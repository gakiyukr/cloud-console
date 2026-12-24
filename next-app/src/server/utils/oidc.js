// 純 SSO（authentik OIDC）核心：issuer/discovery 正規化、Authorization Code
// + PKCE（S256）、nonce/state 驗證、owner_email + owner_sub 雙鎖、
// email_verified 嚴格檢查與 OOBE pending 設定啟用。
//
// 與 omniarchive（單一行程記憶體 StateStore）不同：Cloudflare Workers 是多
// isolate、短生命週期執行期，state 必須存 D1，以 DELETE ... RETURNING 原子
// 單次消費；瀏覽器端另加 state 雜湊綁定 Cookie，callback 時以固定時間比對，
// 完整防範 Login CSRF。sso_config 一律直接讀 D1（id = 1 主鍵），不經 isolate
// 快取，避免多 isolate 出現設定不一致。
import * as oauth from "oauth4webapi";
import { OidcConfigurationError } from "../lib/oidc-configuration-error.js";
import { OidcError } from "../lib/oidc-error.js";
import { sanitizeNext } from "../../lib/sanitize-next.js";
import {
  BIND_COOKIE,
  buildBindCookie,
  buildClearedBindCookie,
  constantTimeCompare,
  getCookieFromRequest,
  normalizeEmail,
  randomToken,
  sha256Hex,
} from "./auth.js";
import { bytesToBase64 } from "./bytes.js";
import { deleteExpiredPendingSsoSetups, getPendingSsoSetup, savePendingSsoSetup } from "./db.js";
import {
  activatePendingSsoConfig,
  bindOwnerSubIfUnlocked,
  consumeOidcAuthState,
  readSsoConfigRow,
  readSsoConfigWithSecret,
  saveOidcAuthState,
} from "./sso-store.js";

const STATE_TTL_MS = 10 * 60 * 1000;
const DISCOVERY_TTL_MS = 10 * 60 * 1000;
const DISCOVERY_CACHE_LIMIT = 8;
const DEFAULT_SCOPES = "openid profile email";
const DEFAULT_USERNAME_CLAIM = "preferred_username";
const MAX_USERNAME_LENGTH = 128;

// discovery metadata 以 isolate 記憶體快取（並非 sso_config）；key 含完整端點，
// 設定一變 key 即改變，不會取到舊設定。callback 只直讀 D1 sso_config。
const discoveryCache = new Map();

/** 組出 IdP callback 的 redirect URI（D2：回呼沿用 /api/auth/callback）。 */
export function buildCallbackRedirectUri(origin) {
  return new URL("/api/auth/callback", origin).href;
}

function isLoopbackHost(hostname) {
  const host = String(hostname || "").toLowerCase();
  return host === "localhost" || host === "127.0.0.1" || host === "[::1]";
}

/**
 * 驗證授權伺服器端點 URL 的 scheme，回傳解析後的 URL。
 * discovery 文件與 D1 設定皆屬外部輸入，若被注入 `javascript:`、`data:`
 * 等 scheme，瀏覽器導向或 fetch 會直接執行；因此只接受 https，僅本機
 * 回環位址（測試用 IdP）允許 http。
 * @param {string} url
 * @param {string} label 錯誤訊息中顯示的端點名稱
 * @returns {URL}
 */
export function assertSafeEndpointUrl(url, label) {
  let parsed;
  try {
    parsed = new URL(String(url));
  } catch {
    const error = new OidcError("insecure_endpoint", 400);
    error.message = `${label} 必須使用 https://（僅 localhost 等本機回環位址允許 http://）。`;
    throw error;
  }
  if (parsed.protocol === "https:") {
    return parsed;
  }
  if (parsed.protocol === "http:" && isLoopbackHost(parsed.hostname)) {
    return parsed;
  }
  const error = new OidcError("insecure_endpoint", 400);
  error.message = `${label} 必須使用 https://（僅 localhost 等本機回環位址允許 http://）。`;
  throw error;
}

/**
 * 正規化 Issuer 輸入：
 * - 接受 Issuer URL 或完整 discovery URL（會剝除 `/.well-known/openid-configuration`）
 * - 去除尾斜線，作為儲存與「設定是否變更」的比較基準
 * - 只允許 https（本機回環允許 http）
 * 注意：authentik 的 metadata `issuer` 通常帶尾斜線，因此真正傳給
 * oauth4webapi 的 `as.issuer` 會使用 discovery 文件內的原字串，而不是這個
 * 正規化值，否則 id_token 的 `iss` 驗證會因尾斜線不符而失敗。
 * @param {unknown} raw
 * @returns {{ issuer: string, issuerUrl: URL } | { error: string }}
 */
