// SSO 設定（sso_config）與 OIDC state 的 D1 存取層。
// 認證關鍵路徑一律直接讀 D1（id = 1 主鍵查詢），不經過任何 isolate 記憶體
// 快取，避免多 isolate 之間出現最長數十秒的設定／撤銷不一致。
import {
  decryptOidcClientSecret,
  encryptOidcClientSecret,
} from "./credential-crypto.js";

const NEW_COLUMNS = `issuer, authorization_endpoint AS authorizationEndpoint,
  token_endpoint AS tokenEndpoint, jwks_uri AS jwksUri, client_id AS clientId,
  client_secret_ciphertext AS clientSecretCiphertext, client_secret_iv AS clientSecretIv,
  allowed_email AS allowedEmail, enabled, owner_sub AS ownerSub,
  owner_email AS ownerEmail, scopes, username_claim AS usernameClaim,
  redirect_url AS redirectUrl, updated_at AS updatedAt`;

// 0025 migration 尚未套用時的降級查詢：舊程式與舊資料仍可運作。
const LEGACY_COLUMNS = `issuer, authorization_endpoint AS authorizationEndpoint,
  token_endpoint AS tokenEndpoint, jwks_uri AS jwksUri, client_id AS clientId,
  client_secret_ciphertext AS clientSecretCiphertext, client_secret_iv AS clientSecretIv,
  allowed_email AS allowedEmail, updated_at AS updatedAt`;

const DEFAULT_SCOPES = "openid profile email";
const DEFAULT_USERNAME_CLAIM = "preferred_username";

function isMissingColumnError(error) {
  return String(error?.message || error).toLowerCase().includes("no such column");
}

// issuer 比較用：去除 discovery 尾綴與尾斜線，避免舊資料的尾斜線被誤判為
// 「issuer 變更」而每次保存都清除 owner_sub。
function issuerComparisonKey(value) {
  return String(value || "")
    .trim()
    .replace(/\/\.well-known\/openid-configuration\/?$/i, "")
    .replace(/\/+$/, "");
}

function normalizeRow(row) {
  if (!row) {
    return null;
  }
  const ownerEmail = String(row.ownerEmail || row.allowedEmail || "").trim().toLowerCase();
  return {
    issuer: String(row.issuer || ""),
    authorizationEndpoint: String(row.authorizationEndpoint || ""),
    tokenEndpoint: String(row.tokenEndpoint || ""),
    jwksUri: String(row.jwksUri || ""),
    clientId: String(row.clientId || ""),
    clientSecretCiphertext: row.clientSecretCiphertext || "",
    clientSecretIv: row.clientSecretIv || "",
    allowedEmail: String(row.allowedEmail || ""),
    enabled: row.enabled === undefined || row.enabled === null ? true : Number(row.enabled) !== 0,
    ownerSub: String(row.ownerSub || ""),
    ownerEmail,
    scopes: String(row.scopes || DEFAULT_SCOPES),
    usernameClaim: String(row.usernameClaim || DEFAULT_USERNAME_CLAIM),
    redirectUrl: String(row.redirectUrl || ""),
    updatedAt: row.updatedAt || null,
    migratedColumns: row.enabled !== undefined && row.enabled !== null,
  };
}

/**
 * 直接讀取 sso_config（含新欄位）；表不存在或舊 schema 時回 null/降級資料。
 * @param {D1Database} db
 * @returns {Promise<object|null>} 未含 client_secret 明文
 */
export async function readSsoConfigRow(db) {
  let row;
  try {
    row = await db.prepare(`SELECT ${NEW_COLUMNS} FROM sso_config WHERE id = 1`).first();
  } catch (error) {
    if (!isMissingColumnError(error)) {
      throw error;
    }
    row = await db.prepare(`SELECT ${LEGACY_COLUMNS} FROM sso_config WHERE id = 1`).first();
  }
  return normalizeRow(row);
}

/**
 * 讀取並解密完整設定（僅登入流程與設定頁需要 secret）。
 * 解密失敗會拋錯，由呼叫端轉成固定錯誤碼。
 */
export async function readSsoConfigWithSecret(db, encryptionKey) {
  const row = await readSsoConfigRow(db);
  if (!row) {
    return null;
  }
  if (!row.clientSecretCiphertext || !row.clientSecretIv) {
    return { ...row, clientSecret: "" };
  }
  const clientSecret = await decryptOidcClientSecret(row, encryptionKey);
  return { ...row, clientSecret };
}

/**
 * 守衛用的輕量讀取：只需 enabled / ownerEmail / ownerSub，不解密 secret。
 * @returns {Promise<{ enabled: boolean, ownerEmail: string, ownerSub: string } | null>}
 */
