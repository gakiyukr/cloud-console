package httpapi

// 分享頁換 IP 的錯誤路徑測試：429 帶冷卻到期、失敗退還冷卻、每 IP 速率限制。

import (
	"context"
	"database/sql"
	"fmt"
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

// failingStartAWS 讓 start 永遠失敗，其餘行為沿用 fakeAWS。
type failingStartAWS struct {
	*fakeAWS
}

func (f *failingStartAWS) EC2Action(ctx context.Context, region, id, action string) error {
	if action == "start" {
		return fmt.Errorf("啟動失敗（測試）")
	}
	return f.fakeAWS.EC2Action(ctx, region, id, action)
}

type shareCooldownFixture struct {
	conn       *sql.DB
	server     *httptest.Server
	client     *client
	shareToken string
	linkID     int64
}

func newShareCooldownFixture(t *testing.T, awsClient AWSClient) *shareCooldownFixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "share-cooldown.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: make([]byte, 32),
		Now: func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) {
			return awsClient, nil
		},
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return &fakeOCI{}, nil },
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c := &client{t: t, base: server.URL, server: server}
	token, _, err := auth.CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	resp := c.do("POST", "/api/auth/emergency", map[string]string{"token": token}, false)
	if resp.StatusCode != 200 {
		t.Fatalf("登入失敗: %d", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case auth.SessionCookie:
			c.cookie = cookie.Name + "=" + cookie.Value
		case auth.CSRFCookie:
			c.csrf = cookie.Value
		}
	}
	if resp := c.do("POST", "/api/accounts", map[string]any{
		"name": "aws", "accessKeyId": "AKIATEST", "secretAccessKey": "secret",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if resp := c.do("POST", "/api/machines", map[string]any{
		"awsAccountId": 1, "region": "us-east-1", "instanceId": "i-123", "name": "web", "platform": "ec2",
	}, true); resp.StatusCode != 201 {
		t.Fatalf("建立機器失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("POST", "/api/share-links", map[string]any{
		"name": "share", "cooldownMinutes": 5, "machineIds": []int64{1},
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立連結失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	created := readBody(t, resp)
	linkMap, _ := created["link"].(map[string]any)
	shareToken, _ := linkMap["token"].(string)
	linkID, _ := linkMap["id"].(float64)
	return &shareCooldownFixture{conn: conn, server: server, client: c, shareToken: shareToken, linkID: int64(linkID)}
}

// waitForShareJob 輪詢 job 直到脫離 running（最多 5 秒）。
func waitForShareJob(t *testing.T, c *client, shareToken, jobID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp := c.do("GET", "/api/share/"+shareToken+"/job/"+jobID, nil, false)
		if resp.StatusCode == 200 {
			body := readBody(t, resp)
			if body["status"] != "running" {
				return body
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("job 未在期限內完成")
	return nil
}

func TestShareRotateFailureRefundsCooldown(t *testing.T) {
	oldBudget := shareRecoveryBudget
	shareRecoveryBudget = 50 * time.Millisecond
	t.Cleanup(func() { shareRecoveryBudget = oldBudget })

	fake := &failingStartAWS{&fakeAWS{ec2State: "running"}}
	f := newShareCooldownFixture(t, fake)
	resp := f.client.do("POST", "/api/share/"+f.shareToken+"/rotate", map[string]any{
		"machineKey": "aws:1",
	}, true)
	if resp.StatusCode != 202 {
		t.Fatalf("rotate 應回 202，got %d %v", resp.StatusCode, readBody(t, resp))
	}
	accepted := readBody(t, resp)
	jobID, _ := accepted["jobId"].(string)
	job := waitForShareJob(t, f.client, f.shareToken, jobID)
	if job["status"] != "failure" {
		t.Fatalf("job 應失敗：%v", job)
	}
	link, err := store.GetShareLink(f.conn, f.linkID)
	if err != nil || link == nil {
		t.Fatal(err)
	}
	if len(link.Machines) != 1 || link.Machines[0].LastTriggeredAt != nil {
		t.Fatalf("失敗後應退還冷卻（last_triggered_at 應為 NULL）：%+v", link.Machines)
	}
}

func TestShareCooldown429CarriesUntil(t *testing.T) {
	f := newShareCooldownFixture(t, &fakeAWS{ec2State: "running"})
	resp := f.client.do("POST", "/api/share/"+f.shareToken+"/rotate", map[string]any{
		"machineKey": "aws:1",
	}, true)
	if resp.StatusCode != 202 {
		t.Fatalf("rotate 應回 202，got %d", resp.StatusCode)
	}
	accepted := readBody(t, resp)
	jobID, _ := accepted["jobId"].(string)
	job := waitForShareJob(t, f.client, f.shareToken, jobID)
	if job["status"] != "success" {
		t.Fatalf("job 應成功：%v", job)
	}
	link, err := store.GetShareLink(f.conn, f.linkID)
	if err != nil || link == nil {
		t.Fatal(err)
	}
	if len(link.Machines) != 1 || link.Machines[0].LastTriggeredAt == nil {
		t.Fatalf("成功後應記錄冷卻：%+v", link.Machines)
	}
	// 冷卻期內再轉：429 且帶 cooldownUntil。
	resp = f.client.do("POST", "/api/share/"+f.shareToken+"/rotate", map[string]any{
		"machineKey": "aws:1",
	}, true)
	if resp.StatusCode != 429 {
		t.Fatalf("冷卻中應回 429，got %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	until, ok := body["cooldownUntil"].(float64)
	if !ok || until <= 0 {
		t.Fatalf("429 應帶 cooldownUntil：%v", body)
	}
}

func TestShareRateLimit(t *testing.T) {
	oldLimit := shareRateLimit
	shareRateLimit = 3
	t.Cleanup(func() { shareRateLimit = oldLimit })

	f := newShareCooldownFixture(t, &fakeAWS{ec2State: "running"})
	for i := 0; i < 3; i++ {
		resp := f.client.do("GET", "/api/share/"+f.shareToken+"/machines", nil, false)
		if resp.StatusCode == 429 {
			t.Fatalf("第 %d 次不應被限流", i+1)
		}
		readBody(t, resp)
	}
	resp := f.client.do("GET", "/api/share/"+f.shareToken+"/machines", nil, false)
	if resp.StatusCode != 429 {
		t.Fatalf("第 4 次應被限流，got %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(fmt.Sprint(body["error"]), "頻繁") {
		t.Fatalf("限流錯誤訊息不符：%v", body)
	}
}
