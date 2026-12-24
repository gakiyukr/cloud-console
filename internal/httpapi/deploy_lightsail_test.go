package httpapi

import (
	"context"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestLightsailDeployAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "deploy-lightsail.db"))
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
	if resp := c.do("POST", "/api/accounts", map[string]any{
		"name": "aws", "accessKeyId": "AKIAEXAMPLE", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 AWS 帳號失敗: %d", resp.StatusCode)
	}

	resp = c.do("GET", "/api/lightsail/blueprints?account_id=1&region=ap-northeast-1", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || len(body["blueprints"].([]any)) != 1 {
		t.Fatalf("Blueprint 查詢失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("GET", "/api/lightsail/bundles?account_id=1&region=ap-northeast-1", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || len(body["bundles"].([]any)) != 1 {
		t.Fatalf("Bundle 查詢失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/lightsail/deploy", map[string]any{
		"account_id": 1, "region": "ap-northeast-1", "blueprint_id": "ubuntu_24_04",
		"bundle_id": "nano_3_0", "instance_name": "web-1", "ipv6": true,
		"credential_type": "password", "root_password": "TestPassw0rd!",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("Lightsail 部署失敗: %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "web-1") || !strings.Contains(string(raw), "203.0.113.40") {
		t.Fatalf("Lightsail SSE 結果不符: %s", string(raw))
	}
}
