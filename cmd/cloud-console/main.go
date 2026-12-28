// cloud-console：Go 單 binary 的多雲控制台。
// M1 提供 OIDC/session、AWS EC2/Lightsail、OCI 電源與操作日誌；
// 阿里雲守護將於 M2 以獨立 guard home 併入。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	guardaliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
	guardlogging "github.com/gakiyukr/cloud-console/internal/aliyunguard/logging"
	guardtgbot "github.com/gakiyukr/cloud-console/internal/aliyunguard/tgbot"
	"github.com/gakiyukr/cloud-console/internal/auth"
	appconfig "github.com/gakiyukr/cloud-console/internal/config"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/httpapi"
	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

// version / commit 由 release workflow 以 -ldflags -X 注入；本機建置保留開發值。
var (
	version = "0.1.3"
	commit  = "dev"
)

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cfg, err := appconfig.Load()
	if err != nil {
		log.Fatalf("設定載入失敗: %v", err)
	}
	switch os.Args[1] {
	case "serve":
		serve(cfg)
	case "admin":
		admin(cfg, os.Args[2:])
	case "version":
		fmt.Printf("cloud-console %s (%s)\n", version, commit)
	default:
		usage()
		os.Exit(2)
	}
}

func serve(cfg appconfig.Config) {
	key, err := appcrypto.DecodeKey(cfg.EncryptionKey)
	if err != nil {
		log.Fatalf("憑證主金鑰無效: %v", err)
	}
	conn, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("開啟資料庫失敗: %v", err)
	}
	defer conn.Close()

	// 阿里雲守護使用獨立 guard home，避免與 console 的 SQLite/日誌混用。
	guardHome := os.Getenv("ALIYUN_GUARD_HOME")
	if guardHome == "" {
		guardHome = filepath.Join(filepath.Dir(cfg.DBPath), "guardhome")
	}
	if err := os.MkdirAll(filepath.Join(guardHome, "logs"), 0o700); err != nil {
		log.Fatalf("建立 guard home 失敗: %v", err)
	}
	guardPaths := guardconfig.Paths{
		Config: filepath.Join(guardHome, "config.json"),
		State:  filepath.Join(guardHome, "state.json"),
	}
	guardRotate := guardlogging.New(filepath.Join(guardHome, "logs", "guard.log"), 14)
	guardcore.Logger = guardlogging.NewLeveled(os.Stdout, guardRotate)
	guardcore.WireAccountAPIs()
	guardaliyun.LogWarning = guardcore.Logger.Warningf

	migrateAliyunAccounts(conn, key, guardPaths)

	// 守護的開關機事件寫入 console 操作日誌，讓三雲紀錄集中呈現。
	guardcore.AuditHook = func(event guardcore.AuditEvent) {
		optional := func(value string) *string {
			if strings.TrimSpace(value) == "" {
				return nil
			}
			return &value
		}
		var accountID *int64
		if event.AccountID > 0 {
			id := event.AccountID
			accountID = &id
		}
		_ = store.InsertOperationLog(conn, store.OperationLog{
			Action:          event.Action,
			Region:          optional(event.Region),
			InstanceID:      optional(event.InstanceID),
			DisplayName:     optional(event.DisplayName),
			Status:          event.Status,
			Detail:          optional(event.Detail),
			AliyunAccountID: accountID,
		})
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if guardEnabled() {
		go func() {
			if err := guardcore.RunDaemonContext(ctx, guardPaths); err != nil {
				log.Printf("阿里雲守護結束: %v", err)
			}
		}()
		go func() {
			if err := guardtgbot.RunContext(ctx, guardPaths); err != nil {
				log.Printf("Telegram Bot 控制結束: %v", err)
			}
		}()
		log.Printf("阿里雲守護已啟動（guard home: %s）", guardHome)
	}

	// 過期 session／OIDC state／應急 token 的例行清理（每小時；保留 7 天寬限期）。
	go func() {
		cleanup := func() {
			if err := auth.PurgeExpired(conn, time.Now()); err != nil {
				log.Printf("清理過期憑證失敗: %v", err)
			}
		}
		cleanup()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanup()
			}
		}
	}()

	handler := httpapi.New(httpapi.Deps{
		DB:         conn,
		Config:     cfg,
		Key:        key,
		Now:        time.Now,
		GuardPaths: guardPaths,
		Version:    version,
		Commit:     commit,
		StartedAt:  time.Now(),
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (httpapi.AWSClient, error) {
			creds, err := awsCredentialFor(conn, key, account)
			if err != nil {
				return nil, err
			}
			return aws.New(ctx, aws.Credentials{
				AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey,
				SessionToken: creds.SessionToken, ProxyURL: creds.ProxyURL,
			})
		},
		AWSCredentialFactory: func(account store.AWSAccount) (httpapi.AWSCredentials, error) {
			return awsCredentialFor(conn, key, account)
		},
		AliyunFactory: func(account store.AliyunAccount) (httpapi.AliyunClient, error) {
			plain, err := appcrypto.Decrypt(key, account.SecretCiphertext, account.SecretIV, appcrypto.AliyunAAD)
			if err != nil {
				return nil, err
			}
			return guardaliyun.NewAccount(account.AccessKeyID, string(plain), account.Site), nil
		},
		OCIFactory: func(account store.OCIAccount) (httpapi.OCIClient, error) {
			plain, err := appcrypto.Decrypt(key, account.KeyCiphertext, account.KeyIV, appcrypto.OCIAAD)
			if err != nil {
				return nil, err
			}
			var creds struct {
				PrivateKeyPEM string `json:"privateKeyPem"`
			}
			if err := json.Unmarshal(plain, &creds); err != nil {
				return nil, err
			}
			proxyURL, err := proxyURLFor(conn, key, account.ProxyID)
			if err != nil {
				return nil, err
			}
			return oci.New(oci.Credentials{
				TenancyOCID: account.TenancyOCID, UserOCID: account.UserOCID,
				Fingerprint: account.Fingerprint, Region: account.Region,
				PrivateKeyPEM: creds.PrivateKeyPEM, ProxyURL: proxyURL,
			})
		},
	})

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	log.Printf("cloud-console 已啟動: %s（DB: %s）", cfg.Addr, cfg.DBPath)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("HTTP 服務結束: %v", err)
	}
}