export function normalizeIssuerInput(raw) {
  const value = String(raw || "").trim();
  if (!value) {
    return { error: "Issuer URL 為必填（IdP 頁面顯示的 Issuer / Discovery URL）" };
  }
  let url;
  try {
    url = new URL(value);
  } catch {
    return { error: "Issuer URL 格式無效" };
  }
  if (url.protocol !== "https:" && !(url.protocol === "http:" && isLoopbackHost(url.hostname))) {
    return { error: "Issuer URL 必須以 https:// 開頭" };
  }
  url.search = "";
  url.hash = "";
  let pathname = url.pathname.replace(/\/+$/, "");
  if (/\/\.well-known\/openid-configuration$/i.test(pathname)) {
    pathname = pathname.replace(/\/\.well-known\/openid-configuration$/i, "");
  }
  const issuer = `${url.origin}${pathname}`.replace(/\/+$/, "");
  return { issuer, issuerUrl: new URL(issuer) };
}

/** 由正規化 issuer 組出 discovery URL（authentik 為 /application/o/<slug>/ 下的路徑）。 */
export function buildDiscoveryUrl(issuer) {
  return `${String(issuer).replace(/\/+$/, "")}/.well-known/openid-configuration`;
}

/** Scopes 正規化：接受逗號或空白分隔，強制包含 openid。 */
export function normalizeScopes(raw) {
  const values = String(raw || "")
    .split(/[\s,]+/)
    .map(value => value.trim())
    .filter(Boolean);
  if (!values.includes("openid")) {
    values.unshift("openid");
  }
  return Array.from(new Set(values)).join(" ");
}

/** 以 client_secret_basic 組出 Authorization 標頭值（支援非 ASCII secret）。 */
function basicAuthorization(clientId, clientSecret) {
  return `Basic ${bytesToBase64(new TextEncoder().encode(`${clientId}:${clientSecret}`))}`;
}

async function fetchJson(url, fetchImpl, label) {
  let response;
  try {
    response = await fetchImpl(url, {
      headers: { accept: "application/json" },
      redirect: "manual",
    });
  } catch {
    const error = new OidcError("oidc_failed", 502);
    error.message = `${label}無法連線`;
    throw error;
  }
  if (!response.ok) {
    const error = new OidcError("oidc_failed", 502);
    error.message = `${label}回應 HTTP ${response.status}`;
    error.status = response.status;
    throw error;
  }
  try {
    return await response.json();
  } catch {
    const error = new OidcError("oidc_failed", 502);
    error.message = `${label}不是有效的 JSON（authentik 請確認 Issuer 含 /application/o/<app-slug>/）`;
    throw error;
  }
}

async function fetchJwks(jwksUri, fetchImpl) {
  assertSafeEndpointUrl(jwksUri, "JWKS 端點 (jwks_uri)");
  const body = await fetchJson(jwksUri, fetchImpl, "JWKS 端點");
  return Array.isArray(body?.keys) ? body.keys : [];
}

/**
 * 預檢 client 憑證：向 token endpoint 送假授權碼。
 * - invalid_grant / invalid_request / HTTP 400 → client 認證已通過（只是 code 無效）
 * - 401 / invalid_client / unauthorized_client → client_id 或 secret 錯誤
 * 先試 client_secret_basic，失敗再試 client_secret_post（相容兩種 Provider 設定）。
 */
