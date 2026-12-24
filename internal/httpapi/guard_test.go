package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestGuardAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	guardHome := t.TempDir()
	guardPaths := guardconfig.Paths{
		Config: filepath.Join(guardHome, "config.json"),
		State:  filepath.Join(guardHome, "state.json"),
	}
	if err := guardconfig.Save(guardPaths.Config, map[string]any{"users": []any{}}); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: key,
		Now: func() time.Time { return now }, GuardPaths: guardPaths,
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return &fakeAWS{}, nil },
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return &fakeOCI{}, nil },
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	c := &client{t: t, base: server.URL, server: server}

	token, _, err := auth.CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	resp := c.do("POST", "/api/auth/emergency", map[string]string{"token": token}, false)
	if resp.StatusCode != 200 {
		t.Fatalf("登入失敗: %d", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.SessionCookie {
			c.cookie = cookie.Name + "=" + cookie.Value
		}
		if cookie.Name == auth.CSRFCookie {
			c.csrf = cookie.Value
			c.cookie += "; " + cookie.Name + "=" + cookie.Value
		}
	}

	resp = c.do("GET", "/api/guard/status", nil, true)
	body := readBody(t, resp)
	instances, _ := body["instances"].([]any)
	if resp.StatusCode != 200 || len(instances) != 0 {
		t.Fatalf("初始守護狀態不符: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/guard/instances", map[string]any{
		"name": "HK-CDT", "ak": "ak", "sk": "sk", "region": "cn-hongkong",
		"instance_id": "i-hk", "traffic_limit_gb": 100, "schedule_enabled": true,
		"schedule_start_time": "08:00", "schedule_stop_time": "23:00", "schedule_timezone": "Asia/Taipei",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("新增守護實例失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/guard/status", nil, true)
	body = readBody(t, resp)
	instances, _ = body["instances"].([]any)
	if len(instances) != 1 {
		t.Fatalf("新增後應有 1 個實例: %v", body)
	}
	item := instances[0].(map[string]any)
	if item["name"] != "HK-CDT" || item["schedule_enabled"] != true {
		t.Fatalf("實例欄位不符: %v", item)
	}

	resp = c.do("POST", "/api/guard/instances/0/pause", map[string]any{"paused": true}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("暫停失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("POST", "/api/guard/instances/0/schedule", map[string]any{
		"enabled": true, "start_time": "09:00", "stop_time": "22:30", "timezone": "UTC+8",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("排程更新失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/guard/settings", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["interval_seconds"] == nil {
		t.Fatalf("讀取守護設定失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("PUT", "/api/guard/settings", map[string]any{"interval_seconds": 180, "notification_mode": "errors"}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("更新守護設定失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/guard/logs", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("讀取守護日誌失敗: %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var logPayload map[string]any
	_ = json.Unmarshal(raw, &logPayload)
	if logPayload["logs"] == nil {
		t.Fatalf("日誌回應格式不符: %s", string(raw))
	}

	resp = c.do("DELETE", "/api/guard/instances/0", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除守護實例失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
