-- v2：分享連結（公開一鍵換 IP）與每日配額。
CREATE TABLE IF NOT EXISTS share_links (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  cooldown_minutes INTEGER NOT NULL DEFAULT 5,
  daily_limit INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
  last_used_at TEXT
);
CREATE TABLE IF NOT EXISTS share_link_machines (
  share_link_id INTEGER NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
  machine_id INTEGER NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
  last_triggered_at INTEGER,
  PRIMARY KEY (share_link_id, machine_id)
);
CREATE INDEX IF NOT EXISTS idx_share_link_machines_machine ON share_link_machines (machine_id);
CREATE TABLE IF NOT EXISTS share_link_daily_usage (
  share_link_id INTEGER NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
  day TEXT NOT NULL,
  count INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (share_link_id, day)
);
