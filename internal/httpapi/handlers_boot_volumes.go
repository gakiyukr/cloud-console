// OCI 引導卷 API。
package httpapi

import (
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleBootVolumesList(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, region, compartment, err := s.ociNetworkContext(accountID, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := client.ListBootVolumes(r.Context(), region, compartment)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取引導卷失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleBootVolumeUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "引導卷 OCID 格式無效")
		return
	}
	var body struct {
		AccountID int64  `json:"accountId"`
		Region    string `json:"region"`
		SizeInGBs *int64 `json:"sizeInGBs"`
		VpusPerGB *int64 `json:"vpusPerGB"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if body.SizeInGBs == nil && body.VpusPerGB == nil {
		writeError(w, http.StatusBadRequest, "請提供 sizeInGBs 或 vpusPerGB")
		return
	}
	if body.SizeInGBs != nil && (*body.SizeInGBs < 50 || *body.SizeInGBs > 32768) {
		writeError(w, http.StatusBadRequest, "引導卷大小須為 50–32768 GB")
		return
	}
	if body.VpusPerGB != nil && (*body.VpusPerGB < 0 || *body.VpusPerGB > 120) {
		writeError(w, http.StatusBadRequest, "VPUs/GB 須為 0–120")
		return
	}
	accountPtr := body.AccountID
	account, client, region, err := s.resolveOCIContext(&accountPtr, "", strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.UpdateBootVolume(r.Context(), region, id, body.SizeInGBs, body.VpusPerGB); err != nil {
		writeError(w, http.StatusBadGateway, "更新引導卷失敗: "+err.Error())
		return
	}
	detail := "{}"
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "boot-volume-update", OCIAccountID: &account.ID, Region: &region, InstanceID: &id, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBootVolumeDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "引導卷 OCID 格式無效")
		return
	}
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	account, client, region, compartment, err := s.ociNetworkContext(accountID, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.DeleteBootVolume(r.Context(), region, compartment, id); err != nil {
		writeError(w, http.StatusBadGateway, "刪除引導卷失敗: "+err.Error())
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "boot-volume-delete", OCIAccountID: &account.ID, Region: &region, InstanceID: &id, Status: "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
