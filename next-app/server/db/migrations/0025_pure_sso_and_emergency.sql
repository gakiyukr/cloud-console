-- 0025：純 SSO（authentik OIDC）與 CLI 應急登入所需的資料結構。
-- 既有 sso_config 只做 ADD COLUMN（皆有預設值），舊版 Worker 可繼續讀取
-- 原欄位，回滾時無須降級 schema；allowed_email 保留並由應用層同步寫入。
ALTER TABLE sso_config ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sso_config ADD COLUMN owner_sub TEXT NOT NULL DEFAULT '';
ALTER TABLE sso_config ADD COLUMN owner_email TEXT NOT NULL DEFAULT '';
ALTER TABLE sso_config ADD COLUMN scopes TEXT NOT NULL DEFAULT 'openid profile email';
ALTER TABLE sso_config ADD COLUMN username_claim TEXT NOT NULL DEFAULT 'preferred_username';
ALTER TABLE sso_config ADD COLUMN redirect_url TEXT NOT NULL DEFAULT '';

-- 既有列回填 owner_email（正規化為小寫、去空白），owner_sub 保持空白代表
-- 尚未鎖定，首次以新 IdP 登入時再以 TOFU 方式綁定。
UPDATE sso_config
SET owner_email = lower(trim(allowed_email))
WHERE id = 1 AND owner_email = '';

-- 伺服器端 session：DB 只存 token 的 SHA-256，Cookie 存 256-bit 隨機明文。
-- auth_method 區分 sso / emergency；csrf_token 為同步器 token。
CREATE TABLE IF NOT EXISTS auth_sessions (
  token_hash TEXT PRIMARY KEY,
  csrf_token TEXT NOT NULL,
  auth_method TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  username TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  revoked_at INTEGER
);

CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires
  ON auth_sessions (expires_at);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_auth_method
  ON auth_sessions (auth_method, revoked_at);

-- OIDC 授權流程 state：多 isolate 共用 D1，callback 以 DELETE ... RETURNING
-- 原子單次消費。只存 state 的 SHA-256，不存原始 state、不含設定快照；
-- pending_id 僅在 OOBE 流程使用，指向 pending_sso_setup 的待驗證設定。
CREATE TABLE IF NOT EXISTS oidc_auth_states (
  state_hash TEXT PRIMARY KEY,
  nonce TEXT NOT NULL,
  code_verifier TEXT NOT NULL,
  next_path TEXT NOT NULL DEFAULT '/',
  pending_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_oidc_auth_states_expires
  ON oidc_auth_states (expires_at);

-- CLI 應急登入 token：只存 SHA-256；used_at 由原子 UPDATE ... RETURNING
-- 單次消費，used_ip / created_by 供審計，不記錄明文 token。
CREATE TABLE IF NOT EXISTS emergency_login_tokens (
  id TEXT PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at INTEGER,
  used_ip TEXT NOT NULL DEFAULT '',
  revoked_at INTEGER,
  created_by TEXT NOT NULL DEFAULT 'cli'
);

CREATE INDEX IF NOT EXISTS idx_emergency_login_tokens_expires
  ON emergency_login_tokens (expires_at);

-- 認證安全審計：只記錄非機密摘要（錯誤碼、sub 前 8 碼、token id），
-- 明文 token / client_secret / session token 一律不得寫入。
CREATE TABLE IF NOT EXISTS auth_audit_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at INTEGER NOT NULL,
  level TEXT NOT NULL,
  event TEXT NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  auth_method TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  detail_json TEXT NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS idx_auth_audit_log_created
  ON auth_audit_log (created_at DESC);
