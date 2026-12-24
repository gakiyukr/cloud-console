// SSH 公鑰庫。
package store

import (
	"database/sql"
	"errors"
)

type SSHPublicKey struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	PublicKey string `json:"publicKey"`
	CreatedAt string `json:"createdAt"`
}

func ListSSHPublicKeys(conn *sql.DB) ([]SSHPublicKey, error) {
	rows, err := conn.Query(`SELECT id, label, public_key, created_at FROM ssh_public_keys ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SSHPublicKey{}
	for rows.Next() {
		var key SSHPublicKey
		if err := rows.Scan(&key.ID, &key.Label, &key.PublicKey, &key.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

func GetSSHPublicKey(conn *sql.DB, id int64) (*SSHPublicKey, error) {
	var key SSHPublicKey
	err := conn.QueryRow(`SELECT id, label, public_key, created_at FROM ssh_public_keys WHERE id = ?`, id).
		Scan(&key.ID, &key.Label, &key.PublicKey, &key.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &key, err
}

func CreateSSHPublicKey(conn *sql.DB, label, publicKey string) (*SSHPublicKey, error) {
	result, err := conn.Exec(`INSERT INTO ssh_public_keys (label, public_key) VALUES (?, ?)`, label, publicKey)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return GetSSHPublicKey(conn, id)
}

func DeleteSSHPublicKey(conn *sql.DB, id int64) (bool, error) {
	result, err := conn.Exec(`DELETE FROM ssh_public_keys WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}