export async function readSsoGuardState(db) {
  const row = await readSsoConfigRow(db);
  if (!row) {
    return null;
  }
  return { enabled: row.enabled, ownerEmail: row.ownerEmail, ownerSub: row.ownerSub };
}

/**
 * owner_sub TOFU 原子鎖定：
 * - 未鎖定（空字串/NULL）→ 寫入本次 sub
 * - 已鎖定且等於本次 sub → 條件成立但不改值，照樣回傳
 * - 已鎖定且不同 → UPDATE 不匹配任何列，回 null（呼叫端視為 owner_mismatch）
 * 單一 SQL 語句完成，跨 isolate / 併發下不存在先讀再寫的競態。
 * @param {D1Database} db
 * @param {string} sub
 */
export async function bindOwnerSubIfUnlocked(db, sub) {
  const subject = String(sub || "").trim();
  if (!subject) {
    return null;
  }
  const row = await db
    .prepare(`UPDATE sso_config SET owner_sub = ?1, updated_at = datetime('now')
      WHERE id = 1 AND (COALESCE(owner_sub, '') = '' OR owner_sub = ?1)
      RETURNING owner_sub AS ownerSub`)
    .bind(subject)
    .first();
  return row?.ownerSub ?? null;
}

/** 手動清除 owner_sub 鎖定（設定頁按鈕與 CLI reset-sub）。 */
export async function clearOwnerSub(db) {
  const result = await db
    .prepare("UPDATE sso_config SET owner_sub = '', updated_at = datetime('now') WHERE id = 1 AND owner_sub <> ''")
    .run();
  return (result?.meta?.changes ?? 0) > 0;
}

/**
 * 寫入（或建立）正式 SSO 設定，並同步 allowed_email 供舊版 Worker 回滾相容。
 * - clientSecret 留空代表沿用既有密文（已保存過 secret 時）
 * - owner_email 或 issuer（正規化後）任一變動 → 自動清除 owner_sub
 * @param {D1Database} db
 * @param {string} encryptionKey
 * @param {{ enabled:boolean, ownerEmail:string, issuer:string, clientId:string, clientSecret:string,
 *   redirectUrl:string, scopes:string, usernameClaim:string,
 *   authorizationEndpoint?:string, tokenEndpoint?:string, jwksUri?:string }} input
 */
export async function upsertSsoConfig(db, encryptionKey, input) {
  const previous = await readSsoConfigRow(db);
  const ownerEmail = String(input.ownerEmail || "").trim().toLowerCase();
  const issuer = String(input.issuer || "").trim();
  const clientId = String(input.clientId || "").trim();
  const redirectUrl = String(input.redirectUrl || "").trim();
  const scopes = String(input.scopes || DEFAULT_SCOPES).trim();
  const usernameClaim = String(input.usernameClaim || DEFAULT_USERNAME_CLAIM).trim();
  const enabled = input.enabled === true;

  const ownerEmailChanged = Boolean(previous) && previous.ownerEmail !== ownerEmail;
  const issuerChanged = Boolean(previous)
    && issuerComparisonKey(previous.issuer) !== issuerComparisonKey(issuer);
  const clearSub = ownerEmailChanged || issuerChanged;
  const subClearReason = ownerEmailChanged && issuerChanged
    ? "owner_email_and_issuer_changed"
    : ownerEmailChanged
      ? "owner_email_changed"
      : issuerChanged
        ? "issuer_changed"
        : "";

  let ciphertext = previous?.clientSecretCiphertext || "";
  let iv = previous?.clientSecretIv || "";
  if (input.clientSecret) {
    const encrypted = await encryptOidcClientSecret(input.clientSecret, encryptionKey);
    ciphertext = encrypted.clientSecretCiphertext;
    iv = encrypted.clientSecretIv;
  }
  if (!ciphertext || !iv) {
    throw new Error("Client secret 為必填");
  }

  const ownerSub = clearSub ? "" : (previous?.ownerSub || "");
  const authorizationEndpoint = String(input.authorizationEndpoint || "").trim();
  const tokenEndpoint = String(input.tokenEndpoint || "").trim();
  const jwksUri = String(input.jwksUri || "").trim();

  if (!previous) {
    await db
      .prepare(`INSERT INTO sso_config
        (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
         client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub,
         owner_email, scopes, username_claim, redirect_url)
        VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?8, ?11, ?12, ?13)`)
      .bind(
        issuer,
        authorizationEndpoint,
        tokenEndpoint,
        jwksUri,
        clientId,
        ciphertext,
        iv,
        ownerEmail,
        enabled ? 1 : 0,
        ownerSub,
        scopes,
        usernameClaim,
        redirectUrl,
      )
      .run();
  } else {
    await db
      .prepare(`UPDATE sso_config SET
        issuer = ?1, authorization_endpoint = ?2, token_endpoint = ?3, jwks_uri = ?4,
        client_id = ?5, client_secret_ciphertext = ?6, client_secret_iv = ?7,
        allowed_email = ?8, enabled = ?9, owner_sub = ?10, owner_email = ?8,
        scopes = ?11, username_claim = ?12, redirect_url = ?13, updated_at = datetime('now')
        WHERE id = 1`)
      .bind(
        issuer,
        authorizationEndpoint,
        tokenEndpoint,
        jwksUri,
        clientId,
        ciphertext,
        iv,
        ownerEmail,
        enabled ? 1 : 0,
        ownerSub,
        scopes,
        usernameClaim,
        redirectUrl,
      )
      .run();
  }

  return { clearSub, subClearReason };
}

