package integrations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateTargetAndUpdateDNS(t *testing.T) {
	bad := DNSRecordTarget{Provider: "unknown", Zone: "example.com", RecordName: "www", APIKey: "k"}
	if err := ValidateTarget(bad); err == nil {
		t.Fatal("應拒絕未知供應商")
	}
	bad = DNSRecordTarget{Provider: "cloudflare", Zone: "example.com", RecordName: "www", RecordType: "A", IP: "127.0.0.1", APIKey: "k"}
	if err := ValidateTarget(bad); err == nil {
		t.Fatal("應拒絕回環 IP")
	}
	var updated, dohHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "dns_records") && r.Method == http.MethodPut {
			updated++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		if strings.Contains(r.URL.Path, "dns-query") {
			dohHits++
			w.Header().Set("Content-Type", "application/dns-json")
			_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"type":1,"data":"203.0.113.7"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	results, err := UpdateDNS(context.Background(), DNSRecordTarget{
		Provider: "cloudflare", Zone: "example.com", RecordName: "www", RecordType: "A",
		IP: "203.0.113.7", APIKey: "tok", ZoneID: "z1", RecordID: "r1", Endpoint: srv.URL,
	}, srv.URL+"/dns-query", true, srv.Client())
	if err != nil || len(results) != 1 || !results[0].DoHVerified || updated != 1 || dohHits != 1 {
		t.Fatalf("UpdateDNS: %v %+v updated=%d doh=%d", err, results, updated, dohHits)
	}
}

func TestDNDAndNotifyDispatch(t *testing.T) {
	dnd := DNDConfig{Enabled: true, Start: "22:00", End: "06:00", Timezone: "UTC", Override: true}
	if !InDND(dnd, time.Date(2026, 12, 28, 23, 30, 0, 0, time.UTC)) {
		t.Fatal("23:30 應在免打擾時段")
	}
	if !InDND(dnd, time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)) {
		t.Fatal("跨午夜 02:00 應在免打擾時段")
	}
	if InDND(dnd, time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("12:00 不應在免打擾時段")
	}
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cfg := NotifyConfig{
		DND: dnd,
		Channels: []NotifyChannel{
			{Type: "webhook", Enabled: true, Endpoint: srv.URL, AllowPrivateIP: true},
			{Type: "bark", Enabled: true, Endpoint: srv.URL, DeviceKey: "dev", AllowPrivateIP: true},
		},
	}
	// 一般通知在 DND 時段應全部跳過
	res := dispatchNotifications(context.Background(), cfg, "test", "body", false, true, srv.Client())
	if hits != 0 || len(res) != 2 || !res[0].Skipped {
		t.Fatalf("DND 應跳過: %+v hits=%d", res, hits)
	}
	// 緊急通知 + Override 應送出
	res = dispatchNotifications(context.Background(), cfg, "urgent", "body", true, true, srv.Client())
	if hits != 2 || len(res) != 2 || !res[0].Sent || !res[1].Sent {
		t.Fatalf("Override 應送出: %+v hits=%d", res, hits)
	}
	// 私網 Webhook 應拒絕（SSRF）
	bad := DispatchNotifications(context.Background(), NotifyConfig{Channels: []NotifyChannel{
		{Type: "webhook", Enabled: true, Endpoint: "http://127.0.0.1:8080/hook"},
	}}, "t", "b", false, srv.Client())
	if bad[0].Sent || bad[0].Error == "" {
		t.Fatalf("應拒絕私網 Webhook: %+v", bad)
	}
}

func TestAuditRAMAccessKeys(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(raw)
		body = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"AccessKeys": map[string]any{"AccessKey": []any{
				map[string]any{"AccessKeyId": "AK-OLD", "Status": "Active", "CreateDate": "2025-01-01T00:00:00Z"},
				map[string]any{"AccessKeyId": "AK-NEW", "Status": "Active", "CreateDate": "2026-12-01T00:00:00Z"},
			}},
		})
	}))
	defer srv.Close()
	res := AuditRAMAccessKeys("AK-TEST", "sk-secret", srv.URL, now, srv.Client())
	if res.Error != "" || len(res.Keys) != 2 || res.StaleCount != 1 || !res.Keys[0].Stale || res.Keys[1].Stale {
		t.Fatalf("RAM audit: %+v", res)
	}
	if strings.Contains(body, "sk-secret") || !strings.Contains(body, "Signature=") {
		t.Fatalf("SK 不得出現在請求 body: %s", body)
	}
}
