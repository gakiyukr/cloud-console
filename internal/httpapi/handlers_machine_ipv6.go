// EC2／Lightsail 機器 IPv6 開通。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleMachineIPv6(w http.ResponseWriter, r *http.Request) {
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
	if machine.IsWavelength {
		writeError(w, http.StatusBadRequest, "Wavelength Zone 不支援 IPv6。")
		return
	}
	account, client, err := s.awsFor(r.Context(), machine.AWSAccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	platform := strings.ToLower(strings.TrimSpace(machine.Platform))
	var outcome *awsIPv6Outcome
	var enableErr error
	if platform == "lightsail" {
		outcome, enableErr = client.EnableLightsailIPv6(r.Context(), machine.Region, machine.InstanceID)
	} else {
		outcome, enableErr = client.EnableEC2IPv6(r.Context(), machine.Region, machine.InstanceID)
		if enableErr != nil && platform == "" && strings.Contains(enableErr.Error(), "找不到執行個體") {
			platform = "lightsail"
			outcome, enableErr = client.EnableLightsailIPv6(r.Context(), machine.Region, machine.InstanceID)
		}
	}
	if enableErr != nil {
		detail := enableErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "enable-ipv6", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
			Region: &machine.Region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "開通 IPv6 失敗："+enableErr.Error())
		return
	}
	if platform == "" {
		platform = "ec2"
	}
	raw, _ := json.Marshal(map[string]any{
		"platform": platform, "ipv6_address": outcome.IPv6Address, "rebooted": outcome.Rebooted,
	})
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "enable-ipv6", AWSAccountID: &account.ID, InstanceID: &machine.InstanceID,
		Region: &machine.Region, Status: "success", Detail: &text,
	})
	message := "IPv6 已開通"
	if outcome.IPv6Address != "" {
		message = "IPv6 已開通：" + outcome.IPv6Address
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "platform": platform, "ipv6Address": outcome.IPv6Address,
		"rebooted": outcome.Rebooted, "warnings": outcome.Warnings, "message": message,
	})
}

type awsIPv6Outcome = aws.IPv6EnableOutcome
