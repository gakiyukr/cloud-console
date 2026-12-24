package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestLightsailFirewallAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "firewall.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fake := &fakeAWS{firewallRules: []aws.FirewallRule{
		{Key: "k1", FromPort: 22, ToPort: 22, Protocol: "tcp", Cidrs: []string{"0.0.0.0/0"}},
	}}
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
		"name": "aws", "accessKeyId": "AKIATEST", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立帳號失敗: %d", resp.StatusCode)
	}
	if resp := c.do("POST", "/api/machines", map[string]any{
		"awsAccountId": 1, "region": "us-east-1", "instanceId": "web-1", "name": "web-1", "platform": "lightsail",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 Lightsail 機器失敗: %d", resp.StatusCode)
	}

	resp = c.do("GET", "/api/machines/1/firewall/rules", nil, true)
	body := readBody(t, resp)
	rules, _ := body["rules"].([]any)
	if resp.StatusCode != 200 || len(rules) != 1 {
		t.Fatalf("初始規則不符: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/machines/1/firewall", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("一鍵全開失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if len(fake.firewallRules) != 1 || fake.firewallRules[0].Protocol != "all" || len(fake.firewallRules[0].IPv6Cidrs) != 1 {
		t.Fatalf("全開規則不符: %+v", fake.firewallRules)
	}

	resp = c.do("POST", "/api/machines/1/firewall/rules", map[string]any{
		"protocol": "tcp", "fromPort": 443, "toPort": 443, "cidrs": []string{"1.2.3.4/32"},
	}, true)
	body = readBody(t, resp)
	key, _ := body["key"].(string)
	if resp.StatusCode != 200 || key == "" || len(fake.firewallRules) != 2 {
		t.Fatalf("新增規則失敗: %d %v %+v", resp.StatusCode, body, fake.firewallRules)
	}

	resp = c.do("PATCH", "/api/machines/1/firewall/rules", map[string]any{
		"key": key, "protocol": "tcp", "fromPort": 8443, "toPort": 8443, "cidrs": []string{"1.2.3.4/32"},
	}, true)
	body = readBody(t, resp)
	nextKey, _ := body["key"].(string)
	if resp.StatusCode != 200 || nextKey == "" || len(fake.firewallRules) != 2 {
		t.Fatalf("編輯規則失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("DELETE", "/api/machines/1/firewall/rules", map[string]any{"key": nextKey}, true)
	if resp.StatusCode != 200 || len(fake.firewallRules) != 1 {
		t.Fatalf("刪除規則失敗: %d %+v", resp.StatusCode, fake.firewallRules)
	}

	resp = c.do("GET", "/api/machines/1/firewall/rules", nil, true)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	if payload["rules"] == nil {
		t.Fatalf("規則回應格式不符: %s", string(raw))
	}
}
