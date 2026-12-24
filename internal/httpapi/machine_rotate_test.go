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

func TestMachineRebootIP(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "machine-rotate.db"))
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
	if resp := c.do("POST", "/api/machines", map[string]any{
		"awsAccountId": 1, "region": "ap-northeast-1", "instanceId": "i-0123456789abcdef0", "name": "web", "platform": "ec2",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立機器失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/machines/1/reboot-ip", map[string]any{"includeIpv6": false}, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || body["newIp"] != "203.0.113.11" {
		t.Fatalf("EC2 換 IP 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/machines/1/ipv6", map[string]any{}, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["ipv6Address"] != "2001:db8::1" || body["platform"] != "ec2" {
		t.Fatalf("EC2 開通 IPv6 失敗: %d %v", resp.StatusCode, body)
	}
}
