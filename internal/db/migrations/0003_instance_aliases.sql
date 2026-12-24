-- v3：OCI 執行個體自訂別名與備註。
CREATE TABLE IF NOT EXISTS instance_aliases (
  instance_id TEXT PRIMARY KEY,
  alias TEXT NOT NULL,
  notes TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
