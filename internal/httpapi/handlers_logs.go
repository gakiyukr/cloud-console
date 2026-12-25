package httpapi

import (
	"net/http"
	"strconv"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	status := query.Get("status")
	if status != "" && status != "success" && status != "failure" {
		writeError(w, http.StatusBadRequest, "status 參數無效")
		return
	}
	limit := 200
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "limit 參數無效")
			return
		}
		if parsed > 1000 {
			parsed = 1000
		}
		limit = parsed
	}
	platform := query.Get("platform")
	if platform != "" && platform != "aws" && platform != "oci" && platform != "aliyun" {
		writeError(w, http.StatusBadRequest, "platform 參數無效")
		return
	}
	logs, err := store.ListOperationLogs(s.deps.DB, store.LogFilter{
		AccountID: query.Get("account_id"), Platform: platform,
		Action: query.Get("action"), Status: status, Limit: limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取操作日誌失敗")
		return
	}
	if logs == nil {
		logs = []store.OperationLog{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}
