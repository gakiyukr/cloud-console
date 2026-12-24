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

func TestOCIIAMAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-iam.db"))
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

	resp = c.do("GET", "/api/oci-accounts/1/tenant", nil, true)
	body := readBody(t, resp)
	tenancy, _ := body["tenancy"].(map[string]any)
	users, _ := body["users"].([]any)
	if resp.StatusCode != 200 || tenancy["name"] != "test-tenancy" || len(users) != 1 {
		t.Fatalf("租戶總覽失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/oci-accounts/1/iam/users", nil, true)
	body = readBody(t, resp)
	if users, _ := body["users"].([]any); resp.StatusCode != 200 || len(users) != 1 {
		t.Fatalf("使用者清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/users", map[string]any{
		"name": "bob", "email": "bob@example.com", "admin": false,
	}, true)
	body = readBody(t, resp)
	item, _ := body["item"].(map[string]any)
	if resp.StatusCode != 200 || item["name"] != "bob" {
		t.Fatalf("建立使用者失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/users", map[string]any{"name": "bad", "email": "nope"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("非法 Email 應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/users/ocid1.user.oc1..u/action", map[string]any{
		"action": "resetPassword",
	}, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["password"] != "one-time-password" {
		t.Fatalf("重設密碼失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/users/ocid1.user.oc1..u/action", map[string]any{
		"action": "clearApiKeys",
	}, true)
	body = readBody(t, resp)
	if count, _ := body["count"].(float64); resp.StatusCode != 200 || count != 2 {
		t.Fatalf("清除 API Key 失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/users/ocid1.user.oc1..u/action", map[string]any{
		"action": "nope",
	}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("未知操作應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/oci-accounts/1/iam/settings", nil, true)
	body = readBody(t, resp)
	if days, _ := body["passwordExpiresAfter"].(float64); resp.StatusCode != 200 || days != 90 {
		t.Fatalf("讀取 IAM 設定失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/settings/password-expiry", map[string]any{"days": 30}, true)
	body = readBody(t, resp)
	if days, _ := body["days"].(float64); resp.StatusCode != 200 || days != 30 {
		t.Fatalf("設定密碼過期失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/oci-accounts/1/iam/settings/notification-recipients", map[string]any{
		"recipients": []string{"ops@example.com"},
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("設定通知收件人失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/oci-accounts/1/plan-type", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["planType"] != "PAYG" {
		t.Fatalf("套餐查詢失敗: %d %v", resp.StatusCode, body)
	}
}
