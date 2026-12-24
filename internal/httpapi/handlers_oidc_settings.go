// OIDC SSO 設定與 owner_sub 重設。
package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
)

const (
	defaultOIDCScopes    = "openid profile email"
	defaultUsernameClaim = "preferred_username"
	maxOIDCSecretLength  = 4096
)

var usernameClaimPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

type oidcSettingsInput struct {
	Enabled          bool
	OwnerEmail       string
	Issuer           string
	ClientID         string
	ClientSecret     string
	Scopes           string
	UsernameClaim    string
	RedirectURL      string
	AuthorizationURL string
	TokenURL         string
	JWKSURL          string
}

type oidcProbeResult struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorizationEndpoint"`
	TokenEndpoint         string `json:"tokenEndpoint"`
	JWKSKeys              int    `json:"jwksKeys"`
	ClientAuthMethod      string `json:"clientAuthMethod"`
}

func (s *Server) handleOIDCSettingsGet(w http.ResponseWriter, r *http.Request) {
	response := map[string]any{
		"configured": false, "source": "none", "enabled": false, "ownerEmail": "",
		"ownerSubLocked": false, "ownerSubPreview": "", "issuer": "", "clientId": "",
		"clientSecretSet": false, "redirectUrl": "", "scopes": defaultOIDCScopes,
		"usernameClaim": defaultUsernameClaim,
	}
	if session := s.session(r); session != nil {
		response["authMethod"] = session.AuthMethod
		response["email"] = session.Email
	}
	var (
		issuer, clientID, ciphertext, iv, allowedEmail, ownerSub, ownerEmail     string
		scopes, redirectURL, usernameClaim, authEndpoint, tokenEndpoint, jwksURI string
		enabled                                                                  int
	)
	err := s.deps.DB.QueryRow(`SELECT issuer, client_id, client_secret_ciphertext, client_secret_iv,
		allowed_email, owner_sub, owner_email, scopes, redirect_url, username_claim,
		authorization_endpoint, token_endpoint, jwks_uri, enabled
		FROM sso_config WHERE id = 1`).Scan(
		&issuer, &clientID, &ciphertext, &iv, &allowedEmail, &ownerSub, &ownerEmail,
		&scopes, &redirectURL, &usernameClaim, &authEndpoint, &tokenEndpoint, &jwksURI, &enabled,
	)
	if err == nil {
		if ownerEmail == "" {
			ownerEmail = allowedEmail
		}
		preview := ""
		if len(ownerSub) > 8 {
			preview = ownerSub[:8]
		} else {
			preview = ownerSub
		}
		response["configured"] = true
		response["source"] = "database"
		response["enabled"] = enabled != 0
		response["ownerEmail"] = ownerEmail
		response["ownerSubLocked"] = ownerSub != ""
		response["ownerSubPreview"] = preview
		response["issuer"] = issuer
		response["clientId"] = clientID
		response["clientSecretSet"] = ciphertext != ""
		response["redirectUrl"] = redirectURL
		response["scopes"] = scopes
		response["usernameClaim"] = usernameClaim
		response["authorizationEndpoint"] = authEndpoint
		response["tokenEndpoint"] = tokenEndpoint
		response["jwksUri"] = jwksURI
		writeJSON(w, http.StatusOK, response)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "讀取 SSO 設定失敗")
		return
	}
	env := s.deps.Config.OIDC
	if env.Issuer != "" && env.ClientID != "" && env.OwnerEmail != "" {
		response["configured"] = true
		response["source"] = "environment"
		response["enabled"] = true
		response["ownerEmail"] = env.OwnerEmail
		response["issuer"] = env.Issuer
		response["clientId"] = env.ClientID
		response["clientSecretSet"] = env.ClientSecret != ""
		response["redirectUrl"] = env.RedirectURL
		response["scopes"] = env.Scopes
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleOIDCSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	input, err := normalizeOIDCSettings(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var (
		existingIssuer, existingEmail, existingSub, existingCipher, existingIV string
	)
	err = s.deps.DB.QueryRow(`SELECT issuer, owner_email, owner_sub, client_secret_ciphertext, client_secret_iv
		FROM sso_config WHERE id = 1`).Scan(&existingIssuer, &existingEmail, &existingSub, &existingCipher, &existingIV)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "讀取 SSO 設定失敗")
		return
	}
	secret := input.ClientSecret
	if secret == "" && existingCipher != "" && existingIV != "" {
		plain, decErr := appcrypto.Decrypt(s.deps.Key, existingCipher, existingIV, appcrypto.OIDCSecretAAD)
		if decErr == nil {
			secret = string(plain)
		}
	}
	if input.Enabled && secret == "" {
		writeError(w, http.StatusBadRequest, "啟用 SSO 時 Client Secret 為必填")
		return
	}
	redirectURI := input.RedirectURL
	if redirectURI == "" {
		redirectURI = s.deps.Config.BaseURL + "/api/auth/callback"
	}
	if input.Enabled {
		probe, probeErr := probeOIDC(r.Context(), input, secret, redirectURI)
		if probeErr != nil {
			writeError(w, http.StatusBadRequest, "設定未保存：連線測試失敗 — "+probeErr.Error())
			return
		}
		_ = probe
	}
	ciphertext, iv := existingCipher, existingIV
	if input.ClientSecret != "" {
		ciphertext, iv, err = appcrypto.Encrypt(s.deps.Key, []byte(input.ClientSecret), appcrypto.OIDCSecretAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Client Secret 加密失敗")
			return
		}
	}
	if ciphertext == "" || iv == "" {
		writeError(w, http.StatusBadRequest, "Client Secret 為必填")
		return
	}
	clearSub := existingSub != "" && (!strings.EqualFold(existingEmail, input.OwnerEmail) || existingIssuer != input.Issuer)
	_, err = s.deps.DB.Exec(`INSERT INTO sso_config
		(id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
		 client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub, owner_email,
		 scopes, username_claim, redirect_url)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			issuer = excluded.issuer,
			authorization_endpoint = excluded.authorization_endpoint,
			token_endpoint = excluded.token_endpoint,
			jwks_uri = excluded.jwks_uri,
			client_id = excluded.client_id,
			client_secret_ciphertext = excluded.client_secret_ciphertext,
			client_secret_iv = excluded.client_secret_iv,
			allowed_email = excluded.allowed_email,
			enabled = excluded.enabled,
			owner_sub = excluded.owner_sub,
			owner_email = excluded.owner_email,
			scopes = excluded.scopes,
			username_claim = excluded.username_claim,
			redirect_url = excluded.redirect_url,
			updated_at = datetime('now')`,
		input.Issuer, input.AuthorizationURL, input.TokenURL, input.JWKSURL, input.ClientID,
		ciphertext, iv, input.OwnerEmail, oidcBoolInt(input.Enabled), subValue(existingSub, clearSub),
		input.OwnerEmail, input.Scopes, input.UsernameClaim, input.RedirectURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SSO 設定儲存失敗")
		return
	}
	s.auditAuth(r, "auth_oidc_config_changed", map[string]any{
		"enabled": input.Enabled, "owner_email": input.OwnerEmail,
		"issuer": input.Issuer, "cleared_owner_sub": clearSub,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "enabled": input.Enabled, "clearedOwnerSub": clearSub,
		"subClearReason": ifString(clearSub, "owner_email_or_issuer_changed"),
	})
}