func admin(cfg appconfig.Config, args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: cloud-console admin <emergency-login|emergency-revoke|set-oidc|reset-sub>")
		os.Exit(2)
	}
	key, err := appcrypto.DecodeKey(cfg.EncryptionKey)
	if err != nil {
		log.Fatalf("憑證主金鑰無效: %v", err)
	}
	conn, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("開啟資料庫失敗: %v", err)
	}
	defer conn.Close()

	switch args[0] {
	case "emergency-login":
		fs := flag.NewFlagSet("emergency-login", flag.ExitOnError)
		ttl := fs.Duration("ttl", 10*time.Minute, "token 有效期（上限 60 分鐘）")
		baseURL := fs.String("base-url", cfg.BaseURL, "對外網址")
		_ = fs.Parse(args[1:])
		if *ttl <= 0 || *ttl > time.Hour {
			log.Fatalf("ttl 必須介於 1 秒與 60 分鐘")
		}
		token, meta, err := auth.CreateEmergencyToken(conn, *ttl, time.Now())
		if err != nil {
			log.Fatalf("建立應急 token 失敗: %v", err)
		}
		fmt.Printf("%s/emergency#%s\n", strings.TrimRight(*baseURL, "/"), token)
		fmt.Fprintf(os.Stderr, "token id=%s，到期=%s（只顯示一次）\n", meta.ID, time.UnixMilli(meta.ExpiresAt).Format(time.RFC3339))
	case "emergency-revoke":
		count, err := auth.RevokeAllEmergencyTokens(conn, time.Now())
		if err != nil {
			log.Fatalf("撤銷失敗: %v", err)
		}
		sessionCount, _ := auth.RevokeAllEmergency(conn, time.Now())
		fmt.Printf("已撤銷 %d 個未使用 token、%d 個應急 session\n", count, sessionCount)
	case "set-oidc":
		fs := flag.NewFlagSet("set-oidc", flag.ExitOnError)
		issuer := fs.String("issuer", "", "OIDC issuer（含結尾斜線需與 IdP 一致）")
		clientID := fs.String("client-id", "", "Client ID")
		clientSecret := fs.String("client-secret", "", "Client Secret")
		ownerEmail := fs.String("owner-email", "", "允許登入的 owner email")
		redirectURL := fs.String("redirect-url", "", "Callback URL（空值用 BASE_URL + /api/auth/callback）")
		scopes := fs.String("scopes", "openid profile email", "Scopes")
		_ = fs.Parse(args[1:])
		if *issuer == "" || *clientID == "" || *clientSecret == "" || *ownerEmail == "" {
			log.Fatalf("issuer、client-id、client-secret、owner-email 為必填")
		}
		ciphertext, iv, err := appcrypto.Encrypt(key, []byte(*clientSecret), appcrypto.OIDCSecretAAD)
		if err != nil {
			log.Fatalf("加密 client secret 失敗: %v", err)
		}
		_, err = conn.Exec(`INSERT INTO sso_config
			(id, issuer, client_id, client_secret_ciphertext, client_secret_iv, allowed_email,
			 enabled, owner_email, scopes, redirect_url)
			VALUES (1, ?, ?, ?, ?, ?, 1, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				issuer=excluded.issuer, client_id=excluded.client_id,
				client_secret_ciphertext=excluded.client_secret_ciphertext, client_secret_iv=excluded.client_secret_iv,
				owner_email=excluded.owner_email, allowed_email=excluded.allowed_email,
				scopes=excluded.scopes, redirect_url=excluded.redirect_url,
				enabled=1, updated_at=datetime('now')`,
			*issuer, *clientID, ciphertext, iv, strings.ToLower(strings.TrimSpace(*ownerEmail)),
			strings.ToLower(strings.TrimSpace(*ownerEmail)), *scopes, *redirectURL)
		if err != nil {
			log.Fatalf("寫入 SSO 設定失敗: %v", err)
		}
		fmt.Println("SSO 設定已寫入 sso_config（owner_sub 保留原值）")
	case "import-export-json":
		fs := flag.NewFlagSet("import-export-json", flag.ExitOnError)
		file := fs.String("file", "", "舊 Worker /api/export 下載的 JSON")
		_ = fs.Parse(args[1:])
		if *file == "" {
			log.Fatalf("--file 為必填")
		}
		stats, err := importExportJSON(conn, key, *file)
		if err != nil {
			log.Fatalf("匯入失敗: %v", err)
		}
		fmt.Printf("已重新加密並更新：AWS %d 筆、OCI %d 筆、OIDC secret %d 筆；匯入其他資料 %d 筆\n", stats.AWS, stats.OCI, stats.SSO, stats.Tables)
	case "check-credentials":
		awsAccounts, err := store.ListAWSAccounts(conn)
		if err != nil {
			log.Fatalf("讀取 AWS 帳號失敗: %v", err)
		}
		awsOK, awsFail := 0, 0
		for _, account := range awsAccounts {
			plain, err := appcrypto.Decrypt(key, account.CredentialCiphertext, account.CredentialIV, appcrypto.AWSAAD)
			var value struct {
				AccessKeyID     string `json:"accessKeyId"`
				SecretAccessKey string `json:"secretAccessKey"`
			}
			if err == nil && json.Unmarshal(plain, &value) == nil && value.AccessKeyID != "" && value.SecretAccessKey != "" {
				awsOK++
			} else {
				awsFail++
				fmt.Printf("AWS 帳號 %q（%s）無法解密\n", account.Name, account.AccessKeyHint)
			}
		}
		ociAccounts, err := store.ListOCIAccounts(conn)
		if err != nil {
			log.Fatalf("讀取 OCI 帳號失敗: %v", err)
		}
		ociOK, ociFail := 0, 0
		for _, account := range ociAccounts {
			plain, err := appcrypto.Decrypt(key, account.KeyCiphertext, account.KeyIV, appcrypto.OCIAAD)
			var value struct {
				PrivateKeyPEM string `json:"privateKeyPem"`
			}
			if err == nil && json.Unmarshal(plain, &value) == nil && value.PrivateKeyPEM != "" {
				ociOK++
			} else {
				ociFail++
				fmt.Printf("OCI 帳號 %q（%s）無法解密\n", account.Name, account.KeyHint)
			}
		}
		fmt.Printf("AWS 憑證：%d 可解密、%d 失敗；OCI 憑證：%d 可解密、%d 失敗\n", awsOK, awsFail, ociOK, ociFail)
		if awsFail > 0 || ociFail > 0 {
			os.Exit(1)
		}
	case "reset-sub":
		result, err := conn.Exec(`UPDATE sso_config SET owner_sub = '', updated_at = datetime('now') WHERE id = 1`)
		if err != nil {
			log.Fatalf("清除 owner_sub 失敗: %v", err)
		}
		rows, _ := result.RowsAffected()
		fmt.Printf("已清除 owner_sub（%d 列）\n", rows)
	default:
		fmt.Fprintf(os.Stderr, "未知的 admin 子命令: %s\n", args[0])
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`用法: cloud-console <命令>

serve                       啟動 HTTP 服務（OIDC + 多雲 API + SPA）
admin emergency-login       產生一次性應急登入連結
admin emergency-revoke      撤銷所有未使用應急 token 與 session
admin set-oidc              寫入 OIDC/SSO 設定
admin import-export-json    匯入 Worker 匯出的 JSON 並以目前金鑰重新加密
admin check-credentials     檢查既有憑證能否以目前金鑰解密
admin reset-sub             清除 owner_sub 鎖定
version                     顯示版本
`)
}

