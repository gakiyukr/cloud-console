// D1 資料存取層：所有 SQL 集中於此，路由檔只呼叫這些函式。
// 慣例：每個函式的第一個參數都是 D1 binding（env.DB），
// 不在模組內持有任何連線狀態，以符合 Workers 每請求注入的模式。
import {
  decryptOidcClientSecret,
  decryptPendingOidcClientSecret,
  encryptOidcClientSecret,
  encryptPendingOidcClientSecret,
} from "./credential-crypto.js";

// ─── 機器清單 ───────────────────────────────────────────────

/**
 * 取得受管機器（依新增順序）。可依平台篩選（"ec2" | "lightsail"），
 * 省略時回傳全部——分享連結管理頁需要跨平台清單。
 * @param {D1Database} db
 * @param {"ec2" | "lightsail" | null} [platform]
 * @returns {Promise<Array<{id:number, awsAccountId:number|null, region:string, instanceId:string, name:string, platform:string, isWavelength:boolean, createdAt:string}>>}
 */
export async function listMachines(db, platform = null) {
  const base = "SELECT id, aws_account_id AS awsAccountId, region, instance_id AS instanceId, name, platform, is_wavelength AS isWavelength, created_at AS createdAt FROM machines";
  const statement = platform
    ? db.prepare(`${base} WHERE platform = ?1 ORDER BY id`).bind(platform)
    : db.prepare(`${base} ORDER BY id`);
  const { results } = await statement.all();
  // is_wavelength 以 0/1 儲存，統一在此轉為布林，避免各呼叫端重複轉換
  return results.map((row) => ({ ...row, isWavelength: Boolean(row.isWavelength) }));
}

/**
 * 新增機器；同一 (region, instanceId) 重複時回 null 而非拋錯，
 * 讓路由層能回應 409 語意而不需解析 SQLite 錯誤字串。
 * @returns {Promise<{id:number}|null>} null 表示已存在
 */
export async function createMachine(db, { awsAccountId = /** @type {number|null} */ (null), region, instanceId, name, isWavelength, platform = "ec2" }) {
  try {
    const result = await db
      .prepare("INSERT INTO machines (aws_account_id, region, instance_id, name, is_wavelength, platform) VALUES (?1, ?2, ?3, ?4, ?5, ?6)")
      .bind(awsAccountId, region, instanceId, name, isWavelength ? 1 : 0, platform)
      .run();
    return { id: result.meta.last_row_id };
  } catch (error) {
    // D1 的 UNIQUE 衝突訊息含 "UNIQUE constraint failed"
    if (String(error?.message || error).includes("UNIQUE")) {
      return null;
    }
    throw error;
  }
}

/** 依主鍵取得單一機器；不存在回 null。 */
export async function getMachineById(db, id) {
  const row = await db
    .prepare("SELECT id, aws_account_id AS awsAccountId, region, instance_id AS instanceId, name, platform, is_wavelength AS isWavelength FROM machines WHERE id = ?1")
    .bind(id)
    .first();
  return row ? { ...row, isWavelength: Boolean(row.isWavelength) } : null;
}

/** 移除機器；同時清理分享連結的綁定關聯，回傳是否確實刪除任一列。 */
export async function deleteMachine(db, id) {
  const results = await db.batch([
    db.prepare("DELETE FROM share_link_machines WHERE machine_id = ?1").bind(id),
    db.prepare("DELETE FROM machines WHERE id = ?1").bind(id),
  ]);
  return (results[1].meta.changes ?? 0) > 0;
}

// ─── SSH 公鑰庫 ─────────────────────────────────────────────

/**
 * 取得全部登入用 SSH 公鑰（依新增順序）。
 * @param {D1Database} db
 * @returns {Promise<Array<{id:number, label:string, publicKey:string, createdAt:string}>>}
 */
export async function listSshPublicKeys(db) {
  const { results } = await db
    .prepare("SELECT id, label, public_key AS publicKey, created_at AS createdAt FROM ssh_public_keys ORDER BY id")
    .all();
  return results;
}

/** 依主鍵取得單一公鑰；不存在回 null。部署流程解析 ssh_key_id 時使用。 */
export async function getSshPublicKeyById(db, id) {
  return await db
    .prepare("SELECT id, label, public_key AS publicKey FROM ssh_public_keys WHERE id = ?1")
    .bind(id)
    .first() ?? null;
}

/**
 * 新增公鑰；同一 public_key 重複時回 null 而非拋錯，
 * 讓路由層能回應 409 語意而不需解析 SQLite 錯誤字串。
 * @returns {Promise<{id:number}|null>} null 表示已存在
 */
export async function createSshPublicKey(db, { label, publicKey }) {
  try {
    const result = await db
      .prepare("INSERT INTO ssh_public_keys (label, public_key) VALUES (?1, ?2)")
      .bind(label, publicKey)
      .run();
    return { id: result.meta.last_row_id };
  } catch (error) {
    // D1 的 UNIQUE 衝突訊息含 "UNIQUE constraint failed"
    if (String(error?.message || error).includes("UNIQUE")) {
      return null;
    }
    throw error;
  }
}

/** 移除公鑰；回傳是否確實刪除任一列。 */
export async function deleteSshPublicKey(db, id) {
  const result = await db.prepare("DELETE FROM ssh_public_keys WHERE id = ?1").bind(id).run();
  return (result.meta.changes ?? 0) > 0;
}

// ─── 操作日誌 ───────────────────────────────────────────────

/**
 * @typedef {object} OperationLogEntry
 * @property {string} action
 * @property {string | null | undefined} [region]
 * @property {string | null | undefined} [instanceId]
 * @property {string} status
 * @property {unknown} [detail]
 * @property {number | null} [awsAccountId]
 * @property {number | null} [ociAccountId]
 * @property {string | null | undefined} [displayName]
 */

/**
 * 寫入一筆操作日誌。detail 接受任意值：字串直接存入，
 * 其他型別序列化為 JSON；null/undefined 存 NULL。
 * 寫入失敗不應中斷主流程，由呼叫端決定是否另行處理，
 * 因此此函式僅在資料庫層拋錯時向上傳遞（呼叫端以 catch 吞掉）。
 * @param {any} db
 * @param {OperationLogEntry} entry
 */
export async function appendOperationLog(db, entry) {
  const {
    action,
    region = null,
    instanceId = null,
    status,
    detail = null,
    awsAccountId = null,
    ociAccountId = null,
    displayName = null,
  } = entry;
  const serialized = detail === null || detail === undefined
    ? null
    : (typeof detail === "string" ? detail : JSON.stringify(detail));
  await db
    .prepare("INSERT INTO operation_log (aws_account_id, oci_account_id, action, region, instance_id, display_name, status, detail) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)")
    .bind(awsAccountId, ociAccountId, action, region, instanceId, displayName, status, serialized)
    .run();
}

