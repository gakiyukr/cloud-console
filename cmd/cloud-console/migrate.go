// 匯入舊 Cloudflare Worker 的 /api/export JSON：
// 以目前部署的 CREDENTIAL_ENCRYPTION_KEY 重新加密 AWS/OCI 憑證與 OIDC secret。
// 只更新憑證欄位；帳號、機器、日誌等資料由 D1 SQL 匯出先行匯入。
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
)

type exportFile struct {
	Format          string `json:"format"`
	CredentialsMode string `json:"credentials_mode"`
	Tables          struct {
		AWSAccounts []struct {
			ID                   int64  `json:"id"`
			Name                 string `json:"name"`
			AccessKeyHint        string `json:"access_key_hint"`
			CredentialCiphertext string `json:"credential_ciphertext"`
			CredentialIV         string `json:"credential_iv"`
			EncryptionKeyVersion int    `json:"encryption_key_version"`
			Credentials          *struct {
				AccessKeyID     string `json:"accessKeyId"`
				SecretAccessKey string `json:"secretAccessKey"`
				SessionToken    string `json:"sessionToken"`
			} `json:"credentials"`
		} `json:"aws_accounts"`
		OCIAccounts []struct {
			ID                   int64  `json:"id"`
			Name                 string `json:"name"`
			Fingerprint          string `json:"fingerprint"`
			KeyHint              string `json:"key_hint"`
			KeyCiphertext        string `json:"key_ciphertext"`
			KeyIV                string `json:"key_iv"`
			EncryptionKeyVersion int    `json:"encryption_key_version"`
			PrivateKeyPEM        string `json:"private_key_pem"`
		} `json:"oci_accounts"`
		SSOConfig []struct {
			ID                     int64  `json:"id"`
			ClientSecret           string `json:"client_secret"`
			ClientSecretCiphertext string `json:"client_secret_ciphertext"`
			ClientSecretIV         string `json:"client_secret_iv"`
		} `json:"sso_config"`
	} `json:"tables"`
}

type importStats struct {
	AWS, OCI, SSO, Tables int
}

func importExportJSON(conn *sql.DB, key []byte, path string) (importStats, error) {
	var stats importStats
	raw, err := os.ReadFile(path)
	if err != nil {
		return stats, err
	}
	var doc exportFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return stats, fmt.Errorf("JSON 解析失敗: %w", err)
	}
	if doc.Format != "cloud-console-export-v1" {
		return stats, fmt.Errorf("不支援的匯出格式: %q", doc.Format)
	}
	var generic struct {
		Tables map[string][]map[string]any `json:"tables"`
	}
	_ = json.Unmarshal(raw, &generic)
	tx, err := conn.Begin()
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()

	for _, account := range doc.Tables.AWSAccounts {
		ciphertext, iv, hint := account.CredentialCiphertext, account.CredentialIV, account.AccessKeyHint
		if account.Credentials != nil && account.Credentials.AccessKeyID != "" {
			plain, err := json.Marshal(map[string]string{
				"accessKeyId":     account.Credentials.AccessKeyID,
				"secretAccessKey": account.Credentials.SecretAccessKey,
				"sessionToken":    account.Credentials.SessionToken,
			})
			if err != nil {
				return stats, err
			}
			ciphertext, iv, err = appcrypto.Encrypt(key, plain, appcrypto.AWSAAD)
			if err != nil {
				return stats, fmt.Errorf("加密 AWS 帳號 %q 失敗: %w", account.Name, err)
			}
			hint = lastN(account.Credentials.AccessKeyID, 4)
		}
		if ciphertext == "" || iv == "" {
			return stats, fmt.Errorf("AWS 帳號 %q 缺少憑證", account.Name)
		}
		result, err := tx.Exec(`UPDATE aws_accounts
			SET credential_ciphertext = ?, credential_iv = ?, access_key_hint = ?,
			    encryption_key_version = 1, updated_at = datetime('now')
			WHERE id = ?`, ciphertext, iv, hint, account.ID)
		if err != nil {
			return stats, fmt.Errorf("更新 AWS 帳號 %q 失敗: %w", account.Name, err)
		}
		if rows, _ := result.RowsAffected(); rows == 0 {
			return stats, fmt.Errorf("AWS 帳號 %q（id=%d）不存在，請先匯入 D1 SQL", account.Name, account.ID)
		}
		stats.AWS++
	}

	for _, account := range doc.Tables.OCIAccounts {
		ciphertext, iv, hint := account.KeyCiphertext, account.KeyIV, account.KeyHint
		if account.PrivateKeyPEM != "" {
			plain, err := json.Marshal(map[string]string{"privateKeyPem": account.PrivateKeyPEM})
			if err != nil {
				return stats, err
			}
			ciphertext, iv, err = appcrypto.Encrypt(key, plain, appcrypto.OCIAAD)
			if err != nil {
				return stats, fmt.Errorf("加密 OCI 帳號 %q 失敗: %w", account.Name, err)
			}
			hint = lastN(account.Fingerprint, 5)
		}
		if ciphertext == "" || iv == "" {
			return stats, fmt.Errorf("OCI 帳號 %q 缺少私鑰", account.Name)
		}
		result, err := tx.Exec(`UPDATE oci_accounts
			SET key_ciphertext = ?, key_iv = ?, key_hint = ?,
			    encryption_key_version = 1, updated_at = datetime('now')
			WHERE id = ?`, ciphertext, iv, hint, account.ID)
		if err != nil {
			return stats, fmt.Errorf("更新 OCI 帳號 %q 失敗: %w", account.Name, err)
		}
		if rows, _ := result.RowsAffected(); rows == 0 {
			return stats, fmt.Errorf("OCI 帳號 %q（id=%d）不存在，請先匯入 D1 SQL", account.Name, account.ID)
		}
		stats.OCI++
	}

	for _, row := range doc.Tables.SSOConfig {
		ciphertext, iv := row.ClientSecretCiphertext, row.ClientSecretIV
		if row.ClientSecret != "" {
			var err error
			ciphertext, iv, err = appcrypto.Encrypt(key, []byte(row.ClientSecret), appcrypto.OIDCSecretAAD)
			if err != nil {
				return stats, fmt.Errorf("加密 OIDC client secret 失敗: %w", err)
			}
		}
		if ciphertext == "" || iv == "" {
			continue
		}
		if _, err := tx.Exec(`UPDATE sso_config
			SET client_secret_ciphertext = ?, client_secret_iv = ?, updated_at = datetime('now')
			WHERE id = 1`, ciphertext, iv); err != nil {
			return stats, fmt.Errorf("更新 OIDC client secret 失敗: %w", err)
		}
		stats.SSO++
	}

	if err := importGenericTables(tx, generic.Tables); err != nil {
		return stats, err
	}
	stats.Tables = countGenericRows(generic.Tables)
	return stats, tx.Commit()
}

