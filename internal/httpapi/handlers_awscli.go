// 網頁版 AWS CLI：以儲存帳號的解密憑證跑 aws 子進程，輸出以 SSE 串流回瀏覽器。
// 安全邊界：不經 shell、子進程環境為白名單、工作目錄隔離、
// 禁用會把憑證寫進檔案的子命令、併發與時間上限、每筆指令寫操作日誌。
package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gakiyukr/cloud-console/internal/store"
)

const (
	awsCLITimeout       = 5 * time.Minute
	awsCLIMaxOutput     = 4 << 20 // 4 MiB
	awsCLIMaxCommand    = 8 << 10 // 8 KiB
	awsCLIMaxTokens     = 64
	awsCLIDefaultRegion = "us-east-1"
)

// 測試可覆寫：binary 偵測與子進程執行。
var (
	awscliLookPath = exec.LookPath
	awscliRun      = runAWSCLIProcess
)

// awscliBlockedSubcommands 會被拒絕的頂層子命令：
// configure 會把 AK/SK 明文寫進伺服器檔案；sso 需要瀏覽器互動會吊死連線。
var awscliBlockedSubcommands = map[string]bool{
	"configure": true,
	"sso":       true,
}

func (s *Server) handleAWSCLI(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID int64  `json:"accountId"`
		Region    string `json:"region"`
		Command   string `json:"command"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	command := strings.TrimSpace(body.Command)
	if command == "" {
		writeError(w, http.StatusBadRequest, "請輸入要執行的 AWS CLI 指令")
		return
	}
	if len(command) > awsCLIMaxCommand {
		writeError(w, http.StatusBadRequest, "指令過長（上限 8 KiB）")
		return
	}
	args := tokenizeCLICommand(command)
	if len(args) == 0 {
		writeError(w, http.StatusBadRequest, "請輸入要執行的 AWS CLI 指令")
		return
	}
	if len(args) > awsCLIMaxTokens {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("指令參數過多（上限 %d 個）", awsCLIMaxTokens))
		return
	}
	if awscliBlockedSubcommands[args[0]] {
		writeError(w, http.StatusBadRequest, "基於安全考量，不允許在網頁 CLI 執行 configure 或 sso 子命令")
		return
	}
	if s.deps.AWSCredentialFactory == nil {
		writeError(w, http.StatusServiceUnavailable, "此建置未設定 AWS 憑證來源")
		return
	}
	var account *store.AWSAccount
	var err error
	if body.AccountID > 0 {
		account, err = store.GetAWSAccount(s.deps.DB, body.AccountID)
	} else {
		account, err = store.GetDefaultAWSAccount(s.deps.DB)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 AWS 帳號失敗")
		return
	}
	if account == nil {
		writeError(w, http.StatusBadRequest, "尚未設定可用的 AWS 帳號")
		return
	}
	if !account.Enabled {
		writeError(w, http.StatusBadRequest, "指定的 AWS 帳號已停用")
		return
	}
	creds, err := s.deps.AWSCredentialFactory(*account)
	if err != nil {
		writeError(w, http.StatusBadGateway, "解密 AWS 憑證失敗")
		return
	}
	if _, err := awscliLookPath("aws"); err != nil {
		writeError(w, http.StatusServiceUnavailable,
			"伺服器未安裝 AWS CLI（aws）。請先安裝 AWS CLI v2 再使用此功能，例如 Debian/Ubuntu 可用官方安裝器或 pip install awscli。")
		return
	}
	// 併發閘門：同時最多 2 個 CLI 子進程，滿載直接回 429。
	select {
	case s.cliSem <- struct{}{}:
		defer func() { <-s.cliSem }()
	default:
		writeError(w, http.StatusTooManyRequests, "已有其他指令正在執行中，請稍後再試")
		return
	}
	region := strings.TrimSpace(body.Region)
	if region == "" {
		region = awsCLIDefaultRegion
	}

	workDir, dirErr := os.MkdirTemp("", "cloud-console-awscli-*")
	if dirErr != nil {
		writeError(w, http.StatusInternalServerError, "建立暫存工作目錄失敗")
		return
	}
	defer os.RemoveAll(workDir)
	env := awscliEnv(creds, region, workDir)

	stream := newSSEStream(w)
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), awsCLITimeout)
	defer cancel()

	var emitted atomic.Int64
	truncated := false
	emit := func(line string) {
		if emitted.Add(int64(len(line))) > awsCLIMaxOutput {
			truncated = true
			return
		}
		s.cliMu.Lock()
		stream.progress("cli_output", line)
		s.cliMu.Unlock()
	}
	exitCode, runErr := awscliRun(ctx, env, workDir, args, emit)

	detailMap := map[string]any{
		"command": command, "region": region, "duration_ms": time.Since(started).Milliseconds(),
	}
	if r.Context().Err() != nil {
		// 瀏覽器已斷線（Stop 或關頁），串流寫不出去；只留日誌。
		detailMap["status"] = "cancelled"
		writeCLIOperationLog(s, account.ID, region, "failure", detailMap)
		return
	}
	if ctx.Err() == context.DeadlineExceeded {
		detailMap["exit_code"] = exitCode
		detailMap["status"] = "timeout"
		writeCLIOperationLog(s, account.ID, region, "failure", detailMap)
		s.cliMu.Lock()
		stream.failure(fmt.Sprintf("指令逾時（%d 秒），已中止子進程", int(awsCLITimeout.Seconds())))
		s.cliMu.Unlock()
		return
	}
	status := "success"
	if runErr != nil || exitCode != 0 {
		status = "failure"
	}
	detailMap["exit_code"] = exitCode
	detailMap["truncated"] = truncated
	writeCLIOperationLog(s, account.ID, region, status, detailMap)

	s.cliMu.Lock()
	defer s.cliMu.Unlock()
	stream.result(map[string]any{
		"exit_code": exitCode, "duration_ms": time.Since(started).Milliseconds(), "truncated": truncated,
	})
}

// writeCLIOperationLog 記錄每筆 CLI 指令（不含憑證）供稽核。
func writeCLIOperationLog(s *Server, accountID int64, region, status string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "aws_cli", AWSAccountID: &accountID, Region: &region, Status: status, Detail: &text,
	})
}

// scanReaderLines 逐行讀取並回呼 emit；CLI 子進程與安裝器輸出共用。
func scanReaderLines(reader io.Reader, emit func(string)) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		emit(scanner.Text())
	}
}

// runAWSCLIProcess 執行 aws 子進程，逐行回呼 emit；回傳結束碼。
func runAWSCLIProcess(ctx context.Context, env []string, dir string, args []string, emit func(string)) (int, error) {
	cmd := exec.CommandContext(ctx, "aws", args...)
	cmd.Env = env
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return -1, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return -1, err
	}
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	var wg sync.WaitGroup
	pump := func(reader io.Reader) {
		defer wg.Done()
		scanReaderLines(reader, emit)
	}
	wg.Add(2)
	go pump(stdout)
	go pump(stderr)
	wg.Wait()
	runErr := cmd.Wait()
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	return exitCode, runErr
}

// awscliEnv 組白名單環境：只繼承執行必需的變數，注入解密後的憑證與區域，
// 並把 aws 的設定檔指到暫存目錄，隔離伺服器自身的 ~/.aws。
func awscliEnv(creds AWSCredentials, region, workDir string) []string {
	inherit := map[string]bool{"PATH": true, "TEMP": true, "TMP": true, "SYSTEMROOT": true, "HOME": true}
	env := []string{}
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if inherit[strings.ToUpper(name)] {
			env = append(env, item)
		}
	}
	env = append(env,
		"AWS_ACCESS_KEY_ID="+creds.AccessKeyID,
		"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey,
		"AWS_DEFAULT_REGION="+region,
		"AWS_REGION="+region,
		// 關閉分頁器與互動提示，避免子進程吊死。
		"AWS_PAGER=",
		"AWS_CLI_AUTO_PROMPT=off",
		// 設定檔指向暫存目錄內不存在的路徑：aws 視為空設定，
		// 也不會誤用或改寫伺服器上的 ~/.aws。
		"AWS_CONFIG_FILE="+filepath.Join(workDir, "config"),
		"AWS_SHARED_CREDENTIALS_FILE="+filepath.Join(workDir, "credentials"),
	)
	if creds.SessionToken != "" {
		env = append(env, "AWS_SESSION_TOKEN="+creds.SessionToken)
	}
	if creds.ProxyURL != "" {
		env = append(env, "HTTPS_PROXY="+creds.ProxyURL, "HTTP_PROXY="+creds.ProxyURL)
	}
	return env
}

// tokenizeCLICommand 做引號感知的分詞（支援單/雙引號，不處理跳脫），
// 供不經 shell 的 exec 使用。
func tokenizeCLICommand(command string) []string {
	var args []string
	var current strings.Builder
	inSingle, inDouble := false, false
	flush := func() {
		if current.Len() > 0 {
			args = append(args, current.String())
			current.Reset()
		}
	}
	for _, r := range command {
		switch {
		case r == '\'' && !inDouble:
			inSingle = !inSingle
		case r == '"' && !inSingle:
			inDouble = !inDouble
		case (r == ' ' || r == '\t' || r == '\n') && !inSingle && !inDouble:
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return args
}
