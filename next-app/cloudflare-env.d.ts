interface CloudflareEnv {
  ASSETS: Fetcher;
  CAP_SECRET?: string;
  // AWS／OCI 憑證、OIDC client secret 與待驗證設定的加密主金鑰（必填）
  CREDENTIAL_ENCRYPTION_KEY: string;
  DB: D1Database;
  // 舊版 HMAC session 簽章密鑰；新版改用 D1 auth_sessions，僅保留回滾相容
  SESSION_SECRET?: string;
  // 僅在完全沒有 sso_config 的 OOBE 初始化時需要
  SETUP_TOKEN?: string;
  WORKER_SELF_REFERENCE: Fetcher;
  // 環境變數備援設定（D1 sso_config 優先）；僅在未使用 D1 設定時生效
  OIDC_ISSUER?: string;
  OIDC_CLIENT_ID?: string;
  OIDC_CLIENT_SECRET?: string;
  OIDC_OWNER_EMAIL?: string;
  OIDC_ALLOWED_EMAILS?: string;
  OIDC_SCOPES?: string;
  OIDC_USERNAME_CLAIM?: string;
  OIDC_REDIRECT_URL?: string;
  OIDC_AUTHORIZATION_URL?: string;
  OIDC_TOKEN_URL?: string;
  OIDC_JWKS_URL?: string;
}
