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

func TestOCIAdvancedAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-adv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fakeOCI := &fakeOCI{}
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now:        func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return &fakeAWS{}, nil },
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return fakeOCI, nil },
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

	ocid := "ocid1.instance.oc1..test"
	resp = c.do("PUT", "/api/instances/"+ocid+"/alias", map[string]string{
		"alias": "proxy-seoul", "notes": "primary",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("設定別名失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/instances/"+ocid+"/alias", nil, true)
	body := readBody(t, resp)
	alias, _ := body["alias"].(map[string]any)
	if resp.StatusCode != 200 || alias["alias"] != "proxy-seoul" {
		t.Fatalf("讀取別名失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("PATCH", "/api/instances/"+ocid+"/name", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "name": "new-name",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("修改名稱失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if len(fakeOCI.actions) == 0 || fakeOCI.actions[len(fakeOCI.actions)-1] != "oci:rename:new-name" {
		t.Fatalf("未呼叫 OCI rename: %v", fakeOCI.actions)
	}

	resp = c.do("PATCH", "/api/instances/"+ocid+"/spec", map[string]any{
		"accountId": 1, "region": "eu-frankfurt-1", "ocpus": 2, "memoryInGBs": 8,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("更新規格失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if len(fakeOCI.actions) == 0 || fakeOCI.actions[len(fakeOCI.actions)-1] != "oci:spec" {
		t.Fatalf("未呼叫 OCI spec: %v", fakeOCI.actions)
	}

	resp = c.do("GET", "/api/instances", nil, true)
	body = readBody(t, resp)
	instances, _ := body["instances"].([]any)
	if resp.StatusCode != 200 || len(instances) == 0 {
		t.Fatalf("OCI 列表失敗: %d %v", resp.StatusCode, body)
	}
	first := instances[0].(map[string]any)
	if first["alias"] != "proxy-seoul" {
		t.Fatalf("列表未帶別名: %v", first)
	}
}
