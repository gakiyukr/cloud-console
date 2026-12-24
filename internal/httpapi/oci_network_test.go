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

func TestOCINetworkAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-net.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fake := &fakeOCI{}
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now:        func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return &fakeAWS{}, nil },
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return fake, nil },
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
	if resp := c.do("POST", "/api/oci-accounts", map[string]any{
		"name": "oci", "tenancyOcid": "ocid1.tenancy.oc1..t", "userOcid": "ocid1.user.oc1..u",
		"fingerprint": "aa:bb:cc:dd:ee", "region": "eu-frankfurt-1", "privateKeyPem": "pem",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 OCI 帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/network/vcns?account_id=1&region=eu-frankfurt-1", nil, true)
	body := readBody(t, resp)
	vcns, _ := body["items"].([]any)
	if resp.StatusCode != 200 || len(vcns) != 1 {
		t.Fatalf("VCN 清單失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("GET", "/api/network/subnets?account_id=1&region=eu-frankfurt-1", nil, true)
	body = readBody(t, resp)
	subnets, _ := body["items"].([]any)
	if resp.StatusCode != 200 || len(subnets) != 1 {
		t.Fatalf("子網清單失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("GET", "/api/network/security-lists?account_id=1&region=eu-frankfurt-1", nil, true)
	body = readBody(t, resp)
	lists, _ := body["items"].([]any)
	if resp.StatusCode != 200 || len(lists) != 1 {
		t.Fatalf("安全清單失敗: %d %v", resp.StatusCode, body)
	}
	first := lists[0].(map[string]any)
	if rules, _ := first["ingress"].([]any); len(rules) != 1 {
		t.Fatalf("規則視圖不符: %v", first)
	}

	resp = c.do("POST", "/api/network/security-lists", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "vcnId": "ocid1.vcn.oc1..v", "name": "web",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("建立安全清單失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("PATCH", "/api/network/security-lists/ocid1.securitylist.oc1..l", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "name": "renamed",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("改名失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("POST", "/api/network/security-lists/ocid1.securitylist.oc1..l/rules", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "direction": "ingress", "protocol": "tcp",
		"cidr": "0.0.0.0/0", "portMin": 443, "portMax": 443,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("新增規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("PATCH", "/api/network/security-lists/ocid1.securitylist.oc1..l/rules", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "direction": "ingress",
		"ruleKey":  "6|CIDR_BLOCK|0.0.0.0/0|in|ports:22-22||stateless:false",
		"protocol": "tcp", "cidr": "0.0.0.0/0", "portMin": 22, "portMax": 22,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("編輯規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/network/security-lists/ocid1.securitylist.oc1..l/rules", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "direction": "ingress",
		"ruleKey": "6|CIDR_BLOCK|0.0.0.0/0|in|ports:22-22||stateless:false",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除規則失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("PUT", "/api/network/subnets/ocid1.subnet.oc1..s", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "securityListIds": []string{"ocid1.securitylist.oc1..l"},
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("更新子網安全清單失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/network/subnets/ocid1.subnet.oc1..s", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除子網失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("DELETE", "/api/network/vcns/ocid1.vcn.oc1..v", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("刪除 VCN 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
