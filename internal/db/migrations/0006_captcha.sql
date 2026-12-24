CREATE TABLE IF NOT EXISTS app_settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS captcha_providers (
  provider TEXT PRIMARY KEY,
  enabled INTEGER NOT NULL DEFAULT 0,
  endpoint TEXT NOT NULL DEFAULT '',
  site_key TEXT NOT NULL DEFAULT '',
  secret_ciphertext TEXT,
  secret_iv TEXT,
  secret_hint TEXT,
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