/**
 * OOBE：把 pending_sso_setup 提升為正式設定（含新增欄位），並刪除 pending。
 * 僅在 sso_config 完全不存在時呼叫；INSERT 主鍵衝突代表已被其他請求搶先設定。
 * @param {D1Database} db
 * @param {string} encryptionKey
 * @param {{ issuer:string, clientId:string, clientSecret:string, allowedEmail:string,
 *   authorizationEndpoint?:string, tokenEndpoint?:string, jwksUri?:string }} pending
 */
export async function activatePendingSsoConfig(db, encryptionKey, pending, pendingId) {
  const encrypted = await encryptOidcClientSecret(pending.clientSecret, encryptionKey);
  const ownerEmail = String(pending.allowedEmail || "").trim().toLowerCase();
  try {
    await db.batch([
      db.prepare(`INSERT INTO sso_config
        (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
         client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub,
         owner_email, scopes, username_claim, redirect_url)
        VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 1, '', ?8,
          'openid profile email', 'preferred_username', '')`)
        .bind(
          pending.issuer,
          String(pending.authorizationEndpoint || ""),
          String(pending.tokenEndpoint || ""),
          String(pending.jwksUri || ""),
          pending.clientId,
          encrypted.clientSecretCiphertext,
          encrypted.clientSecretIv,
          ownerEmail,
        ),
      db.prepare("DELETE FROM pending_sso_setup WHERE id = ?1").bind(pendingId),
    ]);
    return true;
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE")) {
      return false;
    }
    throw error;
  }
}

/**
 * 寫入單次 OIDC state（TTL 10 分鐘），並順手清理已過期列。
 * 只存 state 的 SHA-256；pendingId 僅 OOBE 使用，不存任何設定快照。
 */
export async function saveOidcAuthState(db, input) {
  const now = Number(input.now ?? Date.now());
  const ttlMs = Number(input.ttlMs ?? 10 * 60 * 1000);
  await db.batch([
    db.prepare("DELETE FROM oidc_auth_states WHERE expires_at <= ?1").bind(now),
    db.prepare(`INSERT INTO oidc_auth_states
      (state_hash, nonce, code_verifier, next_path, pending_id, created_at, expires_at)
      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)`)
      .bind(
        input.stateHash,
        input.nonce,
        input.codeVerifier,
        input.nextPath || "/",
        input.pendingId || "",
        now,
        now + ttlMs,
      ),
  ]);
}

/**
 * 原子單次消費 state：DELETE ... RETURNING 一步取出即刪除，
 * 重放（第二次呼叫）必然回 null；過期列也回 null。
 */
export async function consumeOidcAuthState(db, stateHash, now = Date.now()) {
  const row = await db
    .prepare(`DELETE FROM oidc_auth_states WHERE state_hash = ?1
      RETURNING nonce, code_verifier AS codeVerifier, next_path AS nextPath,
        pending_id AS pendingId, expires_at AS expiresAt`)
    .bind(stateHash)
    .first();
  if (!row) {
    return null;
  }
  if (Number(row.expiresAt) <= now) {
    return null;
  }
  return row;
}

/**
 * 寫入認證審計（非機密摘要）。審計失敗不可影響登入流程，因此吞掉錯誤。
 * @returns {Promise<boolean>}
 */
export async function appendAuthAudit(db, entry) {
  try {
    await db
      .prepare(`INSERT INTO auth_audit_log
        (created_at, level, event, ip, auth_method, email, detail_json)
        VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)`)
      .bind(
        Number(entry.now ?? Date.now()),
        entry.level || "info",
        entry.event,
        String(entry.ip || ""),
        String(entry.authMethod || ""),
        String(entry.email || ""),
        JSON.stringify(entry.detail || {}),
      )
      .run();
    return true;
  } catch {
    return false;
  }
}