async function probeClientAuthentication(as, config, fetchImpl, redirectUri = "https://localhost/api/auth/callback") {
  const verifier = oauth.generateRandomCodeVerifier();
  const baseParams = {
    grant_type: "authorization_code",
    code: "cloud-console-connection-test",
    // 必須使用 IdP 已註冊的 callback；部分 IdP（含 authentik）會在 token
    // 階段驗證 redirect_uri，傳 localhost 會被誤判為 invalid_client。
    redirect_uri: redirectUri,
    code_verifier: verifier,
  };

  async function attempt(style) {
    const params = new URLSearchParams(baseParams);
    const headers = new Headers({
      accept: "application/json",
      "content-type": "application/x-www-form-urlencoded",
    });
    if (style === "basic") {
      headers.set("authorization", basicAuthorization(config.clientId, config.clientSecret));
    } else {
      params.set("client_id", config.clientId);
      params.set("client_secret", config.clientSecret);
    }
    let response;
    try {
      response = await fetchImpl(as.token_endpoint, {
        method: "POST",
        headers,
        body: params.toString(),
        redirect: "manual",
      });
    } catch {
      return { ok: false, error: "無法連線 Token 端點" };
    }
    let data = null;
    try {
      data = await response.json();
    } catch {
      // 非 JSON 回應仍可依 HTTP 狀態判斷
    }
    const code = String(data?.error || "");
    if (response.status === 401 || code === "invalid_client" || code === "unauthorized_client") {
      return { ok: false, error: "Client ID 或 Client Secret 驗證失敗", status: response.status, code };
    }
    if (
      response.ok
      || response.status === 400
      || ["invalid_grant", "invalid_request", "unsupported_grant_type", "invalid_scope"].includes(code)
    ) {
      return { ok: true, method: style };
    }
    return { ok: false, error: `Token 端點回應異常（HTTP ${response.status}）`, status: response.status, code };
  }

  const basic = await attempt("basic");
  if (basic.ok) {
    return basic;
  }
  const post = await attempt("post");
  return post.ok ? post : basic;
}

/**
 * 取得 Authorization Server metadata。
 * - 明確三端點模式：直接組出 metadata（不支援 UserInfo）。
 * - discovery 模式：抓取 metadata 後核對其 issuer（容許尾斜線差異）並驗證
 *   所有端點 scheme；as.issuer 使用 metadata 原字串以正確驗證 id_token iss。
 * @param {{ issuer:string, clientId:string, authorizationEndpoint?:string, tokenEndpoint?:string, jwksUri?:string }} config
 * @param {{ fetchImpl?: typeof fetch, forceRefresh?: boolean }} [options]
 */
export async function fetchAuthorizationServer(config, { fetchImpl = fetch, forceRefresh = false } = {}) {
  const cacheKey = [
    config.issuer,
    config.clientId,
    config.authorizationEndpoint || "",
    config.tokenEndpoint || "",
    config.jwksUri || "",
  ].join("|");

  if (!forceRefresh) {
    const cached = discoveryCache.get(cacheKey);
    if (cached && Date.now() - cached.fetchedAt <= DISCOVERY_TTL_MS) {
      return cached.as;
    }
  }

  let as;
  if (config.authorizationEndpoint && config.tokenEndpoint && config.jwksUri) {
    as = {
      issuer: config.issuer,
      authorization_endpoint: config.authorizationEndpoint,
      token_endpoint: config.tokenEndpoint,
      jwks_uri: config.jwksUri,
    };
  } else {
    const discoveryUrl = buildDiscoveryUrl(config.issuer);
    const metadata = await fetchJson(discoveryUrl, fetchImpl, "IdP discovery 文件");
    const metadataIssuer = normalizeIssuerInput(metadata?.issuer);
    if (metadataIssuer.error || metadataIssuer.issuer !== config.issuer) {
      const error = new OidcError("oidc_failed", 502);
      error.message = "discovery 文件的 issuer 與輸入的 Issuer URL 不符";
      throw error;
    }
    as = {
      // 保留 metadata 原字串（authentik 通常帶尾斜線），確保 id_token iss 精確比對
      issuer: String(metadata.issuer),
      authorization_endpoint: String(metadata.authorization_endpoint || ""),
      token_endpoint: String(metadata.token_endpoint || ""),
      jwks_uri: String(metadata.jwks_uri || ""),
      userinfo_endpoint: metadata.userinfo_endpoint ? String(metadata.userinfo_endpoint) : undefined,
    };
  }

  assertSafeEndpointUrl(as.authorization_endpoint, "授權端點 (authorization_endpoint)");
  assertSafeEndpointUrl(as.token_endpoint, "Token 端點 (token_endpoint)");
  assertSafeEndpointUrl(as.jwks_uri, "JWKS 端點 (jwks_uri)");
  if (as.userinfo_endpoint) {
    assertSafeEndpointUrl(as.userinfo_endpoint, "UserInfo 端點 (userinfo_endpoint)");
  }

  discoveryCache.set(cacheKey, { as, fetchedAt: Date.now() });
  if (discoveryCache.size > DISCOVERY_CACHE_LIMIT) {
    discoveryCache.delete(discoveryCache.keys().next().value);
  }
  return as;
}

