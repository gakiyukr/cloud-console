package orchestrate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShiftPlanDayAndMonth(t *testing.T) {
	members := []Member{
		{InstanceID: "i-1", Region: "cn-hangzhou", Running: true},
		{InstanceID: "i-2", Region: "cn-hangzhou", Running: false},
		{InstanceID: "i-3", Region: "cn-hangzhou", Running: false},
	}
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	plan, err := ShiftPlan(ShiftConfig{Mode: "day", Order: []string{"i-1", "i-2", "i-3"}, IntervalMin: 60}, members, now)
	if err != nil || plan.Cursor != 1 || len(plan.Actions) != 2 {
		t.Fatalf("Shift day: %v %+v", err, plan)
	}
	if plan.Actions[0].Type != "stop" || plan.Actions[0].InstanceID != "i-1" || plan.Actions[1].Type != "start" || plan.Actions[1].InstanceID != "i-2" {
		t.Fatalf("Shift day actions: %+v", plan.Actions)
	}
	plan, err = ShiftPlan(ShiftConfig{Mode: "month", Order: []string{"i-1", "i-2", "i-3"}, MonthDay: 1}, members, now)
	if err != nil || plan.Cursor != 2 {
		t.Fatalf("Shift month: %v %+v", err, plan)
	}
	if _, err := ShiftPlan(ShiftConfig{Mode: "week", Order: []string{"i-1"}}, members, now); err == nil {
		t.Fatal("應拒絕未知 Shift mode")
	}
}

func TestBalanceAndComposite(t *testing.T) {
	members := []Member{
		{InstanceID: "i-1", Region: "cn-hangzhou", Running: true, TrafficGB: 80, LimitGB: 100},
		{InstanceID: "i-2", Region: "cn-hangzhou", Running: false, TrafficGB: 0, LimitGB: 100},
	}
	plan := BalancePlan(BalanceConfig{Enabled: true, TargetGB: 60, MinRunning: 1}, members)
	if len(plan.Actions) != 1 || plan.Actions[0].Type != "start" || plan.Actions[0].InstanceID != "i-2" {
		t.Fatalf("Balance: %+v", plan.Actions)
	}
	plan, err := CompositePlan(CompositeConfig{
		Logic: "and", OnMatch: "throttle", ThrottleTo: 50,
		Conditions: []Condition{
			{Field: "trafficPercent", Operator: "gte", Value: 80},
			{Field: "running", Operator: "eq", Value: 1},
		},
	}, members)
	if err != nil || len(plan.Actions) != 1 || plan.Actions[0].Type != "throttle" || plan.Actions[0].Value != 50 {
		t.Fatalf("Composite: %v %+v", err, plan.Actions)
	}
	if _, err := CompositePlan(CompositeConfig{Logic: "xor", Conditions: []Condition{{Field: "running"}}}, members); err == nil {
		t.Fatal("應拒絕未知 logic")
	}
}

func TestBudgetRelayAndRoundDownDisplayOnly(t *testing.T) {
	costs := []CostSnapshot{
		{InstanceID: "i-1", AmountUSD: 12.0, RoundDownDiscount: 0.01},
		{InstanceID: "i-2", AmountUSD: 3.0, RoundDownDiscount: 0.02},
	}
	cfg := BudgetConfig{MonthlyUSD: 15, RelayEnabled: true, RoundDownNote: true}
	report := EvaluateBudget(cfg, costs, []string{"i-1", "i-2"})
	if !report.Exceeded || report.TotalUSD != 15 || report.RoundDownTotalUSD != 0.03 || report.ActiveInstanceID != "i-2" {
		t.Fatalf("Budget relay: %+v", report)
	}
	if len(report.Notes) != 2 {
		t.Fatalf("應有接力與抹零提示: %+v", report.Notes)
	}
	cfg.RelayEnabled = false
	cfg.ShareEnabled = true
	report = EvaluateBudget(cfg, costs, []string{"i-1", "i-2"})
	if !report.Exceeded || report.ActiveInstanceID != "i-1" || report.PerMemberUSD != 7.5 {
		t.Fatalf("Budget share: %+v", report)
	}
}

func TestBufferOptIn(t *testing.T) {
	m := Member{InstanceID: "i-1", Region: "cn-hangzhou", Running: true, TrafficGB: 86, LimitGB: 100, BandwidthMbps: 100}
	if _, ok := BufferAction(BufferConfig{}, m); ok {
		t.Fatal("未 Opt-In 不應限速")
	}
	act, ok := BufferAction(BufferConfig{Enabled: true}, m)
	if !ok || act.Type != "throttle" || act.Value != 50 {
		t.Fatalf("Buffer throttle: %v %+v", ok, act)
	}
	m.TrafficGB = 20
	m.BandwidthMbps = 50
	act, ok = BufferAction(BufferConfig{Enabled: true, RestoreMbps: 100}, m)
	if !ok || act.Type != "restore" || act.Value != 100 {
		t.Fatalf("Buffer restore: %v %+v", ok, act)
	}
}

func TestProbeSSRFProtection(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8080/", "http://localhost/", "http://169.254.169.254/latest/meta-data/",
		"http://[::1]/", "http://100.64.0.1/", "ftp://example.com", "https://user:pass@example.com/",
	} {
		if _, err := ValidateProbeURL(raw, false); err == nil {
			t.Fatalf("應拒絕 SSRF 目標 %s", raw)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	// 本機測試伺服器需明確 allowPrivate；正式 SanitizeProbeConfig 會強制關閉。
	cfgSanitized := SanitizeProbeConfig(ProbeConfig{URL: srv.URL, AllowPrivateIP: true})
	if cfgSanitized.AllowPrivateIP {
		t.Fatal("SanitizeProbeConfig 應關閉 AllowPrivateIP")
	}
	res := HTTPProbe(context.Background(), ProbeConfig{URL: srv.URL, AllowPrivateIP: true}, nil)
	if !res.OK || res.Status != 200 {
		t.Fatalf("HTTPProbe: %+v", res)
	}
	res = HTTPProbe(context.Background(), ProbeConfig{URL: "http://169.254.169.254/latest/meta-data/"}, nil)
	if res.OK || res.Error == "" {
		t.Fatalf("應拒絕 metadata: %+v", res)
	}
	bad := TCPProbe(context.Background(), "127.0.0.1", "80", 1, false)
	if bad.OK || bad.Error == "" {
		t.Fatalf("TCPProbe 應拒絕回環: %+v", bad)
	}
}
