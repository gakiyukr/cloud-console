// 系統資訊與自架 binary 的版本更新。
// 更新流程：查 GitHub Releases 最新穩定版 → 下載目前平台資產 → 驗證 SHA-256
// → 備份舊執行檔 → 原子替換 → 送 SIGTERM 讓 systemd 以新 binary 重啟。
package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/store"
)

const (
	githubRepo      = "gakiyukr/cloud-console"
	maxUpdateSize   = 200 << 20 // 200 MiB
	maxReleaseNotes = 6000
	updateAssetName = "cloud-console"
)

// 測試可覆寫 API base。
var githubAPIBase = "https://api.github.com"

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	HTMLURL     string        `json:"html_url"`
	Body        string        `json:"body"`
	PublishedAt string        `json:"published_at"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	startedAt := s.deps.StartedAt
	if startedAt.IsZero() {
		startedAt = s.now()
	}
	executable, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	dbSize := int64(0)
	if info, err := os.Stat(s.deps.Config.DBPath); err == nil {
		dbSize = info.Size()
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	writeJSON(w, http.StatusOK, map[string]any{
		"version":       s.deps.Version,
		"commit":        s.deps.Commit,
		"goVersion":     runtime.Version(),
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"dataDir":       filepath.Dir(s.deps.Config.DBPath),
		"dbPath":        s.deps.Config.DBPath,
		"dbSize":        dbSize,
		"baseUrl":       s.deps.Config.BaseURL,
		"executable":    executable,
		"startedAt":     startedAt.UTC().Format(time.RFC3339),
		"uptimeSeconds": int64(s.now().Sub(startedAt).Seconds()),
		"pid":           os.Getpid(),
		"numCpu":        runtime.NumCPU(),
		"goroutines":    runtime.NumGoroutine(),
		"memoryAlloc":   memory.Alloc,
	})
}

func (s *Server) handleSystemUpdateCheck(w http.ResponseWriter, r *http.Request) {
	release, err := fetchLatestRelease(r.Context(), s.deps.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 GitHub Releases 失敗: "+err.Error())
		return
	}
	asset, assetErr := releaseAssetFor(release)
	updateAvailable := isNewerVersion(release.TagName, s.deps.Version)
	writeJSON(w, http.StatusOK, map[string]any{
		"currentVersion":  s.deps.Version,
		"currentCommit":   s.deps.Commit,
		"latestVersion":   release.TagName,
		"updateAvailable": updateAvailable,
		"canUpdate":       updateAvailable && s.deps.Version != "dev" && assetErr == nil,
		"assetAvailable":  assetErr == nil,
		"assetName":       asset.Name,
		"assetSize":       asset.Size,
		"assetDigest":     asset.Digest,
		"releaseUrl":      release.HTMLURL,
		"publishedAt":     release.PublishedAt,
		"notes":           truncateText(release.Body, maxReleaseNotes),
	})
}

func (s *Server) handleSystemUpdateApply(w http.ResponseWriter, r *http.Request) {
	if s.deps.Version == "dev" {
		writeError(w, http.StatusConflict, "開發版不可自動更新")
		return
	}
	if !s.systemMu.TryLock() {
		writeError(w, http.StatusConflict, "已有系統更新正在進行")
		return
	}
	defer s.systemMu.Unlock()

	release, err := fetchLatestRelease(r.Context(), s.deps.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 GitHub Releases 失敗: "+err.Error())
		return
	}
	if !isNewerVersion(release.TagName, s.deps.Version) {
		writeError(w, http.StatusConflict, "目前已是最新版本")
		return
	}
	executable, err := os.Executable()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "無法取得執行檔路徑")
		return
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	asset, err := applyReleaseUpdate(r.Context(), release, executable, s.deps.Version)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	detail, _ := json.Marshal(map[string]any{
		"from": s.deps.Version, "to": release.TagName, "asset": asset.Name, "digest": asset.Digest,
	})
	text := string(detail)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "system_update", Status: "success", Detail: &text,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "fromVersion": s.deps.Version, "version": release.TagName,
		"message": "更新檔已驗證並替換，服務將重新啟動",
	})
	scheduleProcessRestart(900 * time.Millisecond)
}

func (s *Server) handleSystemRestart(w http.ResponseWriter, r *http.Request) {
	text := `{"source":"web"}`
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "system_restart", Status: "success", Detail: &text,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "服務將重新啟動"})
	scheduleProcessRestart(500 * time.Millisecond)
}

func scheduleProcessRestart(delay time.Duration) {
	go func() {
		time.Sleep(delay)
		requestProcessRestart()
	}()
}

func fetchLatestRelease(ctx context.Context, currentVersion string) (*githubRelease, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, githubAPIBase+"/repos/"+githubRepo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "cloud-console/"+currentVersion)
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		message := strings.TrimSpace(string(body))
		if message == "" {
			message = response.Status
		}
		return nil, fmt.Errorf("HTTP %d: %s", response.StatusCode, message)
	}
	var release githubRelease
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&release); err != nil {
		return nil, err
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, fmt.Errorf("release 缺少 tag_name")
	}
	return &release, nil
}

func releaseAssetFor(release *githubRelease) (githubAsset, error) {
	want := fmt.Sprintf("%s-%s-%s", updateAssetName, runtime.GOOS, runtime.GOARCH)
	for _, asset := range release.Assets {
		if asset.Name == want {
			return asset, nil
		}
	}
	return githubAsset{}, fmt.Errorf("release 沒有 %s 資產", want)
}

// applyReleaseUpdate 下載、驗證並替換執行檔；呼叫端負責重啟進程。
func applyReleaseUpdate(ctx context.Context, release *githubRelease, executable, currentVersion string) (githubAsset, error) {
	asset, err := releaseAssetFor(release)
	if err != nil {
		return githubAsset{}, err
	}
	digest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(asset.Digest)), "sha256:")
	if len(digest) != 64 {
		return githubAsset{}, fmt.Errorf("Release 未提供可驗證的 SHA-256 digest，拒絕自動更新")
	}
	temp, err := os.CreateTemp(filepath.Dir(executable), ".cloud-console-update-*")
	if err != nil {
		return githubAsset{}, fmt.Errorf("建立暫存檔失敗: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		temp.Close()
		return githubAsset{}, fmt.Errorf("建立下載請求失敗")
	}
	request.Header.Set("User-Agent", "cloud-console/"+currentVersion)
	client := &http.Client{Timeout: 5 * time.Minute}
	response, err := client.Do(request)
	if err != nil {
		temp.Close()
		return githubAsset{}, fmt.Errorf("下載更新檔失敗: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		temp.Close()
		return githubAsset{}, fmt.Errorf("下載更新檔失敗: HTTP %d", response.StatusCode)
	}

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hasher), io.LimitReader(response.Body, maxUpdateSize+1))
	if err != nil {
		temp.Close()
		return githubAsset{}, fmt.Errorf("寫入更新檔失敗: %w", err)
	}
	if written > maxUpdateSize {
		temp.Close()
		return githubAsset{}, fmt.Errorf("更新檔超過大小上限")
	}
	if err := temp.Chmod(0o755); err != nil {
		temp.Close()
		return githubAsset{}, fmt.Errorf("設定更新檔權限失敗")
	}
	if err := temp.Close(); err != nil {
		return githubAsset{}, fmt.Errorf("關閉更新檔失敗")
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		return githubAsset{}, fmt.Errorf("更新檔 SHA-256 驗證失敗，已中止")
	}

	backup := executable + ".bak-" + sanitizeVersion(currentVersion)
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		if err := copyExecutable(executable, backup); err != nil {
			return githubAsset{}, fmt.Errorf("備份目前執行檔失敗: %w", err)
		}
	}
	if err := os.Rename(tempPath, executable); err != nil {
		return githubAsset{}, fmt.Errorf("替換執行檔失敗: %w", err)
	}
	return asset, nil
}

func isNewerVersion(latest, current string) bool {
	latestParts := parseVersion(latest)
	currentParts := parseVersion(current)
	length := len(latestParts)
	if len(currentParts) > length {
		length = len(currentParts)
	}
	for i := 0; i < length; i++ {
		latestValue, currentValue := 0, 0
		if i < len(latestParts) {
			latestValue = latestParts[i]
		}
		if i < len(currentParts) {
			currentValue = currentParts[i]
		}
		if latestValue != currentValue {
			return latestValue > currentValue
		}
	}
	return false
}

func parseVersion(value string) []int {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(strings.TrimPrefix(value, "v"), "V")
	if index := strings.IndexAny(value, "-+"); index >= 0 {
		value = value[:index]
	}
	parts := strings.Split(value, ".")
	out := make([]int, len(parts))
	for i, part := range parts {
		parsed, _ := strconv.Atoi(strings.TrimSpace(part))
		out[i] = parsed
	}
	return out
}

func sanitizeVersion(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", " ", "_")
	return replacer.Replace(value)
}

func copyExecutable(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}
