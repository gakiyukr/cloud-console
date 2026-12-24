// 伺服器端 session（auth_sessions）與 CSRF 驗證。
// 所有函式皆以 (db, ..., now) 形式接收依賴，方便以 node:sqlite 模擬 D1
// 做真實 SQL 與併發行為測試；不在此模組建立任何全域連線或快取。
import {
  checkRequestOrigin,
  constantTimeCompare,
  sha256Hex,
  getSessionFromRequest,
  randomToken,
} from "./auth.js";

export const SSO_SESSION_TTL_MS = 24 * 60 * 60 * 1000;
export const EMERGENCY_SESSION_TTL_MS = 2 * 60 * 60 * 1000;

// last_seen_at 僅在距上次更新超過 10 分鐘時才寫入，避免每個請求打一次 D1。
const LAST_SEEN_UPDATE_INTERVAL_MS = 10 * 60 * 1000;
// 已撤銷/過期 session 的保留期：保留 24 小時供審計查詢後清除。
const REVOKED_RETENTION_MS = 24 * 60 * 60 * 1000;

const SESSION_COLUMNS = `token_hash AS tokenHash, csrf_token AS csrfToken,
  auth_method AS authMethod, subject, email, username, ip,
  created_at AS createdAt, expires_at AS expiresAt,
  last_seen_at AS lastSeenAt, revoked_at AS revokedAt`;

/**
 * 建立新 session：DB 只存 token 的 SHA-256；回傳明文 token 與 csrf token。
 * 寫入時順手清理過期與已撤銷逾保留期的列（讀取路徑不做全表掃描）。
 * @param {D1Database} db
 * @param {{ authMethod: "sso"|"emergency", subject?: string, email?: string, username?: string, ip?: string, ttlMs?: number, now?: number }} input
 */
export async function createAuthSession(db, input) {
  const now = Number(input.now ?? Date.now());
  const ttlMs = Number(input.ttlMs ?? (input.authMethod === "emergency" ? EMERGENCY_SESSION_TTL_MS : SSO_SESSION_TTL_MS));
  const token = randomToken(32);
  const csrfToken = randomToken(32);
  const tokenHash = await sha256Hex(token);
  const expiresAt = now + ttlMs;

  await db.batch([
    db.prepare("DELETE FROM auth_sessions WHERE expires_at <= ?1 OR (revoked_at IS NOT NULL AND revoked_at < ?2)")
      .bind(now, now - REVOKED_RETENTION_MS),
    db.prepare(`INSERT INTO auth_sessions
      (token_hash, csrf_token, auth_method, subject, email, username, ip, created_at, expires_at, last_seen_at)
      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?8)`)
      .bind(
        tokenHash,
        csrfToken,
        input.authMethod,
        String(input.subject || ""),
        String(input.email || ""),
        String(input.username || ""),
        String(input.ip || "unknown"),
        now,
        expiresAt,
      ),
  ]);

  return { token, csrfToken, tokenHash, expiresAt, authMethod: input.authMethod };
}

/**
 * 以明文 token 查詢有效 session；過期或已撤銷回 null。
 * last_seen_at 採 10 分鐘節流更新，維持閒置判斷又避免每請求寫 D1。
 * @param {D1Database} db
 * @param {string|null} token
 * @param {number} [now]
 */
export async function lookupAuthSession(db, token, now = Date.now()) {
  if (typeof token !== "string" || !token) {
    return null;
  }
  const tokenHash = await sha256Hex(token);
  const row = await db
    .prepare(`SELECT ${SESSION_COLUMNS} FROM auth_sessions WHERE token_hash = ?1`)
    .bind(tokenHash)
    .first();
  if (!row) {
    return null;
  }
  if (row.revokedAt !== null && row.revokedAt !== undefined) {
    return null;
  }
  if (Number(row.expiresAt) <= now) {
    return null;
  }

  const lastSeen = Number(row.lastSeenAt) || 0;
  if (now - lastSeen > LAST_SEEN_UPDATE_INTERVAL_MS) {
    await db.prepare("UPDATE auth_sessions SET last_seen_at = ?1 WHERE token_hash = ?2 AND revoked_at IS NULL")
      .bind(now, tokenHash)
      .run();
    row.lastSeenAt = now;
  }
  return row;
}

/** 撤銷單一 session（登入成功當下撤銷請求帶的舊 session、登出）。 */
export async function revokeAuthSession(db, token, now = Date.now()) {
  if (typeof token !== "string" || !token) {
    return false;
  }
  const tokenHash = await sha256Hex(token);
  const result = await db
    .prepare("UPDATE auth_sessions SET revoked_at = ?1 WHERE token_hash = ?2 AND revoked_at IS NULL")
    .bind(now, tokenHash)
    .run();
  return (result?.meta?.changes ?? 0) > 0;
}

/** 撤銷所有仍有效的應急 session（CLI emergency-revoke 與設定頁使用）。 */
export async function revokeAllEmergencySessions(db, now = Date.now()) {
  const result = await db
    .prepare("UPDATE auth_sessions SET revoked_at = ?1 WHERE auth_method = 'emergency' AND revoked_at IS NULL")
    .bind(now)
    .run();
  return result?.meta?.changes ?? 0;
}

/**
 * 驗證狀態變更請求的 CSRF：Origin（若有）必須同源，且 X-CSRF-Token 必須與
 * session 內的同步器 token 恆定時間相符。GET/HEAD/OPTIONS 不檢查。
 * @param {Request} request
 * @param {{ csrfToken: string }} session
 */
export async function verifyCsrf(request, session) {
  const originStatus = checkRequestOrigin(request);
  if (originStatus === "mismatch") {
    return false;
  }
  const provided = request.headers.get("x-csrf-token") || "";
  if (!provided || !session?.csrfToken) {
    return false;
  }
  return constantTimeCompare(provided, session.csrfToken);
}

/** 非讀取方法才需要 CSRF 驗證。 */
export function methodRequiresCsrf(method) {
  return !["GET", "HEAD", "OPTIONS"].includes(String(method || "GET").toUpperCase());
}

/**
 * 依 token 判斷 session 是否可存取目前部署：
 * - emergency session 一律放行（即使 SSO 停用、設定毀損、IdP 無法連線）。
 * - sso session 需 still 符合 owner_email/owner_sub 且 SSO 未停用。
 * 此函式不呼叫 OIDC discovery、不讀 60 秒設定快取，SSO 設定一律由呼叫端
 * 直接讀 D1 後傳入，避免多 isolate 不一致。
 * @param {{ session: object, sso: { enabled: boolean, ownerEmail: string, ownerSub: string } | null }} input
 */
export function sessionMatchesSsoConfig(session, sso) {
  if (!session) {
    return false;
  }
  if (session.authMethod === "emergency") {
    return true;
  }
  if (!sso || sso.enabled !== true) {
    return false;
  }
  if (!sso.ownerEmail || session.email !== sso.ownerEmail) {
    return false;
  }
  if (sso.ownerSub && session.subject !== sso.ownerSub) {
    return false;
  }
  return true;
}

/** 取得請求中的 session token（給路由與守衛共用）。 */
export { getSessionFromRequest };
