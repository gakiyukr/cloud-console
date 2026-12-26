// Package store 封裝 SQLite CRUD；欄位名與舊 D1 查詢保持一致。
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type AWSAccount struct {
	ID                   int64   `json:"id"`
	Name                 string  `json:"name"`
	CredentialCiphertext string  `json:"-"`
	CredentialIV         string  `json:"-"`
	AccessKeyHint        string  `json:"accessKeyHint"`
	EncryptionKeyVersion int     `json:"encryptionKeyVersion"`
	Enabled              bool    `json:"enabled"`
	IsDefault            bool    `json:"isDefault"`
	ProxyID              *int64  `json:"proxyId"`
	LastVerifiedAt       *string `json:"lastVerifiedAt"`
	CreatedAt            string  `json:"createdAt"`
	UpdatedAt            string  `json:"updatedAt"`
}

type OCIAccount struct {
	ID                   int64   `json:"id"`
	Name                 string  `json:"name"`
	TenancyOCID          string  `json:"tenancyOcid"`
	UserOCID             string  `json:"userOcid"`
	Fingerprint          string  `json:"fingerprint"`
	Region               string  `json:"region"`
	CompartmentOCID      string  `json:"compartmentOcid"`
	KeyCiphertext        string  `json:"-"`
	KeyIV                string  `json:"-"`
	KeyHint              string  `json:"keyHint"`
	EncryptionKeyVersion int     `json:"encryptionKeyVersion"`
	Enabled              bool    `json:"enabled"`
	IsDefault            bool    `json:"isDefault"`
	ProxyID              *int64  `json:"proxyId"`
	PlanType             *string `json:"planType"`
	LastVerifiedAt       *string `json:"lastVerifiedAt"`
	CreatedAt            string  `json:"createdAt"`
	UpdatedAt            string  `json:"updatedAt"`
}

type Machine struct {
	ID            int64    `json:"id"`
	AWSAccountID  *int64   `json:"awsAccountId"`
	Region        string   `json:"region"`
	InstanceID    string   `json:"instanceId"`
	Name          string   `json:"name"`
	Platform      string   `json:"platform"`
	IsWavelength  bool     `json:"isWavelength"`
	DDNSHostnames []string `json:"ddnsHostnames,omitempty"`
	CreatedAt     string   `json:"createdAt"`
}

type OperationLog struct {
	ID              int64   `json:"id"`
	CreatedAt       string  `json:"createdAt"`
	Action          string  `json:"action"`
	Region          *string `json:"region"`
	InstanceID      *string `json:"instanceId"`
	Status          string  `json:"status"`
	Detail          *string `json:"detail"`
	AWSAccountID    *int64  `json:"awsAccountId"`
	OCIAccountID    *int64  `json:"ociAccountId"`
	AliyunAccountID *int64  `json:"aliyunAccountId"`
	DisplayName     *string `json:"displayName"`
}

type OCIInstance struct {
	ID                 string  `json:"id"`
	AccountID          int64   `json:"-"`
	Region             string  `json:"region"`
	DisplayName        string  `json:"displayName"`
	LifecycleState     string  `json:"lifecycleState"`
	Shape              string  `json:"shape"`
	AvailabilityDomain string  `json:"availabilityDomain"`
	TimeCreated        *string `json:"timeCreated"`
	PublicIP           *string `json:"publicIp"`
	IPv6Address        *string `json:"ipv6Address"`
	CachedAt           string  `json:"cachedAt"`
}

type Region struct {
	Region    string `json:"region"`
	RegionKey string `json:"regionKey,omitempty"`
	IsHome    bool   `json:"isHomeRegion,omitempty"`
	Status    string `json:"status,omitempty"`
	Refreshed string `json:"refreshedAt,omitempty"`
}

// ---------- AWS accounts ----------

