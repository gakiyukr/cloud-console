package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

var powerMessages = map[string]string{
	"start":     "已送出開機請求。",
	"stop":      "已送出關機請求。",
	"reboot":    "已送出重啟請求。",
	"terminate": "已終止執行個體，並自清單移除。",
}

var powerLabels = map[string]string{
	"start": "開機", "stop": "關機", "reboot": "重啟", "terminate": "終止",
}

func (s *Server) handleMachinesList(w http.ResponseWriter, r *http.Request) {
	platform := r.URL.Query().Get("platform")
	if platform != "" && platform != "ec2" && platform != "lightsail" {
		writeError(w, http.StatusBadRequest, "平台參數無效。")
		return
	}
	machines, err := store.ListMachines(s.deps.DB, platform)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取機器清單失敗")
		return
	}
	ddnsByMachine := map[int64][]string{}
	if bindings, bindErr := store.ListDDNSBindings(s.deps.DB, 0); bindErr == nil {
		for _, binding := range bindings {
			ddnsByMachine[binding.MachineID] = append(ddnsByMachine[binding.MachineID], binding.FQDN)
		}
	}
	for index := range machines {
		machines[index].DDNSHostnames = ddnsByMachine[machines[index].ID]
	}
	accountNames := map[int64]string{}
	accounts, _ := store.ListAWSAccounts(s.deps.DB)
	for _, account := range accounts {
		accountNames[account.ID] = account.Name
	}

	type groupKey struct {
		accountID int64
		platform  string
		region    string
	}
	groups := map[groupKey][]store.Machine{}
	for _, machine := range machines {
		var accountID int64
		if machine.AWSAccountID != nil {
			accountID = *machine.AWSAccountID
		}
		key := groupKey{accountID: accountID, platform: machine.Platform, region: machine.Region}
		groups[key] = append(groups[key], machine)
	}

	states := map[int64]map[string]any{}
	for key, group := range groups {
		accountID := key.accountID
		var accountPtr *int64
		if accountID > 0 {
			accountPtr = &accountID
		}
		_, client, err := s.awsFor(r.Context(), accountPtr)
		if err != nil {
			for _, machine := range group {
				states[machine.ID] = failedMachineState()
			}
			continue
		}
		if key.platform == "lightsail" {
			instances, err := client.ListLightsail(r.Context(), key.region)
			if err != nil {
				for _, machine := range group {
					states[machine.ID] = failedMachineState()
				}
				continue
			}
			byName := map[string]any{}
			for _, inst := range instances {
				byName[inst.Name] = map[string]any{
					"state": inst.State, "publicDnsName": "", "publicIpAddress": inst.PublicIP, "ipv6Address": inst.IPv6,
				}
			}
			for _, machine := range group {
				if state, ok := byName[machine.InstanceID]; ok {
					states[machine.ID] = state.(map[string]any)
				} else {
					states[machine.ID] = failedMachineState()
				}
			}
			continue
		}
		ids := make([]string, 0, len(group))
		for _, machine := range group {
			ids = append(ids, machine.InstanceID)
		}
		found, err := client.DescribeEC2(r.Context(), key.region, ids)
		if err != nil {
			for _, machine := range group {
				states[machine.ID] = failedMachineState()
			}
			continue
		}
		for _, machine := range group {
			if inst, ok := found[machine.InstanceID]; ok {
				states[machine.ID] = map[string]any{
					"state": inst.State, "publicDnsName": inst.PublicDNS,
					"publicIpAddress": inst.PublicIP, "ipv6Address": inst.IPv6,
				}
			} else {
				states[machine.ID] = failedMachineState()
			}
		}
	}

	out := make([]map[string]any, 0, len(machines))
	for _, machine := range machines {
		state := states[machine.ID]
		if state == nil {
			state = failedMachineState()
		}
		var accountName any
		if machine.AWSAccountID != nil {
			accountName = accountNames[*machine.AWSAccountID]
		}
		item := map[string]any{
			"id": machine.ID, "awsAccountId": machine.AWSAccountID, "region": machine.Region,
			"instanceId": machine.InstanceID, "name": machine.Name, "platform": machine.Platform,
			"isWavelength": machine.IsWavelength, "createdAt": machine.CreatedAt,
			"awsAccountName": accountName, "ddnsHostnames": []string{},
		}
		for k, v := range state {
			item[k] = v
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}

func failedMachineState() map[string]any {
	return map[string]any{
		"state": "查詢失敗", "publicDnsName": "查詢失敗",
		"publicIpAddress": "查詢失敗", "ipv6Address": "查詢失敗",
	}
}

type machineInput struct {
	AWSAccountID *int64 `json:"awsAccountId"`
	Region       string `json:"region"`
	InstanceID   string `json:"instanceId"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	IsWavelength bool   `json:"isWavelength"`
}

func (s *Server) handleMachinesCreate(w http.ResponseWriter, r *http.Request) {
	var in machineInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in.Region = strings.TrimSpace(in.Region)
	in.InstanceID = strings.TrimSpace(in.InstanceID)
	in.Name = strings.TrimSpace(in.Name)
	if in.Platform != "lightsail" {
		in.Platform = "ec2"
	}
	if in.Region == "" || in.InstanceID == "" || in.Name == "" {
		writeError(w, http.StatusBadRequest, "地區、執行個體 ID 與顯示名稱為必填")
		return
	}
	if in.AWSAccountID == nil || *in.AWSAccountID <= 0 {
		writeError(w, http.StatusBadRequest, "請選擇有效的 AWS 帳號")
		return
	}
	account, err := store.GetAWSAccount(s.deps.DB, *in.AWSAccountID)
	if err != nil || account == nil {
		writeError(w, http.StatusBadRequest, "請選擇有效的 AWS 帳號")
		return
	}
	id, err := store.CreateMachine(s.deps.DB, store.Machine{
		AWSAccountID: in.AWSAccountID, Region: in.Region, InstanceID: in.InstanceID,
		Name: in.Name, Platform: in.Platform, IsWavelength: in.IsWavelength,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "此機器已在清單中。")
			return
		}
		writeError(w, http.StatusInternalServerError, "新增機器失敗")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleMachinesDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "機器 ID 無效。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, id)
	if err != nil || machine == nil {
		writeError(w, http.StatusNotFound, "機器不存在。")
		return
	}
	if err := store.DeleteMachine(s.deps.DB, id); err != nil {
		writeError(w, http.StatusInternalServerError, "移除機器失敗")
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "machine_remove", Region: &machine.Region, InstanceID: &machine.InstanceID,
		Status: "success", Detail: strPtr(fmt.Sprintf("已移除機器「%s」", machine.Name)), AWSAccountID: machine.AWSAccountID,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMachinesAction(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "機器 ID 無效。")
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if _, ok := powerMessages[body.Action]; !ok {
		writeError(w, http.StatusBadRequest, "不支援的操作。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, id)
	if err != nil || machine == nil {
		writeError(w, http.StatusBadRequest, "指定的機器不在清單內。")
		return
	}
	_, client, err := s.awsFor(r.Context(), machine.AWSAccountID)
	if err != nil {
		s.logMachineFailure(r.Context(), machine, body.Action, err)
		writeError(w, http.StatusInternalServerError, powerLabels[body.Action]+"操作失敗。")
		return
	}
	if machine.Platform == "lightsail" {
		err = client.LightsailAction(r.Context(), machine.Region, machine.InstanceID, body.Action)
	} else {
		err = client.EC2Action(r.Context(), machine.Region, machine.InstanceID, body.Action)
	}
	if err != nil {
		s.logMachineFailure(r.Context(), machine, body.Action, err)
		writeError(w, http.StatusInternalServerError, powerLabels[body.Action]+"操作失敗。")
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: body.Action, Region: &machine.Region, InstanceID: &machine.InstanceID,
		Status: "success", AWSAccountID: machine.AWSAccountID,
	})
	if body.Action == "terminate" {
		_ = store.DeleteMachine(s.deps.DB, machine.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": powerMessages[body.Action]})
}

func (s *Server) logMachineFailure(ctx context.Context, machine *store.Machine, action string, cause error) {
	_ = ctx
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, Region: &machine.Region, InstanceID: &machine.InstanceID,
		Status: "failure", Detail: strPtr(cause.Error()), AWSAccountID: machine.AWSAccountID,
	})
}

func strPtr(value string) *string { return &value }
