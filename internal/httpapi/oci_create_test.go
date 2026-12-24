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

func TestOCICreateAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-create.db"))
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
		t.Fatalf("建立 OCI 帳號失敗: %d", resp.StatusCode)
	}

	resp = c.do("GET", "/api/instances/create-options?account_id=1&region=eu-frankfurt-1", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || len(body["shapes"].([]any)) != 1 {
		t.Fatalf("create-options 失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("GET", "/api/instances/create-options/images?account_id=1&region=eu-frankfurt-1&shape=VM.Standard.A1.Flex", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || len(body["images"].([]any)) != 1 {
		t.Fatalf("images 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/instances/create", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "displayName": "oci-web-1",
		"availabilityDomain": "AD-1", "shape": "VM.Standard.A1.Flex",
		"imageOcid": "ocid1.image.oc1..i", "subnetOcid": "ocid1.subnet.oc1..s",
		"sshPublicKey":        "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey user@example",
		"bootVolumeSizeInGBs": 50, "assignPublicIp": true, "ipv6": false,
		"ocpus": 1, "memoryInGBs": 6,
	}, true)
	body = readBody(t, resp)
	instance, _ := body["instance"].(map[string]any)
	if resp.StatusCode != 200 || instance["LifecycleState"] != "PROVISIONING" {
		t.Fatalf("OCI 建機失敗: %d %v", resp.StatusCode, body)
	}
}
