// Package orchestrate 實作阿里雲第四輪多機輪換編排：Shift 排班、Balance 整點均衡、
// Composite 複合條件、月費預算接力／均攤、臨界自動限速緩衝與 SSRF 防護業務探活。
// 本套件只做純決策與受控探測，不直接改寫 guard config；呼叫端依 Plan 套用至實例。
package orchestrate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Member 是參與編排的單一實例狀態快照。
type Member struct {
	InstanceID    string  `json:"instanceId"`
	Region        string  `json:"region"`
	Name          string  `json:"name,omitempty"`
	Running       bool    `json:"running"`
	TrafficGB     float64 `json:"trafficGb"`
	LimitGB       float64 `json:"limitGb"`
	CostUSD       float64 `json:"costUsd"`       // 當月帳單金額（不含 RoundDownDiscount 抹零）
	BandwidthMbps int     `json:"bandwidthMbps"` // 目前 EIP/公網頻寬
	Probe         Healthy `json:"-"`
}

// Healthy 是業務探活結果。
type Healthy struct {
	Checked bool   `json:"checked"`
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Action 是編排對單一實例的建議動作。
type Action struct {
	InstanceID string `json:"instanceId"`
	Region     string `json:"region"`
	Type       string `json:"type"` // start / stop / throttle / restore
	Value      int    `json:"value,omitempty"`
	Reason     string `json:"reason"`
}

// Plan 是編排計算結果。
type Plan struct {
	Mode    string   `json:"mode"`
	Actions []Action `json:"actions"`
	Notes   []string `json:"notes,omitempty"`
	Cursor  int      `json:"cursor,omitempty"`
}

// --- Shift 排班（日／月） ---

type ShiftConfig struct {
	Mode        string   `json:"mode"`  // day / month
	Order       []string `json:"order"` // InstanceID 順序
	Timezone    string   `json:"timezone,omitempty"`
	StartMinute int      `json:"startMinute,omitempty"` // 日排班起始分鐘 0–1439
	IntervalMin int      `json:"intervalMin,omitempty"` // 日排班每輪分鐘數，預設 1440/len(order)
	MonthDay    int      `json:"monthDay,omitempty"`    // 月排班切換日 1–28
}

// ShiftPlan 依日／月排班計算唯一應開機的實例，其餘關機。
func ShiftPlan(cfg ShiftConfig, members []Member, now time.Time) (Plan, error) {
	if len(cfg.Order) == 0 {
		return Plan{}, fmt.Errorf("Shift 編排需要 order 清單")
	}
	byID := map[string]Member{}
	for _, m := range members {
		byID[m.InstanceID] = m
	}
	for _, id := range cfg.Order {
		if _, ok := byID[id]; !ok {
			return Plan{}, fmt.Errorf("Shift order 包含未知實例 %s", id)
		}
	}
	location := time.UTC
	if loc, err := time.LoadLocation(cfg.Timezone); err == nil && cfg.Timezone != "" {
		location = loc
	}
	local := now.In(location)
	cursor := 0
	switch cfg.Mode {
	case "day":
		interval := cfg.IntervalMin
		if interval <= 0 {
			interval = 1440 / len(cfg.Order)
			if interval < 1 {
				interval = 1
			}
		}
		minute := local.Hour()*60 + local.Minute()
		elapsed := minute - cfg.StartMinute
		if elapsed < 0 {
			elapsed += 1440
		}
		cursor = (elapsed / interval) % len(cfg.Order)
	case "month":
		day := cfg.MonthDay
		if day < 1 || day > 28 {
			day = 1
		}
		monthIndex := local.Month() - time.January
		// 每月 day 日輪替一台；若當月日 < day，取上月輪值。
		if local.Day() < day {
			monthIndex--
		}
		cursor = ((int(monthIndex) % len(cfg.Order)) + len(cfg.Order)) % len(cfg.Order)
	default:
		return Plan{}, fmt.Errorf("Shift mode 必須是 day 或 month")
	}
	active := cfg.Order[cursor]
	plan := Plan{Mode: "shift", Cursor: cursor}
	for _, id := range cfg.Order {
		m := byID[id]
		want := id == active
		if want && !m.Running {
			plan.Actions = append(plan.Actions, Action{InstanceID: id, Region: m.Region, Type: "start", Reason: "Shift 排班輪值"})
		} else if !want && m.Running {
			plan.Actions = append(plan.Actions, Action{InstanceID: id, Region: m.Region, Type: "stop", Reason: "Shift 非輪值實例"})
		}
	}
	return plan, nil
}

// --- Balance 整點流量均衡 ---

type BalanceConfig struct {
	TargetGB   float64 `json:"targetGb"`   // 每輪目標流量上限（GB）
	MinRunning int     `json:"minRunning"` // 至少保持幾台開機
	Enabled    bool    `json:"enabled"`
}

// BalancePlan 在整點依流量由低到高挑選足夠實例開機，其他關機；
// 若開機實例流量已超過 TargetGB，啟動下一台分攤。
func BalancePlan(cfg BalanceConfig, members []Member) Plan {
	plan := Plan{Mode: "balance"}
	if !cfg.Enabled || len(members) == 0 {
		return plan
	}
	sorted := append([]Member(nil), members...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Running != sorted[j].Running {
			return sorted[i].Running
		}
		return sorted[i].TrafficGB < sorted[j].TrafficGB
	})
	minRunning := cfg.MinRunning
	if minRunning < 1 {
		minRunning = 1
	}
	if minRunning > len(sorted) {
		minRunning = len(sorted)
	}
	selected := map[string]bool{}
	used := 0.0
	for _, m := range sorted {
		if !m.Running || len(selected) < minRunning || (cfg.TargetGB > 0 && used < cfg.TargetGB) {
			selected[m.InstanceID] = true
			used += m.TrafficGB
		}
	}
	for _, m := range sorted {
		want := selected[m.InstanceID]
		if want && !m.Running {
			plan.Actions = append(plan.Actions, Action{InstanceID: m.InstanceID, Region: m.Region, Type: "start", Reason: fmt.Sprintf("整點流量均衡（目標 %.1f GB）", cfg.TargetGB)})
		} else if !want && m.Running {
			plan.Actions = append(plan.Actions, Action{InstanceID: m.InstanceID, Region: m.Region, Type: "stop", Reason: "整點流量均衡：流量已達目標"})
		}
	}
	return plan
}

