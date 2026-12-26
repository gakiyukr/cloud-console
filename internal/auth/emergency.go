package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// EmergencyToken 是 CLI 產生的單次應急登入 token。
type EmergencyToken struct {
	ID        string
	ExpiresAt int64
}

// CreateEmergencyToken 產生單次 token；DB 只存 SHA-256。
func CreateEmergencyToken(conn *sql.DB, ttl time.Duration, now time.Time) (string, EmergencyToken, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", EmergencyToken{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	idRaw := make([]byte, 16)
	if _, err := rand.Read(idRaw); err != nil {
		return "", EmergencyToken{}, err
	}
	id := base64.RawURLEncoding.EncodeToString(idRaw)
	expires := now.Add(ttl).UnixMilli()
	_, err := conn.Exec(`INSERT INTO emergency_login_tokens
		(id, token_hash, created_at, expires_at, created_by) VALUES (?, ?, ?, ?, 'cli')`,
		id, sha256Hex(token), now.UnixMilli(), expires)
	if err != nil {
		return "", EmergencyToken{}, err
	}
	return token, EmergencyToken{ID: id, ExpiresAt: expires}, nil
}

// ConsumeEmergencyToken 原子消費 token；已使用、撤銷或過期回錯誤。
func ConsumeEmergencyToken(conn *sql.DB, token, ip string, now time.Time) (*EmergencyToken, error) {
	if token == "" {
		return nil, fmt.Errorf("缺少 token")
	}
	var id string
	var expires int64
	err := conn.QueryRow(`UPDATE emergency_login_tokens
		SET used_at = ?, used_ip = ?
		WHERE token_hash = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?
		RETURNING id, expires_at`,
		now.UnixMilli(), ip, sha256Hex(token), now.UnixMilli()).Scan(&id, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("token 無效、已使用或已過期")
	}
	if err != nil {
		return nil, err
	}
	return &EmergencyToken{ID: id, ExpiresAt: expires}, nil
}

// RevokeAllEmergencyTokens 撤銷所有未使用的應急 token。
func RevokeAllEmergencyTokens(conn *sql.DB, now time.Time) (int64, error) {
	result, err := conn.Exec(`UPDATE emergency_login_tokens SET revoked_at = ?
		WHERE revoked_at IS NULL AND used_at IS NULL`, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// OwnerEmail 回傳 sso_config 的 owner_email（fallback allowed_email）。
func OwnerEmail(conn *sql.DB) string {
	var owner, allowed string
	if err := conn.QueryRow(`SELECT owner_email, allowed_email FROM sso_config WHERE id = 1`).Scan(&owner, &allowed); err != nil {
		return ""
	}
	if owner != "" {
		return owner
	}
	return allowed
}

// PurgeExpired 清理過期的 session／OIDC state／應急 token；
// 保留 7 天寬限期內的紀錄供排查（這些表原本只進不出，長期運行會無限增長）。
func PurgeExpired(conn *sql.DB, now time.Time) error {
	cutoff := now.Add(-7 * 24 * time.Hour).UnixMilli()
	for _, statement := range []string{
		`DELETE FROM auth_sessions WHERE expires_at < ?`,
		`DELETE FROM oidc_auth_states WHERE expires_at < ?`,
		`DELETE FROM emergency_login_tokens WHERE expires_at < ?`,
	} {
		if _, err := conn.Exec(statement, cutoff); err != nil {
			return err
		}
	}
	return nil
}
