package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestAliyunOrchestrationEndpoints(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	c := f.client
	const base = "/api/aliyun-accounts/1"

	// DryRun 編排試算：不呼叫 AWS/Aliyun 寫入
	resp := call(c, "POST", base+"/orchestration/plan", map[string]any{
		"mode": "shift", "dryRun": true,
		"shift": map[string]any{"mode": "day", "order": []string{"i-1", "i-2"}, "intervalMin": 60},
		"members": []map[string]any{
			{"instanceId": "i-1", "region": "cn-hangzhou", "running": true},
			{"instanceId": "i-2", "region": "cn-hangzhou", "running": false},
		},
		"budget": map[string]any{"monthlyUsd": 10, "relayEnabled": true, "roundDownNote": true},
		"costs":  []map[string]any{{"instanceId": "i-1", "amountUsd": 11, "roundDownDiscount": 0.01}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("plan dryRun: %d %s", resp.StatusCode, respBody(resp))
	}
	body := respBody(resp)
	if !strings.Contains(body, `"dryRun":true`) || !strings.Contains(body, "接力") || !strings.Contains(body, "抹零") {
		t.Fatalf("plan 結果不符: %s", body)
	}
	if len(fake.ops) != 0 {
		t.Fatalf("DryRun 不應呼叫寫入: %+v", fake.ops)
	}

	// 實際套用：Shift 動作會呼叫 StartInstance/StopInstanceWithMode
	resp = call(c, "POST", base+"/orchestration/plan", map[string]any{
		"mode": "shift", "dryRun": false,
		"shift": map[string]any{"mode": "day", "order": []string{"i-1", "i-2"}, "intervalMin": 60},
		"members": []map[string]any{
			{"instanceId": "i-1", "region": "cn-hangzhou", "running": false},
			{"instanceId": "i-2", "region": "cn-hangzhou", "running": false},
		},
	})
	if resp.StatusCode != 200 || !strings.Contains(strings.Join(fake.ops, ","), "StartInstance") {
		t.Fatalf("plan apply: %d %s ops=%+v", resp.StatusCode, respBody(resp), fake.ops)
	}

	// 探活：SSRF 防護拒絕私網
	resp = call(c, "POST", base+"/probe", map[string]any{"mode": "http", "url": "http://169.254.169.254/latest/meta-data/"})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), `"ok":false`) {
		t.Fatalf("probe SSRF: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/probe", map[string]any{"mode": "tcp", "host": "127.0.0.1", "port": "80"})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "禁止探活") {
		t.Fatalf("TCP probe SSRF: %d %s", resp.StatusCode, respBody(resp))
	}

	// DNS 更新：非法 IP 應 502 而非假裝成功
	resp = call(c, "POST", base+"/dns/update", map[string]any{
		"target": map[string]any{"provider": "cloudflare", "zone": "example.com", "recordName": "www", "recordType": "A", "ip": "127.0.0.1", "apiKey": "k"},
	})
	if resp.StatusCode != 502 {
		t.Fatalf("DNS 私網 IP 應拒絕: %d %s", resp.StatusCode, respBody(resp))
	}

	// 通知 DND 跳過（不發外部請求）
	resp = call(c, "POST", base+"/notify/test", map[string]any{
		"title": "test", "body": "body",
		"config": map[string]any{
			"dnd":      map[string]any{"enabled": true, "start": "00:00", "end": "23:59", "timezone": "UTC"},
			"channels": []map[string]any{{"type": "webhook", "enabled": true, "endpoint": "https://example.invalid/hook"}},
		},
	})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "免打擾時段") {
		t.Fatalf("notify DND: %d %s", resp.StatusCode, respBody(resp))
	}

	// RAM 審計（fake AK，不會有真實 RAM 回應，但不得回 500）
	resp = call(c, "GET", base+"/ram/audit", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("ram audit: %d %s", resp.StatusCode, respBody(resp))
	}
}

func TestMetricsBearerAndSession(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	// 預設無 METRICS_API_KEY → 未登入 401，session 200。
	res := call(f.client, "GET", "/api/metrics", nil)
	if res.StatusCode != 200 || !strings.Contains(respBody(res), "cloud_console_accounts_total") {
		t.Fatalf("session metrics: %d %s", res.StatusCode, respBody(res))
	}
	unauth := &client{t: t, base: f.client.base, server: f.client.server}
	res = unauth.do("GET", "/api/metrics", nil, false)
	if res.StatusCode != 401 {
		t.Fatalf("未登入應 401: %d", res.StatusCode)
	}

	// 設定 METRICS_API_KEY 後，Bearer 可讀、錯誤 key 仍 401。
	key := bytes.Repeat([]byte{7}, 32)
	cfg := config.Config{Addr: ":0", DBPath: "unused", BaseURL: "http://example.com", MetricsAPIKey: "secret-key"}
	guardPaths := guardconfig.Paths{Config: f.home + "/config.json", State: f.home + "/state.json"}
	handler := New(Deps{
		DB: f.conn, Config: cfg, Key: key, Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
		GuardPaths: guardPaths, AliyunFactory: func(account store.AliyunAccount) (AliyunClient, error) { return fake, nil },
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/metrics", nil)
	req.Header.Set("Authorization", "Bearer secret-key")
	r1, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if r1.StatusCode != 200 || !strings.Contains(respBody(r1), "cloud_console_operation_failures_24h") {
		t.Fatalf("bearer metrics: %d", r1.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/metrics", nil)
	req.Header.Set("Authorization", "Bearer wrong-key")
	r2, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if r2.StatusCode != 401 {
		t.Fatalf("錯誤 Bearer 應 401: %d", r2.StatusCode)
	}
}
