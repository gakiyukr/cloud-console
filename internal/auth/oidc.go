package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
)

// OIDCEnv 是環境變數提供的 SSO 備援設定。
type OIDCEnv struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	OwnerEmail   string
	RedirectURL  string
	Scopes       string
}

// OIDCConfig 是本次登入流程實際使用的設定（DB 優先、環境變數 fallback）。
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	OwnerEmail   string
	OwnerSub     string
	RedirectURL  string
	Scopes       string
	FromDatabase bool
}

// LoadOIDCConfig 讀取 sso_config；不存在時退回環境變數。兩者皆缺回 nil。
func LoadOIDCConfig(conn *sql.DB, env OIDCEnv, key []byte) (*OIDCConfig, error) {
	var (
		issuer, clientID, ciphertext, iv, allowedEmail string
		enabled                                        int
		ownerSub, ownerEmail, scopes, redirectURL      string
	)
	err := conn.QueryRow(`SELECT issuer, client_id, client_secret_ciphertext, client_secret_iv,
		enabled, owner_sub, owner_email, allowed_email, scopes, redirect_url
		FROM sso_config WHERE id = 1`).Scan(
		&issuer, &clientID, &ciphertext, &iv, &enabled, &ownerSub, &ownerEmail, &allowedEmail, &scopes, &redirectURL,
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		if env.Issuer == "" || env.ClientID == "" || env.OwnerEmail == "" {
			return nil, nil
		}
		return &OIDCConfig{
			Issuer:       env.Issuer,
			ClientID:     env.ClientID,
			ClientSecret: env.ClientSecret,
			OwnerEmail:   strings.ToLower(strings.TrimSpace(env.OwnerEmail)),
			RedirectURL:  env.RedirectURL,
			Scopes:       defaultScopes(env.Scopes),
		}, nil
	}
	if enabled == 0 {
		return nil, nil
	}
	secret := env.ClientSecret
	if ciphertext != "" && iv != "" {
		plain, decErr := appcrypto.Decrypt(key, ciphertext, iv, appcrypto.OIDCSecretAAD)
		if decErr != nil {
			return nil, decErr
		}
		secret = string(plain)
	}
	if ownerEmail == "" {
		ownerEmail = allowedEmail
	}
	if ownerEmail == "" {
		ownerEmail = env.OwnerEmail
	}
	return &OIDCConfig{
		Issuer:       issuer,
		ClientID:     clientID,
		ClientSecret: secret,
		OwnerEmail:   strings.ToLower(strings.TrimSpace(ownerEmail)),
		OwnerSub:     ownerSub,
		RedirectURL:  redirectURL,
		Scopes:       defaultScopes(scopes),
		FromDatabase: true,
	}, nil
}

func defaultScopes(scopes string) string {
	if strings.TrimSpace(scopes) == "" {
		return "openid profile email"
	}
	return scopes
}

func (c *OIDCConfig) redirectURI(baseURL string) string {
	if c.RedirectURL != "" {
		return c.RedirectURL
	}
	return strings.TrimRight(baseURL, "/") + "/api/auth/callback"
}

// StartOIDC 產生 state/nonce/PKCE，寫入 DB 與 bind cookie 後轉址到 IdP。
func StartOIDC(ctx context.Context, conn *sql.DB, cfg *OIDCConfig, baseURL string, w http.ResponseWriter, r *http.Request) error {
	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return fmt.Errorf("OIDC discovery 失敗: %w", err)
	}
	oauthCfg := &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  cfg.redirectURI(baseURL),
		Scopes:       strings.Fields(cfg.Scopes),
	}
	state := randomToken(32)
	nonce := randomToken(32)
	verifier := oauth2.GenerateVerifier()
	next := sanitizeNext(r.URL.Query().Get("next"))
	now := time.Now()
	if _, err := conn.Exec(`INSERT INTO oidc_auth_states
		(state_hash, nonce, code_verifier, next_path, pending_id, created_at, expires_at)
		VALUES (?, ?, ?, ?, '', ?, ?)`,
		sha256Hex(state), nonce, verifier, next, now.UnixMilli(), now.Add(10*time.Minute).UnixMilli(),
	); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: BindCookie, Value: sha256Hex(state), Path: BindCookiePath, HttpOnly: true,
		Secure: secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	authURL := oauthCfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	http.Redirect(w, r, authURL, http.StatusFound)
	return nil
}