func ListAWSAccounts(conn *sql.DB) ([]AWSAccount, error) {
	rows, err := conn.Query(`SELECT id, name, credential_ciphertext, credential_iv, access_key_hint,
		encryption_key_version, enabled, is_default, proxy_id, last_verified_at, created_at, updated_at
		FROM aws_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AWSAccount
	for rows.Next() {
		account, err := scanAWSAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

func GetAWSAccount(conn *sql.DB, id int64) (*AWSAccount, error) {
	row := conn.QueryRow(`SELECT id, name, credential_ciphertext, credential_iv, access_key_hint,
		encryption_key_version, enabled, is_default, proxy_id, last_verified_at, created_at, updated_at
		FROM aws_accounts WHERE id = ?`, id)
	account, err := scanAWSAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func GetDefaultAWSAccount(conn *sql.DB) (*AWSAccount, error) {
	row := conn.QueryRow(`SELECT id, name, credential_ciphertext, credential_iv, access_key_hint,
		encryption_key_version, enabled, is_default, proxy_id, last_verified_at, created_at, updated_at
		FROM aws_accounts WHERE is_default = 1`)
	account, err := scanAWSAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAWSAccount(row rowScanner) (AWSAccount, error) {
	var a AWSAccount
	var proxyID sql.NullInt64
	var enabled, isDefault int
	err := row.Scan(&a.ID, &a.Name, &a.CredentialCiphertext, &a.CredentialIV, &a.AccessKeyHint,
		&a.EncryptionKeyVersion, &enabled, &isDefault, &proxyID, &a.LastVerifiedAt, &a.CreatedAt, &a.UpdatedAt)
	a.Enabled = enabled != 0
	a.IsDefault = isDefault != 0
	a.ProxyID = nullableInt(proxyID)
	return a, err
}

type NewAWSAccount struct {
	Name                 string
	CredentialCiphertext string
	CredentialIV         string
	AccessKeyHint        string
	EncryptionKeyVersion int
	Enabled              bool
	IsDefault            bool
	ProxyID              *int64
}

func CreateAWSAccount(conn *sql.DB, in NewAWSAccount) (int64, error) {
	tx, err := conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM aws_accounts`).Scan(&count); err != nil {
		return 0, err
	}
	isDefault := in.IsDefault || count == 0
	if count == 0 && !in.Enabled {
		return 0, fmt.Errorf("第一個 AWS 帳號必須保持啟用")
	}
	if isDefault {
		if _, err := tx.Exec(`UPDATE aws_accounts SET is_default = 0 WHERE is_default = 1`); err != nil {
			return 0, err
		}
	}
	result, err := tx.Exec(`INSERT INTO aws_accounts
		(name, credential_ciphertext, credential_iv, access_key_hint, encryption_key_version, enabled, is_default, proxy_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.CredentialCiphertext, in.CredentialIV, in.AccessKeyHint, in.EncryptionKeyVersion,
		boolInt(in.Enabled), boolInt(isDefault), nullableIntValue(in.ProxyID))
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if count == 0 {
		_, _ = tx.Exec(`UPDATE machines SET aws_account_id = ? WHERE aws_account_id IS NULL`, id)
	}
	return id, tx.Commit()
}

type AWSAccountUpdate struct {
	Name                 string
	CredentialCiphertext string
	CredentialIV         string
	AccessKeyHint        string
	EncryptionKeyVersion int
	Enabled              bool
	IsDefault            bool
	ProxyID              *int64
}

func UpdateAWSAccount(conn *sql.DB, id int64, in AWSAccountUpdate) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if in.IsDefault {
		if _, err := tx.Exec(`UPDATE aws_accounts SET is_default = 0 WHERE is_default = 1`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE aws_accounts SET name = ?, credential_ciphertext = ?, credential_iv = ?,
		access_key_hint = ?, encryption_key_version = ?, enabled = ?, is_default = ?, proxy_id = ?,
		updated_at = datetime('now') WHERE id = ?`,
		in.Name, in.CredentialCiphertext, in.CredentialIV, in.AccessKeyHint, in.EncryptionKeyVersion,
		boolInt(in.Enabled), boolInt(in.IsDefault), nullableIntValue(in.ProxyID), id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func DeleteAWSAccount(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`DELETE FROM aws_accounts WHERE id = ?`, id)
	return err
}

func MarkAWSVerified(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`UPDATE aws_accounts SET last_verified_at = datetime('now') WHERE id = ?`, id)
	return err
}

