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

func TestOCICostLimitsAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "oci-cost.db"))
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

	resp = c.do("GET", "/api/oci-accounts/1/cost?start=2026-12-01&end=2026-12-24&granularity=DAILY&query_type=COST&report_type=COST_BY_SERVICE", nil, true)
	body := readBody(t, resp)
	items, _ := body["items"].([]any)
	if resp.StatusCode != 200 || len(items) != 1 || body["currency"] != "USD" {
		t.Fatalf("成本查詢失敗: %d %v", resp.StatusCode, body)
	}
	if totalCost, _ := body["totalCost"].(float64); totalCost != 1.25 {
		t.Fatalf("成本合計不符: %v", body)
	}

	resp = c.do("GET", "/api/oci-accounts/1/cost?start=2026-13-01&end=2026-12-24", nil, true)
	if resp.StatusCode != 400 {
		t.Fatalf("非法日期應回 400: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("GET", "/api/oci-accounts/1/limits?service=compute", nil, true)
	body = readBody(t, resp)
	rows, _ := body["rows"].([]any)
	if resp.StatusCode != 200 || len(rows) != 1 {
		t.Fatalf("配額查詢失敗: %d %v", resp.StatusCode, body)
	}
	row, _ := rows[0].(map[string]any)
	if row["name"] != "standard-a1-core-count" || row["used"] == nil {
		t.Fatalf("配額內容不符: %v", row)
	}
}
