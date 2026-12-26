package httpapi

import (
	"context"
	"database/sql"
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

// cliFixture 是 AWS CLI 測試的共用組裝：暫存 DB + fake factory + 登入後的 client。
type cliFixture struct {
	conn   *sql.DB
	server *httptest.Server
	client *client
}

func newCLIFixture(t *testing.T, factory func(store.AWSAccount) (AWSCredentials, error)) *cliFixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "http.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB:                   conn,
		Config:               config.Config{Addr: ":0", DBPath: "unused", BaseURL: "http://example.com", CookieSecure: false},
		Key:                  []byte("0123456789abcdef0123456789abcdef"),
		Now:                  func() time.Time { return now },
		AWSCredentialFactory: factory,
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	token, _, err := auth.CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, base: server.URL, server: server}
	resp := c.do("POST", "/api/auth/emergency", map[string]string{"token": token}, false)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("emergency 登入失敗: %d", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case auth.SessionCookie:
			c.cookie = cookie.Name + "=" + cookie.Value
		case auth.CSRFCookie:
			c.csrf = cookie.Value
		}
	}
	return &cliFixture{conn: conn, server: server, client: c}
}

func fakeCLICredentialFactory(account store.AWSAccount) (AWSCredentials, error) {
	return AWSCredentials{AccessKeyID: "AKIAFAKE", SecretAccessKey: "fake-secret"}, nil
}

func overrideCLI(t *testing.T, look func(string) (string, error), run func(context.Context, []string, string, []string, func(string)) (int, error)) {
	t.Helper()
	oldLook, oldRun := awscliLookPath, awscliRun
	awscliLookPath, awscliRun = look, run
	t.Cleanup(func() { awscliLookPath, awscliRun = oldLook, oldRun })
}

func TestTokenizeCLICommand(t *testing.T) {
	cases := []struct {
		input string
		want  []string
	}{
		{"sts get-caller-identity", []string{"sts", "get-caller-identity"}},
		{`ec2 describe-instances --filters "Name=tag:env,Values=prod dev"`, []string{"ec2", "describe-instances", "--filters", "Name=tag:env,Values=prod dev"}},
		{`  s3   ls   `, []string{"s3", "ls"}},
		{`--profile "x" 'y z'`, []string{"--profile", "x", "y z"}},
		{"", nil},
	}
	for _, tc := range cases {
		got := tokenizeCLICommand(tc.input)
		if len(got) != len(tc.want) {
			t.Fatalf("tokenize(%q) = %v, want %v", tc.input, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("tokenize(%q) = %v, want %v", tc.input, got, tc.want)
			}
		}
	}
}

func TestAWSCLIValidation(t *testing.T) {
	f := newCLIFixture(t, fakeCLICredentialFactory)
	c := f.client
	for _, tc := range []struct {
		name    string
		command string
	}{
		{"空指令", "   "},
		{"configure", "configure set aws_access_key_id x"},
		{"sso", "sso login"},
	} {
		resp := c.do("POST", "/api/aws-cli", map[string]any{"command": tc.command}, true)
		if resp.StatusCode != 400 {
			t.Fatalf("%s 應回 400，got %d", tc.name, resp.StatusCode)
		}
		readBody(t, resp)
	}
	// 未登入 → mutation 包裝應回 401。
	unauth := &client{t: t, base: f.server.URL, server: f.server}
	resp := unauth.do("POST", "/api/aws-cli", map[string]any{"command": "sts get-caller-identity"}, false)
	if resp.StatusCode != 401 {
		t.Fatalf("未登入應 401，got %d", resp.StatusCode)
	}
	readBody(t, resp)
}

func TestAWSCLIMissingBinary(t *testing.T) {
	overrideCLI(t,
		func(string) (string, error) { return "", fmt.Errorf("not found") },
		func(context.Context, []string, string, []string, func(string)) (int, error) {
			t.Fatal("binary 缺失時不應執行子進程")
			return -1, nil
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)
	if _, err := store.CreateAWSAccount(f.conn, store.NewAWSAccount{Name: "test", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	resp := f.client.do("POST", "/api/aws-cli", map[string]any{"command": "sts get-caller-identity"}, true)
	if resp.StatusCode != 503 {
		t.Fatalf("缺 binary 應回 503，got %d", resp.StatusCode)
	}
	readBody(t, resp)
}

func TestAWSCLIRun(t *testing.T) {
	var gotEnv []string
	var gotArgs []string
	overrideCLI(t,
		func(string) (string, error) { return "/usr/bin/aws", nil },
		func(ctx context.Context, env []string, dir string, args []string, emit func(string)) (int, error) {
			gotEnv, gotArgs = env, args
			emit("caller-arn")
			emit("第二行輸出")
			return 0, nil
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)

	// 尚未建立帳號 → 400。
	resp := f.client.do("POST", "/api/aws-cli", map[string]any{"command": "sts get-caller-identity"}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("無帳號應回 400，got %d", resp.StatusCode)
	}
	readBody(t, resp)

	accountID, err := store.CreateAWSAccount(f.conn, store.NewAWSAccount{Name: "test", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	resp = f.client.do("POST", "/api/aws-cli", map[string]any{
		"accountId": accountID, "region": "ap-northeast-1", "command": "sts get-caller-identity",
	}, true)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("執行應回 200，got %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	for _, want := range []string{
		"event: progress", `"stage":"cli_output"`, "caller-arn", "第二行輸出",
		"event: result", `"exit_code":0`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE 回應缺少 %q：%s", want, body)
		}
	}
	if strings.Contains(body, "AKIAFAKE") || strings.Contains(body, "fake-secret") {
		t.Fatal("SSE 回應不得含憑證")
	}

	// 子進程環境應注入憑證與區域，並關閉分頁器。
	joined := strings.Join(gotEnv, "\n")
	for _, want := range []string{"AWS_ACCESS_KEY_ID=AKIAFAKE", "AWS_SECRET_ACCESS_KEY=fake-secret", "AWS_REGION=ap-northeast-1", "AWS_PAGER="} {
		if !strings.Contains(joined, want) {
			t.Fatalf("子進程環境缺少 %q：%v", want, gotEnv)
		}
	}
	if strings.Join(gotArgs, " ") != "sts get-caller-identity" {
		t.Fatalf("子進程參數不符：%v", gotArgs)
	}

	// 操作日誌應記錄這筆指令（成功）。
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "aws_cli", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("應記錄 1 筆 aws_cli 日誌，got %d", len(logs))
	}
	if logs[0].Status != "success" || !strings.Contains(*logs[0].Detail, "sts get-caller-identity") {
		t.Fatalf("日誌內容不符：%+v", logs[0])
	}
}

func TestAWSCLIFailureExitCode(t *testing.T) {
	overrideCLI(t,
		func(string) (string, error) { return "/usr/bin/aws", nil },
		func(ctx context.Context, env []string, dir string, args []string, emit func(string)) (int, error) {
			emit("AccessDenied")
			return 254, nil
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)
	if _, err := store.CreateAWSAccount(f.conn, store.NewAWSAccount{Name: "test", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	resp := f.client.do("POST", "/api/aws-cli", map[string]any{"command": "s3 ls"}, true)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("執行應回 200，got %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	if !strings.Contains(body, `"exit_code":254`) {
		t.Fatalf("result 應含 exit_code 254：%s", body)
	}
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "aws_cli", Status: "failure", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("應記錄 1 筆失敗日誌，got %d", len(logs))
	}
}