// ---------- OCI accounts ----------

func ListOCIAccounts(conn *sql.DB) ([]OCIAccount, error) {
	rows, err := conn.Query(`SELECT id, name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid,
		key_ciphertext, key_iv, key_hint, encryption_key_version, enabled, is_default, proxy_id, plan_type,
		last_verified_at, created_at, updated_at FROM oci_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OCIAccount
	for rows.Next() {
		account, err := scanOCIAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, account)
	}
	return out, rows.Err()
}

func GetOCIAccount(conn *sql.DB, id int64) (*OCIAccount, error) {
	row := conn.QueryRow(`SELECT id, name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid,
		key_ciphertext, key_iv, key_hint, encryption_key_version, enabled, is_default, proxy_id, plan_type,
		last_verified_at, created_at, updated_at FROM oci_accounts WHERE id = ?`, id)
	account, err := scanOCIAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func GetDefaultOCIAccount(conn *sql.DB) (*OCIAccount, error) {
	row := conn.QueryRow(`SELECT id, name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid,
		key_ciphertext, key_iv, key_hint, encryption_key_version, enabled, is_default, proxy_id, plan_type,
		last_verified_at, created_at, updated_at FROM oci_accounts WHERE is_default = 1`)
	account, err := scanOCIAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func scanOCIAccount(row rowScanner) (OCIAccount, error) {
	var a OCIAccount
	var proxyID sql.NullInt64
	var enabled, isDefault int
	err := row.Scan(&a.ID, &a.Name, &a.TenancyOCID, &a.UserOCID, &a.Fingerprint, &a.Region, &a.CompartmentOCID,
		&a.KeyCiphertext, &a.KeyIV, &a.KeyHint, &a.EncryptionKeyVersion, &enabled, &isDefault, &proxyID, &a.PlanType,
		&a.LastVerifiedAt, &a.CreatedAt, &a.UpdatedAt)
	a.Enabled = enabled != 0
	a.IsDefault = isDefault != 0
	a.ProxyID = nullableInt(proxyID)
	return a, err
}

type NewOCIAccount struct {
	Name                 string
	TenancyOCID          string
	UserOCID             string
	Fingerprint          string
	Region               string
	CompartmentOCID      string
	KeyCiphertext        string
	KeyIV                string
	KeyHint              string
	EncryptionKeyVersion int
	Enabled              bool
	IsDefault            bool
	ProxyID              *int64
}

func CreateOCIAccount(conn *sql.DB, in NewOCIAccount) (int64, error) {
	tx, err := conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM oci_accounts`).Scan(&count); err != nil {
		return 0, err
	}
	isDefault := in.IsDefault || count == 0
	if count == 0 && !in.Enabled {
		return 0, fmt.Errorf("第一個 OCI 帳號必須保持啟用")
	}
	if isDefault {
		if _, err := tx.Exec(`UPDATE oci_accounts SET is_default = 0 WHERE is_default = 1`); err != nil {
			return 0, err
		}
	}
	result, err := tx.Exec(`INSERT INTO oci_accounts
		(name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid,
		 key_ciphertext, key_iv, key_hint, encryption_key_version, enabled, is_default, proxy_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.TenancyOCID, in.UserOCID, in.Fingerprint, in.Region, in.CompartmentOCID,
		in.KeyCiphertext, in.KeyIV, in.KeyHint, in.EncryptionKeyVersion, boolInt(in.Enabled), boolInt(isDefault),
		nullableIntValue(in.ProxyID))
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

type OCIAccountUpdate struct {
	Name            string
	TenancyOCID     string
	UserOCID        string
	Fingerprint     string
	Region          string
	CompartmentOCID string
	KeyCiphertext   string
	KeyIV           string
	KeyHint         string
	Enabled         bool
	IsDefault       bool
	ProxyID         *int64
}

func UpdateOCIAccount(conn *sql.DB, id int64, in OCIAccountUpdate) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if in.IsDefault {
		if _, err := tx.Exec(`UPDATE oci_accounts SET is_default = 0 WHERE is_default = 1`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE oci_accounts SET name = ?, tenancy_ocid = ?, user_ocid = ?, fingerprint = ?,
		region = ?, compartment_ocid = ?, key_ciphertext = ?, key_iv = ?, key_hint = ?, enabled = ?,
		is_default = ?, proxy_id = ?, updated_at = datetime('now') WHERE id = ?`,
		in.Name, in.TenancyOCID, in.UserOCID, in.Fingerprint, in.Region, in.CompartmentOCID,
		in.KeyCiphertext, in.KeyIV, in.KeyHint, boolInt(in.Enabled), boolInt(in.IsDefault),
		nullableIntValue(in.ProxyID), id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func DeleteOCIAccount(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`DELETE FROM oci_accounts WHERE id = ?`, id)
	return err
}

func MarkOCIVerified(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`UPDATE oci_accounts SET last_verified_at = datetime('now') WHERE id = ?`, id)
	return err
}