/** 清除 discovery 快取（設定變更後測試與預檢使用）。 */
export function clearSsoConfigCache() {
  discoveryCache.clear();
}

function isCredentialEncryptionKeyValid(value) {
  try {
    return atob(String(value).trim()).length === 32;
  } catch {
    return false;
  }
}

function classifySsoStorageError(error) {
  const message = String(error?.message || error).toLowerCase();
  if (message.includes("no such table") || (message.includes("sso_config") && message.includes("not found"))) {
    return "sso_schema_missing";
  }
  if (message.includes("解密") || message.includes("credential_encryption_key")) {
    return "sso_config_decryption_failed";
  }
  return "d1_unavailable";
}

/** 讀取環境變數 OIDC 設定（D1 完全沒有設定時的最後備援）。 */
function getOidcEnvironmentConfig(env) {
  const issuerInput = normalizeIssuerInput(env?.OIDC_ISSUER);
  if (issuerInput.error) {
    return null;
  }
  const clientId = String(env?.OIDC_CLIENT_ID || "").trim();
  const clientSecret = String(env?.OIDC_CLIENT_SECRET || "");
  const ownerEmail = normalizeEmail(
    String(env?.OIDC_OWNER_EMAIL || String(env?.OIDC_ALLOWED_EMAILS || "").split(",")[0] || ""),
  );
  if (!clientId || !clientSecret || !ownerEmail) {
    return null;
  }
  return {
    issuer: issuerInput.issuer,
    issuerUrl: issuerInput.issuerUrl,
    clientId,
    clientSecret,
    ownerEmail,
    ownerSub: "",
    enabled: true,
    scopes: normalizeScopes(env?.OIDC_SCOPES || DEFAULT_SCOPES),
    usernameClaim: String(env?.OIDC_USERNAME_CLAIM || DEFAULT_USERNAME_CLAIM).trim() || DEFAULT_USERNAME_CLAIM,
    redirectUrl: String(env?.OIDC_REDIRECT_URL || "").trim(),
    authorizationEndpoint: String(env?.OIDC_AUTHORIZATION_URL || "").trim(),
    tokenEndpoint: String(env?.OIDC_TOKEN_URL || "").trim(),
    jwksUri: String(env?.OIDC_JWKS_URL || "").trim(),
  };
}

function toOidcConfig(row) {
  const issuer = normalizeIssuerInput(row.issuer);
  if (issuer.error || !row.clientId || !row.clientSecret) {
    return null;
  }
  return {
    issuer: issuer.issuer,
    issuerUrl: issuer.issuerUrl,
    clientId: row.clientId,
    clientSecret: row.clientSecret,
    ownerEmail: normalizeEmail(row.ownerEmail),
    ownerSub: String(row.ownerSub || ""),
    enabled: row.enabled === true,
    scopes: normalizeScopes(row.scopes || DEFAULT_SCOPES),
    usernameClaim: String(row.usernameClaim || DEFAULT_USERNAME_CLAIM).trim() || DEFAULT_USERNAME_CLAIM,
    redirectUrl: String(row.redirectUrl || "").trim(),
    authorizationEndpoint: row.authorizationEndpoint || "",
    tokenEndpoint: row.tokenEndpoint || "",
    jwksUri: row.jwksUri || "",
  };
}

/**
 * 回傳 OIDC 設定狀態（不含任何密鑰），供頁面守衛決定 OOBE 或登入頁。
 * @returns {Promise<{state:"configured"|"unconfigured"|"error", source?:string, reason?:string, enabled?:boolean}>}
 */
export async function getOidcConfigurationStatus(env) {
  if (!env?.DB) {
    return { state: "error", reason: "d1_binding_missing" };
  }
  let row;
  try {
    row = await readSsoConfigRow(env.DB);
  } catch (error) {
    return { state: "error", reason: classifySsoStorageError(error) };
  }
  if (row) {
    return { state: "configured", source: "d1", enabled: row.enabled };
  }
  if (getOidcEnvironmentConfig(env)) {
    return { state: "configured", source: "environment", enabled: true };
  }
  return { state: "unconfigured" };
}

