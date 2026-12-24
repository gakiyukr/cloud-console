// 人機驗證渠道設定與一般 app_settings。
package store

import (
	"database/sql"
	"errors"
)

const ShareCaptchaEnabledKey = "share_captcha_enabled"

type CaptchaProvider struct {
	Provider         string `json:"provider"`
	Enabled          bool   `json:"enabled"`
	Endpoint         string `json:"endpoint"`
	SiteKey          string `json:"siteKey"`
	SecretCiphertext string `json:"-"`
	SecretIV         string `json:"-"`
	SecretHint       string `json:"-"`
}

func GetAppSetting(conn *sql.DB, key string) (string, error) {
	var value string
	err := conn.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func SetAppSetting(conn *sql.DB, key, value string) error {
	_, err := conn.Exec(`INSERT INTO app_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')`, key, value)
	return err
}

func ListCaptchaProviders(conn *sql.DB) (map[string]CaptchaProvider, error) {
	rows, err := conn.Query(`SELECT provider, enabled, endpoint, site_key,
		COALESCE(secret_ciphertext, ''), COALESCE(secret_iv, ''), COALESCE(secret_hint, '')
		FROM captcha_providers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]CaptchaProvider{}
	for rows.Next() {
		var item CaptchaProvider
		var enabled int
		if err := rows.Scan(&item.Provider, &enabled, &item.Endpoint, &item.SiteKey,
			&item.SecretCiphertext, &item.SecretIV, &item.SecretHint); err != nil {
			return nil, err
		}
		item.Enabled = enabled != 0
		out[item.Provider] = item
	}
	return out, rows.Err()
}

func GetCaptchaProvider(conn *sql.DB, provider string) (*CaptchaProvider, error) {
	var item CaptchaProvider
	var enabled int
	err := conn.QueryRow(`SELECT provider, enabled, endpoint, site_key,
		COALESCE(secret_ciphertext, ''), COALESCE(secret_iv, ''), COALESCE(secret_hint, '')
		FROM captcha_providers WHERE provider = ?`, provider).Scan(
		&item.Provider, &enabled, &item.Endpoint, &item.SiteKey,
		&item.SecretCiphertext, &item.SecretIV, &item.SecretHint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.Enabled = enabled != 0
	return &item, nil
}

func SaveCaptchaProvider(conn *sql.DB, item CaptchaProvider, ciphertext, iv, hint string) error {
	enabled := 0
	if item.Enabled {
		enabled = 1
	}
	_, err := conn.Exec(`INSERT INTO captcha_providers
		(provider, enabled, endpoint, site_key, secret_ciphertext, secret_iv, secret_hint)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider) DO UPDATE SET
			enabled = excluded.enabled, endpoint = excluded.endpoint, site_key = excluded.site_key,
			secret_ciphertext = excluded.secret_ciphertext, secret_iv = excluded.secret_iv,
			secret_hint = excluded.secret_hint, updated_at = datetime('now')`,
		item.Provider, enabled, item.Endpoint, item.SiteKey,
		nullableString(ciphertext), nullableString(iv), nullableString(hint))
	return err
}

func DeleteCaptchaProvider(conn *sql.DB, provider string) error {
	_, err := conn.Exec(`DELETE FROM captcha_providers WHERE provider = ?`, provider)
	return err
}
