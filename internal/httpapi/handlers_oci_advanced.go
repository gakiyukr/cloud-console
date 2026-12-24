package httpapi

import (
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleInstanceAliasGet(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	alias, err := store.GetInstanceAlias(s.deps.DB, instanceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取別名失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alias": alias})
}

func (s *Server) handleInstanceAliasPut(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		Alias string `json:"alias"`
		Notes string `json:"notes"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	alias := strings.TrimSpace(body.Alias)
	notes := strings.TrimSpace(body.Notes)
	if alias == "" {
		if err := store.DeleteInstanceAlias(s.deps.DB, instanceID); err != nil {
			writeError(w, http.StatusInternalServerError, "刪除別名失敗")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alias": nil})
		return
	}
	if len(alias) > 50 {
		writeError(w, http.StatusBadRequest, "別名長度不可超過 50 個字元")
		return
	}
	if len(notes) > 1000 {
		writeError(w, http.StatusBadRequest, "備註長度不可超過 1000 個字元")
		return
	}
	if err := store.SetInstanceAlias(s.deps.DB, instanceID, alias, notes); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存別名失敗")
		return
	}
	item, _ := store.GetInstanceAlias(s.deps.DB, instanceID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alias": item})
}

func (s *Server) handleInstanceNameUpdate(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 255 {
		writeError(w, http.StatusBadRequest, "名稱必須為 1 至 255 個字元")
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
	current, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 OCI 實例失敗: "+err.Error())
		return
	}
	previous := ""
	if current != nil {
		previous = current.DisplayName
	}
	if err := client.UpdateInstanceName(r.Context(), region, instanceID, name); err != nil {
		writeError(w, http.StatusBadGateway, "修改名稱失敗: "+err.Error())
		return
	}
	detail := fmt.Sprintf(`{"previous_name":%q,"new_name":%q}`, previous, name)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "rename", OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: &name, Region: &region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

func (s *Server) handleInstanceSpecUpdate(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID   any      `json:"accountId"`
		Region      string   `json:"region"`
		OCPUs       *float64 `json:"ocpus"`
		MemoryInGBs *float64 `json:"memoryInGBs"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if body.OCPUs == nil && body.MemoryInGBs == nil {
		writeError(w, http.StatusBadRequest, "請提供 ocpus 或 memoryInGBs")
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
	current, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil || current == nil {
		writeError(w, http.StatusBadGateway, "讀取 OCI 實例失敗")
		return
	}
	shape := current.Shape
	if !strings.HasSuffix(shape, ".Flex") {
		writeError(w, http.StatusConflict, fmt.Sprintf("此執行個體為固定規格（%s），不支援調整 OCPU／記憶體。", shape))
		return
	}
	maxOCPUs, maxMemory := 64.0, 1024.0
	if shape == "VM.Standard.A1.Flex" {
		maxOCPUs, maxMemory = 4, 24
	}
	ocpus := 1.0
	if current.OCPUs != nil {
		ocpus = float64(*current.OCPUs)
	}
	if body.OCPUs != nil {
		ocpus = *body.OCPUs
	}
	memory := 1.0
	if current.MemoryInGBs != nil {
		memory = float64(*current.MemoryInGBs)
	}
	if body.MemoryInGBs != nil {
		memory = *body.MemoryInGBs
	}
	if math.Trunc(ocpus) != ocpus || ocpus < 1 || ocpus > maxOCPUs {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("OCPU 數須為 1–%.0f", maxOCPUs))
		return
	}
	if math.Trunc(memory) != memory || memory < 1 || memory > maxMemory {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("記憶體須為 1–%.0f GB", maxMemory))
		return
	}
	ocpus32, memory32 := float32(ocpus), float32(memory)
	if err := client.UpdateInstanceShape(r.Context(), region, instanceID, &ocpus32, &memory32); err != nil {
		writeError(w, http.StatusBadGateway, "更新規格失敗: "+err.Error())
		return
	}
	detail := fmt.Sprintf(`{"shape":%q,"ocpus":%g,"memory_in_gbs":%g}`, shape, ocpus, memory)
	display := current.DisplayName
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "update-spec", OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: &display, Region: &region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "shape": shape, "ocpus": ocpus, "memoryInGBs": memory})
}
