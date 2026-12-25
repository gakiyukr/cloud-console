package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"v1.0.7", "v1.0.6", true},
		{"v1.0.7", "1.0.7", false},
		{"v1.10.0", "v1.9.9", true},
		{"v2.0.0", "v1.99.99", true},
		{"v1.0.7", "dev", true},
		{"v1.0.7-rc1", "v1.0.7", false},
	}
	for _, test := range cases {
		if got := isNewerVersion(test.latest, test.current); got != test.want {
			t.Fatalf("isNewerVersion(%q, %q) = %v, want %v", test.latest, test.current, got, test.want)
		}
	}
}

func TestApplyReleaseUpdate(t *testing.T) {
	payload := []byte("new cloud-console binary")
	sum := sha256.Sum256(payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	executable := filepath.Join(dir, "cloud-console")
	if err := os.WriteFile(executable, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	release := &githubRelease{Assets: []githubAsset{{
		Name:               fmt.Sprintf("cloud-console-%s-%s", runtime.GOOS, runtime.GOARCH),
		BrowserDownloadURL: server.URL,
		Digest:             "sha256:" + hex.EncodeToString(sum[:]),
	}}}
	asset, err := applyReleaseUpdate(context.Background(), release, executable, "v1.0.6")
	if err != nil {
		t.Fatalf("applyReleaseUpdate: %v", err)
	}
	if asset.Name == "" {
		t.Fatal("未回傳 asset")
	}
	updated, err := os.ReadFile(executable)
	if err != nil || string(updated) != string(payload) {
		t.Fatalf("執行檔未更新: %q %v", updated, err)
	}
	backup, err := os.ReadFile(executable + ".bak-v1.0.6")
	if err != nil || string(backup) != "old binary" {
		t.Fatalf("備份不符: %q %v", backup, err)
	}
}
