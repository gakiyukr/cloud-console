// OCI 雲層／主機防火牆與 root 密碼。
package httpapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

var rootPasswordInputPattern = regexp.MustCompile(`^[A-Za-z0-9!@#$%^&*._+-]{8,64}$`)

func (s *Server) handleInstanceFirewall(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		CleanHost *bool  `json:"cleanHost"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取執行個體失敗: "+err.Error())
		return
	}
	displayName := instance.DisplayName
	added, warnings, err := client.OpenInstanceSecurityList(r.Context(), region, ociCompartment(account), instanceID)
	if err != nil {
		s.logOCIFailure(account, instanceID, displayName, "open-firewall", err)
		writeError(w, http.StatusBadGateway, "設定雲層防火牆失敗: "+err.Error())
		return
	}
	cleanHost := body.CleanHost == nil || *body.CleanHost
	hostCleaned := false
	if cleanHost {
		if strings.EqualFold(instance.LifecycleState, "RUNNING") {
			if _, err := client.CleanHostFirewall(r.Context(), region, ociCompartment(account), instanceID); err != nil {
				warnings = append(warnings, "主機端 Cloud Agent 清理未成功（"+err.Error()+"）。雲層規則已生效，其他埠若仍不通請手動於主機端清理 iptables。")
			} else {
				hostCleaned = true
			}
		} else {
			warnings = append(warnings, "執行個體狀態為 "+instance.LifecycleState+"（非開機），已跳過主機端 iptables 清理。請開機後單獨執行「主機防火牆」操作。")
		}
	}
	message := "安全清單原本即已全開，未做變更。"
	if len(added) > 0 {
		message = "安全清單已全開（新增 " + strconv.Itoa(len(added)) + " 條雲層規則）。"
	}
	if hostCleaned {
		message += "主機端 iptables REJECT 規則亦已清理。"
	}
	s.logOCISuccess(account, instanceID, displayName, region, "open-firewall", map[string]any{
		"added_rules": added, "host_clean_attempted": cleanHost, "host_clean_success": hostCleaned,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "added": added, "warnings": warnings, "message": message,
	})
}

func (s *Server) handleInstanceHostFirewall(w http.ResponseWriter, r *http.Request) {
	account, client, region, instanceID, ok := s.instanceOCIContext(w, r)
	if !ok {
		return
	}
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取執行個體失敗: "+err.Error())
		return
	}
	if !strings.EqualFold(instance.LifecycleState, "RUNNING") {
		writeError(w, http.StatusConflict, "執行個體必須在開機狀態才能清理主機防火牆")
		return
	}
	result, err := client.CleanHostFirewall(r.Context(), region, ociCompartment(account), instanceID)
	if err != nil {
		s.logOCIFailure(account, instanceID, instance.DisplayName, "clean-host-firewall", err)
		writeError(w, http.StatusBadGateway, "清理主機防火牆失敗: "+err.Error())
		return
	}
	s.logOCISuccess(account, instanceID, instance.DisplayName, region, "clean-host-firewall", map[string]any{
		"command_id": result.CommandID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "commandId": result.CommandID, "output": result.Output, "message": "主機端 iptables REJECT 規則已清理。",
	})
}

func (s *Server) handleInstanceRootPassword(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		Password  string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if !rootPasswordInputPattern.MatchString(body.Password) {
		writeError(w, http.StatusBadRequest, "root 密碼只允許字母、數字與 !@#$%^&*._+-，長度 8-64")
		return
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取執行個體失敗: "+err.Error())
		return
	}
	if !strings.EqualFold(instance.LifecycleState, "RUNNING") {
		writeError(w, http.StatusConflict, "執行個體必須在開機狀態才能重設 root 密碼")
		return
	}
	result, err := client.SetRootPassword(r.Context(), region, ociCompartment(account), instanceID, body.Password)
	if err != nil {
		s.logOCIFailure(account, instanceID, instance.DisplayName, "reset-root-password", err)
		writeError(w, http.StatusBadGateway, "重設 root 密碼失敗: "+err.Error())
		return
	}
	detail, _ := json.Marshal(map[string]any{"command_id": result.CommandID})
	text := string(detail)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "reset-root-password", OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: strPtrOrNil(instance.DisplayName), Region: &region, Status: "success", Detail: &text,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "commandId": result.CommandID, "output": result.Output, "message": "root 密碼已更新。",
	})
}
