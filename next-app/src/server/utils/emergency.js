// CLI 應急登入 token：產生、寫入、原子單次消耗與撤銷。
// DB 只存 token 的 SHA-256；明文 token 僅出現在 CLI 終端輸出的 URL fragment
// 與瀏覽器記憶體，不寫入 D1、審計日誌或任何檔案。
import { normalizeEmail, randomToken, sha256Hex } from "./auth.js";
import { appendAuthAudit, readSsoConfigRow } from "./sso-store.js";

export const EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES = 10;
export const EMERGENCY_TOKEN_MAX_TTL_MINUTES = 60;

// base64url 32 bytes = 43 字元；保留合理範圍以相容未來密鑰長度調整。
const TOKEN_PATTERN = /^[A-Za-z0-9_-]{20,128}$/;

/** 占位用的固定錯誤訊息：不區分不存在／已使用／過期，避免枚舉。 */
export const EMERGENCY_INVALID_MESSAGE = "應急登入連結無效或已過期";

/**
 * 產生一組新的應急 token（不寫 DB）。
 * @param {{ now?: number, ttlMinutes?: number }} [options]
 */
export function createEmergencyTokenRecord({ now = Date.now(), ttlMinutes = EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES } = {}) {
  const ttl = Math.min(
    EMERGENCY_TOKEN_MAX_TTL_MINUTES,
    Math.max(1, Math.floor(Number(ttlMinutes) || EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES)),
  );
  const token = randomToken(32);
  return {
    id: crypto.randomUUID(),
    token,
    tokenHash: "", // 由呼叫端以 sha256Hex 補上（此函式保持同步以便 CLI 重用）
    createdAt: now,
    expiresAt: now + ttl * 60 * 1000,
  };
}

/** 建立 token 並計算雜湊，回傳可直接寫入 DB 的紀錄。 */
export async function buildEmergencyToken({ now = Date.now(), ttlMinutes } = {}) {
  const record = createEmergencyTokenRecord({ now, ttlMinutes });
  record.tokenHash = await sha256Hex(record.token);
  return record;
}

/**
 * 寫入應急 token：撤銷所有尚未使用／未撤銷的舊 token，讓同一時間最多只有
 * 一組有效連結；寫入前後順手清理過期列（讀取路徑不做全表掃描）。
 * @param {D1Database} db
 * @param {{ id:string, tokenHash:string, createdAt:number, expiresAt:number, createdBy?:string }} record
 */
export async function issueEmergencyToken(db, record) {
  await db.batch([
    db.prepare("DELETE FROM emergency_login_tokens WHERE expires_at <= ?1").bind(record.createdAt),
    db.prepare(`UPDATE emergency_login_tokens SET revoked_at = ?1
      WHERE used_at IS NULL AND revoked_at IS NULL`).bind(record.createdAt),
    db.prepare(`INSERT INTO emergency_login_tokens
      (id, token_hash, created_at, expires_at, created_by)
      VALUES (?1, ?2, ?3, ?4, ?5)`)
      .bind(
        record.id,
        record.tokenHash,
        record.createdAt,
        record.expiresAt,
        String(record.createdBy || "cli").slice(0, 64),
      ),
  ]);
  return { id: record.id, expiresAt: record.expiresAt };
}

/**
 * 原子單次消耗應急 token：
 * UPDATE ... WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at > now
 * RETURNING ...，回傳 null 代表不存在、已使用、已撤銷或已過期。
 * SQLite/D1 的單一語句具原子性，併發請求只會有一個拿到資料列。
 * @param {D1Database} db
 * @param {string} rawToken
 * @param {string} ip
 * @param {number} [now]
 */
export async function consumeEmergencyToken(db, rawToken, ip, now = Date.now()) {
  if (typeof rawToken !== "string" || !TOKEN_PATTERN.test(rawToken)) {
    return null;
  }
  const tokenHash = await sha256Hex(rawToken);
  const row = await db
    .prepare(`UPDATE emergency_login_tokens
      SET used_at = ?1, used_ip = ?2
      WHERE token_hash = ?3 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?1
      RETURNING id, created_at AS createdAt, expires_at AS expiresAt`)
    .bind(now, String(ip || "unknown"), tokenHash)
    .first();
  if (!row) {
    return null;
  }
  // 寫入路徑順手清理過期列（不影響本次已成功的消耗）
  await db.prepare("DELETE FROM emergency_login_tokens WHERE expires_at <= ?1").bind(now).run();
  return row;
}

/** 撤銷所有尚未使用的應急 token（CLI emergency-revoke）。 */
export async function revokePendingEmergencyTokens(db, now = Date.now()) {
  const result = await db
    .prepare("UPDATE emergency_login_tokens SET revoked_at = ?1 WHERE used_at IS NULL AND revoked_at IS NULL")
    .bind(now)
    .run();
  return result?.meta?.changes ?? 0;
}

/**
 * 讀取 owner_email 供應急 session 標記（失敗不阻擋登入）。
 * SSO 設定毀損、被停用、甚至資料列不存在時，應急登入都必須可用。
 */
export async function resolveEmergencyEmail(db) {
  try {
    const row = await readSsoConfigRow(db);
    return normalizeEmail(row?.ownerEmail || row?.allowedEmail || "");
  } catch {
    return "";
  }
}

/** 應急登入成功後的審計（只記錄 token id 與 IP，不記錄明文）。 */
export async function auditEmergencyLogin(db, { tokenId, ip, email, now = Date.now() }) {
  return appendAuthAudit(db, {
    now,
    level: "warn",
    event: "auth_emergency_login",
    ip,
    authMethod: "emergency",
    email,
    detail: { token_id: tokenId },
  });
}