// --- Composite 複合條件（OR / AND） ---

type Condition struct {
	Field    string  `json:"field"`    // trafficGb / trafficPercent / running / probeOk / costUsd
	Operator string  `json:"operator"` // gt / gte / lt / lte / eq / neq
	Value    float64 `json:"value"`
}

type CompositeConfig struct {
	Logic      string      `json:"logic"` // and / or
	Conditions []Condition `json:"conditions"`
	OnMatch    string      `json:"onMatch"` // start / stop / throttle
	ThrottleTo int         `json:"throttleTo,omitempty"`
}

// CompositePlan 對每台實例評估複合條件，產生對應動作。
func CompositePlan(cfg CompositeConfig, members []Member) (Plan, error) {
	if len(cfg.Conditions) == 0 {
		return Plan{Mode: "composite"}, nil
	}
	logic := strings.ToLower(strings.TrimSpace(cfg.Logic))
	if logic != "and" && logic != "or" {
		return Plan{}, fmt.Errorf("Composite logic 必須是 and 或 or")
	}
	plan := Plan{Mode: "composite"}
	for _, m := range members {
		matched := logic == "and"
		for _, cond := range cfg.Conditions {
			ok, err := evalCondition(cond, m)
			if err != nil {
				return Plan{}, err
			}
			if logic == "and" {
				matched = matched && ok
			} else {
				matched = matched || ok
			}
		}
		if !matched {
			continue
		}
		switch cfg.OnMatch {
		case "start":
			if !m.Running {
				plan.Actions = append(plan.Actions, Action{InstanceID: m.InstanceID, Region: m.Region, Type: "start", Reason: "Composite 條件成立"})
			}
		case "stop":
			if m.Running {
				plan.Actions = append(plan.Actions, Action{InstanceID: m.InstanceID, Region: m.Region, Type: "stop", Reason: "Composite 條件成立"})
			}
		case "throttle":
			if cfg.ThrottleTo > 0 {
				plan.Actions = append(plan.Actions, Action{InstanceID: m.InstanceID, Region: m.Region, Type: "throttle", Value: cfg.ThrottleTo, Reason: "Composite 條件成立：限速"})
			}
		default:
			return Plan{}, fmt.Errorf("Composite onMatch 不支援: %s", cfg.OnMatch)
		}
	}
	return plan, nil
}

