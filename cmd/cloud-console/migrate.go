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
	AWS, OCI, SSO int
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

	return stats, tx.Commit()
}

func lastN(value string, n int) string {
	value = strings.TrimSpace(value)
	if len(value) <= n {
		return value
	}
	return value[len(value)-n:]
}