/**
 * @typedef {object} OperationLogQuery
 * @property {string} [action]
 * @property {string} [status]
 * @property {number | string} [limit]
 * @property {number | string} [awsAccountId]
 */

/**
 * 查詢操作日誌（新→舊）。
 * @param {any} db
 * @param {OperationLogQuery} [options] 可選篩選條件
 */
export async function listOperationLogs(db, options = {}) {
  const { action, status, awsAccountId, ociAccountId, limit = 200 } = options;
  const conditions = [];
  const bindings = [];
  if (action) {
    conditions.push("action = ?");
    bindings.push(action);
  }
  if (status) {
    conditions.push("status = ?");
    bindings.push(status);
  }
  if (awsAccountId) {
    conditions.push("aws_account_id = ?");
    bindings.push(Number(awsAccountId));
  }
  if (ociAccountId) {
    conditions.push("oci_account_id = ?");
    bindings.push(Number(ociAccountId));
  }
  const whereSql = conditions.length ? ` WHERE ${conditions.join(" AND ")}` : "";
  const numericLimit = Number(limit);
  const safeLimit = Number.isFinite(numericLimit) && numericLimit >= 1
    ? Math.min(Math.trunc(numericLimit), 1000)
    : 200;
  bindings.push(safeLimit);
  const { results } = await db
    .prepare(`SELECT id, aws_account_id AS awsAccountId, oci_account_id AS ociAccountId, created_at AS createdAt, action, region, instance_id AS instanceId, display_name AS displayName, status, detail FROM operation_log${whereSql} ORDER BY id DESC LIMIT ?`)
    .bind(...bindings)
    .all();
  return results;
}

// ─── AWS 帳號 ───────────────────────────────────────────────────────────────

const ACCOUNT_COLUMNS = "id, name, credential_ciphertext AS credentialCiphertext, credential_iv AS credentialIv, access_key_hint AS accessKeyHint, encryption_key_version AS encryptionKeyVersion, enabled, is_default AS isDefault, proxy_id AS proxyId, last_verified_at AS lastVerifiedAt, created_at AS createdAt, updated_at AS updatedAt";

function normalizeAccount(row) {
  return row ? { ...row, enabled: Boolean(row.enabled), isDefault: Boolean(row.isDefault), proxyId: row.proxyId ? Number(row.proxyId) : null } : null;
}

export async function listAwsAccounts(db) {
  const { results } = await db.prepare(`SELECT ${ACCOUNT_COLUMNS} FROM aws_accounts ORDER BY id`).all();
  return results.map(normalizeAccount);
}

export async function getAwsAccountById(db, id) {
  return normalizeAccount(await db.prepare(`SELECT ${ACCOUNT_COLUMNS} FROM aws_accounts WHERE id = ?1`).bind(id).first());
}

export async function getDefaultAwsAccount(db) {
  return normalizeAccount(await db.prepare(`SELECT ${ACCOUNT_COLUMNS} FROM aws_accounts WHERE is_default = 1`).first());
}

export async function createAwsAccount(db, account) {
  const existing = await listAwsAccounts(db);
  if (existing.length === 0 && account.enabled === false)
    throw new Error("第一個 AWS 帳號必須保持啟用");
  if (existing.some(item => item.name === account.name))
    return null;
  const isDefault = account.isDefault || existing.length === 0;
  if (isDefault)
    await db.prepare("UPDATE aws_accounts SET is_default = 0, updated_at = datetime('now') WHERE is_default = 1").run();
  const proxyId = account.proxyId ? Number(account.proxyId) : null;
  try {
    const result = await db.prepare(`INSERT INTO aws_accounts
      (name, credential_ciphertext, credential_iv, access_key_hint, encryption_key_version, enabled, is_default, proxy_id)
      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`)
      .bind(account.name, account.credentialCiphertext, account.credentialIv, account.accessKeyHint, account.encryptionKeyVersion, account.enabled === false ? 0 : 1, isDefault ? 1 : 0, proxyId)
      .run();
    const id = result.meta.last_row_id;
    if (existing.length === 0) {
      await db.prepare("UPDATE machines SET aws_account_id = ?1 WHERE aws_account_id IS NULL").bind(id).run();
    }
    return getAwsAccountById(db, id);
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE"))
      return null;
    throw error;
  }
}

export async function updateAwsAccount(db, id, account) {
  const existing = await listAwsAccounts(db);
  const current = existing.find(item => item.id === id);
  if (existing.some(item => item.id !== id && item.name === account.name))
    return null;
  if (account.isDefault)
    await db.prepare("UPDATE aws_accounts SET is_default = 0, updated_at = datetime('now') WHERE is_default = 1").run();
  const proxyId = account.proxyId !== undefined ? (account.proxyId ? Number(account.proxyId) : null) : (current?.proxyId ?? null);
  const result = await db.prepare(`UPDATE aws_accounts SET
    name = ?2, credential_ciphertext = ?3, credential_iv = ?4, access_key_hint = ?5,
    encryption_key_version = ?6, enabled = ?7, is_default = ?8, proxy_id = ?9, updated_at = datetime('now')
    WHERE id = ?1`)
    .bind(id, account.name, account.credentialCiphertext, account.credentialIv, account.accessKeyHint, account.encryptionKeyVersion, account.enabled ? 1 : 0, account.isDefault ? 1 : 0, proxyId)
    .run();
  return (result.meta.changes ?? 0) > 0 ? getAwsAccountById(db, id) : null;
}

export async function markAwsAccountVerified(db, id) {
  await db.prepare("UPDATE aws_accounts SET last_verified_at = datetime('now'), updated_at = datetime('now') WHERE id = ?1").bind(id).run();
}

async function countMachinesForAwsAccount(db, id) {
  const { results } = await db.prepare("SELECT id FROM machines WHERE aws_account_id = ?1").bind(id).all();
  return results.length;
}

export async function deleteAwsAccount(db, id) {
  if (await countMachinesForAwsAccount(db, id))
    return { deleted: false, reason: "in_use" };
  const account = await getAwsAccountById(db, id);
  if (!account)
    return { deleted: false, reason: "not_found" };
  const result = await db.batch([
    db.prepare("DELETE FROM account_regions WHERE aws_account_id = ?1").bind(id),
    db.prepare("DELETE FROM aws_accounts WHERE id = ?1").bind(id),
  ]);
  if (account.isDefault) {
    const next = (await listAwsAccounts(db)).find(item => item.enabled);
    if (next)
      await db.prepare("UPDATE aws_accounts SET is_default = 1, updated_at = datetime('now') WHERE id = ?1").bind(next.id).run();
  }
  return { deleted: (result[1].meta.changes ?? 0) > 0 };
}

// ─── 帳號區域快取 ───────────────────────────────────────────

/**
 * 讀取帳號的快取區域（依平台）；無快取回空陣列，由呼叫端決定是否回填。
 * @param {D1Database} db
 * @param {number} accountId
 * @param {"ec2" | "lightsail"} platform
 * @returns {Promise<string[]>}
 */
