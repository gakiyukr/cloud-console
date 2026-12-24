// DDNS 域名與前綴綁定資料存取。
package store

import (
	"database/sql"
	"errors"
)

type DDNSDomain struct {
	ID              int64  `json:"id"`
	ZoneName        string `json:"zoneName"`
	ZoneID          string `json:"zoneId"`
	TokenCiphertext string `json:"-"`
	TokenIV         string `json:"-"`
	TokenHint       string `json:"tokenHint"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type DDNSBinding struct {
	ID          int64  `json:"id"`
	DomainID    int64  `json:"domainId"`
	ZoneName    string `json:"zoneName"`
	Prefix      string `json:"prefix"`
	MachineID   int64  `json:"machineId"`
	MachineName string `json:"machineName"`
	InstanceID  string `json:"machineInstanceId"`
	RecordID    string `json:"recordId"`
	FQDN        string `json:"fqdn"`
}

func ListDDNSDomains(conn *sql.DB) ([]DDNSDomain, error) {
	rows, err := conn.Query(`SELECT id, zone_name, zone_id, token_ciphertext, token_iv, token_hint, created_at, updated_at
		FROM ddns_domains ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DDNSDomain{}
	for rows.Next() {
		var domain DDNSDomain
		if err := rows.Scan(&domain.ID, &domain.ZoneName, &domain.ZoneID, &domain.TokenCiphertext,
			&domain.TokenIV, &domain.TokenHint, &domain.CreatedAt, &domain.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, domain)
	}
	return out, rows.Err()
}

func GetDDNSDomain(conn *sql.DB, id int64) (*DDNSDomain, error) {
	var domain DDNSDomain
	err := conn.QueryRow(`SELECT id, zone_name, zone_id, token_ciphertext, token_iv, token_hint, created_at, updated_at
		FROM ddns_domains WHERE id = ?`, id).Scan(&domain.ID, &domain.ZoneName, &domain.ZoneID,
		&domain.TokenCiphertext, &domain.TokenIV, &domain.TokenHint, &domain.CreatedAt, &domain.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &domain, err
}

func CreateDDNSDomain(conn *sql.DB, zoneName, zoneID, ciphertext, iv, hint string) (*DDNSDomain, error) {
	result, err := conn.Exec(`INSERT INTO ddns_domains (zone_name, zone_id, token_ciphertext, token_iv, token_hint)
		VALUES (?, ?, ?, ?, ?)`, zoneName, zoneID, ciphertext, iv, hint)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return GetDDNSDomain(conn, id)
}

func UpdateDDNSDomainToken(conn *sql.DB, id int64, zoneID, ciphertext, iv, hint string) error {
	_, err := conn.Exec(`UPDATE ddns_domains SET zone_id = ?, token_ciphertext = ?, token_iv = ?, token_hint = ?,
		updated_at = datetime('now') WHERE id = ?`, zoneID, ciphertext, iv, hint, id)
	return err
}

func DeleteDDNSDomain(conn *sql.DB, id int64) (bool, error) {
	result, err := conn.Exec(`DELETE FROM ddns_domains WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func ListDDNSBindings(conn *sql.DB, machineID int64) ([]DDNSBinding, error) {
	query := `SELECT b.id, b.domain_id, d.zone_name, b.prefix, b.machine_id, m.name, m.instance_id,
		COALESCE(b.record_id, '')
		FROM ddns_bindings b
		JOIN ddns_domains d ON d.id = b.domain_id
		JOIN machines m ON m.id = b.machine_id`
	args := []any{}
	if machineID > 0 {
		query += ` WHERE b.machine_id = ?`
		args = append(args, machineID)
	}
	query += ` ORDER BY b.id`
	rows, err := conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DDNSBinding{}
	for rows.Next() {
		var binding DDNSBinding
		if err := rows.Scan(&binding.ID, &binding.DomainID, &binding.ZoneName, &binding.Prefix,
			&binding.MachineID, &binding.MachineName, &binding.InstanceID, &binding.RecordID); err != nil {
			return nil, err
		}
		binding.FQDN = binding.Prefix + "." + binding.ZoneName
		out = append(out, binding)
	}
	return out, rows.Err()
}

func CreateDDNSBinding(conn *sql.DB, domainID, machineID int64, prefix string) (*DDNSBinding, error) {
	result, err := conn.Exec(`INSERT INTO ddns_bindings (domain_id, prefix, machine_id) VALUES (?, ?, ?)`,
		domainID, prefix, machineID)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	bindings, err := ListDDNSBindings(conn, 0)
	if err != nil {
		return nil, err
	}
	for index := range bindings {
		if bindings[index].ID == id {
			return &bindings[index], nil
		}
	}
	return nil, nil
}

func DeleteDDNSBinding(conn *sql.DB, id int64) (bool, error) {
	result, err := conn.Exec(`DELETE FROM ddns_bindings WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func SetDDNSBindingRecord(conn *sql.DB, id int64, recordID string) error {
	_, err := conn.Exec(`UPDATE ddns_bindings SET record_id = ? WHERE id = ?`, nullableString(recordID), id)
	return err
}
