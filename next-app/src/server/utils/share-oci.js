// 分享連結的 OCI 執行個體目標驗證。
// OCI 執行個體以「OCI 帳號 × Region × 執行個體 OCID」識別，不共用 machines 表；
// 建立／更新分享連結時先在此正規化與去重，再由路由驗證帳號存在且啟用。
const REGION_RE = /^[a-z]{2,3}-[a-z0-9-]+-\d+$/;
const INSTANCE_OCID_RE = /^ocid1\.instance\.[a-z0-9._-]+$/i;
export const MAX_SHARE_TARGETS = 50;

/**
 * 正規化分享連結的 OCI 目標陣列。
 * @param {unknown} raw
 * @returns {{ valid: boolean, targets: Array<{ accountId: number, region: string, instanceId: string, displayName: string }>, error?: string }}
 */
export function normalizeOciShareTargets(raw) {
  if (raw === undefined || raw === null) {
    return { valid: true, targets: [] };
  }
  if (!Array.isArray(raw)) {
    return { valid: false, error: "OCI 實例清單格式無效" };
  }
  const targets = [];
  const seen = new Set();
  for (const item of raw) {
    if (!item || typeof item !== "object") {
      return { valid: false, error: "OCI 實例資料格式無效" };
    }
    const source = /** @type {Record<string, unknown>} */ (item);
    const accountId = Number(source.accountId ?? source.ociAccountId);
    const region = String(source.region ?? "").trim();
    const instanceId = String(source.instanceId ?? "").trim();
    const displayName = typeof source.displayName === "string" ? source.displayName.trim() : "";
    if (!Number.isInteger(accountId) || accountId <= 0) {
      return { valid: false, error: "OCI 帳號 ID 無效" };
    }
    if (!REGION_RE.test(region)) {
      return { valid: false, error: `OCI 區域格式無效：${region}` };
    }
    if (!INSTANCE_OCID_RE.test(instanceId) || instanceId.length > 255) {
      return { valid: false, error: "OCI 執行個體 OCID 格式無效" };
    }
    if (displayName.length > 200) {
      return { valid: false, error: "OCI 顯示名稱過長" };
    }
    const key = `${accountId}|${region}|${instanceId}`;
    if (seen.has(key)) continue;
    seen.add(key);
    targets.push({ accountId, region, instanceId, displayName });
  }
  if (targets.length > MAX_SHARE_TARGETS) {
    return { valid: false, error: `一條連結最多綁定 ${MAX_SHARE_TARGETS} 台機器。` };
  }
  return { valid: true, targets };
}
