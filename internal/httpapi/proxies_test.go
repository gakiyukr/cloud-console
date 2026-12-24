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

func TestProxiesAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "proxies.db"))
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

	resp = c.do("POST", "/api/proxies", map[string]any{
		"name": "hk-exit", "protocol": "http", "host": "127.0.0.1", "port": 7890,
		"username": "user", "password": "ProxyPass1234",
	}, true)
	body := readBody(t, resp)
	proxy, _ := body["proxy"].(map[string]any)
	if resp.StatusCode != 201 || proxy["passwordHint"] != "····1234" {
		t.Fatalf("建立代理失敗: %d %v", resp.StatusCode, body)
	}
	if _, leaked := proxy["passwordCiphertext"]; leaked {
		t.Fatalf("代理回應不可含密文: %v", proxy)
	}

	resp = c.do("GET", "/api/proxies", nil, true)
	body = readBody(t, resp)
	proxies, _ := body["proxies"].([]any)
	if resp.StatusCode != 200 || len(proxies) != 1 {
		t.Fatalf("代理清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("PUT", "/api/proxies/1", map[string]any{
		"name": "hk-exit-2", "protocol": "socks5", "host": "127.0.0.1", "port": 1080, "username": "",
	}, true)
	body = readBody(t, resp)
	updated, _ := body["proxy"].(map[string]any)
	if resp.StatusCode != 200 || updated["passwordHint"] != "····1234" || updated["protocol"] != "socks5" {
		t.Fatalf("更新代理（保留密碼）失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/accounts", map[string]any{
		"name": "aws-proxied", "accessKeyId": "AKIAEXAMPLE", "secretAccessKey": "secret", "proxyId": 1,
	}, true)
	body = readBody(t, resp)
	account, _ := body["account"].(map[string]any)
	if resp.StatusCode != 201 || account["proxyId"] != float64(1) {
		t.Fatalf("建立綁定代理的帳號失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("DELETE", "/api/proxies/1", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除代理失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/accounts", nil, true)
	body = readBody(t, resp)
	accounts, _ := body["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("帳號清單失敗: %v", body)
	}
	first, _ := accounts[0].(map[string]any)
	if first["proxyId"] != nil {
		t.Fatalf("刪除代理後帳號仍綁定: %v", first)
	}
}