func evalCondition(cond Condition, m Member) (bool, error) {
	var left float64
	switch cond.Field {
	case "trafficGb":
		left = m.TrafficGB
	case "trafficPercent":
		if m.LimitGB > 0 {
			left = m.TrafficGB / m.LimitGB * 100
		}
	case "running":
		if m.Running {
			left = 1
		}
	case "probeOk":
		if m.Probe.Checked && m.Probe.OK {
			left = 1
		}
	case "costUsd":
		left = m.CostUSD
	default:
		return false, fmt.Errorf("未知 Composite 條件欄位: %s", cond.Field)
	}
	switch cond.Operator {
	case "gt":
		return left > cond.Value, nil
	case "gte":
		return left >= cond.Value, nil
	case "lt":
		return left < cond.Value, nil
	case "lte":
		return left <= cond.Value, nil
	case "eq":
		return math.Abs(left-cond.Value) < 1e-9, nil
	case "neq":
		return math.Abs(left-cond.Value) >= 1e-9, nil
	default:
		return false, fmt.Errorf("未知 Composite 比較運算子: %s", cond.Operator)
	}
}

// --- 月費預算接力／均攤 ---

type BudgetConfig struct {
	MonthlyUSD    float64 `json:"monthlyUsd"`    // 月費預算上限
	RelayEnabled  bool    `json:"relayEnabled"`  // 超預算時接力到下一台
	ShareEnabled  bool    `json:"shareEnabled"`  // 均攤模式：每台分攤上限
	RoundDownNote bool    `json:"roundDownNote"` // 國際站抹零僅顯示不扣減觸發值
}

// CostSnapshot 是單實例當月帳單原始資料（含 RoundDownDiscount 抹零）。
type CostSnapshot struct {
	InstanceID        string  `json:"instanceId"`
	AmountUSD         float64 `json:"amountUsd"`         // 應付金額（已扣抹零前）
	RoundDownDiscount float64 `json:"roundDownDiscount"` // 抹零金額（僅顯示）
}

// BudgetReport 是預算評估結果。
type BudgetReport struct {
	TotalUSD          float64  `json:"totalUsd"`
	RoundDownTotalUSD float64  `json:"roundDownTotalUsd"` // 國際站抹零合計（僅顯示）
	BudgetUSD         float64  `json:"budgetUsd"`
	UsedPercent       float64  `json:"usedPercent"`
	Exceeded          bool     `json:"exceeded"`
	PerMemberUSD      float64  `json:"perMemberUsd"`
	ActiveInstanceID  string   `json:"activeInstanceId,omitempty"`
	NextInstanceID    string   `json:"nextInstanceId,omitempty"`
	Notes             []string `json:"notes,omitempty"`
}

// EvaluateBudget 計算預算接力或均攤；RoundDownDiscount 只顯示、不從觸發值扣除。
func EvaluateBudget(cfg BudgetConfig, costs []CostSnapshot, order []string) BudgetReport {
	report := BudgetConfigReport(cfg, costs)
	if len(order) == 0 {
		return report
	}
	index := -1
	for i, id := range order {
		for _, c := range costs {
			if c.InstanceID == id && c.AmountUSD > 0 {
				index = i
				break
			}
		}
		if index >= 0 {
			break
		}
	}
	if cfg.ShareEnabled {
		report.ActiveInstanceID = order[0]
		report.NextInstanceID = ""
	} else if cfg.RelayEnabled && report.Exceeded {
		next := (index + 1) % len(order)
		if next < 0 {
			next = 0
		}
		report.ActiveInstanceID = order[next]
		report.NextInstanceID = order[next]
		report.Notes = append(report.Notes, fmt.Sprintf("預算已用 %.1f%%，接力至 %s", report.UsedPercent, order[next]))
	} else if index >= 0 {
		report.ActiveInstanceID = order[index]
	}
	return report
}

