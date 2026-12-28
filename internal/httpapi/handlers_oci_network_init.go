// OCI 一鍵初始化網路（SSE）。
package httpapi

import (
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleOCINetworkInit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID int64  `json:"accountId"`
		Region    string `json:"region"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	accountPtr := body.AccountID
	account, client, region, err := s.resolveOCIContext(&accountPtr, "", strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stream := newSSEStream(w)
	result, initErr := client.InitializeNetwork(r.Context(), region, ociCompartment(account),
		func(stage, message string) { stream.progress(stage, message) })
	if initErr != nil {
		detail := initErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "init-network", OCIAccountID: &account.ID, Region: &region, Status: "failure", Detail: &detail,
		})
		stream.failure("網路初始化失敗：" + initErr.Error())
		return
	}
	message := "網路初始化完成，可直接建立執行個體。"
	if len(result.Warnings) > 0 {
		message = "網路初始化完成（" + strings.Join(result.Warnings, "；") + "）"
	}
	stream.result(map[string]any{
		"ok": true, "vcnId": result.VcnID, "subnetId": result.SubnetID,
		"warnings": result.Warnings, "message": message,
	})
	detail := "{\"vcn_id\":\"" + result.VcnID + "\",\"subnet_id\":\"" + result.SubnetID + "\"}"
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "init-network", OCIAccountID: &account.ID, Region: &region, Status: "success", Detail: &detail,
	})
}
