package httpapi

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleReservedIPsList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	account, client, region, compartment, err := s.ociNetworkContext(query.Get("account_id"), query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	regions := []string{region}
	if strings.TrimSpace(query.Get("region")) == "" {
		cached, _ := store.ListOCIRegions(s.deps.DB, account.ID)
		regions = regions[:0]
		for _, item := range cached {
			if strings.EqualFold(item.Status, "READY") {
				regions = append(regions, item.Region)
			}
		}
		if len(regions) == 0 {
			regions = []string{account.Region}
		}
	}
	var items []oci.ReservedIP
	var warnings []string
	for _, targetRegion := range regions {
		found, err := client.ListReservedPublicIPs(r.Context(), targetRegion, compartment)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("區域 %s 保留 IP 清單取得失敗：%v", targetRegion, err))
			continue
		}
		items = append(items, found...)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].TimeCreated > items[j].TimeCreated })
	if items == nil {
		items = []oci.ReservedIP{}
	}
	payload := map[string]any{"reservedIps": items, "region": strings.Join(regions, ",")}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleReservedIPCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID   any    `json:"accountId"`
		Region      string `json:"region"`
		DisplayName string `json:"displayName"`
		PrivateIPID string `json:"privateIpId"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	account, client, region, compartment, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	privateIPID := strings.TrimSpace(body.PrivateIPID)
	if privateIPID != "" {
		if err := client.ReleaseEphemeralForPrivateIP(r.Context(), region, compartment, privateIPID, ""); err != nil {
			writeError(w, http.StatusBadGateway, "釋放臨時公網 IP 失敗: "+err.Error())
			return
		}
	}
	created, err := client.CreateReservedPublicIP(r.Context(), region, compartment, strings.TrimSpace(body.DisplayName), privateIPID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "申請保留公網 IP 失敗: "+err.Error())
		return
	}
	display := body.DisplayName
	if display == "" && created != nil {
		display = created.IPAddress
	}
	s.logOCIResource(account, "create-reserved-ip", region, stringOrEmpty(created), display)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reservedIp": created, "region": region})
}

func (s *Server) handleReservedIPUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "保留公網 IP OCID 格式無效")
		return
	}
	var body struct {
		AccountID   any    `json:"accountId"`
		Region      string `json:"region"`
		PrivateIPID string `json:"privateIpId"`
		DisplayName string `json:"displayName"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	account, client, region, compartment, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	privateIPID := strings.TrimSpace(body.PrivateIPID)
	if privateIPID != "" {
		if err := client.ReleaseEphemeralForPrivateIP(r.Context(), region, compartment, privateIPID, id); err != nil {
			writeError(w, http.StatusBadGateway, "釋放臨時公網 IP 失敗: "+err.Error())
			return
		}
	}
	updated, err := client.UpdateReservedPublicIP(r.Context(), region, id, privateIPID, strings.TrimSpace(body.DisplayName))
	if err != nil {
		writeError(w, http.StatusBadGateway, "更新保留公網 IP 失敗: "+err.Error())
		return
	}
	action := "unassign-reserved-ip"
	if privateIPID != "" {
		action = "assign-reserved-ip"
	}
	display := body.DisplayName
	if display == "" && updated != nil {
		display = updated.IPAddress
	}
	s.logOCIResource(account, action, region, id, display)
	message := "已成功解綁保留 IP"
	if privateIPID != "" {
		message = "已成功綁定保留 IP"
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reservedIp": updated, "message": message})
}

func (s *Server) handleReservedIPDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "保留公網 IP OCID 格式無效")
		return
	}
	query := r.URL.Query()
	account, client, region, _, err := s.ociNetworkContext(query.Get("account_id"), query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.DeleteReservedPublicIP(r.Context(), region, id); err != nil {
		writeError(w, http.StatusBadGateway, "釋放保留公網 IP 失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "delete-reserved-ip", region, id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "保留公網 IP 已成功釋放。"})
}

func (s *Server) handleOCIVNICsList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	query := r.URL.Query()
	instanceID := strings.TrimSpace(query.Get("instance_id"))
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	account, client, region, compartment, err := s.ociNetworkContext(id, query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = account
	items, err := client.ListInstanceVNICs(r.Context(), region, compartment, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 VNIC 失敗: "+err.Error())
		return
	}
	if items == nil {
		items = []oci.VNICOption{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "region": region})
}

func stringOrEmpty(item *oci.ReservedIP) string {
	if item == nil {
		return ""
	}
	return item.ID
}
