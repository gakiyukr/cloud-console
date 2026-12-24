package httpapi

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestCaptchaSettingsAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "captcha.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now:        func() time.Time { return now },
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

	resp = c.do("GET", "/api/captcha-settings", nil, true)
	body := readBody(t, resp)
	providers, _ := body["providers"].([]any)
	if resp.StatusCode != 200 || len(providers) != 3 || body["enabled"] != false {
		t.Fatalf("初始 Captcha 設定不符: %d %v", resp.StatusCode, body)
	}

	resp = c.do("PUT", "/api/captcha-settings", map[string]any{"captchaEnabled": true}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("開啟分享頁驗證失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("PUT", "/api/captcha-settings", map[string]any{
		"provider": "turnstile", "siteKey": "site-key", "secret": "secret-value", "enabled": true,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("儲存 Turnstile 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/captcha-settings", nil, true)
	body = readBody(t, resp)
	providers, _ = body["providers"].([]any)
	configured := false
	for _, raw := range providers {
		item, _ := raw.(map[string]any)
		if item["provider"] == "turnstile" && item["configured"] == true && item["secretHint"] == "····alue" {
			configured = true
		}
	}
	if !configured || body["enabled"] != true || body["configured"] != true {
		t.Fatalf("Turnstile 設定未生效: %v", body)
	}

	resp = c.do("PUT", "/api/captcha-settings", map[string]any{"provider": "bad"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("未知渠道應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
