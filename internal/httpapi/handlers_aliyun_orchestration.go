// 阿里雲第四輪編排與整合端點：Shift/Balance/Composite 決策、預算接力、
// 限速緩衝、SSRF 防護探活、DNS 聯動、通知通道與 RAM AK 帳齡審計、Prometheus /metrics。
package httpapi

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gakiyukr/cloud-console/internal/aliyunguard/integrations"
	"github.com/gakiyukr/cloud-console/internal/aliyunguard/orchestrate"
	"github.com/gakiyukr/cloud-console/internal/auth"
)

// --- 編排決策 ---

type orchestrationInput struct {
	AccountID int64                        `json:"accountId"`
	Mode      string                       `json:"mode"` // shift / balance / composite
	Shift     *orchestrate.ShiftConfig     `json:"shift"`
	Balance   *orchestrate.BalanceConfig   `json:"balance"`
	Composite *orchestrate.CompositeConfig `json:"composite"`
	Budget    *orchestrate.BudgetConfig    `json:"budget"`
	Buffer    *orchestrate.BufferConfig    `json:"buffer"`
	Probe     *orchestrate.ProbeConfig     `json:"probe"`
	Costs     []orchestrate.CostSnapshot   `json:"costs"`
	Members   []orchestrate.Member         `json:"members"`
	DryRun    bool                         `json:"dryRun"`
}

