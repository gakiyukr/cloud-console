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

func TestOCITrafficAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-traffic.db"))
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

	resp = c.do("GET", "/api/oci-accounts/1/traffic?vnic_id=ocid1.vnic.oc1..v&region=eu-frankfurt-1&start=2026-12-24T00:00:00Z&end=2026-12-24T01:00:00Z&interval=5m", nil, true)
	body := readBody(t, resp)
	points, _ := body["points"].(map[string]any)
	if resp.StatusCode != 200 || points == nil {
		t.Fatalf("流量查詢失敗: %d %v", resp.StatusCode, body)
	}
	if inbound, _ := points["inbound"].([]any); len(inbound) != 1 {
		t.Fatalf("流量點數不符: %v", points)
	}

	resp = c.do("GET", "/api/oci-accounts/1/traffic/summary?vnic_id=ocid1.vnic.oc1..v&region=eu-frankfurt-1&year=2026&month=12", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["inbound"] == nil {
		t.Fatalf("月度流量失敗: %d %v", resp.StatusCode, body)
	}
}
