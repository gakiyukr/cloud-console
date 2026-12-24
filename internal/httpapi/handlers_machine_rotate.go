// EC2／Lightsail 機器換 IP。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleMachineRebootIP(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "機器 ID 無效。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取機器失敗")
		return
	}
	if machine == nil {
		writeError(w, http.StatusBadRequest, "指定的機器不在清單內。")
		return
	}
	var body struct {
		IncludeIPv6 bool `json:"includeIpv6"`
	}
	_ = readJSON(r, &body)
	if machine.IsWavelength && body.IncludeIPv6 {
		writeError(w, http.StatusBadRequest, "Wavelength Zone 不支援 IPv6，無法同時更換 IPv6。")
		return
	}
	account, client, err := s.awsFor(r.Context(), machine.AWSAccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var outcome *aws.RotateIPOutcome
	if strings.EqualFold(machine.Platform, "lightsail") {
		outcome, err = client.RotateLightsailPublicIP(r.Context(), machine.Region, machine.InstanceID, body.IncludeIPv6 && !machine.IsWavelength)
	} else {
		outcome, err = client.RotateEC2PublicIP(r.Context(), machine.Region, machine.InstanceID, body.IncludeIPv6 && !machine.IsWavelength)
		if err != nil && machine.Platform == "" && strings.Contains(err.Error(), "找不到執行個體") {
			outcome, err = client.RotateLightsailPublicIP(r.Context(), machine.Region, machine.InstanceID, body.IncludeIPv6 && !machine.IsWavelength)
		}
	}
	if err != nil {
		detail := err.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "reboot-ip", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
			Region: &machine.Region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "更換 IP 失敗："+err.Error())
		return
	}
	raw, _ := json.Marshal(map[string]any{
		"previous_ip": outcome.PreviousIP, "new_ip": outcome.NewIP,
		"method": outcome.Method, "ipv6_rotated": outcome.IPv6Rotated,
	})
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "reboot-ip", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
		Region: &machine.Region, Status: "success", Detail: &text,
	})
	message := "已更換公網 IP：" + outcome.PreviousIP + " → " + outcome.NewIP
	if outcome.PreviousIP == "" {
		message = "已配置公網 IP：" + outcome.NewIP
	}
	ddnsWarning := ""
	if strings.EqualFold(machine.Platform, "ec2") && !machine.IsWavelength {
		if _, err := s.syncMachineDDNS(r.Context(), machine, outcome.NewIP); err != nil {
			ddnsWarning = "DDNS 同步失敗：" + err.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "previousIp": outcome.PreviousIP, "newIp": outcome.NewIP,
		"method": outcome.Method, "ipv6Rotated": outcome.IPv6Rotated,
		"warnings": outcome.Warnings, "ddnsWarning": nilIfEmpty(ddnsWarning), "message": message,
	})
}
