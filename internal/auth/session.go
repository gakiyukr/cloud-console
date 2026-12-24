// Package auth 實作與舊 Cloud Console 相容的認證語意：
// 伺服器端 session（DB 只存 SHA-256）、CSRF 同步器 token、Origin 檢查。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	SessionCookie = "cloud_console_session"
	CSRFCookie    = "cloud_console_csrf"
	BindCookie    = "oidc_bind"

	BindCookiePath = "/api/auth/callback"

	SSOSessionTTL       = 24 * time.Hour
	EmergencySessionTTL = 2 * time.Hour

	lastSeenInterval = 10 * time.Minute
)

// Session 是 auth_sessions 的一列。
type Session struct {
	TokenHash  string
	CSRFToken  string
	AuthMethod string
	Subject    string
	Email      string
	Username   string
	IP         string
	CreatedAt  int64
	ExpiresAt  int64
	LastSeenAt int64
	RevokedAt  *int64
}

// CreateSession 建立 session，回傳明文 token 與 CSRF token。
func CreateSession(conn *sql.DB, authMethod, subject, email, username, ip string, ttl time.Duration, now time.Time) (string, string, error) {
	token := randomToken(32)
	csrf := randomToken(32)
	hash := sha256Hex(token)
	expires := now.Add(ttl).UnixMilli()
	_, err := conn.Exec(
		`INSERT INTO auth_sessions
		(token_hash, csrf_token, auth_method, subject, email, username, ip, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hash, csrf, authMethod, subject, email, username, ip, now.UnixMilli(), expires, now.UnixMilli(),
	)
	if err != nil {
		return "", "", err
	}
	return token, csrf, nil
}

// LookupSession 以明文 token 查詢有效 session；過期或撤銷回 nil。
func LookupSession(conn *sql.DB, token string, now time.Time) (*Session, error) {
	if token == "" {
		return nil, nil
	}
	hash := sha256Hex(token)
	var s Session
	err := conn.QueryRow(
		`SELECT token_hash, csrf_token, auth_method, subject, email, username, ip,
		created_at, expires_at, last_seen_at, revoked_at
		FROM auth_sessions WHERE token_hash = ?`, hash,
	).Scan(&s.TokenHash, &s.CSRFToken, &s.AuthMethod, &s.Subject, &s.Email, &s.Username, &s.IP,
		&s.CreatedAt, &s.ExpiresAt, &s.LastSeenAt, &s.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if s.RevokedAt != nil || s.ExpiresAt <= now.UnixMilli() {
		return nil, nil
	}
	if now.UnixMilli()-s.LastSeenAt > lastSeenInterval.Milliseconds() {
		_, _ = conn.Exec(`UPDATE auth_sessions SET last_seen_at = ? WHERE token_hash = ? AND revoked_at IS NULL`,
			now.UnixMilli(), hash)
		s.LastSeenAt = now.UnixMilli()
	}
	return &s, nil
}

// RevokeSession 撤銷單一 session。
func RevokeSession(conn *sql.DB, token string, now time.Time) error {
	if token == "" {
		return nil
	}
	_, err := conn.Exec(`UPDATE auth_sessions SET revoked_at = ? WHERE token_hash = ? AND revoked_at IS NULL`,
		now.UnixMilli(), sha256Hex(token))
	return err
}

// RevokeAllEmergency 撤銷所有仍有效的應急 session。
func RevokeAllEmergency(conn *sql.DB, now time.Time) (int64, error) {
	result, err := conn.Exec(`UPDATE auth_sessions SET revoked_at = ? WHERE auth_method = 'emergency' AND revoked_at IS NULL`,
		now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// VerifyCSRF 檢查 Origin 與 X-CSRF-Token；missingOriginOK 為 true 時允許缺少 Origin。
func VerifyCSRF(r *http.Request, s *Session, missingOriginOK bool) error {
	switch originState(r) {
	case "mismatch":
		return fmt.Errorf("Origin 不符")
	case "missing":
		if !missingOriginOK {
			return fmt.Errorf("缺少 Origin")
		}
	}
	provided := r.Header.Get("X-CSRF-Token")
	if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(s.CSRFToken)) != 1 {
		return fmt.Errorf("CSRF 校驗失敗")
	}
	return nil
}

func originState(r *http.Request) string {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return "missing"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
		scheme = strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	return matchOrigin(origin, scheme, r.Host)
}

// OriginMatch 回傳請求 Origin 是否與目前主機同源；缺少 Origin 視為 false。
func OriginMatch(r *http.Request) bool {
	return originState(r) == "match"
}

func matchOrigin(origin, scheme, host string) string {
	trimmed := strings.TrimRight(origin, "/")
	if trimmed == scheme+"://"+host {
		return "match"
	}
	return "mismatch"
}

// ClientIP 取得用戶端 IP；只保留合法字元，避免寫入任意內容。
func ClientIP(r *http.Request) string {
	candidate := strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))
	if candidate == "" {
		candidate = strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0])
	}
	if candidate == "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err == nil {
			candidate = host
		} else {
			candidate = r.RemoteAddr
		}
	}
	var b strings.Builder
	for _, ch := range candidate {
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') || ch == ':' || ch == '.' {
			b.WriteRune(ch)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	if out == "" {
		return "unknown"
	}
	return out
}

// SessionToken 從請求 cookie 取出 session token。
func SessionToken(r *http.Request) string {
	cookie, err := r.Cookie(SessionCookie)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// SetSessionCookies 寫入 session 與 CSRF cookie。
func SetSessionCookies(w http.ResponseWriter, token, csrf string, maxAge time.Duration, secure bool) {
	maxSeconds := int(maxAge.Seconds())
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: maxSeconds,
	})
	http.SetCookie(w, &http.Cookie{
		Name: CSRFCookie, Value: csrf, Path: "/",
		Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: maxSeconds,
	})
}

// ClearSessionCookies 清除 session 與 CSRF cookie。
func ClearSessionCookies(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: CSRFCookie, Value: "", Path: "/", Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// Audit 寫入認證審計（只記非機密摘要）。
func Audit(conn *sql.DB, now time.Time, level, event, ip, authMethod, email, detail string) {
	if detail == "" {
		detail = "{}"
	}
	_, _ = conn.Exec(`INSERT INTO auth_audit_log (created_at, level, event, ip, auth_method, email, detail_json)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, now.UnixMilli(), level, event, ip, authMethod, email, detail)
}
