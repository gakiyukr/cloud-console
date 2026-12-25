// 匯出 SQLite 資料為 cloud-console-export-v1 JSON。
package httpapi

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
)

var exportTables = []string{
	"machines", "operation_log", "account_regions", "oci_account_regions",
	"oci_instance_cache", "instance_aliases", "ssh_public_keys", "share_links",
	"share_link_machines", "share_link_oci_targets", "share_link_daily_usage",
	"ddns_domains", "ddns_bindings", "proxies", "captcha_providers", "app_settings", "aliyun_accounts",
	"auth_audit_log",
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReencryptKey string `json:"reencrypt_key"`
	}
	_ = readJSON(r, &body)
	targetKey := s.deps.Key
	mode := "plaintext"
	if strings.TrimSpace(body.ReencryptKey) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ReencryptKey))
		if err != nil || len(decoded) != 32 {
			writeError(w, http.StatusBadRequest, "reencrypt_key 必須是 32 bytes 的 Base64 值")
			return
		}
		targetKey = decoded
		mode = "reencrypted"
	}
	out := map[string]any{
		"format":           "cloud-console-export-v1",
		"exported_at":      time.Now().UTC().Format(time.RFC3339),
		"source":           "go",
		"credentials_mode": mode,
		"tables":           map[string]any{},
	}
	tables := out["tables"].(map[string]any)

	awsAccounts, err := s.exportAWSAccounts(targetKey, mode == "plaintext")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "匯出 AWS 帳號失敗")
		return
	}
	tables["aws_accounts"] = awsAccounts
	ociAccounts, err := s.exportOCIAccounts(targetKey, mode == "plaintext")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "匯出 OCI 帳號失敗")
		return
	}
	tables["oci_accounts"] = ociAccounts
	ssoRows, err := s.exportSSOConfig(targetKey, mode == "plaintext")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "匯出 SSO 設定失敗")
		return
	}
	tables["sso_config"] = ssoRows
	for _, table := range exportTables {
		rows, err := dumpTable(s.deps.DB, table)
		if err != nil {
			continue
		}
		tables[table] = rows
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="cloud-console-export.json"`)
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) exportAWSAccounts(targetKey []byte, plain bool) ([]map[string]any, error) {
	rows, err := s.deps.DB.Query(`SELECT id, name, access_key_hint, credential_ciphertext, credential_iv,
		encryption_key_version, COALESCE(proxy_id, 0) FROM aws_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, version, proxyID int64
		var name, hint, ciphertext, iv string
		if err := rows.Scan(&id, &name, &hint, &ciphertext, &iv, &version, &proxyID); err != nil {
			return nil, err
		}
		row := map[string]any{
			"id": id, "name": name, "access_key_hint": hint,
			"credential_ciphertext": ciphertext, "credential_iv": iv,
			"encryption_key_version": version, "proxy_id": proxyID,
		}
		if plain {
			if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.AWSAAD); err == nil {
				var creds map[string]string
				if json.Unmarshal(plainBytes, &creds) == nil {
					row["credentials"] = creds
				}
			}
		} else if string(targetKey) != string(s.deps.Key) {
			if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.AWSAAD); err == nil {
				if newCipher, newIV, err := appcrypto.Encrypt(targetKey, plainBytes, appcrypto.AWSAAD); err == nil {
					row["credential_ciphertext"], row["credential_iv"] = newCipher, newIV
				}
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Server) exportOCIAccounts(targetKey []byte, plain bool) ([]map[string]any, error) {
	rows, err := s.deps.DB.Query(`SELECT id, name, fingerprint, key_hint, key_ciphertext, key_iv,
		encryption_key_version, COALESCE(proxy_id, 0) FROM oci_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, version, proxyID int64
		var name, fingerprint, hint, ciphertext, iv string
		if err := rows.Scan(&id, &name, &fingerprint, &hint, &ciphertext, &iv, &version, &proxyID); err != nil {
			return nil, err
		}
		row := map[string]any{
			"id": id, "name": name, "fingerprint": fingerprint, "key_hint": hint,
			"key_ciphertext": ciphertext, "key_iv": iv,
			"encryption_key_version": version, "proxy_id": proxyID,
		}
		if plain {
			if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.OCIAAD); err == nil {
				var creds map[string]string
				if json.Unmarshal(plainBytes, &creds) == nil {
					row["private_key_pem"] = creds["privateKeyPem"]
				}
			}
		} else if string(targetKey) != string(s.deps.Key) {
			if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.OCIAAD); err == nil {
				if newCipher, newIV, err := appcrypto.Encrypt(targetKey, plainBytes, appcrypto.OCIAAD); err == nil {
					row["key_ciphertext"], row["key_iv"] = newCipher, newIV
				}
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Server) exportSSOConfig(targetKey []byte, plain bool) ([]map[string]any, error) {
	var id int64
	var ciphertext, iv string
	err := s.deps.DB.QueryRow(`SELECT id, client_secret_ciphertext, client_secret_iv FROM sso_config WHERE id = 1`).
		Scan(&id, &ciphertext, &iv)
	if err == sql.ErrNoRows {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	row := map[string]any{
		"id": id, "client_secret_ciphertext": ciphertext, "client_secret_iv": iv,
	}
	if plain {
		if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.OIDCSecretAAD); err == nil {
			row["client_secret"] = string(plainBytes)
		}
	} else if string(targetKey) != string(s.deps.Key) {
		if plainBytes, err := appcrypto.Decrypt(s.deps.Key, ciphertext, iv, appcrypto.OIDCSecretAAD); err == nil {
			if newCipher, newIV, err := appcrypto.Encrypt(targetKey, plainBytes, appcrypto.OIDCSecretAAD); err == nil {
				row["client_secret_ciphertext"], row["client_secret_iv"] = newCipher, newIV
			}
		}
	}
	return []map[string]any{row}, nil
}

func dumpTable(conn *sql.DB, table string) ([]map[string]any, error) {
	rows, err := conn.Query(`SELECT * FROM "` + table + `"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for index, column := range columns {
			if raw, ok := values[index].([]byte); ok {
				row[column] = string(raw)
			} else {
				row[column] = values[index]
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
