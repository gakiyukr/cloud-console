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

func TestEC2DeployAndSSHKeys(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "deploy-ec2.db"))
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

	resp = c.do("GET", "/api/ec2/os-options", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || len(body["os"].([]any)) < 5 {
		t.Fatalf("OS 選項失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/ssh-keys", map[string]any{
		"label": "laptop", "publicKey": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyForDeploy user@example",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("新增 SSH 公鑰失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/ec2/deploy", map[string]any{
		"account_id": 1, "region": "ap-northeast-1", "vpc_id": "vpc-0123456789abcdef0",
		"os": "ubuntu24", "ipv6": false, "credential_type": "ssh_key", "ssh_key_id": 1,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("部署請求失敗: %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	text := string(raw)
	if !strings.Contains(text, "event: result") || !strings.Contains(text, "instance_id") || !strings.Contains(text, "\"registered\":true") {
		t.Fatalf("SSE 回應不符: %s", text)
	}

	resp = c.do("DELETE", "/api/ssh-keys/1", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除 SSH 公鑰失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
