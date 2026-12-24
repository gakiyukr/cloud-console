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

func TestDDNSAPIValidation(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "ddns.db"))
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

	resp = c.do("GET", "/api/ddns/domains", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || len(body["domains"].([]any)) != 0 {
		t.Fatalf("初始 DDNS 域名應為空: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/ddns/domains", map[string]any{"zoneName": "bad", "token": "x"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("非法 Zone 應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/ddns/bindings", map[string]any{"domainId": 1, "machineId": 1, "prefix": "web"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("不存在的域名應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