var importTableOrder = []string{
	"machines", "account_regions", "oci_account_regions", "oci_instance_cache",
	"instance_aliases", "ssh_public_keys", "operation_log", "share_links",
	"share_link_machines", "share_link_oci_targets", "share_link_daily_usage",
	"ddns_domains", "ddns_bindings", "proxies", "captcha_providers", "app_settings", "aliyun_accounts",
	"auth_audit_log",
}

func countGenericRows(tables map[string][]map[string]any) int {
	total := 0
	for _, table := range importTableOrder {
		total += len(tables[table])
	}
	return total
}

func importGenericTables(tx *sql.Tx, tables map[string][]map[string]any) error {
	for _, table := range importTableOrder {
		rows := tables[table]
		if len(rows) == 0 {
			continue
		}
		columns, err := tableColumns(tx, table)
		if err != nil {
			return err
		}
		for _, row := range rows {
			names := []string{}
			placeholders := []string{}
			values := []any{}
			for _, column := range columns {
				value, ok := row[column]
				if !ok {
					continue
				}
				names = append(names, `"`+column+`"`)
				placeholders = append(placeholders, "?")
				values = append(values, normalizeJSONValue(value))
			}
			if len(names) == 0 {
				continue
			}
			statement := fmt.Sprintf(`INSERT OR REPLACE INTO "%s" (%s) VALUES (%s)`,
				table, strings.Join(names, ", "), strings.Join(placeholders, ", "))
			if _, err := tx.Exec(statement, values...); err != nil {
				return fmt.Errorf("匯入 %s 失敗: %w", table, err)
			}
		}
	}
	return nil
}

func tableColumns(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query(`PRAGMA table_info("` + table + `")`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := []string{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notnull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

func normalizeJSONValue(value any) any {
	switch typed := value.(type) {
	case float64:
		if typed == float64(int64(typed)) {
			return int64(typed)
		}
		return typed
	case bool:
		if typed {
			return 1
		}
		return 0
	default:
		return value
	}
}

func lastN(value string, n int) string {
	value = strings.TrimSpace(value)
	if len(value) <= n {
		return value
	}
	return value[len(value)-n:]
}