/**
 * 解析生效的 OIDC 設定：D1 設定優先，其次退回環境變數。
 * 每次直接查 D1 主鍵，不使用 isolate 快取（callback / 守衛 / 設定頁皆須
 * 看到最新的 owner_sub、enabled 與 secret）。
 * @returns {Promise<object|null>} 未設定回 null；D1/schema/解密故障拋 OidcConfigurationError
 */
export async function resolveOidcConfig(env) {
  if (!env?.DB) {
    throw new OidcConfigurationError("d1_binding_missing");
  }
  let row;
  try {
    if (!env.CREDENTIAL_ENCRYPTION_KEY) {
      throw new OidcConfigurationError("credential_encryption_key_missing");
    }
    if (!isCredentialEncryptionKeyValid(env.CREDENTIAL_ENCRYPTION_KEY)) {
      throw new OidcConfigurationError("credential_encryption_key_invalid");
    }
    row = await readSsoConfigWithSecret(env.DB, env.CREDENTIAL_ENCRYPTION_KEY);
  } catch (error) {
    if (error instanceof OidcConfigurationError) {
      throw error;
    }
    throw new OidcConfigurationError(classifySsoStorageError(error));
  }
  if (row) {
    const config = toOidcConfig(row);
    if (!config) {
      throw new OidcConfigurationError("sso_config_invalid");
    }
    return config;
  }
  return getOidcEnvironmentConfig(env);
}

/** email 是否等於目前 owner_email（設定頁顯示與相容用途）。 */
export async function isAllowedEmail(env, email) {
  try {
    const config = await resolveOidcConfig(env);
    return Boolean(config && normalizeEmail(email) === normalizeEmail(config.ownerEmail));
  } catch {
    return false;
  }
}

/**
 * 舊版匯出：維持 `email_verified` 缺席時放行，供既有 auth-hardening 測試與
 * 相容用途。新的 SSO callback 使用嚴格的 `isStrictEmailVerified`。
 */
export function isEmailVerifiedClaimAcceptable(claims) {
  return claims?.email_verified !== false;
}

/** 正式 SSO 流程：必須明確為 JSON 布林 true。 */
export function isStrictEmailVerified(claims) {
  return claims?.email_verified === true;
}

/**
 * OOBE 表單輸入正規化：issuer 支援 discovery URL 與尾斜線容錯。
 * @returns {{ config: object, email: string } | { error: string }}
 */
export function normalizeSetupInput(input) {
  const email = normalizeEmail(input?.email);
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
    return { error: "綁定 email 格式無效" };
  }
  const clientId = String(input?.clientId || "").trim();
  const clientSecret = String(input?.clientSecret || "");
  if (!clientId) {
    return { error: "Client ID 為必填" };
  }
  if (!clientSecret) {
    return { error: "Client secret 為必填" };
  }

  const issuer = normalizeIssuerInput(input?.issuer);
  if (issuer.error) {
    return { error: issuer.error };
  }

  const authorizationEndpoint = String(input?.authorizationUrl || "").trim();
  const tokenEndpoint = String(input?.tokenUrl || "").trim();
  const jwksUri = String(input?.jwksUrl || "").trim();
  if (authorizationEndpoint || tokenEndpoint || jwksUri) {
    if (!(authorizationEndpoint && tokenEndpoint && jwksUri)) {
      return { error: "明確端點模式需同時填齊授權、token 與 JWKS 三個端點" };
    }
    for (const value of [authorizationEndpoint, tokenEndpoint, jwksUri]) {
      try {
        assertSafeEndpointUrl(value, "OIDC 端點");
      } catch {
        return { error: "OIDC 端點必須使用 https://（本機回環位址除外）" };
      }
    }
  }

  return {
    email,
    config: {
      issuer: issuer.issuer,
      issuerUrl: issuer.issuerUrl,
      clientId,
      clientSecret,
      allowedEmails: [email],
      authorizationEndpoint,
      tokenEndpoint,
      jwksUri,
    },
  };
}

/**
 * 測試連線：discovery + JWKS + client 認證三段預檢，不發起使用者登入。
 * 供 OOBE「測試連線」與帳戶安全「保存前預檢」共用。
 * @returns {Promise<{ok:true, issuer:string, authorizationEndpoint:string, tokenEndpoint:string,
 *   jwksKeys:number, clientAuthMethod?:string} | {ok:false, error:string}>}
 */
