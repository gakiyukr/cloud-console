package httpapi

import (
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleOCICost(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	query := r.URL.Query()
	startText := strings.TrimSpace(query.Get("start"))
	endText := strings.TrimSpace(query.Get("end"))
	if startText == "" || endText == "" {
		writeError(w, http.StatusBadRequest, "請提供 start 與 end 日期（YYYY-MM-DD）")
		return
	}
	start, err1 := time.Parse("2006-01-02", startText)
	end, err2 := time.Parse("2006-01-02", endText)
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "日期格式不正確（YYYY-MM-DD）")
		return
	}
	if end.Before(start) {
		writeError(w, http.StatusBadRequest, "日期範圍不正確")
		return
	}
	if end.Sub(start) > 366*24*time.Hour {
		writeError(w, http.StatusBadRequest, "日期範圍不可超過一年")
		return
	}
	_, client, region, _, err := s.ociNetworkContext(id, query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	report, err := client.GetCostAnalysis(r.Context(), region, startText, endText,
		strings.TrimSpace(query.Get("granularity")),
		strings.TrimSpace(query.Get("query_type")),
		strings.TrimSpace(query.Get("report_type")))
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取成本失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleOCILimits(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	query := r.URL.Query()
	_, client, region, compartment, err := s.ociNetworkContext(id, query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	report, err := client.QueryLimits(r.Context(), region, compartment, strings.TrimSpace(query.Get("service")))
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取配額失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}
