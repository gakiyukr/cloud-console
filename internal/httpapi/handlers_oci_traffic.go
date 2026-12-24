package httpapi

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var trafficIntervalPattern = regexp.MustCompile(`^[0-9]+(m|h|d)$`)

func (s *Server) handleOCITraffic(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	query := r.URL.Query()
	vnicID := strings.TrimSpace(query.Get("vnic_id"))
	if !ocidOK(vnicID) {
		writeError(w, http.StatusBadRequest, "請提供有效的 VNIC OCID")
		return
	}
	startText := strings.TrimSpace(query.Get("start"))
	endText := strings.TrimSpace(query.Get("end"))
	start, err1 := time.Parse(time.RFC3339, startText)
	end, err2 := time.Parse(time.RFC3339, endText)
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "時間格式不正確")
		return
	}
	if !end.After(start) {
		writeError(w, http.StatusBadRequest, "結束時間必須晚於開始時間")
		return
	}
	interval := strings.TrimSpace(query.Get("interval"))
	if interval == "" {
		interval = "5m"
	}
	if !trafficIntervalPattern.MatchString(interval) {
		writeError(w, http.StatusBadRequest, "間隔格式無效（如 1m、5m、60m）")
		return
	}
	_, client, region, compartment, err := s.ociNetworkContext(id, query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	series, err := client.GetTrafficData(r.Context(), region, compartment, vnicID, start, end, interval)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取流量失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"points": series})
}

func (s *Server) handleOCITrafficSummary(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	query := r.URL.Query()
	vnicID := strings.TrimSpace(query.Get("vnic_id"))
	if !ocidOK(vnicID) {
		writeError(w, http.StatusBadRequest, "請先選擇 VNIC")
		return
	}
	year, err1 := strconv.Atoi(query.Get("year"))
	month, err2 := strconv.Atoi(query.Get("month"))
	if err1 != nil || err2 != nil || year < 2020 || year > 2100 || month < 1 || month > 12 {
		writeError(w, http.StatusBadRequest, "年月參數無效")
		return
	}
	_, client, region, compartment, err := s.ociNetworkContext(id, query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inbound, outbound, err := client.GetMonthlyTraffic(r.Context(), region, compartment, vnicID, year, month)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取月度流量失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inbound": inbound, "outbound": outbound, "vnicCount": 1, "warnings": []string{},
	})
}