func (s *Server) handleOIDCSettingsTest(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	input, err := normalizeOIDCSettings(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	secret := input.ClientSecret
	if secret == "" {
		var ciphertext, iv string
		if scanErr := s.deps.DB.QueryRow(`SELECT client_secret_ciphertext, client_secret_iv FROM sso_config WHERE id = 1`).Scan(&ciphertext, &iv); scanErr == nil && ciphertext != "" && iv != "" {
			if plain, decErr := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.OIDCSecretAAD); decErr == nil {
				secret = string(plain)
			}
		}
	}
	if secret == "" {
		writeError(w, http.StatusBadRequest, "Client Secret 為必填（若已保存過可留空沿用）")
		return
	}
	redirectURI := input.RedirectURL
	if redirectURI == "" {
		redirectURI = s.deps.Config.BaseURL + "/api/auth/callback"
	}
	probe, err := probeOIDC(r.Context(), input, secret, redirectURI)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "issuer": probe.Issuer,
		"authorizationEndpoint": probe.AuthorizationEndpoint,
		"tokenEndpoint":         probe.TokenEndpoint,
		"jwksKeys":              probe.JWKSKeys,
		"clientAuthMethod":      probe.ClientAuthMethod,
	})
}

func (s *Server) handleOwnerSubReset(w http.ResponseWriter, r *http.Request) {
	result, err := s.deps.DB.Exec(`UPDATE sso_config SET owner_sub = '', updated_at = datetime('now') WHERE id = 1 AND owner_sub != ''`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "重設 owner_sub 失敗")
		return
	}
	affected, _ := result.RowsAffected()
	if affected > 0 {
		s.auditAuth(r, "auth_owner_sub_cleared", map[string]any{"reason": "manual_reset"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cleared": affected > 0})
}

func (s *Server) auditAuth(r *http.Request, event string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	session := s.session(r)
	authMethod, email := "", ""
	if session != nil {
		authMethod, email = session.AuthMethod, session.Email
	}
	_, _ = s.deps.DB.Exec(`INSERT INTO auth_audit_log (level, event, auth_method, email, ip, detail)
		VALUES ('warn', ?, ?, ?, ?, ?)`, event, authMethod, email, sessionIP(r), string(raw))
}

func normalizeOIDCSettings(body map[string]any) (oidcSettingsInput, error) {
	input := oidcSettingsInput{
		Enabled:          body["enabled"] != false,
		OwnerEmail:       strings.ToLower(strings.TrimSpace(stringValue(body["ownerEmail"]))),
		ClientID:         strings.TrimSpace(stringValue(body["clientId"])),
		ClientSecret:     stringValue(body["clientSecret"]),
		UsernameClaim:    strings.TrimSpace(stringValue(body["usernameClaim"])),
		RedirectURL:      strings.TrimSpace(stringValue(body["redirectUrl"])),
		AuthorizationURL: strings.TrimSpace(stringValue(body["authorizationUrl"])),
		TokenURL:         strings.TrimSpace(stringValue(body["tokenUrl"])),
		JWKSURL:          strings.TrimSpace(stringValue(body["jwksUrl"])),
	}
	if !emailPattern.MatchString(input.OwnerEmail) {
		return input, fmt.Errorf("owner_email 格式無效")
	}
	issuer, err := normalizeIssuer(stringValue(body["issuer"]))
	if err != nil {
		return input, err
	}
	input.Issuer = issuer
	if input.ClientID == "" {
		return input, fmt.Errorf("Client ID 為必填")
	}
	if len(input.ClientSecret) > maxOIDCSecretLength {
		return input, fmt.Errorf("Client Secret 長度超出上限")
	}
	if input.UsernameClaim == "" {
		input.UsernameClaim = defaultUsernameClaim
	}
	if !usernameClaimPattern.MatchString(input.UsernameClaim) {
		return input, fmt.Errorf("Username claim 格式無效")
	}
	if input.RedirectURL != "" {
		parsed, err := safeEndpointURL(input.RedirectURL)
		if err != nil {
			return input, fmt.Errorf("Redirect URL 必須使用 https://（本機回環位址除外）")
		}
		if parsed.Path != "/api/auth/callback" {
			return input, fmt.Errorf("Redirect URL 路徑必須是 /api/auth/callback")
		}
	}
	for name, value := range map[string]string{
		"authorizationUrl": input.AuthorizationURL, "tokenUrl": input.TokenURL, "jwksUrl": input.JWKSURL,
	} {
		if value == "" {
			continue
		}
		if _, err := safeEndpointURL(value); err != nil {
			return input, fmt.Errorf("%s 必須使用 https://（本機回環位址除外）", name)
		}
	}
	input.Scopes = normalizeScopes(stringValue(body["scopes"]))
	return input, nil
}

func normalizeIssuer(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("Issuer 為必填")
	}
	parsed, err := safeEndpointURL(value)
	if err != nil {
		return "", fmt.Errorf("Issuer 必須使用 https://（本機回環位址除外）")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/") + "/", nil
}

func safeEndpointURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("URL 無效")
	}
	host := strings.ToLower(parsed.Hostname())
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && loopback) {
		return nil, fmt.Errorf("URL 必須使用 https")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("URL 不可包含帳密")
	}
	return parsed, nil
}