export async function probeOidcSetup(setupInput, fetchImpl = fetch, options = {}) {
  const normalized = normalizeSetupInput(setupInput);
  if (normalized.error) {
    return { ok: false, error: normalized.error };
  }
  try {
    const config = normalized.config;
    const as = await fetchAuthorizationServer(config, { fetchImpl, forceRefresh: true });
    const keys = await fetchJwks(as.jwks_uri, fetchImpl);
    if (keys.length === 0) {
      return { ok: false, error: "JWKS 端點未提供任何簽章金鑰，請確認 Provider 已配置 signing key。" };
    }
    const clientAuth = await probeClientAuthentication(as, config, fetchImpl, options.redirectUri);
    if (!clientAuth.ok) {
      return { ok: false, error: clientAuth.error };
    }
    return {
      ok: true,
      issuer: as.issuer,
      authorizationEndpoint: as.authorization_endpoint,
      tokenEndpoint: as.token_endpoint,
      jwksKeys: keys.length,
      clientAuthMethod: clientAuth.method,
    };
  } catch (error) {
    const raw = String(error?.message || "");
    if (raw.includes("issuer")) {
      return {
        ok: false,
        error: "discovery 文件存在，但其 issuer 與輸入的 Issuer URL 不符；請以 IdP 頁面顯示的 Issuer 為準。",
      };
    }
    if (raw.includes("不是有效的 JSON")) {
      return {
        ok: false,
        error: "discovery 網址回傳的不是 JSON。authentik 請確認 Issuer 為 Application 頁面顯示的 /application/o/<app-slug>/ 路徑。",
      };
    }
    return { ok: false, error: error?.message || "無法取得 IdP metadata" };
  }
}

/** 依設定決定 redirect_uri：明確設定優先，否則由請求 origin 組回呼路徑。 */
export function resolveRedirectUri(config, requestUrl) {
  if (config?.redirectUrl) {
    const parsed = assertSafeEndpointUrl(config.redirectUrl, "Redirect URL");
    if (parsed.pathname !== "/api/auth/callback") {
      throw new OidcError("configuration", 400);
    }
    return parsed.href;
  }
  return buildCallbackRedirectUri(new URL(requestUrl).origin);
}

function selectUsername(claims, usernameClaim) {
  const candidate = claims?.[usernameClaim] || claims?.preferred_username || claims?.name || "";
  return String(candidate).slice(0, MAX_USERNAME_LENGTH);
}

async function loadPendingSetup(env, pendingId, now) {
  try {
    return await getPendingSsoSetup(env.DB, pendingId, env.CREDENTIAL_ENCRYPTION_KEY, now);
  } catch {
    throw new OidcError("oidc_failed", 502);
  }
}

/**
 * 建立一筆 OIDC 授權流程：產生 state/nonce/PKCE、寫入 D1 state 與綁定 Cookie。
 * 不檢查本地 session（方案 B：每次點 Launch 都重新走授權，利於切換帳號同步）。
 * @param {CloudflareEnv} env
 * @param {{ request: Request, next?: string, setupInput?: object|null, fetchImpl?: typeof fetch, now?: number }} options
 * @returns {Promise<{ redirectUrl: string, bindCookie: string, stateHash: string, nextPath: string }>}
 */
