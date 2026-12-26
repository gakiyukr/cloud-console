package httpapi

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func overridePluginDeps(t *testing.T, supported bool, detect func(context.Context) (bool, string), install func(context.Context, func(string)) (string, error)) {
	t.Helper()
	oldDetect, oldSupported, oldInstall := awscliDetect, awscliInstallSupported, awscliInstall
	awscliDetect, awscliInstallSupported, awscliInstall = detect, supported, install
	t.Cleanup(func() {
		awscliDetect, awscliInstallSupported, awscliInstall = oldDetect, oldSupported, oldInstall
	})
}

func TestAWSCLIDownloadURL(t *testing.T) {
	// 官方 v2 安裝包路徑；曾因拼成 /cli/awscli-cliv2-linux-*.zip 而 404。
	if got := awscliDownloadURL("x86_64"); got != "https://awscli.amazonaws.com/awscli-exe-linux-x86_64.zip" {
		t.Fatalf("x86_64 URL 不符: %s", got)
	}
	if got := awscliDownloadURL("aarch64"); got != "https://awscli.amazonaws.com/awscli-exe-linux-aarch64.zip" {
		t.Fatalf("aarch64 URL 不符: %s", got)
	}
}

func TestPluginsList(t *testing.T) {
	overridePluginDeps(t, true,
		func(context.Context) (bool, string) { return true, "aws-cli/2.22.35 Python/3.13.3" },
		func(context.Context, func(string)) (string, error) { return "", nil })
	f := newCLIFixture(t, fakeCLICredentialFactory)
	resp := f.client.do("GET", "/api/plugins", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("plugins 應回 200，got %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	plugins, ok := body["plugins"].([]any)
	if !ok || len(plugins) != 1 {
		t.Fatalf("應回 1 個插件：%v", body)
	}
	item, _ := plugins[0].(map[string]any)
	if item["id"] != "aws-cli" || item["installed"] != true || item["version"] != "aws-cli/2.22.35 Python/3.13.3" || item["installable"] != true {
		t.Fatalf("插件狀態不符：%v", item)
	}

	// 未安裝狀態。
	overridePluginDeps(t, true,
		func(context.Context) (bool, string) { return false, "" },
		func(context.Context, func(string)) (string, error) { return "", nil })
	resp = f.client.do("GET", "/api/plugins", nil, true)
	body = readBody(t, resp)
	plugins, _ = body["plugins"].([]any)
	item, _ = plugins[0].(map[string]any)
	if item["installed"] != false {
		t.Fatalf("未安裝狀態不符：%v", item)
	}

	// 未登入 → 401。
	unauth := &client{t: t, base: f.server.URL, server: f.server}
	resp = unauth.do("GET", "/api/plugins", nil, false)
	if resp.StatusCode != 401 {
		t.Fatalf("未登入應 401，got %d", resp.StatusCode)
	}
	readBody(t, resp)
}

func TestPluginInstallValidation(t *testing.T) {
	overridePluginDeps(t, false,
		func(context.Context) (bool, string) { return false, "" },
		func(context.Context, func(string)) (string, error) {
			t.Fatal("不應執行安裝步驟")
			return "", nil
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)
	// 不支援的平台 → 400（Windows 開發機就是此路徑）。
	resp := f.client.do("POST", "/api/plugins/aws-cli/install", map[string]any{}, true)
	if resp.StatusCode != 400 {
		t.Fatalf("不支援平台應回 400，got %d", resp.StatusCode)
	}
	readBody(t, resp)
	// 未知插件 → 404。
	resp = f.client.do("POST", "/api/plugins/unknown/install", map[string]any{}, true)
	if resp.StatusCode != 404 {
		t.Fatalf("未知插件應回 404，got %d", resp.StatusCode)
	}
	readBody(t, resp)
	// 未登入 → 401。
	unauth := &client{t: t, base: f.server.URL, server: f.server}
	resp = unauth.do("POST", "/api/plugins/aws-cli/install", map[string]any{}, false)
	if resp.StatusCode != 401 {
		t.Fatalf("未登入應 401，got %d", resp.StatusCode)
	}
	readBody(t, resp)
}

func TestPluginInstallSuccess(t *testing.T) {
	overridePluginDeps(t, true,
		func(context.Context) (bool, string) { return true, "aws-cli/2.25.0" },
		func(ctx context.Context, emit func(string)) (string, error) {
			emit("下載中 100%（58 MB / 58 MB）")
			emit("執行官方安裝器…")
			return "aws-cli/2.25.0", nil
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)
	resp := f.client.do("POST", "/api/plugins/aws-cli/install", map[string]any{}, true)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("安裝應回 200，got %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	for _, want := range []string{
		"event: progress", "下載中 100%", "執行官方安裝器…",
		"event: result", `"version":"aws-cli/2.25.0"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE 回應缺少 %q：%s", want, body)
		}
	}
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "plugin_install", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || !strings.Contains(*logs[0].Detail, `"plugin":"aws-cli"`) {
		t.Fatalf("應記錄 1 筆 plugin_install 成功日誌：%+v", logs)
	}
}

func TestPluginInstallFailure(t *testing.T) {
	overridePluginDeps(t, true,
		func(context.Context) (bool, string) { return false, "" },
		func(ctx context.Context, emit func(string)) (string, error) {
			emit("下載中 50%…")
			return "", context.DeadlineExceeded
		})
	f := newCLIFixture(t, fakeCLICredentialFactory)
	resp := f.client.do("POST", "/api/plugins/aws-cli/install", map[string]any{}, true)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("安裝應回 200（SSE 內含失敗事件），got %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	if !strings.Contains(body, "event: error") || !strings.Contains(body, "安裝失敗") {
		t.Fatalf("SSE 應含失敗事件：%s", body)
	}
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "plugin_install", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Status != "failure" {
		t.Fatalf("應記錄 1 筆失敗日誌：%+v", logs)
	}
}

func TestExtractZip(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	zipPath := filepath.Join(source, "test.zip")
	archive, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(archive)
	script, err := writer.CreateHeader(&zip.FileHeader{
		Name:           "aws/install",
		Method:         zip.Deflate,
		ExternalAttrs:  uint32(0o755) << 16, // unix 執行位元
		CreatorVersion: 3 << 8,              // unix 建立者，Mode 才會生效
		Modified:       time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := script.Write([]byte("#!/bin/sh\necho installed\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractZip(zipPath, target); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(target, "aws", "install"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "echo installed") {
		t.Fatalf("解壓內容不符：%s", content)
	}
}
