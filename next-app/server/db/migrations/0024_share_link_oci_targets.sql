-- 0024：分享連結支援 OCI 執行個體。
-- OCI 執行個體不在 machines 表（以 OCID 識別、跨帳號／區域），以獨立綁定表
-- 記錄 share_link_id、OCI 帳號、區域、OCID 與顯示名稱；last_triggered_at
-- 與 share_link_machines 同為 per「連結×實例」冷卻鎖。
CREATE TABLE IF NOT EXISTS share_link_oci_targets (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  share_link_id INTEGER NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
  oci_account_id INTEGER NOT NULL REFERENCES oci_accounts(id) ON DELETE CASCADE,
  region TEXT NOT NULL,
  instance_id TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  last_triggered_at INTEGER,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE (share_link_id, oci_account_id, region, instance_id)
);

CREATE INDEX IF NOT EXISTS idx_share_link_oci_targets_link
  ON share_link_oci_targets (share_link_id);
CREATE INDEX IF NOT EXISTS idx_share_link_oci_targets_instance
  ON share_link_oci_targets (oci_account_id, region, instance_id);