export async function listCachedRegions(db, accountId, platform) {
  const { results } = await db
    .prepare("SELECT region FROM account_regions WHERE aws_account_id = ?1 AND platform = ?2 ORDER BY region")
    .bind(accountId, platform)
    .all();
  return results.map(row => row.region);
}

/** 整批替換帳號的平台區域快取（刪除全部後重寫，冪等）。 */
export async function replaceCachedRegions(db, accountId, platform, regions) {
  const cleaned = [...new Set(regions.filter(Boolean))].sort();
  const statements = [
    db.prepare("DELETE FROM account_regions WHERE aws_account_id = ?1 AND platform = ?2").bind(accountId, platform),
    ...cleaned.map(region =>
      db.prepare("INSERT INTO account_regions (aws_account_id, platform, region) VALUES (?1, ?2, ?3)")
        .bind(accountId, platform, region)),
  ];
  // 空清單時只有 DELETE，仍需批次以保持原子性
  await db.batch(statements);
  return cleaned.length;
}

/** 併入單一區域（開通區域成功後）；已存在時靜默略過。 */
export async function addCachedRegion(db, accountId, platform, region) {
  await db
    .prepare("INSERT OR IGNORE INTO account_regions (aws_account_id, platform, region) VALUES (?1, ?2, ?3)")
    .bind(accountId, platform, region)
    .run();
}

// ─── OCI 帳號已訂閱區域快取 ─────────────────────────────────

/**
 * 讀取 OCI 帳號的快取訂閱區域；無快取回空陣列，由呼叫端決定是否回填。
 * @param {D1Database} db
 * @param {number} accountId
 * @returns {Promise<Array<{ region: string, regionKey: string, isHomeRegion: boolean, status: string }>>}
 */
export async function listCachedOciRegions(db, accountId) {
  const { results } = await db
    .prepare("SELECT region, region_key AS regionKey, is_home_region AS isHomeRegion, status FROM oci_account_regions WHERE oci_account_id = ?1 ORDER BY region")
    .bind(accountId)
    .all();
  return results.map(row => ({
    region: String(row.region),
    regionKey: String(row.regionKey),
    isHomeRegion: Boolean(row.isHomeRegion),
    status: String(row.status),
  }));
}

/** 整批替換 OCI 帳號的訂閱區域快取（刪除全部後重寫，冪等、原子）。 */
export async function replaceCachedOciRegions(db, accountId, subscriptions) {
  const seen = new Set();
  const cleaned = [];
  for (const item of subscriptions) {
    if (!item?.region || seen.has(item.region)) continue;
    seen.add(item.region);
    cleaned.push(item);
  }
  const statements = [
    db.prepare("DELETE FROM oci_account_regions WHERE oci_account_id = ?1").bind(accountId),
    ...cleaned.map(sub =>
      db.prepare("INSERT INTO oci_account_regions (oci_account_id, region, region_key, is_home_region, status) VALUES (?1, ?2, ?3, ?4, ?5)")
        .bind(accountId, sub.region, sub.regionKey || "", sub.isHomeRegion ? 1 : 0, sub.status || "READY")),
  ];
  // 空清單時只有 DELETE，仍需批次以保持原子性
  await db.batch(statements);
  return cleaned.length;
}

// ─── OCI 執行個體清單快取 ───────────────────────────────────

const OCI_INSTANCE_CACHE_COLUMNS = "region, instance_id AS id, display_name AS displayName, lifecycle_state AS lifecycleState, shape, availability_domain AS availabilityDomain, time_created AS timeCreated, public_ip AS publicIp, ipv6_address AS ipv6Address, cached_at AS cachedAt";

/**
 * 讀取 OCI 機器清單快取；可依 region 篩選。
 * @param {D1Database} db
 * @param {number} accountId
 * @param {{ region?: string }} [options]
 * @returns {Promise<Array<Record<string, unknown>>>}
 */
export async function listCachedOciInstances(db, accountId, options = {}) {
  const base = `SELECT ${OCI_INSTANCE_CACHE_COLUMNS} FROM oci_instance_cache WHERE oci_account_id = ?1`;
  const statement = options.region
    ? db.prepare(`${base} AND region = ?2 ORDER BY time_created DESC`).bind(accountId, options.region)
    : db.prepare(`${base} ORDER BY time_created DESC`).bind(accountId);
  const { results } = await statement.all();
  return (results || []).map(row => ({ ...row }));
}

/** 快取最後同步時間（該帳號最新一筆）；無資料回 null。 */
export async function getOciInstancesCacheTime(db, accountId) {
  const row = await db
    .prepare("SELECT MAX(cached_at) AS cachedAt FROM oci_instance_cache WHERE oci_account_id = ?1")
    .bind(accountId)
    .first();
  return row?.cachedAt ? String(row.cachedAt) : null;
}

/**
 * 以本次同步結果整批替換帳號的機器快取（原子批次）。
 * OCI 側已刪除的機器不會留下殘影。
 * 指定 options.region 時只替換該區域（多區域帳號逐區刷新），未指定時整帳號替換。
 * @param {D1Database} db
 * @param {number} accountId
 * @param {Array<Record<string, unknown>>} instances
 * @param {{ region?: string }} [options]
 */
export async function replaceCachedOciInstances(db, accountId, instances, options = {}) {
  const region = options.region ? String(options.region) : "";
  const seen = new Set();
  const rows = [];
  for (const item of instances) {
    const id = String(item?.id || "");
    if (!id || seen.has(id)) continue;
    seen.add(id);
    rows.push(item);
  }
  const statements = [
    region
      ? db.prepare("DELETE FROM oci_instance_cache WHERE oci_account_id = ?1 AND region = ?2").bind(accountId, region)
      : db.prepare("DELETE FROM oci_instance_cache WHERE oci_account_id = ?1").bind(accountId),
    ...rows.map(item =>
      db.prepare(`INSERT INTO oci_instance_cache
        (oci_account_id, region, instance_id, display_name, lifecycle_state, shape,
         availability_domain, time_created, public_ip, ipv6_address, cached_at)
        VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, datetime('now'))`)
        .bind(
          accountId,
          String(item.region || region || ""),
          String(item.id),
          String(item.displayName || ""),
          String(item.lifecycleState || ""),
          String(item.shape || ""),
          String(item.availabilityDomain || ""),
          item.timeCreated ? String(item.timeCreated) : null,
          item.publicIp ? String(item.publicIp) : null,
          item.ipv6Address ? String(item.ipv6Address) : null,
        )),
  ];
  await db.batch(statements);
  return rows.length;
}

// ─── DDNS 綁定 ─────────────────────────────────────────────

/**
 * 聚合各機器的 DDNS 綁定 FQDN（多值），供機器清單顯示。
 * @param {D1Database} db
 * @returns {Promise<Map<number, string[]>>} machineId → FQDN 清單
 */
