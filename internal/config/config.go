// Package config 讀取 cloud-console 的執行期設定。
// 所有設定皆可由環境變數覆寫，方便 systemd／容器部署與本機開發。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// OIDC 是環境變數提供的 SSO 備援設定；資料庫 sso_config 有值時優先使用。
type OIDC struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	OwnerEmail   string
	RedirectURL  string
	Scopes       string
}

// Config 是單一 binary 的完整執行期設定。
type Config struct {
	Addr          string
	DBPath        string
	BaseURL       string
	CookieSecure  bool
	EncryptionKey string // Base64 編碼的 32 bytes AES 主金鑰
	SetupToken    string // OOBE /setup 的一次性設定權杖；空值代表停用
	MetricsAPIKey string // Prometheus /api/metrics 的 Bearer API Key；空值代表停用 Bearer
	OIDC          OIDC
}

// Load 從環境變數建立設定；缺必要值時回傳錯誤。
func Load() (Config, error) {
	cfg := Config{
		Addr:          env("ADDR", ":8787"),
		DBPath:        env("DB_PATH", filepath.Join("data", "cloud-console.db")),
		BaseURL:       strings.TrimRight(env("BASE_URL", "http://127.0.0.1:8787"), "/"),
		CookieSecure:  envBool("COOKIE_SECURE", true),
		EncryptionKey: os.Getenv("CREDENTIAL_ENCRYPTION_KEY"),
		SetupToken:    os.Getenv("SETUP_TOKEN"),
		MetricsAPIKey: os.Getenv("METRICS_API_KEY"),
		OIDC: OIDC{
			Issuer:       os.Getenv("OIDC_ISSUER"),
			ClientID:     os.Getenv("OIDC_CLIENT_ID"),
			ClientSecret: os.Getenv("OIDC_CLIENT_SECRET"),
			OwnerEmail:   strings.ToLower(strings.TrimSpace(os.Getenv("OIDC_OWNER_EMAIL"))),
			RedirectURL:  os.Getenv("OIDC_REDIRECT_URL"),
			Scopes:       env("OIDC_SCOPES", "openid profile email"),
		},
	}
	if cfg.BaseURL == "" {
		return Config{}, fmt.Errorf("BASE_URL 不可為空")
	}
	if cfg.DBPath == "" {
		return Config{}, fmt.Errorf("DB_PATH 不可為空")
	}
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o700); err != nil {
		return Config{}, fmt.Errorf("建立資料目錄失敗: %w", err)
	}
	return cfg, nil
}

// RedirectURI 回傳 OIDC callback 的完整網址。
func (c Config) RedirectURI() string {
	if c.OIDC.RedirectURL != "" {
		return c.OIDC.RedirectURL
	}
	return c.BaseURL + "/api/auth/callback"
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}