// awsCredentialFor 解密 AWS 帳號憑證並解析出口代理；SDK 與 CLI 子進程共用。
func awsCredentialFor(conn *sql.DB, key []byte, account store.AWSAccount) (httpapi.AWSCredentials, error) {
	plain, err := appcrypto.Decrypt(key, account.CredentialCiphertext, account.CredentialIV, appcrypto.AWSAAD)
	if err != nil {
		return httpapi.AWSCredentials{}, err
	}
	var creds struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken"`
	}
	if err := json.Unmarshal(plain, &creds); err != nil {
		return httpapi.AWSCredentials{}, err
	}
	proxyURL, err := proxyURLFor(conn, key, account.ProxyID)
	if err != nil {
		return httpapi.AWSCredentials{}, err
	}
	return httpapi.AWSCredentials{
		AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey,
		SessionToken: creds.SessionToken, ProxyURL: proxyURL,
	}, nil
}

// proxyURLFor 組出指定代理的連線字串（含解密後的代理密碼）。
func proxyURLFor(conn *sql.DB, key []byte, proxyID *int64) (string, error) {
	if proxyID == nil || *proxyID <= 0 {
		return "", nil
	}
	proxy, err := store.GetProxy(conn, *proxyID)
	if err != nil || proxy == nil {
		return "", err
	}
	password := ""
	if proxy.PasswordCiphertext != "" && proxy.PasswordIV != "" {
		plain, err := appcrypto.Decrypt(key, proxy.PasswordCiphertext, proxy.PasswordIV, appcrypto.ProxyPasswordAAD)
		if err != nil {
			return "", err
		}
		password = string(plain)
	}
	target := &url.URL{Scheme: proxy.Protocol, Host: fmt.Sprintf("%s:%d", proxy.Host, proxy.Port)}
	if proxy.Username != "" {
		target.User = url.UserPassword(proxy.Username, password)
	}
	return target.String(), nil
}

// guardEnabled 讀取 ALIYUN_GUARD_ENABLED，預設啟用。
func guardEnabled() bool {
	value := strings.TrimSpace(os.Getenv("ALIYUN_GUARD_ENABLED"))
	if value == "" {
		return true
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return true
	}
	return parsed
}