// BudgetConfigReport 只做預算數字與抹零提示計算。
func BudgetConfigReport(cfg BudgetConfig, costs []CostSnapshot) BudgetReport {
	report := BudgetReport{BudgetUSD: cfg.MonthlyUSD, Notes: []string{}}
	for _, c := range costs {
		report.TotalUSD += c.AmountUSD
		report.RoundDownTotalUSD += c.RoundDownDiscount
	}
	report.TotalUSD = math.Round(report.TotalUSD*10000) / 10000
	report.RoundDownTotalUSD = math.Round(report.RoundDownTotalUSD*10000) / 10000
	if cfg.MonthlyUSD > 0 {
		report.UsedPercent = math.Round(report.TotalUSD/cfg.MonthlyUSD*1000) / 10
		report.Exceeded = report.TotalUSD >= cfg.MonthlyUSD
		report.PerMemberUSD = math.Round(cfg.MonthlyUSD/float64(maxInt(1, len(costs)))*100) / 100
	}
	if cfg.RoundDownNote && report.RoundDownTotalUSD > 0 {
		report.Notes = append(report.Notes, fmt.Sprintf("國際站帳單抹零 %.4f USD 僅供顯示，不扣減預算觸發值", report.RoundDownTotalUSD))
	}
	return report
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// --- 臨界自動限速緩衝（Opt-In，預設 85% → 50 Mbps） ---

type BufferConfig struct {
	Enabled        bool    `json:"enabled"`        // Opt-In
	TriggerGB      float64 `json:"triggerGb"`      // 觸發流量（GB），0 時以 85% * LimitGB
	TriggerPercent float64 `json:"triggerPercent"` // 預設 85
	TargetMbps     int     `json:"targetMbps"`     // 預設 50
	RestoreMbps    int     `json:"restoreMbps"`    // 流量回落後恢復的頻寬，0 不恢復
}

// BufferAction 回傳限速決策（套用前呼叫端需確認已啟用共享頻寬包或 EIP 頻寬可調）。
func BufferAction(cfg BufferConfig, m Member) (Action, bool) {
	if !cfg.Enabled || !m.Running {
		return Action{}, false
	}
	trigger := cfg.TriggerGB
	if trigger <= 0 {
		pct := cfg.TriggerPercent
		if pct <= 0 {
			pct = 85
		}
		trigger = m.LimitGB * pct / 100
	}
	target := cfg.TargetMbps
	if target <= 0 {
		target = 50
	}
	if trigger > 0 && m.TrafficGB >= trigger && m.BandwidthMbps > target {
		return Action{InstanceID: m.InstanceID, Region: m.Region, Type: "throttle", Value: target,
			Reason: fmt.Sprintf("流量 %.2f GB 達臨界 %.2f GB，限速至 %d Mbps", m.TrafficGB, trigger, target)}, true
	}
	if cfg.RestoreMbps > 0 && trigger > 0 && m.TrafficGB < trigger*0.7 && m.BandwidthMbps < cfg.RestoreMbps {
		return Action{InstanceID: m.InstanceID, Region: m.Region, Type: "restore", Value: cfg.RestoreMbps,
			Reason: fmt.Sprintf("流量回落至 %.2f GB，恢復頻寬至 %d Mbps", m.TrafficGB, cfg.RestoreMbps)}, true
	}
	return Action{}, false
}

// --- TCP / HTTP / HTTPS 業務探活（SSRF 防護） ---

type ProbeConfig struct {
	URL            string `json:"url"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	ExpectedStatus int    `json:"expectedStatus"`
	AllowPrivateIP bool   `json:"allowPrivateIp"` // 僅供本機測試；正式面板強制 false
}

// ValidateProbeURL 拒絕非 http/https、私人網段、回環、link-local 與雲端中繼資料位址。
func ValidateProbeURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("探活 URL 須為不含帳密資訊的 http/https 位址")
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		if !allowPrivate {
			return nil, fmt.Errorf("禁止探活本機或私人位址")
		}
		return u, nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("無法解析探活目標 %s", host)
	}
	for _, ip := range ips {
		if !allowPrivate && isBlockedIP(ip) {
			return nil, fmt.Errorf("禁止探活私網／回環／中繼資料位址: %s", ip)
		}
	}
	return u, nil
}

func isBlockedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	// 阿里雲／AWS／GCP metadata 與 CGNAT。
	for _, cidr := range []string{
		"100.64.0.0/10", "169.254.0.0/16", "192.0.0.0/24", "198.18.0.0/15", "::ffff:0:0/96",
	} {
		_, block, _ := net.ParseCIDR(cidr)
		if block != nil && block.Contains(ip) {
			return true
		}
	}
	return false
}

// HTTPProbe 以禁止重定向的 Client 執行單次 HTTP/HTTPS 探活。
func HTTPProbe(ctx context.Context, cfg ProbeConfig, client *http.Client) Healthy {
	u, err := ValidateProbeURL(cfg.URL, cfg.AllowPrivateIP)
	if err != nil {
		return Healthy{Checked: true, OK: false, Error: err.Error()}
	}
	timeout := cfg.TimeoutSeconds
	if timeout <= 0 {
		timeout = 5
	}
	if timeout > 20 {
		timeout = 20
	}
	if client == nil {
		dialer := &net.Dialer{Timeout: time.Duration(timeout) * time.Second}
		transport := &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   time.Duration(timeout) * time.Second,
			ResponseHeaderTimeout: time.Duration(timeout) * time.Second,
			DisableKeepAlives:     true,
		}
		client = &http.Client{Transport: transport, Timeout: time.Duration(timeout) * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Healthy{Checked: true, OK: false, Error: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Healthy{Checked: true, OK: false, Error: redactProbeError(err)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	expected := cfg.ExpectedStatus
	if expected == 0 {
		expected = 200
	}
	return Healthy{Checked: true, OK: resp.StatusCode == expected, Status: resp.StatusCode}
}

var urlInError = regexp.MustCompile(`https?://[^\s"']+`)

func redactProbeError(err error) string {
	return urlInError.ReplaceAllString(err.Error(), "<redacted>")
}

// TCPProbe 檢查外部 TCP host:port 是否可連線；拒絕私網／中繼資料。
func TCPProbe(ctx context.Context, host, port string, timeoutSeconds int, allowPrivate bool) Healthy {
	if timeoutSeconds <= 0 {
		timeoutSeconds = 5
	}
	if timeoutSeconds > 20 {
		timeoutSeconds = 20
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return Healthy{Checked: true, OK: false, Error: "連接埠無效"}
	}
	if !allowPrivate {
		if strings.EqualFold(host, "localhost") {
			return Healthy{Checked: true, OK: false, Error: "禁止探活本機或私人位址"}
		}
		ips, err := net.LookupIP(host)
		if err != nil || len(ips) == 0 {
			return Healthy{Checked: true, OK: false, Error: "無法解析探活目標"}
		}
		for _, ip := range ips {
			if isBlockedIP(ip) {
				return Healthy{Checked: true, OK: false, Error: "禁止探活私網／回環／中繼資料位址"}
			}
		}
	}
	dialer := &net.Dialer{Timeout: time.Duration(timeoutSeconds) * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return Healthy{Checked: true, OK: false, Error: "TCP 連線失敗"}
	}
	_ = conn.Close()
	return Healthy{Checked: true, OK: true}
}

// SanitizeProbeConfig 強制關閉 AllowPrivateIP，避免外部請求把開關打開。
func SanitizeProbeConfig(cfg ProbeConfig) ProbeConfig {
	cfg.AllowPrivateIP = false
	return cfg
}

// MarshalJSON 保留 Compact 輸出供日誌使用。
func (p Plan) MarshalJSON() ([]byte, error) {
	type alias Plan
	return json.Marshal(alias(p))
}