/** @returns {Promise<Map<number, string[]>>} */
export async function getMachinesDdnsMap(db) {
  const { results } = await db
    .prepare(`SELECT b.machine_id AS machineId, b.prefix || '.' || d.zone_name AS fqdn
      FROM ddns_bindings b
      JOIN ddns_domains d ON d.id = b.domain_id
      ORDER BY b.id`)
    .all();
  const map = new Map();
  for (const row of results) {
    const list = map.get(Number(row.machineId)) || [];
    list.push(String(row.fqdn));
    map.set(Number(row.machineId), list);
  }
  return map;
}


// ─── 分享連結（對外一鍵換 IP） ─────────────────────────────

const SHARE_LINK_COLUMNS = "id, name, token, cooldown_minutes AS cooldownMinutes, daily_limit AS dailyLimit, enabled, created_at AS createdAt, updated_at AS updatedAt, last_used_at AS lastUsedAt";

function normalizeShareLink(row) {
  return row ? { ...row, enabled: Boolean(row.enabled) } : null;
}

/** 讀取連結綁定的 OCI 執行個體（含最後觸發時間）。 */
async function listShareLinkOciTargets(db, shareLinkId) {
  const { results } = await db
    .prepare(`SELECT id, oci_account_id AS ociAccountId, region, instance_id AS instanceId,
        display_name AS displayName, last_triggered_at AS lastTriggeredAt
      FROM share_link_oci_targets WHERE share_link_id = ?1 ORDER BY id`)
    .bind(shareLinkId)
    .all();
  return results;
}

/** 依主鍵取得單一連結與其綁定機器；不存在回 null。 */
export async function getShareLinkById(db, id) {
  const row = await db
    .prepare(`SELECT ${SHARE_LINK_COLUMNS} FROM share_links WHERE id = ?1`)
    .bind(id)
    .first();
  if (!row) {
    return null;
  }
  const link = normalizeShareLink(row);
  const { results } = await db
    .prepare(`SELECT sm.machine_id AS id, COALESCE(NULLIF(m.name, ''), m.instance_id) AS name, m.instance_id AS instanceId, m.region, sm.last_triggered_at AS lastTriggeredAt
      FROM share_link_machines sm
      JOIN machines m ON m.id = sm.machine_id
      WHERE sm.share_link_id = ?1
      ORDER BY sm.machine_id`)
    .bind(link.id)
    .all();
  const ociTargets = await listShareLinkOciTargets(db, link.id);
  return { ...link, machines: results, ociTargets };
}

/**
 * 依 token 取得連結與其綁定機器（含各機器的最後觸發時間）。
 * token 是 URL 即憑證，以明文比對 UNIQUE 索引；不存在回 null。
 * @returns {Promise<{id:number, name:string, token:string, cooldownMinutes:number,
 *   dailyLimit:number, enabled:boolean, createdAt:string, updatedAt:string, lastUsedAt:string|null,
 *   machines:Array<{id:number, name:string, region:string, lastTriggeredAt:number|null}>,
 *   ociTargets:Array<{id:number, ociAccountId:number, region:string, instanceId:string, displayName:string, lastTriggeredAt:number|null}>}|null>}
 */
export async function getShareLinkByToken(db, token) {
  if (!token) {
    return null;
  }
  const row = await db
    .prepare(`SELECT ${SHARE_LINK_COLUMNS} FROM share_links WHERE token = ?1`)
    .bind(token)
    .first();
  if (!row) {
    return null;
  }
  const link = normalizeShareLink(row);
  const { results } = await db
    .prepare(`SELECT sm.machine_id AS id, COALESCE(NULLIF(m.name, ''), m.instance_id) AS name, m.instance_id AS instanceId, m.region, sm.last_triggered_at AS lastTriggeredAt
      FROM share_link_machines sm
      JOIN machines m ON m.id = sm.machine_id
      WHERE sm.share_link_id = ?1
      ORDER BY sm.machine_id`)
    .bind(link.id)
    .all();
  const ociTargets = await listShareLinkOciTargets(db, link.id);
  return { ...link, machines: results, ociTargets };
}

/**
 * 取得全部分享連結，每條附帶綁定機器的名稱、地區與今日已用配額（管理頁顯示用）。
 * @param {D1Database} db
 * @param {string} [day] 當日日期字串（shareQuotaDay()）；省略則不附 dailyUsed
 */
export async function listShareLinks(db, day = null) {
  const { results } = await db
    .prepare(`SELECT ${SHARE_LINK_COLUMNS} FROM share_links ORDER BY id`)
    .all();
  const usageMap = new Map();
  if (day) {
    const { results: usage } = await db
      .prepare("SELECT share_link_id AS shareLinkId, count FROM share_link_daily_usage WHERE day = ?1")
      .bind(day)
      .all();
    for (const row of usage) {
      usageMap.set(Number(row.shareLinkId), Number(row.count));
    }
  }
  const { results: bindings } = await db
    .prepare(`SELECT share_link_id AS shareLinkId, sm.machine_id AS id,
      COALESCE(NULLIF(m.name, ''), m.instance_id) AS name, m.instance_id AS instanceId, m.region
      FROM share_link_machines sm
      JOIN machines m ON m.id = sm.machine_id
      ORDER BY sm.machine_id`)
    .all();
  const { results: ociBindings } = await db
    .prepare(`SELECT share_link_id AS shareLinkId, id, oci_account_id AS ociAccountId, region,
        instance_id AS instanceId, display_name AS displayName
      FROM share_link_oci_targets ORDER BY id`)
    .all();
  return results.map((link) => ({
    ...normalizeShareLink(link),
    ...(day ? { dailyUsed: usageMap.get(link.id) || 0 } : {}),
    machines: bindings
      .filter(binding => binding.shareLinkId === link.id)
      .map(({ id, name, region, instanceId }) => ({ id, name, region, instanceId })),
    ociTargets: ociBindings
      .filter(binding => binding.shareLinkId === link.id)
      .map(target => ({
        id: target.id,
        ociAccountId: target.ociAccountId,
        region: target.region,
        instanceId: target.instanceId,
        displayName: target.displayName,
      })),
  }));
}

/** 寫入或更新連結與機器的綁定關聯；保留既有機器的最後觸發時間。 */
export async function setShareLinkMachines(db, shareLinkId, machineIds) {
  if (machineIds.length === 0) {
    await db.prepare("DELETE FROM share_link_machines WHERE share_link_id = ?1").bind(shareLinkId).run();
    return;
  }
  const placeholders = machineIds.map((_, index) => `?${index + 2}`).join(", ");
  await db
    .prepare(`DELETE FROM share_link_machines WHERE share_link_id = ?1 AND machine_id NOT IN (${placeholders})`)
    .bind(shareLinkId, ...machineIds)
    .run();
  await db.batch(
    machineIds.map(machineId =>
      db.prepare("INSERT OR IGNORE INTO share_link_machines (share_link_id, machine_id) VALUES (?1, ?2)")
        .bind(shareLinkId, machineId),
    ),
  );
}

