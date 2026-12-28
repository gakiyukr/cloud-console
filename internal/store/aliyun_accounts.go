// 阿里雲帳號（AccessKey）資料存取。
package store

import (
	"database/sql"
	"errors"
	"strings"
)

type AliyunAccount struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	AccessKeyID      string `json:"accessKeyId"`
	SecretCiphertext string `json:"-"`
	SecretIV         string `json:"-"`
	SecretHint       string `json:"secretHint"`
	Region           string `json:"region"`
	// Site 為帳號站點（china／international），決定費用中心端點與 CDT 免費額度。
	Site      string `json:"site"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func ListAliyunAccounts(conn *sql.DB) ([]AliyunAccount, error) {
	rows, err := conn.Query(`SELECT id, name, access_key_id, secret_ciphertext, secret_iv, secret_hint,
		region, site, enabled, created_at, updated_at FROM aliyun_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AliyunAccount{}
	for rows.Next() {
		var item AliyunAccount
		var enabled int
		if err := rows.Scan(&item.ID, &item.Name, &item.AccessKeyID, &item.SecretCiphertext, &item.SecretIV,
			&item.SecretHint, &item.Region, &item.Site, &enabled, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Enabled = enabled != 0
		out = append(out, item)
	}
	return out, rows.Err()
}

func GetAliyunAccount(conn *sql.DB, id int64) (*AliyunAccount, error) {
	var item AliyunAccount
	var enabled int
	err := conn.QueryRow(`SELECT id, name, access_key_id, secret_ciphertext, secret_iv, secret_hint,
		region, site, enabled, created_at, updated_at FROM aliyun_accounts WHERE id = ?`, id).Scan(
		&item.ID, &item.Name, &item.AccessKeyID, &item.SecretCiphertext, &item.SecretIV,
		&item.SecretHint, &item.Region, &item.Site, &enabled, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.Enabled = enabled != 0
	return &item, nil
}

func CreateAliyunAccount(conn *sql.DB, name, accessKeyID, ciphertext, iv, hint, region, site string, enabled bool) (*AliyunAccount, error) {
	result, err := conn.Exec(`INSERT INTO aliyun_accounts
		(name, access_key_id, secret_ciphertext, secret_iv, secret_hint, region, site, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, name, accessKeyID, ciphertext, iv, hint, region, normalizeAliyunSite(site), boolInt(enabled))
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return GetAliyunAccount(conn, id)
}

func UpdateAliyunAccount(conn *sql.DB, id int64, name, accessKeyID, ciphertext, iv, hint, region, site string, enabled bool) error {
	_, err := conn.Exec(`UPDATE aliyun_accounts SET name = ?, access_key_id = ?, secret_ciphertext = ?,
		secret_iv = ?, secret_hint = ?, region = ?, site = ?, enabled = ?, updated_at = datetime('now') WHERE id = ?`,
		name, accessKeyID, ciphertext, iv, hint, region, normalizeAliyunSite(site), boolInt(enabled), id)
	return err
}

// normalizeAliyunSite 正規化站點；只有 international 是國際站，其餘（含空值）一律中國站。
func normalizeAliyunSite(site string) string {
	if strings.EqualFold(strings.TrimSpace(site), "international") {
		return "international"
	}
	return "china"
}

func DeleteAliyunAccount(conn *sql.DB, id int64) (bool, error) {
	result, err := conn.Exec(`DELETE FROM aliyun_accounts WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}