func normalizeScopes(raw string) string {
	fields := strings.Fields(raw)
	cleaned := make([]string, 0, len(fields))
	for _, field := range fields {
		if field != "" {
			cleaned = append(cleaned, field)
		}
	}
	if len(cleaned) == 0 {
		return defaultOIDCScopes
	}
	return strings.Join(cleaned, " ")
}

func probeOIDC(ctx context.Context, input oidcSettingsInput, secret, redirectURI string) (*oidcProbeResult, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	authEndpoint, tokenEndpoint, jwksURI := input.AuthorizationURL, input.TokenURL, input.JWKSURL
	issuer := input.Issuer
	if authEndpoint == "" || tokenEndpoint == "" || jwksURI == "" {
		discoveryURL := strings.TrimRight(input.Issuer, "/") + "/.well-known/openid-configuration"
		payload, err := fetchJSON(ctx, client, discoveryURL)
		if err != nil {
			return nil, fmt.Errorf("無法取得 IdP metadata：%w", err)
		}
		discoveredIssuer := stringValue(payload["issuer"])
		if strings.TrimRight(discoveredIssuer, "/") != strings.TrimRight(input.Issuer, "/") {
			return nil, fmt.Errorf("discovery 文件的 issuer 與輸入的 Issuer URL 不符")
		}
		issuer = discoveredIssuer
		authEndpoint = stringValue(payload["authorization_endpoint"])
		tokenEndpoint = stringValue(payload["token_endpoint"])
		jwksURI = stringValue(payload["jwks_uri"])
	}
	if tokenEndpoint == "" || jwksURI == "" {
		return nil, fmt.Errorf("IdP metadata 缺少 token_endpoint 或 jwks_uri")
	}
	for _, endpoint := range []string{authEndpoint, tokenEndpoint, jwksURI} {
		if endpoint == "" {
			continue
		}
		if _, err := safeEndpointURL(endpoint); err != nil {
			return nil, fmt.Errorf("IdP metadata 端點格式無效：%s", endpoint)
		}
	}
	jwksPayload, err := fetchJSON(ctx, client, jwksURI)
	if err != nil {
		return nil, fmt.Errorf("無法取得 JWKS：%w", err)
	}
	keys, _ := jwksPayload["keys"].([]any)
	if len(keys) == 0 {
		return nil, fmt.Errorf("JWKS 端點未提供任何簽章金鑰")
	}
	method, err := probeClientAuthentication(ctx, client, tokenEndpoint, input.ClientID, secret, redirectURI)
	if err != nil {
		return nil, err
	}
	return &oidcProbeResult{
		Issuer: issuer, AuthorizationEndpoint: authEndpoint, TokenEndpoint: tokenEndpoint,
		JWKSKeys: len(keys), ClientAuthMethod: method,
	}, nil
}