/**
 * 寫入或更新連結與 OCI 執行個體的綁定關聯；保留既有目標的 last_triggered_at。
 * @param {D1Database} db
 * @param {number} shareLinkId
 * @param {Array<{ accountId:number, region:string, instanceId:string, displayName?:string }>} targets
 */
export async function setShareLinkOciTargets(db, shareLinkId, targets) {
  const { results: existing } = await db
    .prepare("SELECT id, oci_account_id AS ociAccountId, region, instance_id AS instanceId FROM share_link_oci_targets WHERE share_link_id = ?1")
    .bind(shareLinkId)
    .all();
  const wanted = new Set(targets.map(target => `${target.accountId}|${target.region}|${target.instanceId}`));
  const statements = existing
    .filter(row => !wanted.has(`${row.ociAccountId}|${row.region}|${row.instanceId}`))
    .map(row => db.prepare("DELETE FROM share_link_oci_targets WHERE id = ?1").bind(row.id));
  for (const target of targets) {
    statements.push(
      db.prepare(`INSERT INTO share_link_oci_targets (share_link_id, oci_account_id, region, instance_id, display_name)
        VALUES (?1, ?2, ?3, ?4, ?5)
        ON CONFLICT(share_link_id, oci_account_id, region, instance_id)
        DO UPDATE SET display_name = excluded.display_name`)
        .bind(shareLinkId, target.accountId, target.region, target.instanceId, String(target.displayName || "")),
    );
  }
  if (statements.length > 0) {
    await db.batch(statements);
  }
}

/** 寫入連結與機器的綁定關聯（呼叫端已確保機器存在）。 */
async function bindShareLinkMachines(db, shareLinkId, machineIds) {
  if (machineIds.length === 0) {
    return;
  }
  await db.batch(machineIds.map(machineId =>
    db.prepare("INSERT INTO share_link_machines (share_link_id, machine_id) VALUES (?1, ?2)")
      .bind(shareLinkId, machineId)));
}

/**
 * 建立連結；token 撞 UNIQUE 時回 null（呼叫端回 409/500 語意）。
 * @param {D1Database} db
 * @param {{ name: string, token: string, cooldownMinutes: number, machineIds: number[], ociTargets?: Array<{ accountId:number, region:string, instanceId:string, displayName?:string }>, dailyLimit?: number }} params
 * @returns {Promise<{id:number}|null>}
 */
export async function createShareLink(db, { name, token, cooldownMinutes, machineIds, ociTargets = [], dailyLimit = 0 }) {
  try {
    const result = await db
      .prepare("INSERT INTO share_links (name, token, cooldown_minutes, daily_limit) VALUES (?1, ?2, ?3, ?4)")
      .bind(name, token, cooldownMinutes, dailyLimit)
      .run();
    const id = result.meta.last_row_id;
    await bindShareLinkMachines(db, id, machineIds);
    await setShareLinkOciTargets(db, id, ociTargets);
    return { id };
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE")) {
      return null;
    }
    throw error;
  }
}

/**
 * 部分更新連結；僅更新有提供的欄位。回傳更新後的連結，不存在回 null。
 * @param {{ name?: string, cooldownMinutes?: number, enabled?: boolean, machineIds?: number[], ociTargets?: Array<{ accountId:number, region:string, instanceId:string, displayName?:string }>, dailyLimit?: number }} updates
 */
export async function updateShareLink(db, id, updates) {
  const sets = [];
  const bindings = [];
  if (updates.name !== undefined) {
    sets.push("name = ?");
    bindings.push(updates.name);
  }
  if (updates.cooldownMinutes !== undefined) {
    sets.push("cooldown_minutes = ?");
    bindings.push(updates.cooldownMinutes);
  }
  if (updates.dailyLimit !== undefined) {
    sets.push("daily_limit = ?");
    bindings.push(updates.dailyLimit);
  }
  if (updates.enabled !== undefined) {
    sets.push("enabled = ?");
    bindings.push(updates.enabled ? 1 : 0);
  }
  if (sets.length > 0) {
    sets.push("updated_at = datetime('now')");
    await db
      .prepare(`UPDATE share_links SET ${sets.join(", ")} WHERE id = ?`)
      .bind(...bindings, id)
      .run();
  }
  if (Array.isArray(updates.machineIds)) {
    await setShareLinkMachines(db, id, updates.machineIds);
    await db.prepare("UPDATE share_links SET updated_at = datetime('now') WHERE id = ?1").bind(id).run();
  }
  if (Array.isArray(updates.ociTargets)) {
    await setShareLinkOciTargets(db, id, updates.ociTargets);
    await db.prepare("UPDATE share_links SET updated_at = datetime('now') WHERE id = ?1").bind(id).run();
  }
  return getShareLinkById(db, id);
}

/** 刪除連結與其綁定關聯；回傳是否確實刪除任一列。 */
export async function deleteShareLink(db, id) {
  const results = await db.batch([
    db.prepare("DELETE FROM share_link_oci_targets WHERE share_link_id = ?1").bind(id),
    db.prepare("DELETE FROM share_link_machines WHERE share_link_id = ?1").bind(id),
    db.prepare("DELETE FROM share_links WHERE id = ?1").bind(id),
  ]);
  return (results[2].meta.changes ?? 0) > 0;
}

/**
 * 以條件式 UPDATE 原子搶取「連結×機器」的換 IP 觸發權：
 * cooldownMs 為 0（不限）或 last_triggered_at 已超過冷卻期時才會更新成功。
 * 回傳 false 表示綁定不存在、冷卻中，或已被併發請求搶走。
 */
export async function claimShareRotation(db, shareLinkId, machineId, now, cooldownMs) {
  const result = await db
    .prepare(`UPDATE share_link_machines SET last_triggered_at = ?3
      WHERE share_link_id = ?1 AND machine_id = ?2
        AND (?4 <= 0 OR last_triggered_at IS NULL OR last_triggered_at <= ?3 - ?4)`)
    .bind(shareLinkId, machineId, now, cooldownMs)
    .run();
  return (result.meta.changes ?? 0) > 0;
}

/** 讀取單一綁定關聯（搶鎖失敗時計算剩餘冷卻用）；不存在回 null。 */
export async function getShareLinkMachineBinding(db, shareLinkId, machineId) {
  return await db
    .prepare("SELECT share_link_id AS shareLinkId, machine_id AS machineId, last_triggered_at AS lastTriggeredAt FROM share_link_machines WHERE share_link_id = ?1 AND machine_id = ?2")
    .bind(shareLinkId, machineId)
    .first() ?? null;
}

/**
 * 原子搶取「連結×OCI 執行個體」的換 IP 觸發權（語意同 claimShareRotation）。
 */
