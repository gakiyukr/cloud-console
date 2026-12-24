// OCI 執行個體 IPv6 開通／更換／關閉。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) instanceOCIContext(w http.ResponseWriter, r *http.Request) (*store.OCIAccount, OCIClient, string, string, bool) {
	instanceID := r.PathValue("id")
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return nil, nil, "", "", false
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return nil, nil, "", "", false
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, "", "", false
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, "", "", false
	}
	return account, client, region, instanceID, true
}

func (s *Server) handleInstanceIPv6Enable(w http.ResponseWriter, r *http.Request) {
	account, client, region, instanceID, ok := s.instanceOCIContext(w, r)
	if !ok {
		return
	}
	displayName := ""
	if instance, err := client.GetInstance(r.Context(), region, instanceID); err == nil && instance != nil {
		displayName = instance.DisplayName
	}
	result, err := client.EnableInstanceIPv6(r.Context(), region, ociCompartment(account), instanceID)
	if err != nil {
		s.logOCIFailure(account, instanceID, displayName, "enable-ipv6", err)
		writeError(w, http.StatusBadGateway, "開通 IPv6 失敗: "+err.Error())
		return
	}
	s.logOCISuccess(account, instanceID, displayName, region, "enable-ipv6", map[string]any{
		"ipv6_address": result.IPv6Address, "warnings": result.Warnings,
	})
	message := "IPv6 已指派，位址稍後重新整理即可查看。"
	if result.IPv6Address != "" {
		message = "IPv6 已開通：" + result.IPv6Address
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "ipv6Address": result.IPv6Address, "warnings": result.Warnings, "message": message,
	})
}

func (s *Server) handleInstanceIPv6Disable(w http.ResponseWriter, r *http.Request) {
	account, client, region, instanceID, ok := s.instanceOCIContext(w, r)
	if !ok {
		return
	}
	displayName := ""
	if instance, err := client.GetInstance(r.Context(), region, instanceID); err == nil && instance != nil {
		displayName = instance.DisplayName
	}
	result, err := client.DisableInstanceIPv6(r.Context(), region, ociCompartment(account), instanceID)
	if err != nil {
		s.logOCIFailure(account, instanceID, displayName, "disable-ipv6", err)
		writeError(w, http.StatusBadGateway, "關閉 IPv6 失敗: "+err.Error())
		return
	}
	s.logOCISuccess(account, instanceID, displayName, region, "disable-ipv6", map[string]any{
		"removed": result.Removed, "addresses": result.Addresses,
	})
	message := "沒有可移除的 IPv6 位址"
	if result.Removed > 0 {
		message = "已移除 " + strconv.Itoa(result.Removed) + " 個 IPv6 位址"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed": result.Removed, "addresses": result.Addresses, "message": message,
	})
}

func (s *Server) handleInstanceIPv6Rotate(w http.ResponseWriter, r *http.Request) {
	account, client, region, instanceID, ok := s.instanceOCIContext(w, r)
	if !ok {
		return
	}
	displayName := ""
	if instance, err := client.GetInstance(r.Context(), region, instanceID); err == nil && instance != nil {
		displayName = instance.DisplayName
	}
	result, err := client.RotateInstanceIPv6(r.Context(), region, ociCompartment(account), instanceID)
	if err != nil {
		s.logOCIFailure(account, instanceID, displayName, "rotate-ipv6", err)
		writeError(w, http.StatusBadGateway, "更換 IPv6 失敗: "+err.Error())
		return
	}
	s.logOCISuccess(account, instanceID, displayName, region, "rotate-ipv6", map[string]any{
		"previous_ip": result.PreviousIP, "new_ip": result.NewIP, "opened": result.Opened,
	})
	message := "已開通 IPv6：" + result.NewIP
	if result.Opened {
		message = "原先未指派 IPv6，已開通：" + result.NewIP
	} else if result.PreviousIP != "" {
		message = "已更換 IPv6：" + result.PreviousIP + " → " + result.NewIP
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "ipv6Address": result.NewIP, "previousIp": result.PreviousIP,
		"opened": result.Opened, "warnings": result.Warnings, "message": message,
	})
}

func (s *Server) logOCISuccess(account *store.OCIAccount, instanceID, displayName, region, action string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: strPtrOrNil(displayName), Region: &region, Status: "success", Detail: &text,
	})
}
