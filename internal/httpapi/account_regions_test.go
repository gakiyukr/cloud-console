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

func TestAccountRegionEnable(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "region-enable.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fake := &fakeAWS{}
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now:        func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return fake, nil },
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
	if resp := c.do("POST", "/api/accounts", map[string]any{
		"name": "aws", "accessKeyId": "AKIAEXAMPLE", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 AWS 帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/accounts/1/regions/enable", map[string]any{"region": "ap-east-1"}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("開通 Region 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	found := false
	for _, action := range fake.actions {
		if action == "enable-region:ap-east-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未呼叫 EnableRegion: %v", fake.actions)
	}

	resp = c.do("POST", "/api/accounts/1/regions/enable", map[string]any{"region": "bad region"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("非法 Region 應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