export async function claimShareOciRotation(db, shareLinkId, targetId, now, cooldownMs) {
  const result = await db
    .prepare(`UPDATE share_link_oci_targets SET last_triggered_at = ?3
      WHERE share_link_id = ?1 AND id = ?2
        AND (?4 <= 0 OR last_triggered_at IS NULL OR last_triggered_at <= ?3 - ?4)`)
    .bind(shareLinkId, targetId, now, cooldownMs)
    .run();
  return (result.meta.changes ?? 0) > 0;
}

/** 讀取單一 OCI 綁定關聯（搶鎖失敗時計算剩餘冷卻用）；不存在回 null。 */
export async function getShareLinkOciTargetBinding(db, shareLinkId, targetId) {
  return await db
    .prepare("SELECT id, last_triggered_at AS lastTriggeredAt FROM share_link_oci_targets WHERE share_link_id = ?1 AND id = ?2")
    .bind(shareLinkId, targetId)
    .first() ?? null;
}

/** 觸發換 IP 後更新連結的最後使用時間。 */
export async function touchShareLinkUsed(db, id) {
  await db.prepare("UPDATE share_links SET last_used_at = datetime('now') WHERE id = ?1").bind(id).run();
}

// ─── 分享連結每日配額 ──────────────────────────────────────

/** 台灣時間（UTC+8）的今日日期字串，作為每日配額的邊界。 */
export function shareQuotaDay(now = Date.now()) {
  return new Date(now + 8 * 3_600_000).toISOString().slice(0, 10);
}

/**
 * 原子搶取每日配額：成功回 { claimed: true, used }；配額滿回 { claimed: false, used }。
 * 單條 UPSERT + 條件 + RETURNING，併發安全。
 * @param {D1Database} db
 * @param {number} shareLinkId
 * @param {string} day shareQuotaDay() 的日期字串
 * @param {number} limit 每日上限（>0）
 * @returns {Promise<{ claimed: boolean, used: number }>}
 */
export async function claimShareDailyQuota(db, shareLinkId, day, limit) {
  const result = await db
    .prepare(`INSERT INTO share_link_daily_usage (share_link_id, day, count)
      VALUES (?1, ?2, 1)
      ON CONFLICT(share_link_id, day) DO UPDATE SET count = count + 1
      WHERE count < ?3
      RETURNING count`)
    .bind(shareLinkId, day, limit)
    .first();
  if (result) {
    return { claimed: true, used: Number(result.count) };
  }
  // 配額滿：回目前已用數
  const row = await db
    .prepare("SELECT count FROM share_link_daily_usage WHERE share_link_id = ?1 AND day = ?2")
    .bind(shareLinkId, day)
    .first();
  return { claimed: false, used: Number(row?.count ?? limit) };
}

/**
 * 讀取連結今日配額使用量。
 * @returns {Promise<{ limit: number, used: number }>}
 */
export async function getShareLinkDailyUsage(db, shareLinkId, day) {
  const link = await db
    .prepare("SELECT daily_limit FROM share_links WHERE id = ?1")
    .bind(shareLinkId)
    .first();
  const row = await db
    .prepare("SELECT count FROM share_link_daily_usage WHERE share_link_id = ?1 AND day = ?2")
    .bind(shareLinkId, day)
    .first();
  return { limit: Number(link?.daily_limit ?? 0), used: Number(row?.count ?? 0) };
}

/** 清除非當日的每日計數列（寫入端 best-effort 呼叫，維持表輕量）。 */
export async function cleanupOldDailyUsage(db, keepDay) {
  await db
    .prepare("DELETE FROM share_link_daily_usage WHERE day <> ?1")
    .bind(keepDay)
    .run();
}

// ─── 全域設定（KV） ────────────────────────────────────────

/** 讀取單一設定值；不存在回 null。 */
export async function getAppSetting(db, key) {
  const row = await db.prepare("SELECT value FROM app_settings WHERE key = ?1").bind(key).first();
  return row?.value ?? null;
}

/** 寫入（upsert）單一設定值。 */
export async function setAppSetting(db, key, value) {
  await db
    .prepare(`INSERT INTO app_settings (key, value, updated_at) VALUES (?1, ?2, datetime('now'))
      ON CONFLICT(key) DO UPDATE SET value = ?2, updated_at = datetime('now')`)
    .bind(key, value)
    .run();
}

// ─── Cap 人機驗證狀態 ──────────────────────────────────────

/**
 * 消費 PoW challenge 的重放防護：簽章插入即成功，UNIQUE 衝突代表重放。
 * 對應 capjs-core 的 consumeNonce(sigHex, ttlMs) 回呼。
 */
export async function consumeCapNonce(db, sig, ttlMs) {
  try {
    await db.prepare("INSERT INTO cap_nonces (sig, expires_at) VALUES (?1, ?2)")
      .bind(sig, Date.now() + Math.max(1, Math.trunc(ttlMs)))
      .run();
    return true;
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE")) {
      return false;
    }
    throw error;
  }
}

/** 保存通過人機驗證的一次性憑證（tokenKey → 到期時間，epoch ms）。 */
export async function storeCapToken(db, tokenKey, expiresAt) {
  await db.prepare("INSERT INTO cap_tokens (token_key, expires_at) VALUES (?1, ?2)")
    .bind(tokenKey, expiresAt)
    .run();
}

/** 讀取人機驗證憑證的到期時間（epoch ms）；不存在回 null。查驗用，不消費。 */
export async function getCapTokenExpiry(db, tokenKey) {
  const row = await db.prepare("SELECT expires_at AS expiresAt FROM cap_tokens WHERE token_key = ?1")
    .bind(tokenKey)
    .first();
  return row ? Number(row.expiresAt) : null;
}

/**
 * 單次消費人機驗證憑證：條件式 DELETE 同時判定存在與未過期，
 * 回傳 false 表示不存在、已過期或已被併發請求使用。
 */
export async function consumeCapToken(db, tokenKey, now = Date.now()) {
  const result = await db.prepare("DELETE FROM cap_tokens WHERE token_key = ?1 AND expires_at > ?2")
    .bind(tokenKey, now)
    .run();
  return (result.meta.changes ?? 0) > 0;
}

/** 清理過期的 cap 重放記錄與憑證；由路由端 best-effort 呼叫。 */
export async function deleteExpiredCapRows(db, now = Date.now()) {
  await db.batch([
    db.prepare("DELETE FROM cap_nonces WHERE expires_at <= ?1").bind(now),
    db.prepare("DELETE FROM cap_tokens WHERE expires_at <= ?1").bind(now),
  ]);
}

// ─── SSO 設定（OOBE 初始設定） ──────────────────────────────

/**
 * 取得 D1 內的 SSO 設定；未設定時回 null。client secret 於此解密。
 * @param {D1Database} db
 * @param {string} encryptionKey CREDENTIAL_ENCRYPTION_KEY（Base64）
 * @returns {Promise<{issuer:string, authorizationEndpoint:string, tokenEndpoint:string, jwksUri:string, clientId:string, clientSecret:string, allowedEmail:string}|null>}
 */