// CallbackResult 是 OIDC callback 成功後的結果。
type CallbackResult struct {
	Email      string
	Username   string
	Subject    string
	NextPath   string
	AuthMethod string
}

// HandleCallback 驗證 state 與 ID token，回傳使用者身分；呼叫端負責建立 session。
func HandleCallback(ctx context.Context, conn *sql.DB, cfg *OIDCConfig, baseURL string, r *http.Request) (*CallbackResult, error) {
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if state == "" || code == "" {
		return nil, fmt.Errorf("缺少 state 或 code")
	}
	bind, err := r.Cookie(BindCookie)
	if err != nil || subtle.ConstantTimeCompare([]byte(bind.Value), []byte(sha256Hex(state))) != 1 {
		return nil, fmt.Errorf("OIDC state 綁定失敗")
	}
	var nonce, verifier, next string
	var expiresAt int64
	err = conn.QueryRow(`DELETE FROM oidc_auth_states WHERE state_hash = ?
		RETURNING nonce, code_verifier, next_path, expires_at`, sha256Hex(state)).
		Scan(&nonce, &verifier, &next, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("OIDC state 已使用或不存在")
	}
	if err != nil {
		return nil, err
	}
	if expiresAt <= time.Now().UnixMilli() {
		return nil, fmt.Errorf("OIDC state 已過期")
	}
	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery 失敗: %w", err)
	}
	oauthCfg := &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  cfg.redirectURI(baseURL),
		Scopes:       strings.Fields(cfg.Scopes),
	}
	token, err := oauthCfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("授權碼交換失敗: %w", err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return nil, fmt.Errorf("IdP 未回傳 id_token")
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("id_token 驗證失敗: %w", err)
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		PreferredName string `json:"preferred_username"`
		Name          string `json:"name"`
		Nonce         string `json:"nonce"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("id_token claims 解析失敗: %w", err)
	}
	// go-oidc 的 Verifier 不檢查 nonce；比對 StartOIDC 產生的值以防 id_token 重放。
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return nil, fmt.Errorf("id_token nonce 不符")
	}
	if !claims.EmailVerified {
		return nil, fmt.Errorf("email 未驗證")
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email == "" || email != cfg.OwnerEmail {
		return nil, fmt.Errorf("非允許的帳號")
	}
	if cfg.OwnerSub != "" && cfg.OwnerSub != idToken.Subject {
		return nil, fmt.Errorf("owner_sub 不符")
	}
	if cfg.OwnerSub == "" && cfg.FromDatabase {
		if _, err := conn.Exec(`UPDATE sso_config SET owner_sub = ?
			WHERE id = 1 AND (owner_sub = '' OR owner_sub = ?)`, idToken.Subject, idToken.Subject); err != nil {
			return nil, err
		}
	}
	username := claims.PreferredName
	if username == "" {
		username = claims.Name
	}
	if username == "" {
		username = email
	}
	return &CallbackResult{
		Email:      email,
		Username:   username,
		Subject:    idToken.Subject,
		NextPath:   sanitizeNext(next),
		AuthMethod: "sso",
	}, nil
}

// sanitizeNext 只允許同源相對路徑，避免 open redirect。
func sanitizeNext(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "/"
	}
	if parsed, err := url.Parse(value); err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "/"
	}
	return value
}

func secureCookie(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); proto == "https" {
		return true
	}
	return false
}

// HashState 供測試與 bind cookie 使用。
func HashState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}
