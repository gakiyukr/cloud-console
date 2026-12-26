// OOBE 初始 SSO 設定（以 SETUP_TOKEN 保護）。
package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
)

func (s *Server) setupAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.Config.SetupToken == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "伺服器尚未設定 SETUP_TOKEN。", "reason": "setup_token_missing",
		})
		return false
	}
	provided := strings.TrimSpace(r.Header.Get("X-Setup-Token"))
	if subtle.ConstantTimeCompare([]byte(provided), []byte(s.deps.Config.SetupToken)) != 1 {
		writeError(w, http.StatusForbidden, "Setup Token 無效。")
		return false
	}
	var count int
	if err := s.deps.DB.QueryRow(`SELECT COUNT(*) FROM sso_config`).Scan(&count); err == nil && count > 0 {
		writeError(w, http.StatusConflict, "SSO 已完成設定；如需修改，請登入後使用「帳號管理 → 帳戶安全」。")
		return false
	}
	return true
}

func (s *Server) handleSetupTest(w http.ResponseWriter, r *http.Request) {
	if !s.setupAuthorized(w, r) {
		return
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	input, err := normalizeOIDCSettings(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	probe, err := probeOIDC(r.Context(), input, input.ClientSecret, s.deps.Config.BaseURL+"/api/auth/callback")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "issuer": probe.Issuer})
}

func (s *Server) handleSetupStart(w http.ResponseWriter, r *http.Request) {
	if !s.setupAuthorized(w, r) {
		return
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	input, err := normalizeOIDCSettings(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if input.ClientSecret == "" {
		writeError(w, http.StatusBadRequest, "Client Secret 為必填")
		return
	}
	if _, err := probeOIDC(r.Context(), input, input.ClientSecret, s.deps.Config.BaseURL+"/api/auth/callback"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(input.ClientSecret), appcrypto.OIDCSecretAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Client Secret 加密失敗")
		return
	}
	_, err = s.deps.DB.Exec(`INSERT INTO sso_config
		(id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
		 client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub, owner_email,
		 scopes, username_claim, redirect_url)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, 1, '', ?, ?, ?, ?)`,
		input.Issuer, input.AuthorizationURL, input.TokenURL, input.JWKSURL, input.ClientID,
		ciphertext, iv, input.OwnerEmail, input.OwnerEmail, input.Scopes, input.UsernameClaim, input.RedirectURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "儲存 SSO 設定失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"redirectUrl": s.deps.Config.BaseURL + "/api/auth/oidc/start?next=/",
		"message":     "SSO 設定已儲存，請使用 SSO 登入以綁定 owner_sub。",
	})
}
