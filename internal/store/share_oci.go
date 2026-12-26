// 分享連結的 OCI 執行個體目標。
package store

import "database/sql"

type ShareOCITarget struct {
	ID              int64  `json:"id"`
	AccountID       int64  `json:"accountId"`
	Region          string `json:"region"`
	InstanceID      string `json:"instanceId"`
	DisplayName     string `json:"displayName"`
	LastTriggeredAt *int64 `json:"lastTriggeredAt"`
}

func ListShareOCITargets(conn *sql.DB, linkID int64) ([]ShareOCITarget, error) {
	rows, err := conn.Query(`SELECT id, oci_account_id, region, instance_id, display_name, last_triggered_at
		FROM share_link_oci_targets WHERE share_link_id = ? ORDER BY id`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareOCITarget{}
	for rows.Next() {
		var target ShareOCITarget
		if err := rows.Scan(&target.ID, &target.AccountID, &target.Region, &target.InstanceID,
			&target.DisplayName, &target.LastTriggeredAt); err != nil {
			return nil, err
		}
		out = append(out, target)
	}
	return out, rows.Err()
}

func AddShareOCITarget(conn *sql.DB, linkID int64, target ShareOCITarget) error {
	_, err := conn.Exec(`INSERT OR IGNORE INTO share_link_oci_targets
		(share_link_id, oci_account_id, region, instance_id, display_name) VALUES (?, ?, ?, ?, ?)`,
		linkID, target.AccountID, target.Region, target.InstanceID, target.DisplayName)
	return err
}

func ReplaceShareOCITargets(conn *sql.DB, linkID int64, targets []ShareOCITarget) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM share_link_oci_targets WHERE share_link_id = ?`, linkID); err != nil {
		return err
	}
	for _, target := range targets {
		if _, err := tx.Exec(`INSERT INTO share_link_oci_targets
			(share_link_id, oci_account_id, region, instance_id, display_name) VALUES (?, ?, ?, ?, ?)`,
			linkID, target.AccountID, target.Region, target.InstanceID, target.DisplayName); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearShareOCITargetCooldown 退還 OCI 目標的冷卻（換 IP 失敗時呼叫）。
func ClearShareOCITargetCooldown(conn *sql.DB, targetID int64) error {
	_, err := conn.Exec(`UPDATE share_link_oci_targets SET last_triggered_at = NULL WHERE id = ?`, targetID)
	return err
}

// ClaimShareOCITargetCooldown 原子搶取 OCI 目標的冷卻鎖。
func ClaimShareOCITargetCooldown(conn *sql.DB, targetID int64, cooldownMS int64, nowMS int64) (bool, error) {
	result, err := conn.Exec(`UPDATE share_link_oci_targets SET last_triggered_at = ?
		WHERE id = ? AND (last_triggered_at IS NULL OR last_triggered_at <= ?)`,
		nowMS, targetID, nowMS-cooldownMS)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func GetShareOCITarget(conn *sql.DB, linkID, targetID int64) (*ShareOCITarget, error) {
	var target ShareOCITarget
	err := conn.QueryRow(`SELECT id, oci_account_id, region, instance_id, display_name, last_triggered_at
		FROM share_link_oci_targets WHERE share_link_id = ? AND id = ?`, linkID, targetID).Scan(
		&target.ID, &target.AccountID, &target.Region, &target.InstanceID, &target.DisplayName, &target.LastTriggeredAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &target, nil
}
