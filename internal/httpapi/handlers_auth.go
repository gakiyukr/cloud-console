package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
)

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	session, err := auth.LookupSession(s.deps.DB, auth.SessionToken(r), s.now())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil, "configurationState": "error"})
		return
	}
	if session == nil {
		state := "unconfigured"
		if cfg, cfgErr := auth.LoadOIDCConfig(s.deps.DB, s.oidcEnv(), s.deps.Key); cfgErr == nil && cfg != nil {
			state = "configured"
		} else if cfgErr != nil {
			state = "error"
		}
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil, "configurationState": state})
		return
	}
	if session.AuthMethod != "emergency" && !s.ssoSessionAllowed(session) {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil, "configurationState": "configured"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user": map[string]any{
			"email":    session.Email,
			"username": session.Username,
		},
		"auth_method": session.AuthMethod,
		"csrf_token":  session.CSRFToken,
	})
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	cfg, err := auth.LoadOIDCConfig(s.deps.DB, s.oidcEnv(), s.deps.Key)
	if err != nil || cfg == nil {
		http.Redirect(w, r, "/auth-error?login_error=configuration", http.StatusFound)
		return
	}
	if err := auth.StartOIDC(r.Context(), s.deps.DB, cfg, s.deps.Config.BaseURL, w, r); err != nil {
		logf("OIDC start 失敗: %v", err)
		http.Redirect(w, r, "/auth-error?login_error=oidc_failed", http.StatusFound)
	}
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	cfg, err := auth.LoadOIDCConfig(s.deps.DB, s.oidcEnv(), s.deps.Key)
	if err != nil || cfg == nil {
		http.Redirect(w, r, "/auth-error?login_error=configuration", http.StatusFound)
		return
	}
	result, err := auth.HandleCallback(r.Context(), s.deps.DB, cfg, s.deps.Config.BaseURL, r)
	if err != nil {
		logf("OIDC callback 失敗: %v", err)
		http.Redirect(w, r, "/auth-error?login_error=oidc_failed", http.StatusFound)
		return
	}
	// 撤銷請求帶的舊 session，避免 session fixation。
	_ = auth.RevokeSession(s.deps.DB, auth.SessionToken(r), s.now())
	token, csrf, err := auth.CreateSession(s.deps.DB, "sso", result.Subject, result.Email, result.Username, auth.ClientIP(r), auth.SSOSessionTTL, s.now())
	if err != nil {
		http.Redirect(w, r, "/auth-error?login_error=oidc_failed", http.StatusFound)
		return
	}
	auth.SetSessionCookies(w, token, csrf, auth.SSOSessionTTL, s.deps.Config.CookieSecure)
	http.SetCookie(w, &http.Cookie{
		Name: auth.BindCookie, Value: "", Path: auth.BindCookiePath, HttpOnly: true,
		Secure: s.deps.Config.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	auth.Audit(s.deps.DB, s.now(), "info", "login_success", auth.ClientIP(r), "sso", result.Email, "{}")
	http.Redirect(w, r, result.NextPath, http.StatusFound)
}

func (s *Server) handleEmergency(w http.ResponseWriter, r *http.Request) {
	if !auth.OriginMatch(r) {
		writeError(w, http.StatusForbidden, "請求來源驗證失敗")
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type 必須為 application/json")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil || body.Token == "" {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	consumed, err := auth.ConsumeEmergencyToken(s.deps.DB, body.Token, auth.ClientIP(r), s.now())
	if err != nil {
		writeError(w, http.StatusUnauthorized, "應急登入連結無效、已使用或已過期")
		return
	}
	email := auth.OwnerEmail(s.deps.DB)
	token, csrf, err := auth.CreateSession(s.deps.DB, "emergency", "cli-emergency", email, "CLI 應急登入", auth.ClientIP(r), auth.EmergencySessionTTL, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "建立 session 失敗")
		return
	}
	auth.SetSessionCookies(w, token, csrf, auth.EmergencySessionTTL, s.deps.Config.CookieSecure)
	auth.Audit(s.deps.DB, s.now(), "warning", "emergency_login", auth.ClientIP(r), "emergency", email, `{"token_id":"`+consumed.ID+`"}`)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"auth_method": "emergency",
		"expires_in":  int(auth.EmergencySessionTTL.Seconds()),
		"csrf_token":  csrf,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	session := s.session(r)
	_ = auth.RevokeSession(s.deps.DB, auth.SessionToken(r), s.now())
	auth.ClearSessionCookies(w, s.deps.Config.CookieSecure)
	auth.Audit(s.deps.DB, s.now(), "info", "logout", auth.ClientIP(r), session.AuthMethod, session.Email, "{}")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// 確保 time 套件被使用（保留給未來 session 過期清理）。
var _ = time.Second