// ---------- Machines ----------

func ListMachines(conn *sql.DB, platform string) ([]Machine, error) {
	query := `SELECT id, aws_account_id, region, instance_id, name, platform, is_wavelength, created_at FROM machines`
	var args []any
	if platform != "" {
		query += ` WHERE platform = ?`
		args = append(args, platform)
	}
	query += ` ORDER BY id`
	rows, err := conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Machine
	for rows.Next() {
		var m Machine
		var accountID sql.NullInt64
		var wavelength int
		if err := rows.Scan(&m.ID, &accountID, &m.Region, &m.InstanceID, &m.Name, &m.Platform, &wavelength, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.AWSAccountID = nullableInt(accountID)
		m.IsWavelength = wavelength != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

func GetMachine(conn *sql.DB, id int64) (*Machine, error) {
	row := conn.QueryRow(`SELECT id, aws_account_id, region, instance_id, name, platform, is_wavelength, created_at
		FROM machines WHERE id = ?`, id)
	var m Machine
	var accountID sql.NullInt64
	var wavelength int
	err := row.Scan(&m.ID, &accountID, &m.Region, &m.InstanceID, &m.Name, &m.Platform, &wavelength, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m.AWSAccountID = nullableInt(accountID)
	m.IsWavelength = wavelength != 0
	return &m, nil
}

func CreateMachine(conn *sql.DB, m Machine) (int64, error) {
	result, err := conn.Exec(`INSERT INTO machines (aws_account_id, region, instance_id, name, is_wavelength, platform)
		VALUES (?, ?, ?, ?, ?, ?)`, nullableIntValue(m.AWSAccountID), m.Region, m.InstanceID, m.Name, boolInt(m.IsWavelength), m.Platform)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return result.LastInsertId()
}

func DeleteMachine(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`DELETE FROM machines WHERE id = ?`, id)
	return err
}

// ErrDuplicate 表示唯一鍵衝突。
var ErrDuplicate = errors.New("duplicate")

// ---------- Operation log ----------

func InsertOperationLog(conn *sql.DB, entry OperationLog) error {
	_, err := conn.Exec(`INSERT INTO operation_log
		(action, region, instance_id, status, detail, aws_account_id, oci_account_id, aliyun_account_id, display_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.Action, entry.Region, entry.InstanceID, entry.Status, entry.Detail,
		nullableIntValue(entry.AWSAccountID), nullableIntValue(entry.OCIAccountID),
		nullableIntValue(entry.AliyunAccountID), entry.DisplayName)
	return err
}

type LogFilter struct {
	AccountID string
	Platform  string
	Action    string
	Status    string
	Limit     int
}

func ListOperationLogs(conn *sql.DB, filter LogFilter) ([]OperationLog, error) {
	query := `SELECT id, created_at, action, region, instance_id, status, detail,
		aws_account_id, oci_account_id, aliyun_account_id, display_name FROM operation_log WHERE 1 = 1`
	var args []any
	if filter.AccountID != "" {
		switch filter.Platform {
		case "aws":
			query += ` AND aws_account_id = ?`
			args = append(args, filter.AccountID)
		case "oci":
			query += ` AND oci_account_id = ?`
			args = append(args, filter.AccountID)
		case "aliyun":
			query += ` AND aliyun_account_id = ?`
			args = append(args, filter.AccountID)
		default:
			query += ` AND (aws_account_id = ? OR oci_account_id = ? OR aliyun_account_id = ?)`
			args = append(args, filter.AccountID, filter.AccountID, filter.AccountID)
		}
	} else if filter.Platform != "" {
		switch filter.Platform {
		case "aws":
			query += ` AND aws_account_id IS NOT NULL`
		case "oci":
			query += ` AND oci_account_id IS NOT NULL`
		case "aliyun":
			query += ` AND aliyun_account_id IS NOT NULL`
		}
	}
	if filter.Action != "" {
		query += ` AND action = ?`
		args = append(args, filter.Action)
	}
	if filter.Status != "" {
		query += ` AND status = ?`
		args = append(args, filter.Status)
	}
	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperationLog
	for rows.Next() {
		var e OperationLog
		var awsID, ociID, aliyunID sql.NullInt64
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.Action, &e.Region, &e.InstanceID, &e.Status, &e.Detail, &awsID, &ociID, &aliyunID, &e.DisplayName); err != nil {
			return nil, err
		}
		e.AWSAccountID = nullableInt(awsID)
		e.OCIAccountID = nullableInt(ociID)
		e.AliyunAccountID = nullableInt(aliyunID)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- Region caches ----------

func ReplaceAccountRegions(conn *sql.DB, accountID int64, platform string, regions []string) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM account_regions WHERE aws_account_id = ? AND platform = ?`, accountID, platform); err != nil {
		return err
	}
	for _, region := range regions {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO account_regions (aws_account_id, platform, region) VALUES (?, ?, ?)`,
			accountID, platform, region); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func AddAccountRegion(conn *sql.DB, accountID int64, platform, region string) error {
	_, err := conn.Exec(`INSERT OR IGNORE INTO account_regions (aws_account_id, platform, region) VALUES (?, ?, ?)`,
		accountID, platform, region)
	return err
}

func ListAccountRegions(conn *sql.DB, accountID int64, platform string) ([]string, error) {
	rows, err := conn.Query(`SELECT region FROM account_regions WHERE aws_account_id = ? AND platform = ? ORDER BY region`,
		accountID, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var region string
		if err := rows.Scan(&region); err != nil {
			return nil, err
		}
		out = append(out, region)
	}
	return out, rows.Err()
}

func ReplaceOCIRegions(conn *sql.DB, accountID int64, regions []Region) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM oci_account_regions WHERE oci_account_id = ?`, accountID); err != nil {
		return err
	}
	for _, region := range regions {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO oci_account_regions
			(oci_account_id, region, region_key, is_home_region, status) VALUES (?, ?, ?, ?, ?)`,
			accountID, region.Region, region.RegionKey, boolInt(region.IsHome), region.Status); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ListOCIRegions(conn *sql.DB, accountID int64) ([]Region, error) {
	rows, err := conn.Query(`SELECT region, region_key, is_home_region, status, refreshed_at
		FROM oci_account_regions WHERE oci_account_id = ? ORDER BY region`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Region
	for rows.Next() {
		var r Region
		var home int
		if err := rows.Scan(&r.Region, &r.RegionKey, &home, &r.Status, &r.Refreshed); err != nil {
			return nil, err
		}
		r.IsHome = home != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- OCI instance cache ----------

func ListOCICache(conn *sql.DB, accountID int64, region string) ([]OCIInstance, string, error) {
	query := `SELECT instance_id, region, display_name, lifecycle_state, shape, availability_domain,
		time_created, public_ip, ipv6_address, cached_at FROM oci_instance_cache WHERE oci_account_id = ?`
	args := []any{accountID}
	if region != "" {
		query += ` AND region = ?`
		args = append(args, region)
	}
	query += ` ORDER BY region, display_name, instance_id`
	rows, err := conn.Query(query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []OCIInstance
	cachedAt := ""
	for rows.Next() {
		var item OCIInstance
		item.AccountID = accountID
		if err := rows.Scan(&item.ID, &item.Region, &item.DisplayName, &item.LifecycleState, &item.Shape,
			&item.AvailabilityDomain, &item.TimeCreated, &item.PublicIP, &item.IPv6Address, &item.CachedAt); err != nil {
			return nil, "", err
		}
		if cachedAt == "" {
			cachedAt = item.CachedAt
		}
		out = append(out, item)
	}
	return out, cachedAt, rows.Err()
}

// FindOCIInstance 以 instance OCID 反查快取（多區域操作時決定 region）。
func FindOCIInstance(conn *sql.DB, instanceID string) (*OCIInstance, error) {
	row := conn.QueryRow(`SELECT oci_account_id, region, instance_id, display_name, lifecycle_state, shape,
		availability_domain, time_created, public_ip, ipv6_address, cached_at
		FROM oci_instance_cache WHERE instance_id = ? LIMIT 1`, instanceID)
	var item OCIInstance
	err := row.Scan(&item.AccountID, &item.Region, &item.ID, &item.DisplayName, &item.LifecycleState, &item.Shape,
		&item.AvailabilityDomain, &item.TimeCreated, &item.PublicIP, &item.IPv6Address, &item.CachedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func ReplaceOCICache(conn *sql.DB, accountID int64, region string, instances []OCIInstance) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM oci_instance_cache WHERE oci_account_id = ? AND region = ?`, accountID, region); err != nil {
		return err
	}
	for _, item := range instances {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO oci_instance_cache
			(oci_account_id, region, instance_id, display_name, lifecycle_state, shape, availability_domain,
			 time_created, public_ip, ipv6_address, cached_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			accountID, region, item.ID, item.DisplayName, item.LifecycleState, item.Shape, item.AvailabilityDomain,
			item.TimeCreated, item.PublicIP, item.IPv6Address, nowText()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- helpers ----------

func nullableInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	value := v.Int64
	return &value
}

func nullableIntValue(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nowText() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05")
}

// ---------- Share links ----------

type ShareLink struct {
	ID              int64            `json:"id"`
	Name            string           `json:"name"`
	Token           string           `json:"token"`
	CooldownMinutes int              `json:"cooldownMinutes"`
	DailyLimit      int              `json:"dailyLimit"`
	Enabled         bool             `json:"enabled"`
	CreatedAt       string           `json:"createdAt"`
	UpdatedAt       string           `json:"updatedAt"`
	LastUsedAt      *string          `json:"lastUsedAt"`
	Machines        []ShareMachine   `json:"machines"`
	OCITargets      []ShareOCITarget `json:"ociTargets"`
}

type ShareMachine struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	InstanceID      string `json:"-"`
	Region          string `json:"-"`
	Platform        string `json:"-"`
	LastTriggeredAt *int64 `json:"lastTriggeredAt"`
}

func ListShareLinks(conn *sql.DB) ([]ShareLink, error) {
	rows, err := conn.Query(`SELECT id, name, token, cooldown_minutes, daily_limit, enabled,
		created_at, updated_at, last_used_at FROM share_links ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	var out []ShareLink
	for rows.Next() {
		var link ShareLink
		var enabled int
		if err := rows.Scan(&link.ID, &link.Name, &link.Token, &link.CooldownMinutes, &link.DailyLimit, &enabled,
			&link.CreatedAt, &link.UpdatedAt, &link.LastUsedAt); err != nil {
			rows.Close()
			return nil, err
		}
		link.Enabled = enabled != 0
		out = append(out, link)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range out {
		out[index].Machines, _ = listShareMachines(conn, out[index].ID)
		out[index].OCITargets, _ = ListShareOCITargets(conn, out[index].ID)
	}
	return out, nil
}

func GetShareLinkByToken(conn *sql.DB, token string) (*ShareLink, error) {
	row := conn.QueryRow(`SELECT id, name, token, cooldown_minutes, daily_limit, enabled,
		created_at, updated_at, last_used_at FROM share_links WHERE token = ?`, token)
	link, err := scanShareLink(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	link.Machines, _ = listShareMachines(conn, link.ID)
	link.OCITargets, _ = ListShareOCITargets(conn, link.ID)
	return &link, nil
}

func GetShareLink(conn *sql.DB, id int64) (*ShareLink, error) {
	row := conn.QueryRow(`SELECT id, name, token, cooldown_minutes, daily_limit, enabled,
		created_at, updated_at, last_used_at FROM share_links WHERE id = ?`, id)
	link, err := scanShareLink(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	link.Machines, _ = listShareMachines(conn, link.ID)
	link.OCITargets, _ = ListShareOCITargets(conn, link.ID)
	return &link, nil
}

func scanShareLink(row rowScanner) (ShareLink, error) {
	var link ShareLink
	var enabled int
	err := row.Scan(&link.ID, &link.Name, &link.Token, &link.CooldownMinutes, &link.DailyLimit, &enabled,
		&link.CreatedAt, &link.UpdatedAt, &link.LastUsedAt)
	link.Enabled = enabled != 0
	return link, err
}

func listShareMachines(conn *sql.DB, linkID int64) ([]ShareMachine, error) {
	rows, err := conn.Query(`SELECT m.id, m.name, m.instance_id, m.region, m.platform, b.last_triggered_at
		FROM share_link_machines b JOIN machines m ON m.id = b.machine_id
		WHERE b.share_link_id = ? ORDER BY m.id`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareMachine
	for rows.Next() {
		var item ShareMachine
		if err := rows.Scan(&item.ID, &item.Name, &item.InstanceID, &item.Region, &item.Platform, &item.LastTriggeredAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func CreateShareLink(conn *sql.DB, name, token string, cooldown, dailyLimit int, machineIDs []int64) (int64, error) {
	tx, err := conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO share_links (name, token, cooldown_minutes, daily_limit, enabled)
		VALUES (?, ?, ?, ?, 1)`, name, token, cooldown, dailyLimit)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, machineID := range machineIDs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO share_link_machines (share_link_id, machine_id) VALUES (?, ?)`, id, machineID); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func UpdateShareLink(conn *sql.DB, id int64, name string, cooldown, dailyLimit int, enabled bool, machineIDs []int64) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE share_links SET name = ?, cooldown_minutes = ?, daily_limit = ?, enabled = ?,
		updated_at = datetime('now') WHERE id = ?`, name, cooldown, dailyLimit, boolInt(enabled), id); err != nil {
		return err
	}
	if machineIDs != nil {
		if _, err := tx.Exec(`DELETE FROM share_link_machines WHERE share_link_id = ?`, id); err != nil {
			return err
		}
		for _, machineID := range machineIDs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO share_link_machines (share_link_id, machine_id) VALUES (?, ?)`, id, machineID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func DeleteShareLink(conn *sql.DB, id int64) error {
	_, err := conn.Exec(`DELETE FROM share_links WHERE id = ?`, id)
	return err
}

// ValidateMachineIDs 回傳不存在的機器 ID，供建立/更新分享連結時檢查。
func ValidateMachineIDs(conn *sql.DB, ids []int64) ([]int64, error) {
	var missing []int64
	for _, id := range ids {
		var exists int
		if err := conn.QueryRow(`SELECT 1 FROM machines WHERE id = ?`, id).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				missing = append(missing, id)
				continue
			}
			return nil, err
		}
	}
	return missing, nil
}

// ClaimShareCooldown 以條件式 UPDATE 原子搶佔「連結×機器」冷卻。
func ClaimShareCooldown(conn *sql.DB, linkID, machineID int64, cooldown time.Duration, now time.Time) (bool, error) {
	cutoff := now.UnixMilli() - cooldown.Milliseconds()
	result, err := conn.Exec(`UPDATE share_link_machines SET last_triggered_at = ?
		WHERE share_link_id = ? AND machine_id = ?
		AND (last_triggered_at IS NULL OR last_triggered_at <= ?)`,
		now.UnixMilli(), linkID, machineID, cutoff)
	if err != nil {
		return false, err
	}
	rows, _ := result.RowsAffected()
	return rows > 0, nil
}

// ClearShareCooldown 退還「連結×機器」冷卻（換 IP 失敗時呼叫，讓訪客可立即重試）。
func ClearShareCooldown(conn *sql.DB, linkID, machineID int64) error {
	_, err := conn.Exec(`UPDATE share_link_machines SET last_triggered_at = NULL
		WHERE share_link_id = ? AND machine_id = ?`, linkID, machineID)
	return err
}

// ClaimShareDailyQuota 原子增加當日次數；limit=0 表示不限。
func ClaimShareDailyQuota(conn *sql.DB, linkID int64, day string, limit int) (bool, int, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	result, err := conn.Exec(`INSERT INTO share_link_daily_usage (share_link_id, day, count) VALUES (?, ?, 1)
		ON CONFLICT(share_link_id, day) DO UPDATE SET count = count + 1 WHERE count < ?`, linkID, day, limit)
	if err != nil {
		return false, 0, err
	}
	rows, _ := result.RowsAffected()
	used := 0
	_ = conn.QueryRow(`SELECT count FROM share_link_daily_usage WHERE share_link_id = ? AND day = ?`, linkID, day).Scan(&used)
	return rows > 0, used, nil
}

func GetShareDailyUsage(conn *sql.DB, linkID int64, day string) int {
	var used int
	_ = conn.QueryRow(`SELECT count FROM share_link_daily_usage WHERE share_link_id = ? AND day = ?`, linkID, day).Scan(&used)
	return used
}

// ShareQuotaDay 回傳 UTC+8 日期（YYYY-MM-DD），對應舊版 shareQuotaDay()。
func ShareQuotaDay(now time.Time) string {
	return now.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02")
}

// ---------- OCI instance aliases ----------

type InstanceAlias struct {
	InstanceID string `json:"instanceId"`
	Alias      string `json:"alias"`
	Notes      string `json:"notes"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
}

func GetInstanceAlias(conn *sql.DB, instanceID string) (*InstanceAlias, error) {
	var item InstanceAlias
	var notes sql.NullString
	err := conn.QueryRow(`SELECT instance_id, alias, notes, created_at, updated_at
		FROM instance_aliases WHERE instance_id = ?`, instanceID).
		Scan(&item.InstanceID, &item.Alias, &notes, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.Notes = notes.String
	return &item, nil
}

func ListInstanceAliases(conn *sql.DB) (map[string]InstanceAlias, error) {
	rows, err := conn.Query(`SELECT instance_id, alias, notes, created_at, updated_at FROM instance_aliases`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]InstanceAlias{}
	for rows.Next() {
		var item InstanceAlias
		var notes sql.NullString
		if err := rows.Scan(&item.InstanceID, &item.Alias, &notes, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Notes = notes.String
		out[item.InstanceID] = item
	}
	return out, rows.Err()
}

func SetInstanceAlias(conn *sql.DB, instanceID, alias, notes string) error {
	_, err := conn.Exec(`INSERT INTO instance_aliases (instance_id, alias, notes)
		VALUES (?, ?, ?)
		ON CONFLICT(instance_id) DO UPDATE SET alias = excluded.alias, notes = excluded.notes,
			updated_at = datetime('now')`, instanceID, alias, notes)
	return err
}

func DeleteInstanceAlias(conn *sql.DB, instanceID string) error {
	_, err := conn.Exec(`DELETE FROM instance_aliases WHERE instance_id = ?`, instanceID)
	return err
}

// UpdateOCIPlanType 快取 tenancy 套餐類型（非交易資料，失敗不影響呼叫端）。
func UpdateOCIPlanType(conn *sql.DB, id int64, planType string) error {
	_, err := conn.Exec(`UPDATE oci_accounts SET plan_type = ?, updated_at = datetime('now') WHERE id = ?`, planType, id)
	return err
}