export async function getSsoConfig(db, encryptionKey) {
  const row = await db
    .prepare(`SELECT issuer, authorization_endpoint AS authorizationEndpoint, token_endpoint AS tokenEndpoint,
      jwks_uri AS jwksUri, client_id AS clientId, client_secret_ciphertext AS clientSecretCiphertext,
      client_secret_iv AS clientSecretIv, allowed_email AS allowedEmail FROM sso_config WHERE id = 1`)
    .first();
  if (!row) {
    return null;
  }
  const clientSecret = await decryptOidcClientSecret(row, encryptionKey);
  return { ...row, clientSecret };
}

const PENDING_SSO_SETUP_TTL_MS = 10 * 60 * 1000;

/** 將 OOBE 設定暫存於 D1；Client Secret 只以 pending 專用 AAD 加密保存。 */
export async function savePendingSsoSetup(db, setup, encryptionKey, options = {}) {
  const id = String(options.id || crypto.randomUUID());
  const createdAt = Number.isFinite(options.createdAt) ? options.createdAt : Date.now();
  const ttlMs = Number.isFinite(options.ttlMs) ? options.ttlMs : PENDING_SSO_SETUP_TTL_MS;
  const expiresAt = createdAt + Math.max(1, ttlMs);
  const encrypted = await encryptPendingOidcClientSecret(setup.clientSecret, encryptionKey);
  await db.prepare(`INSERT INTO pending_sso_setup
    (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
     client_secret_ciphertext, client_secret_iv, allowed_email, created_at, expires_at)
    VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)`)
    .bind(
      id,
      setup.issuer,
      setup.authorizationEndpoint,
      setup.tokenEndpoint,
      setup.jwksUri,
      setup.clientId,
      encrypted.clientSecretCiphertext,
      encrypted.clientSecretIv,
      setup.allowedEmail,
      createdAt,
      expiresAt,
    )
    .run();
  return { id, createdAt, expiresAt };
}

/** 讀取尚未完成 OOBE 驗證的設定；過期資料會視為不存在並清理。 */
export async function getPendingSsoSetup(db, id, encryptionKey, now = Date.now()) {
  if (!id) {
    return null;
  }
  const row = await db.prepare(`SELECT id, issuer,
    authorization_endpoint AS authorizationEndpoint, token_endpoint AS tokenEndpoint,
    jwks_uri AS jwksUri, client_id AS clientId,
    client_secret_ciphertext AS clientSecretCiphertext, client_secret_iv AS clientSecretIv,
    allowed_email AS allowedEmail, created_at AS createdAt, expires_at AS expiresAt
    FROM pending_sso_setup WHERE id = ?1`).bind(id).first();
  if (!row) {
    return null;
  }
  if (Number(row.expiresAt) <= now) {
    await deletePendingSsoSetup(db, id);
    return null;
  }
  const clientSecret = await decryptPendingOidcClientSecret(row, encryptionKey);
  return { ...row, clientSecret };
}

/** 刪除指定的 pending OOBE 設定。 */
async function deletePendingSsoSetup(db, id) {
  const result = await db.prepare("DELETE FROM pending_sso_setup WHERE id = ?1").bind(id).run();
  return (result.meta.changes ?? 0) > 0;
}

/** 清理所有已過期的 pending OOBE 設定。 */
export async function deleteExpiredPendingSsoSetups(db, now = Date.now()) {
  const result = await db.prepare("DELETE FROM pending_sso_setup WHERE expires_at <= ?1").bind(now).run();
  return result.meta.changes ?? 0;
}

/**
 * 將已通過 OIDC 驗證的 pending 設定提升為正式設定。
 * INSERT 與 DELETE 放在同一批次，並依賴 sso_config 的單列主鍵避免並行 OOBE 互相覆蓋。
 */
export async function activatePendingSsoSetup(db, id, encryptionKey, now = Date.now()) {
  const pending = await getPendingSsoSetup(db, id, encryptionKey, now);
  if (!pending) {
    return { activated: false, reason: "not_found" };
  }
  const encrypted = await encryptOidcClientSecret(pending.clientSecret, encryptionKey);
  try {
    await db.batch([
      db.prepare(`INSERT INTO sso_config
        (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
         client_secret_ciphertext, client_secret_iv, allowed_email)
        VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`)
        .bind(
          pending.issuer,
          pending.authorizationEndpoint,
          pending.tokenEndpoint,
          pending.jwksUri,
          pending.clientId,
          encrypted.clientSecretCiphertext,
          encrypted.clientSecretIv,
          pending.allowedEmail,
        ),
      db.prepare("DELETE FROM pending_sso_setup WHERE id = ?1").bind(id),
    ]);
    return { activated: true };
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE")) {
      return { activated: false, reason: "already_configured" };
    }
    throw error;
  }
}

// ─── OCI 帳號管理 ───────────────────────────────────────────────

const OCI_ACCOUNT_COLUMNS = "id, name, tenancy_ocid AS tenancyOcid, user_ocid AS userOcid, fingerprint, region, compartment_ocid AS compartmentOcid, key_ciphertext AS keyCiphertext, key_iv AS keyIv, key_hint AS keyHint, encryption_key_version AS encryptionKeyVersion, enabled, is_default AS isDefault, proxy_id AS proxyId, plan_type AS planType, last_verified_at AS lastVerifiedAt, created_at AS createdAt, updated_at AS updatedAt";

function normalizeOciAccount(row) {
  return row ? { ...row, enabled: Boolean(row.enabled), isDefault: Boolean(row.isDefault), proxyId: row.proxyId ? Number(row.proxyId) : null } : null;
}

export async function listOciAccounts(db) {
  const { results } = await db.prepare(`SELECT ${OCI_ACCOUNT_COLUMNS} FROM oci_accounts ORDER BY id`).all();
  return results.map(normalizeOciAccount);
}

export async function getOciAccountById(db, id) {
  return normalizeOciAccount(await db.prepare(`SELECT ${OCI_ACCOUNT_COLUMNS} FROM oci_accounts WHERE id = ?1`).bind(id).first());
}

export async function getDefaultOciAccount(db) {
  return normalizeOciAccount(await db.prepare(`SELECT ${OCI_ACCOUNT_COLUMNS} FROM oci_accounts WHERE is_default = 1`).first());
}

export async function createOciAccount(db, account) {
  const existing = await listOciAccounts(db);
  if (existing.length === 0 && account.enabled === false)
    throw new Error("第一個 OCI 帳號必須保持啟用");
  if (existing.some(item => item.name === account.name))
    return null;
  const isDefault = account.isDefault || existing.length === 0;
  const proxyId = account.proxyId ? Number(account.proxyId) : null;
  const insert = db.prepare(`INSERT INTO oci_accounts
    (name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid,
     key_ciphertext, key_iv, key_hint, encryption_key_version, enabled, is_default, proxy_id)
    VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)`)
    .bind(
      account.name,
      account.tenancyOcid,
      account.userOcid,
      account.fingerprint,
      account.region,
      account.compartmentOcid,
      account.keyCiphertext,
      account.keyIv,
      account.keyHint,
      account.encryptionKeyVersion,
      account.enabled === false ? 0 : 1,
      isDefault ? 1 : 0,
      proxyId,
    );
  const statements = isDefault
    ? [
        db.prepare("UPDATE oci_accounts SET is_default = 0, updated_at = datetime('now') WHERE is_default = 1"),
        insert,
      ]
    : [insert];
  try {
    const results = await db.batch(statements);
    const result = results[results.length - 1];
    return getOciAccountById(db, result.meta.last_row_id);
  } catch (error) {
    if (String(error?.message || error).includes("UNIQUE"))
      return null;
    throw error;
  }
}

