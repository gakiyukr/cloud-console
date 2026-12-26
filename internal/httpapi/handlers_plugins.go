// 設定頁「插件」：伺服器端工具的狀態偵測與一鍵安裝。
// 目前僅 AWS CLI v2：從 AWS 官方網址下載 linux zip → 解開 →
// 跑官方 install --update → 重新偵測版本；全程 SSE 串流進度。
package httpapi

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/store"
)

// AWS CLI v2 官方下載路徑（https://awscli.amazonaws.com/awscli-exe-linux-<arch>.zip）。
const awscliDownloadBase = "https://awscli.amazonaws.com/"

// awscliDownloadURL 回傳指定架構（x86_64／aarch64）的官方安裝包 URL。
func awscliDownloadURL(arch string) string {
	return awscliDownloadBase + "awscli-exe-linux-" + arch + ".zip"
}

// 測試可覆寫：偵測、平台支援判定與安裝步驟。
var (
	awscliDetect           = detectAWSCLI
	awscliInstallSupported = runtime.GOOS == "linux"
	awscliInstall          = installAWSCLI
)

func (s *Server) handlePluginsList(w http.ResponseWriter, r *http.Request) {
	installed, version := awscliDetect(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"plugins": []map[string]any{{
			"id": "aws-cli", "name": "AWS CLI", "installed": installed,
			"version": version, "installable": awscliInstallSupported,
		}},
	})
}

func (s *Server) handlePluginInstall(w http.ResponseWriter, r *http.Request) {
	plugin := r.PathValue("plugin")
	if plugin != "aws-cli" {
		writeError(w, http.StatusNotFound, "未知的插件。")
		return
	}
	if !awscliInstallSupported {
		writeError(w, http.StatusBadRequest, "此功能僅支援在 Linux 伺服器上安裝；Windows／macOS 開發機請自行安裝。")
		return
	}
	// 安裝與 CLI 指令共用同一個子進程併發閘門。
	select {
	case s.cliSem <- struct{}{}:
		defer func() { <-s.cliSem }()
	default:
		writeError(w, http.StatusTooManyRequests, "已有其他指令正在執行中，請稍後再試")
		return
	}
	stream := newSSEStream(w)
	started := time.Now()
	emit := func(line string) {
		s.cliMu.Lock()
		stream.progress("cli_output", line)
		s.cliMu.Unlock()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	version, err := awscliInstall(ctx, emit)
	if r.Context().Err() != nil {
		// 瀏覽器已斷線，串流寫不出去；只留日誌。
		s.writePluginLog("failure", map[string]any{"plugin": plugin, "error": "cancelled", "duration_ms": time.Since(started).Milliseconds()})
		return
	}
	if err != nil {
		s.writePluginLog("failure", map[string]any{"plugin": plugin, "error": err.Error(), "duration_ms": time.Since(started).Milliseconds()})
		s.cliMu.Lock()
		stream.failure("安裝失敗：" + err.Error())
		s.cliMu.Unlock()
		return
	}
	s.writePluginLog("success", map[string]any{"plugin": plugin, "version": version, "duration_ms": time.Since(started).Milliseconds()})
	s.cliMu.Lock()
	defer s.cliMu.Unlock()
	stream.result(map[string]any{"version": version, "duration_ms": time.Since(started).Milliseconds()})
}

func (s *Server) writePluginLog(status string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "plugin_install", Status: status, Detail: &text,
	})
}

// detectAWSCLI 回傳 aws 是否可用與其版本字串（取 aws --version 首行）。
func detectAWSCLI(ctx context.Context) (bool, string) {
	if _, err := awscliLookPath("aws"); err != nil {
		return false, ""
	}
	detectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(detectCtx, "aws", "--version").Output()
	if err != nil {
		return true, ""
	}
	version := strings.TrimSpace(string(out))
	if index := strings.IndexAny(version, "\r\n"); index >= 0 {
		version = version[:index]
	}
	return true, version
}

