// EC2 執行個體挑選、Region 清單與機器 IPv6 單獨更換。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleEC2InstancesList(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instances, err := client.ListEC2Instances(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 EC2 執行個體失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"region": region, "instances": instances})
}

func (s *Server) handleEC2RegionsList(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	regions, err := client.ListEC2Regions(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Region 失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions})
}

func (s *Server) handleMachineRotateIPv6(w http.ResponseWriter, r *http.Request) {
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
	if machine.IsWavelength {
		writeError(w, http.StatusBadRequest, "Wavelength Zone 不支援 IPv6。")
		return
	}
	if !strings.EqualFold(machine.Platform, "ec2") {
		writeError(w, http.StatusBadRequest, "目前僅支援 EC2 機器更換 IPv6。")
		return
	}
	account, client, err := s.awsFor(r.Context(), machine.AWSAccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	previous, current, err := client.RotateEC2IPv6(r.Context(), machine.Region, machine.InstanceID)
	if err != nil {
		detail := err.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "rotate-ipv6", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
			Region: &machine.Region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "更換 IPv6 失敗: "+err.Error())
		return
	}
	raw, _ := json.Marshal(map[string]any{"previous_ip": previous, "new_ip": current})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "rotate-ipv6", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
		Region: &machine.Region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "previousIp": previous, "ipv6Address": current,
		"message": "已更換 IPv6：" + previous + " → " + current,
	})
}
