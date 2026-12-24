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

func TestShareOCITarget(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "share-oci.db"))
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

	resp = c.do("POST", "/api/share-links", map[string]any{
		"name": "oci-share", "cooldownMinutes": 0, "dailyLimit": 0,
		"machineIds": []int64{}, "ociTargets": []map[string]any{{
			"accountId": 1, "region": "eu-frankfurt-1", "instanceId": "ocid1.instance.oc1..test", "displayName": "oci-vm",
		}},
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立含 OCI 目標的分享連結失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/share-links", nil, true)
	body := readBody(t, resp)
	links, _ := body["links"].([]any)
	first, _ := links[0].(map[string]any)
	targets, _ := first["ociTargets"].([]any)
	if len(targets) != 1 {
		t.Fatalf("OCI 目標未保存: %v", first)
	}
	target, _ := targets[0].(map[string]any)
	targetID := int64(target["id"].(float64))

	shareToken := first["token"].(string)
	resp = c.do("GET", "/api/share/"+shareToken+"/machines", nil, false)
	body = readBody(t, resp)
	machines, _ := body["machines"].([]any)
	if len(machines) != 1 {
		t.Fatalf("公開頁未列出 OCI 目標: %v", body)
	}
	entry, _ := machines[0].(map[string]any)
	if entry["ociTargetId"] != float64(targetID) {
		t.Fatalf("公開頁 OCI 目標欄位不符: %v", entry)
	}

	resp = c.do("POST", "/api/share/"+shareToken+"/rotate", map[string]any{"ociTargetId": targetID}, false)
	body = readBody(t, resp)
	jobID, _ := body["jobId"].(string)
	if resp.StatusCode != 202 || jobID == "" {
		t.Fatalf("OCI 換 IP 任務建立失敗: %d %v", resp.StatusCode, body)
	}
	for attempt := 0; attempt < 30; attempt++ {
		time.Sleep(100 * time.Millisecond)
		resp = c.do("GET", "/api/share/"+shareToken+"/job/"+jobID, nil, false)
		job := readBody(t, resp)
		if job["status"] == "success" {
			if job["publicIp"] != "203.0.113.53" {
				t.Fatalf("OCI 換 IP 結果不符: %v", job)
			}
			return
		}
		if job["status"] == "failure" {
			t.Fatalf("OCI 換 IP 失敗: %v", job)
		}
	}
	t.Fatal("等待 OCI 換 IP 任務逾時")
}