// installAWSCLI 下載官方 AWS CLI v2 linux zip、解壓縮並執行官方安裝器，
// 進度逐行回呼 emit；回傳安裝後的版本字串。
func installAWSCLI(ctx context.Context, emit func(string)) (string, error) {
	arch := "x86_64"
	switch runtime.GOARCH {
	case "arm64":
		arch = "aarch64"
	case "amd64":
	default:
		return "", fmt.Errorf("不支援的伺服器架構：%s", runtime.GOARCH)
	}
	workDir, err := os.MkdirTemp("", "cloud-console-plugin-awscli-*")
	if err != nil {
		return "", fmt.Errorf("建立暫存目錄失敗: %w", err)
	}
	defer os.RemoveAll(workDir)

	zipPath := filepath.Join(workDir, "awscliv2.zip")
	if err := downloadAWSCLIZip(ctx, arch, zipPath, emit); err != nil {
		return "", err
	}
	emit("解壓縮安裝包…")
	if err := extractZip(zipPath, workDir); err != nil {
		return "", fmt.Errorf("解壓縮失敗: %w", err)
	}
	installer := filepath.Join(workDir, "aws", "install")
	if _, err := os.Stat(installer); err != nil {
		return "", fmt.Errorf("安裝包缺少官方安裝器（aws/install）")
	}
	emit("執行官方安裝器（--update 安裝或升級至 /usr/local）…")
	cmd := exec.CommandContext(ctx, "bash", installer, "--update", "-i", "/usr/local/aws-cli", "-b", "/usr/local/bin")
	cmd.Env = os.Environ()
	cmd.Dir = workDir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("啟動安裝器失敗: %w", err)
	}
	done := make(chan struct{}, 2)
	pump := func(reader io.Reader) {
		scanReaderLines(reader, emit)
		done <- struct{}{}
	}
	go pump(stdout)
	go pump(stderr)
	<-done
	<-done
	if err := cmd.Wait(); err != nil {
		return "", fmt.Errorf("安裝器執行失敗: %w", err)
	}
	installed, version := awscliDetect(ctx)
	if !installed {
		return "", fmt.Errorf("安裝完成但找不到 aws 執行檔（/usr/local/bin 可能不在 PATH）")
	}
	if version == "" {
		version = "已安裝（無法取得版本）"
	}
	emit("安裝完成：" + version)
	return version, nil
}

// countingReader 在讀取時回報下載進度（每 10% 一行）。
type countingReader struct {
	reader   io.Reader
	total    int64
	written  int64
	lastStep int
	emit     func(string)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.written += int64(n)
	if n > 0 && c.total > 0 {
		step := int(c.written * 10 / c.total)
		if step != c.lastStep {
			c.lastStep = step
			c.emit(fmt.Sprintf("下載中 %d%%（%d MB / %d MB）", step*10, c.written>>20, c.total>>20))
		}
	}
	return n, err
}

func downloadAWSCLIZip(ctx context.Context, arch, zipPath string, emit func(string)) error {
	url := awscliDownloadURL(arch)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "cloud-console-plugin-installer")
	client := &http.Client{Timeout: 5 * time.Minute}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("下載失敗: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("下載失敗: HTTP %d", response.StatusCode)
	}
	file, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer file.Close()
	counter := &countingReader{reader: response.Body, total: response.ContentLength, lastStep: -1, emit: emit}
	written, err := io.Copy(file, counter)
	if err != nil {
		return fmt.Errorf("下載中斷: %w", err)
	}
	if counter.total <= 0 {
		emit(fmt.Sprintf("下載完成（%d MB）", written>>20))
	} else if written != counter.total {
		return fmt.Errorf("下載不完整（%d / %d bytes）", written, counter.total)
	}
	return nil
}

// extractZip 以 Go 原生解壓縮（保留 unix 執行位元），避免依賴伺服器的 unzip。
func extractZip(zipPath, dest string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, file := range reader.File {
		target := filepath.Join(dest, filepath.FromSlash(file.Name))
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := file.FileInfo().Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		source, err := file.Open()
		if err != nil {
			out.Close()
			return err
		}
		_, err = io.Copy(out, source)
		source.Close()
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
