-- M1 合併 schema：對應舊 D1 migrations 0001–0025 的最終形狀（只取核心表）。
-- 時間欄位刻意保留兩種型別：認證表為 epoch 毫秒 INTEGER，業務表為 TEXT。

CREATE TABLE IF NOT EXISTS aws_accounts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  credential_ciphertext TEXT NOT NULL,
  credential_iv TEXT NOT NULL,
  access_key_hint TEXT NOT NULL,
  encryption_key_version INTEGER NOT NULL DEFAULT 1,
  enabled INTEGER NOT NULL DEFAULT 1,
  is_default INTEGER NOT NULL DEFAULT 0,
  proxy_id INTEGER,
  last_verified_at TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_aws_accounts_default
  ON aws_accounts (is_default) WHERE is_default = 1;

CREATE TABLE IF NOT EXISTS oci_accounts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  tenancy_ocid TEXT NOT NULL,
  user_ocid TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  region TEXT NOT NULL,
  compartment_ocid TEXT NOT NULL,
  key_ciphertext TEXT NOT NULL,
  key_iv TEXT NOT NULL,
  key_hint TEXT NOT NULL,
  encryption_key_version INTEGER NOT NULL DEFAULT 1,
  enabled INTEGER NOT NULL DEFAULT 1,
  is_default INTEGER NOT NULL DEFAULT 0,
  proxy_id INTEGER,
  last_verified_at TEXT,
  plan_type TEXT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_oci_accounts_default
  ON oci_accounts (is_default) WHERE is_default = 1;

CREATE TABLE IF NOT EXISTS machines (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  aws_account_id INTEGER REFERENCES aws_accounts(id) ON DELETE RESTRICT,
  region TEXT NOT NULL,
  instance_id TEXT NOT NULL,
  name TEXT NOT NULL,
  is_wavelength INTEGER NOT NULL DEFAULT 0,
  platform TEXT NOT NULL DEFAULT 'ec2',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(aws_account_id, region, instance_id)
);
CREATE INDEX IF NOT EXISTS idx_machines_platform ON machines (platform, id);

CREATE TABLE IF NOT EXISTS operation_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  action TEXT NOT NULL,
  region TEXT,
  instance_id TEXT,
  status TEXT NOT NULL,
  detail TEXT,
  aws_account_id INTEGER REFERENCES aws_accounts(id) ON DELETE SET NULL,
  oci_account_id INTEGER REFERENCES oci_accounts(id) ON DELETE SET NULL,
  display_name TEXT
);
CREATE INDEX IF NOT EXISTS idx_operation_log_created_at ON operation_log (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_operation_log_aws_account_id ON operation_log (aws_account_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_operation_log_oci_account_id ON operation_log (oci_account_id, id DESC);

CREATE TABLE IF NOT EXISTS account_regions (
  aws_account_id INTEGER NOT NULL REFERENCES aws_accounts(id) ON DELETE CASCADE,
  platform TEXT NOT NULL,
  region TEXT NOT NULL,
  refreshed_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY (aws_account_id, platform, region)
);
CREATE INDEX IF NOT EXISTS idx_account_regions_lookup ON account_regions (aws_account_id, platform);

CREATE TABLE IF NOT EXISTS oci_account_regions (
  oci_account_id INTEGER NOT NULL REFERENCES oci_accounts(id) ON DELETE CASCADE,
  region TEXT NOT NULL,
  region_key TEXT NOT NULL,
  is_home_region INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'READY',
  refreshed_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY (oci_account_id, region)
);
CREATE INDEX IF NOT EXISTS idx_oci_account_regions_lookup ON oci_account_regions (oci_account_id);

CREATE TABLE IF NOT EXISTS oci_instance_cache (
  oci_account_id INTEGER NOT NULL REFERENCES oci_accounts(id) ON DELETE CASCADE,
  region TEXT NOT NULL,
  instance_id TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  lifecycle_state TEXT NOT NULL DEFAULT '',
  shape TEXT NOT NULL DEFAULT '',
  availability_domain TEXT NOT NULL DEFAULT '',
  time_created TEXT,
  public_ip TEXT,
  ipv6_address TEXT,
  cached_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY (oci_account_id, instance_id)
);
CREATE INDEX IF NOT EXISTS idx_oci_instance_cache_lookup ON oci_instance_cache (oci_account_id, region);

CREATE TABLE IF NOT EXISTS sso_config (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  issuer TEXT NOT NULL,
  authorization_endpoint TEXT NOT NULL DEFAULT '',
  token_endpoint TEXT NOT NULL DEFAULT '',
  jwks_uri TEXT NOT NULL DEFAULT '',
  client_id TEXT NOT NULL,
  client_secret_ciphertext TEXT NOT NULL,
  client_secret_iv TEXT NOT NULL,
  allowed_email TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  owner_sub TEXT NOT NULL DEFAULT '',
  owner_email TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL DEFAULT 'openid profile email',
  username_claim TEXT NOT NULL DEFAULT 'preferred_username',
  redirect_url TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS pending_sso_setup (
  id TEXT PRIMARY KEY,
  issuer TEXT NOT NULL,
  authorization_endpoint TEXT NOT NULL,
  token_endpoint TEXT NOT NULL,
  jwks_uri TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_secret_ciphertext TEXT NOT NULL,
  client_secret_iv TEXT NOT NULL,
  allowed_email TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pending_sso_setup_expires_at_idx ON pending_sso_setup (expires_at);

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
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions (expires_at);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_auth_method ON auth_sessions (auth_method, revoked_at);

CREATE TABLE IF NOT EXISTS oidc_auth_states (
  state_hash TEXT PRIMARY KEY,
  nonce TEXT NOT NULL,
  code_verifier TEXT NOT NULL,
  next_path TEXT NOT NULL DEFAULT '/',
  pending_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oidc_auth_states_expires ON oidc_auth_states (expires_at);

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
CREATE INDEX IF NOT EXISTS idx_emergency_login_tokens_expires ON emergency_login_tokens (expires_at);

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
CREATE INDEX IF NOT EXISTS idx_auth_audit_log_created ON auth_audit_log (created_at DESC);
