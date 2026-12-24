package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestOIDCSettingsAPI(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 "http://" + r.Host + "/",
				"authorization_endpoint": "http://" + r.Host + "/authorize",
				"token_endpoint":         "http://" + r.Host + "/token",
				"jwks_uri":               "http://" + r.Host + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA"}}})
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()

	conn, err := db.Open(filepath.Join(t.TempDir(), "oidc-settings.db"))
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

	resp = c.do("GET", "/api/settings/oidc", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || body["configured"] != false {
		t.Fatalf("初始 SSO 設定不符: %d %v", resp.StatusCode, body)
	}

	payload := map[string]any{
		"enabled": false, "ownerEmail": "owner@example.com", "issuer": idp.URL,
		"clientId": "console", "clientSecret": "test-secret-value", "scopes": "openid profile email",
		"usernameClaim": "preferred_username",
	}
	resp = c.do("PUT", "/api/settings/oidc", payload, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["ok"] != true {
		t.Fatalf("儲存 SSO 設定失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/settings/oidc", nil, true)
	body = readBody(t, resp)
	if body["configured"] != true || body["source"] != "database" || body["clientSecretSet"] != true {
		t.Fatalf("SSO 設定讀回不符: %v", body)
	}

	// 啟用時會實際探測 discovery／JWKS／token 端點。
	payload["enabled"] = true
	resp = c.do("PUT", "/api/settings/oidc", payload, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["enabled"] != true {
		t.Fatalf("啟用 SSO 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/settings/oidc/test", payload, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["ok"] != true || body["jwksKeys"] == nil {
		t.Fatalf("SSO 連線測試失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/settings/owner-sub/reset", map[string]any{}, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["ok"] != true {
		t.Fatalf("owner_sub 重設失敗: %d %v", resp.StatusCode, body)
	}
}
