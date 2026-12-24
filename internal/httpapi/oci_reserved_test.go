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

func TestOCIReservedIPAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-reserved.db"))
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

	resp = c.do("GET", "/api/oci-accounts/1/vnics?instance_id=ocid1.instance.oc1..test&region=eu-frankfurt-1", nil, true)
	body := readBody(t, resp)
	items, _ := body["items"].([]any)
	if resp.StatusCode != 200 || len(items) != 1 {
		t.Fatalf("VNIC 清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/reserved-ips?account_id=1&region=eu-frankfurt-1", nil, true)
	body = readBody(t, resp)
	ips, _ := body["reservedIps"].([]any)
	if resp.StatusCode != 200 || len(ips) != 1 {
		t.Fatalf("保留 IP 清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/reserved-ips", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "displayName": "web-ip", "privateIpId": "ocid1.privateip.oc1..p",
	}, true)
	body = readBody(t, resp)
	if reserved, _ := body["reservedIp"].(map[string]any); resp.StatusCode != 200 || reserved["id"] == "" {
		t.Fatalf("申請保留 IP 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("PUT", "/api/reserved-ips/ocid1.publicip.oc1..r", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "privateIpId": "ocid1.privateip.oc1..p",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("綁定保留 IP 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("PUT", "/api/reserved-ips/ocid1.publicip.oc1..r", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "privateIpId": "",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("解綁保留 IP 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("DELETE", "/api/reserved-ips/ocid1.publicip.oc1..r?account_id=1&region=eu-frankfurt-1", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("釋放保留 IP 失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
}