func probeClientAuthentication(ctx context.Context, client *http.Client, tokenEndpoint, clientID, secret, redirectURI string) (string, error) {
	attempt := func(basic bool) (bool, error) {
		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {"cloud-console-connection-test"},
			"redirect_uri":  {redirectURI},
			"code_verifier": {base64.RawURLEncoding.EncodeToString([]byte("cloud-console-connection-test"))},
		}
		if !basic {
			form.Set("client_id", clientID)
			form.Set("client_secret", secret)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return false, err
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Accept", "application/json")
		if basic {
			request.SetBasicAuth(clientID, secret)
		}
		response, err := client.Do(request)
		if err != nil {
			return false, err
		}
		defer response.Body.Close()
		payload := map[string]any{}
		_ = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload)
		code := stringValue(payload["error"])
		if response.StatusCode == http.StatusUnauthorized || code == "invalid_client" || code == "unauthorized_client" {
			return false, nil
		}
		if response.StatusCode < 300 || response.StatusCode == http.StatusBadRequest ||
			code == "invalid_grant" || code == "invalid_request" || code == "unsupported_grant_type" || code == "invalid_scope" {
			return true, nil
		}
		return false, fmt.Errorf("Token 端點回應異常（HTTP %d）", response.StatusCode)
	}
	if ok, err := attempt(true); err == nil && ok {
		return "basic", nil
	}
	if ok, err := attempt(false); err != nil {
		return "", err
	} else if ok {
		return "post", nil
	}
	return "", fmt.Errorf("Client ID 或 Client Secret 驗證失敗")
}

func fetchJSON(ctx context.Context, client *http.Client, endpoint string) (map[string]any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	payload := map[string]any{}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("回應不是有效的 JSON")
	}
	return payload, nil
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

func subValue(existing string, clear bool) string {
	if clear {
		return ""
	}
	return existing
}

func ifString(condition bool, value string) any {
	if condition {
		return value
	}
	return nil
}

func oidcBoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func sessionIP(r *http.Request) string {
	if value := r.Context().Value(sessionKey{}); value != nil {
		if session, ok := value.(*auth.Session); ok && session.IP != "" {
			return session.IP
		}
	}
	return r.RemoteAddr
}