export async function updateOciAccount(db, id, account) {
  const existing = await listOciAccounts(db);
  const current = existing.find(item => item.id === id);
  if (!current)
    return null;
  if (existing.some(item => item.id !== id && item.name === account.name))
    return null;
  const proxyId = account.proxyId !== undefined ? (account.proxyId ? Number(account.proxyId) : null) : (current?.proxyId ?? null);
  const verificationFieldsChanged = [
    ["tenancyOcid", account.tenancyOcid],
    ["userOcid", account.userOcid],
    ["fingerprint", account.fingerprint],
    ["region", account.region],
    ["compartmentOcid", account.compartmentOcid],
    ["keyCiphertext", account.keyCiphertext],
    ["keyIv", account.keyIv],
    ["encryptionKeyVersion", account.encryptionKeyVersion],
    ["proxyId", proxyId],
  ].some(([field, value]) => current?.[field] !== value);
  const update = db.prepare(`UPDATE oci_accounts SET
    name = ?2, tenancy_ocid = ?3, user_ocid = ?4, fingerprint = ?5, region = ?6,
    compartment_ocid = ?7, key_ciphertext = ?8, key_iv = ?9, key_hint = ?10,
    encryption_key_version = ?11, enabled = ?12, is_default = ?13, proxy_id = ?14,
    last_verified_at = ${verificationFieldsChanged ? "NULL" : "last_verified_at"},
    updated_at = datetime('now')
    WHERE id = ?1`)
    .bind(
      id,
      account.name,
      account.tenancyOcid,
      account.userOcid,
      account.fingerprint,
      account.region,
      account.compartmentOcid,
      account.keyCiphertext,
      account.keyIv,
      account.keyHint,
      account.encryptionKeyVersion,
      account.enabled ? 1 : 0,
      account.isDefault ? 1 : 0,
      proxyId,
    );
  const statements = account.isDefault
    ? [
        db.prepare("UPDATE oci_accounts SET is_default = 0, updated_at = datetime('now') WHERE is_default = 1"),
        update,
      ]
    : [update];
  const results = await db.batch(statements);
  const result = results[results.length - 1];
  return (result.meta.changes ?? 0) > 0 ? getOciAccountById(db, id) : null;
}

export async function markOciAccountVerified(db, id) {
  await db.prepare("UPDATE oci_accounts SET last_verified_at = datetime('now'), updated_at = datetime('now') WHERE id = ?1").bind(id).run();
}

/**
 * 刪除 OCI 帳號。
 */
export async function deleteOciAccount(db, id) {
  const account = await getOciAccountById(db, id);
  if (!account)
    return { deleted: false, reason: "not_found" };
  await db.prepare("DELETE FROM share_link_oci_targets WHERE oci_account_id = ?1").bind(id).run();
  const result = await db.prepare("DELETE FROM oci_accounts WHERE id = ?1").bind(id).run();
  if (account.isDefault) {
    const next = (await listOciAccounts(db)).find(item => item.enabled);
    if (next)
      await db.prepare("UPDATE oci_accounts SET is_default = 1, updated_at = datetime('now') WHERE id = ?1").bind(next.id).run();
  }
  return { deleted: (result.meta.changes ?? 0) > 0 };
}

// ─── 出口代理池（Proxies） ───────────────────────────────────

const PROXY_COLUMNS = "id, name, protocol, host, port, username, password_ciphertext AS passwordCiphertext, password_iv AS passwordIv, password_hint AS passwordHint, created_at AS createdAt, updated_at AS updatedAt";

function normalizeProxy(row) {
  return row ? {
    ...row,
    port: Number(row.port),
  } : null;
}

/**
 * 列出全部代理節點（密碼欄位僅密文，不出伺服器）。
 * @param {D1Database} db
 * @returns {Promise<Array<{ id: number, name: string, protocol: string, host: string, port: number,
 *   username: string | null, passwordCiphertext: string | null, passwordIv: string | null,
 *   passwordHint: string | null, createdAt: string, updatedAt: string }>>}
 */
export async function listProxies(db) {
  const { results } = await db.prepare(`SELECT ${PROXY_COLUMNS} FROM proxies ORDER BY id`).all();
  return (results || []).map(normalizeProxy);
}

export async function getProxyById(db, id) {
  const row = await db.prepare(`SELECT ${PROXY_COLUMNS} FROM proxies WHERE id = ?1`).bind(id).first();
  return normalizeProxy(row);
}

/**
 * 新增代理節點。
 * @param {D1Database} db
 * @param {{ name: string, protocol: string, host: string, port: number,
 *   username?: string | null, passwordCiphertext?: string | null,
 *   passwordIv?: string | null, passwordHint?: string | null }} fields
 */
export async function createProxy(db, { name, protocol, host, port, username = null, passwordCiphertext = null, passwordIv = null, passwordHint = null }) {
  const result = await db.prepare(`INSERT INTO proxies
    (name, protocol, host, port, username, password_ciphertext, password_iv, password_hint)
    VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`)
    .bind(name, protocol, host, port, username, passwordCiphertext, passwordIv, passwordHint)
    .run();
  return getProxyById(db, result.meta.last_row_id);
}

/**
 * 更新代理節點。
 * @param {D1Database} db
 * @param {number} id
 * @param {{ name: string, protocol: string, host: string, port: number,
 *   username?: string | null, passwordCiphertext?: string | null,
 *   passwordIv?: string | null, passwordHint?: string | null }} fields
 */
export async function updateProxy(db, id, { name, protocol, host, port, username = null, passwordCiphertext = null, passwordIv = null, passwordHint = null }) {
  const result = await db.prepare(`UPDATE proxies SET
    name = ?2, protocol = ?3, host = ?4, port = ?5, username = ?6,
    password_ciphertext = ?7, password_iv = ?8, password_hint = ?9, updated_at = datetime('now')
    WHERE id = ?1`)
    .bind(id, name, protocol, host, port, username, passwordCiphertext, passwordIv, passwordHint)
    .run();
  return (result.meta.changes ?? 0) > 0 ? getProxyById(db, id) : null;
}

export async function deleteProxy(db, id) {
  const result = await db.prepare("DELETE FROM proxies WHERE id = ?1").bind(id).run();
  return (result.meta.changes ?? 0) > 0;
}
