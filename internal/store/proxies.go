// 出口代理池（proxies）資料存取。
package store

import (
	"database/sql"
	"errors"
)

type Proxy struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Protocol           string `json:"protocol"`
	Host               string `json:"host"`
	Port               int    `json:"port"`
	Username           string `json:"username"`
	PasswordCiphertext string `json:"-"`
	PasswordIV         string `json:"-"`
	PasswordHint       string `json:"-"`
	CreatedAt          string `json:"createdAt"`
	UpdatedAt          string `json:"updatedAt"`
}

type ProxyInput struct {
	Name               string
	Protocol           string
	Host               string
	Port               int
	Username           string
	PasswordCiphertext string
	PasswordIV         string
	PasswordHint       string
}

func ListProxies(conn *sql.DB) ([]Proxy, error) {
	rows, err := conn.Query(`SELECT id, name, protocol, host, port, COALESCE(username, ''),
		COALESCE(password_ciphertext, ''), COALESCE(password_iv, ''), COALESCE(password_hint, ''),
		created_at, updated_at FROM proxies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Proxy{}
	for rows.Next() {
		var proxy Proxy
		if err := rows.Scan(&proxy.ID, &proxy.Name, &proxy.Protocol, &proxy.Host, &proxy.Port,
			&proxy.Username, &proxy.PasswordCiphertext, &proxy.PasswordIV, &proxy.PasswordHint,
			&proxy.CreatedAt, &proxy.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, proxy)
	}
	return out, rows.Err()
}

func GetProxy(conn *sql.DB, id int64) (*Proxy, error) {
	var proxy Proxy
	err := conn.QueryRow(`SELECT id, name, protocol, host, port, COALESCE(username, ''),
		COALESCE(password_ciphertext, ''), COALESCE(password_iv, ''), COALESCE(password_hint, ''),
		created_at, updated_at FROM proxies WHERE id = ?`, id).Scan(
		&proxy.ID, &proxy.Name, &proxy.Protocol, &proxy.Host, &proxy.Port,
		&proxy.Username, &proxy.PasswordCiphertext, &proxy.PasswordIV, &proxy.PasswordHint,
		&proxy.CreatedAt, &proxy.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &proxy, err
}

func CreateProxy(conn *sql.DB, in ProxyInput) (*Proxy, error) {
	result, err := conn.Exec(`INSERT INTO proxies
		(name, protocol, host, port, username, password_ciphertext, password_iv, password_hint)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.Protocol, in.Host, in.Port, nullableString(in.Username),
		nullableString(in.PasswordCiphertext), nullableString(in.PasswordIV), nullableString(in.PasswordHint))
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return GetProxy(conn, id)
}

func UpdateProxy(conn *sql.DB, id int64, in ProxyInput) (*Proxy, error) {
	result, err := conn.Exec(`UPDATE proxies SET name = ?, protocol = ?, host = ?, port = ?,
		username = ?, password_ciphertext = ?, password_iv = ?, password_hint = ?,
		updated_at = datetime('now') WHERE id = ?`,
		in.Name, in.Protocol, in.Host, in.Port, nullableString(in.Username),
		nullableString(in.PasswordCiphertext), nullableString(in.PasswordIV), nullableString(in.PasswordHint), id)
	if err != nil {
		return nil, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return nil, nil
	}
	return GetProxy(conn, id)
}

func DeleteProxy(conn *sql.DB, id int64) (bool, error) {
	result, err := conn.Exec(`DELETE FROM proxies WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	if affected > 0 {
		_, _ = conn.Exec(`UPDATE aws_accounts SET proxy_id = NULL WHERE proxy_id = ?`, id)
		_, _ = conn.Exec(`UPDATE oci_accounts SET proxy_id = NULL WHERE proxy_id = ?`, id)
	}
	return affected > 0, nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