export async function buildOidcStart(env, options) {
  const { request, next = "/", setupInput = null, fetchImpl = fetch, now = Date.now() } = options || {};
  const requestUrl = new URL(request.url);
  let config;
  let pendingId = "";

  if (setupInput) {
    if (!env?.DB) {
      throw new OidcConfigurationError("d1_binding_missing");
    }
    const normalized = normalizeSetupInput(setupInput);
    if (normalized.error) {
      throw new OidcError("configuration", 400);
    }
    const existing = await readSsoConfigRow(env.DB);
    if (existing) {
      throw new OidcError("configuration", 409);
    }
    await deleteExpiredPendingSsoSetups(env.DB, now);
    const pending = await savePendingSsoSetup(
      env.DB,
      {
        issuer: normalized.config.issuer,
        authorizationEndpoint: normalized.config.authorizationEndpoint,
        tokenEndpoint: normalized.config.tokenEndpoint,
        jwksUri: normalized.config.jwksUri,
        clientId: normalized.config.clientId,
        clientSecret: normalized.config.clientSecret,
        allowedEmail: normalized.email,
      },
      env.CREDENTIAL_ENCRYPTION_KEY,
      { createdAt: now },
    );
    pendingId = pending.id;
    config = {
      ...normalized.config,
      ownerEmail: normalized.email,
      ownerSub: "",
      enabled: true,
      scopes: DEFAULT_SCOPES,
      usernameClaim: DEFAULT_USERNAME_CLAIM,
      redirectUrl: "",
    };
  } else {
    config = await resolveOidcConfig(env);
    if (!config) {
      throw new OidcError("configuration", 503);
    }
    if (!config.enabled) {
      throw new OidcError("sso_disabled", 403);
    }
  }

  const as = await fetchAuthorizationServer(config, { fetchImpl });
  const state = randomToken(32);
  const nonce = oauth.generateRandomNonce();
  const verifier = oauth.generateRandomCodeVerifier();
  const challenge = await oauth.calculatePKCECodeChallenge(verifier);
  const stateHash = await sha256Hex(state);
  const nextPath = sanitizeNext(next);
  const redirectUri = resolveRedirectUri(config, requestUrl.href);

  await saveOidcAuthState(env.DB, {
    stateHash,
    nonce,
    codeVerifier: verifier,
    nextPath,
    pendingId,
    now,
    ttlMs: STATE_TTL_MS,
  });

  const url = new URL(as.authorization_endpoint);
  for (const [key, value] of Object.entries({
    response_type: "code",
    client_id: config.clientId,
    redirect_uri: redirectUri,
    scope: normalizeScopes(config.scopes),
    state,
    nonce,
    code_challenge: challenge,
    code_challenge_method: "S256",
    // 刻意不加 prompt：方案 B 每次 Launch 都由 IdP 決定是否顯示授權頁
  })) {
    url.searchParams.set(key, value);
  }

  return { redirectUrl: url.href, bindCookie: buildBindCookie(stateHash), stateHash, nextPath };
}

/**
 * 處理 OIDC callback：驗綁定 Cookie、原子消費 state、交換授權碼、驗 ID token
 * （簽章/iss/aud/exp/nonce）、嚴格 email_verified、owner_email + owner_sub 雙鎖。
 * 任何失敗都拋 OidcError（固定錯誤碼），由路由層統一導向 /login?login_error=。
 * @param {CloudflareEnv} env
 * @param {{ request: Request, fetchImpl?: typeof fetch, now?: number }} options
 */
