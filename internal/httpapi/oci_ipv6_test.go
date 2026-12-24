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

func TestOCIInstanceIPv6(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-ipv6.db"))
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
	if resp := c.do("POST", "/api/oci-accounts", map[string]any{
		"name": "oci", "tenancyOcid": "ocid1.tenancy.oc1..t", "userOcid": "ocid1.user.oc1..u",
		"fingerprint": "aa:bb:cc:dd:ee", "region": "eu-frankfurt-1", "privateKeyPem": "pem",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 OCI 帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/instances/ocid1.instance.oc1..test/ipv6", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || body["ipv6Address"] != "2603:c023:8000:100::1" {
		t.Fatalf("開通 IPv6 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/instances/ocid1.instance.oc1..test/rotate-ipv6", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["previousIp"] != "2603:c023:8000:100::1" {
		t.Fatalf("更換 IPv6 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("DELETE", "/api/instances/ocid1.instance.oc1..test/ipv6", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	body = readBody(t, resp)
	if removed, _ := body["removed"].(float64); resp.StatusCode != 200 || removed != 1 {
		t.Fatalf("關閉 IPv6 失敗: %d %v", resp.StatusCode, body)
	}
}
