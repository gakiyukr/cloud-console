// Package db 開啟 SQLite 並套用內嵌 migration。
package db

import (
	"database/sql"
	"embed"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Open 建立 SQLite 連線並設定與舊 D1 行為一致的 PRAGMA。
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := Migrate(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Migrate 以 PRAGMA user_version 做簡單版本控制；目前只有 v1。
func Migrate(conn *sql.DB) error {
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	steps := []struct {
		version int
		file    string
	}{
		{1, "migrations/0001_init.sql"},
		{2, "migrations/0002_share.sql"},
		{3, "migrations/0003_instance_aliases.sql"},
		{4, "migrations/0004_proxies.sql"},
		{5, "migrations/0005_ddns.sql"},
		{6, "migrations/0006_captcha.sql"},
		{7, "migrations/0007_ssh_keys.sql"},
		{8, "migrations/0008_share_oci.sql"},
		{9, "migrations/0009_aliyun_accounts.sql"},
		{10, "migrations/0010_operation_log_aliyun.sql"},
		{11, "migrations/0011_aliyun_account_site.sql"},
	}
	for _, step := range steps {
		if version >= step.version {
			continue
		}
		script, err := migrations.ReadFile(step.file)
		if err != nil {
			return err
		}
		for _, statement := range splitStatements(string(script)) {
			if _, err := conn.Exec(statement); err != nil {
				return fmt.Errorf("套用 migration %d 失敗: %w", step.version, err)
			}
		}
		if _, err := conn.Exec(fmt.Sprintf("PRAGMA user_version = %d", step.version)); err != nil {
			return err
		}
		version = step.version
	}
	return nil
}

// splitStatements 以分號切分 SQL；migration 內沒有含分號的字串常值。
func splitStatements(script string) []string {
	var out []string
	for _, part := range strings.Split(script, ";") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") && !strings.Contains(trimmed, "\n") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}
