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

func TestEC2NetworkAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "network.db"))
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
	if resp := c.do("POST", "/api/accounts", map[string]any{
		"name": "aws", "accessKeyId": "AKIATEST", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立帳號失敗: %d", resp.StatusCode)
	}

	resp = c.do("GET", "/api/ec2/vpcs?account_id=1&region=us-east-1", nil, true)
	body := readBody(t, resp)
	if vpcs, _ := body["vpcs"].([]any); resp.StatusCode != 200 || len(vpcs) != 1 {
		t.Fatalf("VPC 清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/ec2/security-groups?account_id=1&region=us-east-1&vpc_id=vpc-123", nil, true)
	body = readBody(t, resp)
	groups, _ := body["groups"].([]any)
	if resp.StatusCode != 200 || len(groups) != 1 {
		t.Fatalf("安全群組清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/ec2/security-groups", map[string]any{
		"accountId": 1, "region": "us-east-1", "vpcId": "vpc-123", "name": "api", "description": "api",
	}, true)
	body = readBody(t, resp)
	if group, _ := body["group"].(map[string]any); resp.StatusCode != 200 || group["groupId"] != "sg-new" {
		t.Fatalf("建立安全群組失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/ec2/security-groups/sg-123/rules", map[string]any{
		"accountId": 1, "region": "us-east-1", "direction": "ingress", "protocol": "tcp",
		"fromPort": 443, "toPort": 443, "targetType": "ipv4", "target": "0.0.0.0/0", "description": "https",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("新增規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("PATCH", "/api/ec2/security-groups/sg-123/rules", map[string]any{
		"accountId": 1, "region": "us-east-1", "direction": "ingress", "ruleId": "sgr-123",
		"protocol": "tcp", "fromPort": 8443, "toPort": 8443, "targetType": "ipv4", "target": "0.0.0.0/0",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("編輯規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/ec2/security-groups/sg-123/rules", map[string]any{
		"accountId": 1, "region": "us-east-1", "direction": "ingress", "ruleId": "sgr-123",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/ec2/network-interfaces?account_id=1&region=us-east-1&vpc_id=vpc-123", nil, true)
	body = readBody(t, resp)
	interfaces, _ := body["interfaces"].([]any)
	if resp.StatusCode != 200 || len(interfaces) != 1 {
		t.Fatalf("網路介面清單失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("PUT", "/api/ec2/network-interfaces/eni-123/security-groups", map[string]any{
		"accountId": 1, "region": "us-east-1", "groupIds": []string{"sg-123"},
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("更新 ENI 群組失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/accounts/1/regions/cache?platform=ec2", nil, true)
	body = readBody(t, resp)
	if regions, _ := body["regions"].([]any); resp.StatusCode != 200 || len(regions) == 0 {
		t.Fatalf("區域快取失敗: %d %v", resp.StatusCode, body)
	}
}
