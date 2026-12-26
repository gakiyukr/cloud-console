package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestWavelengthAPI(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "wavelength.db"))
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
	if resp := c.do("POST", "/api/accounts", map[string]any{
		"name": "aws", "accessKeyId": "AKIAEXAMPLE", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立 AWS 帳號失敗: %d", resp.StatusCode)
	}

	// Region 清單不應要求 region 查詢參數（使用者還沒選到 Region）；
	// 且只列 Wavelength 支援的母 Region ∩ 帳號已啟用（fake 啟用 5 個，
	// 硬編碼支援 ap-northeast-1/eu-west-2/eu-west-3 → 應恰好回這 3 個）。
	resp = c.do("GET", "/api/wavelength/regions?account_id=1", nil, true)
	body := readBody(t, resp)
	list, _ := body["regions"].([]any)
	joined := fmt.Sprint(list)
	if resp.StatusCode != 200 || len(list) != 3 ||
		!strings.Contains(joined, "ap-northeast-1") || !strings.Contains(joined, "eu-west-3") ||
		strings.Contains(joined, "us-east-1") {
		t.Fatalf("Region 清單查詢失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/wavelength/zones?account_id=1&region=us-east-1", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || len(body["zones"].([]any)) != 1 {
		t.Fatalf("Zone 查詢失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("GET", "/api/wavelength/instance-types?account_id=1&region=us-east-1&zone=us-east-1-wl1-nyc-wlz-1", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || len(body["instanceTypes"].([]any)) != 1 {
		t.Fatalf("類型查詢失敗: %d %v", resp.StatusCode, body)
	}
	resp = c.do("POST", "/api/wavelength/init", map[string]any{
		"account_id": 1, "region": "us-east-1", "zone": "us-east-1-wl1-nyc-wlz-1", "vpc_id": "vpc-0123456789abcdef0",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("Zone 初始化失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/wavelength/deploy", map[string]any{
		"account_id": 1, "region": "us-east-1", "zone": "us-east-1-wl1-nyc-wlz-1",
		"vpc_id": "vpc-0123456789abcdef0", "subnet_id": "subnet-wl1",
		"os": "ubuntu24", "instance_type": "t3.medium",
		"credential_type": "password", "root_password": "TestPassw0rd!",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("Wavelength 部署失敗: %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "carrier_ip") || !strings.Contains(string(raw), "155.146.1.1") {
		t.Fatalf("Wavelength SSE 不符: %s", string(raw))
	}
}
