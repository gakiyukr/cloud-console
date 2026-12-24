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

func TestShareLinkFlow(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "share.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fake := &fakeAWS{}
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now:        func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return fake, nil },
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
		"name": "aws", "accessKeyId": "AKIATEST", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if resp := c.do("POST", "/api/machines", map[string]any{
		"awsAccountId": 1, "region": "us-east-1", "instanceId": "i-123", "name": "web",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立機器失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/share-links", map[string]any{
		"name": "public", "cooldownMinutes": 0, "dailyLimit": 1, "machineIds": []int64{1},
	}, true)
	body := readBody(t, resp)
	link, _ := body["link"].(map[string]any)
	shareToken, _ := link["token"].(string)
	if resp.StatusCode != 201 || shareToken == "" {
		t.Fatalf("建立分享連結失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("GET", "/api/share/"+shareToken+"/machines", nil, false)
	body = readBody(t, resp)
	machines, _ := body["machines"].([]any)
	if resp.StatusCode != 200 || len(machines) != 1 {
		t.Fatalf("公開機器清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/share/"+shareToken+"/rotate", map[string]string{"machineKey": "aws:1"}, false)
	body = readBody(t, resp)
	jobID, _ := body["jobId"].(string)
	if resp.StatusCode != 202 || jobID == "" {
		t.Fatalf("觸發換 IP 失敗: %d %v", resp.StatusCode, body)
	}

	var job map[string]any
	for i := 0; i < 60; i++ {
		time.Sleep(50 * time.Millisecond)
		resp = c.do("GET", "/api/share/"+shareToken+"/job/"+jobID, nil, false)
		job = readBody(t, resp)
		if job["status"] == "success" || job["status"] == "failure" {
			break
		}
	}
	if job["status"] != "success" || job["publicIp"] != "198.51.100.20" {
		t.Fatalf("換 IP 任務結果不符: %v", job)
	}
	if len(fake.actions) < 2 || fake.actions[0] != "ec2:stop" || fake.actions[1] != "ec2:start" {
		t.Fatalf("未執行 stop/start: %v", fake.actions)
	}

	resp = c.do("POST", "/api/share/"+shareToken+"/rotate", map[string]string{"machineKey": "aws:1"}, false)
	if resp.StatusCode != 429 {
		t.Fatalf("每日額度應 429，got %d %v", resp.StatusCode, readBody(t, resp))
	}
}
