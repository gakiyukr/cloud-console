package httpapi

import (
	"context"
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

func TestAliyunAccountAndGuardInstance(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "aliyun.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now: func() time.Time { return now },
		GuardPaths: guardconfig.Paths{
			Config: filepath.Join(dir, "config.json"), State: filepath.Join(dir, "state.json"),
		},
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
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.SessionCookie {
			c.cookie = cookie.Name + "=" + cookie.Value
		}
		if cookie.Name == auth.CSRFCookie {
			c.csrf = cookie.Value
			c.cookie += "; " + cookie.Name + "=" + cookie.Value
		}
	}
	if c.cookie == "" || c.csrf == "" {
		t.Fatal("登入失敗")
	}

	resp = c.do("POST", "/api/aliyun-accounts", map[string]any{
		"name": "aliyun-main", "accessKeyId": "LTAI5tExample", "secret": "TestAliyunSecret1", "region": "cn-hongkong",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立阿里雲帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/guard/instances", map[string]any{
		"aliyun_account_id": 1, "instance_id": "i-aliyun-test", "region": "cn-hongkong", "traffic_limit_gb": 100,
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("以帳號新增守護實例失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/guard/instances", nil, true)
	body := readBody(t, resp)
	instances, _ := body["instances"].([]any)
	first, _ := instances[0].(map[string]any)
	if first["instance_id"] != "i-aliyun-test" || first["region"] != "cn-hongkong" || first["account_id"] != float64(1) {
		t.Fatalf("守護實例內容不符: %v", first)
	}

	resp = c.do("DELETE", "/api/aliyun-accounts/1", nil, true)
	if resp.StatusCode != 409 {
		t.Fatalf("被引用帳號應回 409: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/guard/instances/0", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除守護實例失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/aliyun-accounts/1", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除阿里雲帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