func (s *Server) handleAliyunOrchestrationPlan(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body orchestrationInput
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	// 從雲端 audit 快取或即時audit 取得實例清單；前端可覆寫 members 供試算。
	members := body.Members
	if len(members) == 0 {
		members = s.aliyunMembersFromAudit(id, client)
	}
	now := s.now()

	var plan orchestrate.Plan
	switch strings.ToLower(body.Mode) {
	case "shift":
		if body.Shift == nil {
			writeError(w, http.StatusBadRequest, "shift 設定為必填。")
			return
		}
		plan, err = orchestrate.ShiftPlan(*body.Shift, members, now)
	case "balance":
		if body.Balance == nil {
			writeError(w, http.StatusBadRequest, "balance 設定為必填。")
			return
		}
		plan = orchestrate.BalancePlan(*body.Balance, members)
	case "composite":
		if body.Composite == nil {
			writeError(w, http.StatusBadRequest, "composite 設定為必填。")
			return
		}
		plan, err = orchestrate.CompositePlan(*body.Composite, members)
	default:
		writeError(w, http.StatusBadRequest, "mode 必須是 shift、balance 或 composite。")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var budget *orchestrate.BudgetReport
	if body.Budget != nil {
		report := orchestrate.EvaluateBudget(*body.Budget, body.Costs, body.Shift.Order)
		budget = &report
	}
	bufferActions := []orchestrate.Action{}
	if body.Buffer != nil {
		for i := range members {
			if act, ok := orchestrate.BufferAction(*body.Buffer, members[i]); ok {
				bufferActions = append(bufferActions, act)
			}
		}
	}
	if !body.DryRun {
		// 實際套用動作：開關機／限速（限速由 EIP ModifyEipAddressAttribute 執行）。
		applied := 0
		for _, act := range append(append([]orchestrate.Action(nil), plan.Actions...), bufferActions...) {
			if err := s.applyOrchestrationAction(client, act); err != nil {
				s.logAliyunOp(id, "aliyun_orchestration_apply", "failure", fmt.Sprintf(`{"instanceId":%q,"type":%q,"error":%q}`, act.InstanceID, act.Type, err.Error()))
				writeError(w, http.StatusBadGateway, fmt.Sprintf("套用 %s 失敗: %v", act.InstanceID, err))
				return
			}
			applied++
		}
		s.logAliyunOp(id, "aliyun_orchestration_apply", "success", fmt.Sprintf(`{"mode":%q,"applied":%d}`, plan.Mode, applied))
		s.dropAliyunInstanceCaches(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "plan": plan, "budget": budget, "bufferActions": bufferActions,
		"dryRun": body.DryRun, "applied": !body.DryRun,
	})
}

func (s *Server) aliyunMembersFromAudit(id int64, client AliyunClient) []orchestrate.Member {
	payload, ok := aliyunCacheLookup(&s.aliyunMu, s.aliyunAudit, id, false, s.now())
	if !ok {
		return nil
	}
	instances, _ := payload["instances"].([]any)
	out := make([]orchestrate.Member, 0, len(instances))
	for _, raw := range instances {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		region, _ := m["region"].(string)
		instanceID, _ := m["instanceId"].(string)
		name, _ := m["name"].(string)
		status, _ := m["status"].(string)
		limit, _ := m["bandwidthMbps"].(float64)
		outGB := 0.0
		if v, ok := m["outMbps"].(float64); ok && limit > 0 {
			// 以 60 秒取样估算每小時流量，供決策 reference。
			outGB = v * 3600 / 8 / 1024
		}
		out = append(out, orchestrate.Member{
			InstanceID: instanceID, Region: region, Name: name,
			Running: strings.EqualFold(status, "Running"),
			LimitGB: 100, TrafficGB: outGB, BandwidthMbps: int(limit),
		})
	}
	return out
}

func (s *Server) applyOrchestrationAction(client AliyunClient, act orchestrate.Action) error {
	switch act.Type {
	case "start":
		return client.StartInstance(act.Region, act.InstanceID)
	case "stop":
		return client.StopInstanceWithMode(act.Region, act.InstanceID, "StopCharging", false)
	case "throttle", "restore":
		attrs, err := client.DescribeInstance(act.Region, act.InstanceID)
		if err != nil {
			return err
		}
		if attrs.EIPAllocationID != "" {
			return client.ModifyEIPAttribute(act.Region, attrs.EIPAllocationID, act.Value, "")
		}
		return client.ModifyBandwidth(act.Region, act.InstanceID, act.Value)
	default:
		return fmt.Errorf("不支援的編排動作: %s", act.Type)
	}
}

// --- 業務探活 ---

func (s *Server) handleAliyunProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL            string `json:"url"`
		Host           string `json:"host"`
		Port           string `json:"port"`
		Mode           string `json:"mode"` // http / tcp
		TimeoutSeconds int    `json:"timeoutSeconds"`
		ExpectedStatus int    `json:"expectedStatus"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	// 面板强制禁用 AllowPrivateIP。
	cfg := orchestrate.SanitizeProbeConfig(orchestrate.ProbeConfig{
		URL: body.URL, TimeoutSeconds: body.TimeoutSeconds, ExpectedStatus: body.ExpectedStatus,
	})
	var res orchestrate.Healthy
	if strings.EqualFold(body.Mode, "tcp") {
		res = orchestrate.TCPProbe(r.Context(), body.Host, body.Port, body.TimeoutSeconds, false)
	} else {
		res = orchestrate.HTTPProbe(r.Context(), cfg, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"probe": res})
}

// --- DNS 聯動 ---

func (s *Server) handleAliyunDNSUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Target integrations.DNSRecordTarget `json:"target"`
		DOHURL string                       `json:"dohUrl"`
		Verify bool                         `json:"verify"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	_, _, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	results, err := integrations.UpdateDNS(r.Context(), body.Target, body.DOHURL, body.Verify, nil)
	if err != nil {
		s.logAliyunOp(id, "aliyun_dns_update", "failure", fmt.Sprintf(`{"provider":%q,"record":%q,"error":%q}`, body.Target.Provider, body.Target.RecordName, err.Error()))
		writeError(w, http.StatusBadGateway, "DNS 更新失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_dns_update", "success", fmt.Sprintf(`{"provider":%q,"record":%q,"verified":%t}`, body.Target.Provider, body.Target.RecordName, results[0].DoHVerified))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": results})
}

// --- 通知通道與 RAM AK 審計 ---

func (s *Server) handleAliyunNotifyTest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Config integrations.NotifyConfig `json:"config"`
		Title  string                    `json:"title"`
		Body   string                    `json:"body"`
		Urgent bool                      `json:"urgent"`
	}
	if err := readJSON(r, &body); err != nil || body.Title == "" {
		writeError(w, http.StatusBadRequest, "title 為必填。")
		return
	}
	_, _, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if body.Config.DND.Timezone == "" {
		body.Config.DND.Timezone = "Asia/Taipei"
	}
	results := integrations.DispatchNotifications(r.Context(), body.Config, body.Title, body.Body, body.Urgent, nil)
	s.logAliyunOp(id, "aliyun_notify_test", "success", fmt.Sprintf(`{"channels":%d}`, len(results)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": results})
}

func (s *Server) handleAliyunRAMAudit(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, _, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	_, ak, sk, err := s.aliyunCredentials(id)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取憑證失敗")
		return
	}
	res := integrations.AuditRAMAccessKeys(ak, sk, "", s.now(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": res.Error == "", "audit": res})
}

// --- Prometheus /api/metrics（Bearer API Key 或管理 session） ---

// metricsRegistry 由 httpapi 層蒐集匿名化指標，不暴露實例 ID、IP 或 AK。
type metricsRegistry struct {
	mu      sync.Mutex
	gauges  map[string]float64
	updated time.Time
}

var appMetrics = &metricsRegistry{gauges: map[string]float64{}}

func (m *metricsRegistry) set(key string, value float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gauges[key] = value
	m.updated = time.Now()
}

// HandleMetrics 同時接受 METRICS_API_KEY Bearer 與登入 session；
// 兩者皆無時回 401。標籤已匿名化（僅帳號 ID 與風險等級）。
func (s *Server) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	key := s.deps.Config.MetricsAPIKey
	if key != "" {
		given := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if subtle.ConstantTimeCompare([]byte(given), []byte(key)) == 1 {
			s.writeMetrics(w)
			return
		}
	}
	session, err := auth.LookupSession(s.deps.DB, auth.SessionToken(r), s.now())
	if err == nil && session != nil && (session.AuthMethod == "emergency" || s.ssoSessionAllowed(session)) {
		s.writeMetrics(w)
		return
	}
	writeError(w, http.StatusUnauthorized, "需 METRICS_API_KEY Bearer 或管理 session")
}

func (s *Server) writeMetrics(w http.ResponseWriter) {
	appMetrics.mu.Lock()
	gauges := make(map[string]float64, len(appMetrics.gauges))
	for k, v := range appMetrics.gauges {
		gauges[k] = v
	}
	appMetrics.mu.Unlock()

	// 從 DB 讀取操作日誌與帳號統計（不讀取敏感欄位）。
	conn := s.deps.DB
	var aliyunAccounts, totalAccounts, recentFailures int
	_ = conn.QueryRow("SELECT COUNT(*) FROM aliyun_accounts").Scan(&aliyunAccounts)
	_ = conn.QueryRow("SELECT COUNT(*) FROM accounts").Scan(&totalAccounts)
	_ = conn.QueryRow("SELECT COUNT(*) FROM operation_log WHERE status = 'failure' AND created_at >= ?", s.now().Add(-24*time.Hour).UTC().Format("2006-01-02 15:04:05")).Scan(&recentFailures)

	lines := []string{
		"# HELP cloud_console_accounts_total 已設定的雲端帳號數",
		"# TYPE cloud_console_accounts_total gauge",
		fmt.Sprintf("cloud_console_accounts_total{provider=\"aliyun\"} %d", aliyunAccounts),
		fmt.Sprintf("cloud_console_accounts_total{provider=\"all\"} %d", totalAccounts),
		"# HELP cloud_console_operation_failures_24h 近 24 小時失敗操作數",
		"# TYPE cloud_console_operation_failures_24h gauge",
		fmt.Sprintf("cloud_console_operation_failures_24h %d", recentFailures),
	}
	keys := make([]string, 0, len(gauges))
	for k := range gauges {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		lines = append(lines, "# HELP cloud_console_orchestration_gauge 編排匿名化指標", "# TYPE cloud_console_orchestration_gauge gauge")
		for _, k := range keys {
			lines = append(lines, fmt.Sprintf("cloud_console_orchestration_gauge{metric=%q} %s", sanitizeLabel(k), strconv.FormatFloat(gauges[k], 'f', -1, 64)))
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
}

func sanitizeLabel(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == ':' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