export async function handleOidcCallback(env, options) {
  const { request, fetchImpl = fetch, now = Date.now() } = options || {};
  if (!env?.DB) {
    throw new OidcError("oidc_failed", 503);
  }
  const url = new URL(request.url);
  const query = url.searchParams;

  // IdP 回報錯誤（使用者取消、login_required 等）：只保留固定錯誤碼，不轉述原文
  const idpError = query.get("error");
  if (idpError) {
    const code = ["access_denied", "login_required"].includes(idpError) ? idpError : "oidc_failed";
    throw new OidcError(code, 400);
  }

  const state = query.get("state") || "";
  const bindCookie = getCookieFromRequest(request, BIND_COOKIE) || "";
  if (!state || !bindCookie) {
    throw new OidcError("oidc_failed", 400);
  }
  const stateHash = await sha256Hex(state);
  if (!(await constantTimeCompare(stateHash, bindCookie))) {
    throw new OidcError("oidc_failed", 400);
  }

  const record = await consumeOidcAuthState(env.DB, stateHash, now);
  if (!record) {
    throw new OidcError("oidc_failed", 400);
  }

  let config;
  let pending = null;
  if (record.pendingId) {
    // OOBE 僅在完全沒有正式設定時可用，避免舊 pending 覆蓋既有設定
    const existing = await readSsoConfigRow(env.DB);
    if (existing) {
      throw new OidcError("oidc_failed", 409);
    }
    pending = await loadPendingSetup(env, record.pendingId, now);
    if (!pending) {
      throw new OidcError("oidc_failed", 400);
    }
    const pendingIssuer = normalizeIssuerInput(pending.issuer);
    config = {
      issuer: pendingIssuer.error ? pending.issuer : pendingIssuer.issuer,
      clientId: pending.clientId,
      clientSecret: pending.clientSecret,
      ownerEmail: normalizeEmail(pending.allowedEmail),
      ownerSub: "",
      enabled: true,
      scopes: DEFAULT_SCOPES,
      usernameClaim: DEFAULT_USERNAME_CLAIM,
      redirectUrl: "",
      authorizationEndpoint: pending.authorizationEndpoint || "",
      tokenEndpoint: pending.tokenEndpoint || "",
      jwksUri: pending.jwksUri || "",
    };
  } else {
    config = await resolveOidcConfig(env);
    if (!config) {
      throw new OidcError("sso_disabled", 503);
    }
    if (!config.enabled) {
      throw new OidcError("sso_disabled", 403);
    }
  }

  let as;
  try {
    as = await fetchAuthorizationServer(config, { fetchImpl });
  } catch {
    throw new OidcError("oidc_failed", 502);
  }

  const client = { client_id: config.clientId };
  const callbackParams = new URLSearchParams();
  for (const [key, value] of query) {
    callbackParams.set(key, value);
  }

  let tokens;
  let claims;
  try {
    const validated = oauth.validateAuthResponse(as, client, callbackParams, state);
    const response = await oauth.authorizationCodeGrantRequest(
      as,
      client,
      oauth.ClientSecretBasic(config.clientSecret),
      validated,
      resolveRedirectUri(config, url.href),
      record.codeVerifier,
      { [oauth.customFetch]: fetchImpl },
    );
    tokens = await oauth.processAuthorizationCodeResponse(as, client, response, {
      expectedNonce: record.nonce,
      requireIdToken: true,
      [oauth.customFetch]: fetchImpl,
    });
    // oauth4webapi 依 OIDC 規範視「TLS 即身分驗證」，不預設驗 ID token 簽章；
    // 本主控台額外以 jwks_uri 驗章，並在每次登入建立新的 JWKS 快取。
    await oauth.validateApplicationLevelSignature(as, response, {
      [oauth.customFetch]: fetchImpl,
      [oauth.jwksCache]: {},
    });
    claims = oauth.getValidatedIdTokenClaims(tokens);
  } catch {
    throw new OidcError("oidc_failed", 401);
  }

  const sub = String(claims?.sub || "").trim();
  if (!sub) {
    throw new OidcError("owner_mismatch", 403);
  }

  let email = String(claims?.email || "");
  let emailVerified = claims?.email_verified === true;
  // ID token 未帶 email/email_verified 時，以 UserInfo 補抓並核對 sub 一致
  if ((!email || claims?.email_verified === undefined) && as.userinfo_endpoint && tokens.access_token) {
    try {
      const userInfoResponse = await oauth.userInfoRequest(as, client, tokens.access_token, {
        [oauth.customFetch]: fetchImpl,
      });
      const userInfo = await oauth.processUserInfoResponse(as, client, sub, userInfoResponse);
      if (!email && typeof userInfo.email === "string") {
        email = userInfo.email;
      }
      if (userInfo.email_verified === true) {
        emailVerified = true;
      }
    } catch {
      // UserInfo 失敗時仍以 ID token claims 判斷；缺 email 會在下方被拒絕
    }
  }

  const normalizedEmail = normalizeEmail(email);
  const ownerEmail = normalizeEmail(config.ownerEmail);
  if (!normalizedEmail || normalizedEmail !== ownerEmail) {
    throw new OidcError("owner_mismatch", 403);
  }
  if (!emailVerified) {
    throw new OidcError("email_unverified", 403);
  }

  if (pending) {
    const activated = await activatePendingSsoConfig(
      env.DB,
      env.CREDENTIAL_ENCRYPTION_KEY,
      pending,
      record.pendingId,
    );
    if (!activated) {
      throw new OidcError("oidc_failed", 409);
    }
  } else if (config.ownerSub) {
    // 已鎖定：直接比對，避免每次登入都寫 sso_config
    if (config.ownerSub !== sub) {
      throw new OidcError("owner_mismatch", 403);
    }
  } else {
    // 未鎖定：以單一 SQL 原子 TOFU，併發下只有一個 sub 能寫入
    const bound = await bindOwnerSubIfUnlocked(env.DB, sub);
    if (!bound || bound !== sub) {
      throw new OidcError("owner_mismatch", 403);
    }
  }

  return {
    email: normalizedEmail,
    sub,
    username: selectUsername(claims, config.usernameClaim),
    redirectTo: sanitizeNext(record.nextPath),
    isOobe: Boolean(pending),
    pendingId: record.pendingId || "",
    ownerEmail,
  };
}

/** callback 一律要清除綁定 Cookie（成功或失敗）。 */
export function clearedBindCookie() {
  return buildClearedBindCookie();
}
