// 認證工具：session cookie 的建構與解析、雜湊與隨機值。
// session 改為伺服器端保存（auth_sessions 表，只存 token 的 SHA-256），
// Cookie 只放 256-bit 隨機不透明值；撤銷單筆 session 不需要輪換密鑰。
// Cookie 一律 SameSite=Lax：OIDC 回呼（IdP → callback → 主控台）屬跨站頂層
// 導航，Strict 會讓 callback 後導向的 `/` 第一跳讀不到 session，SSR 守衛會
// 誤判未登入（症狀：登入後彈回 /login，重整才進去）。狀態變更請求另以
// X-CSRF-Token 同步器 token 與 Origin 檢查防護。
import { bytesToBase64 } from "./bytes.js";
import { getHeaderValue } from "./http.js";

export const SESSION_COOKIE = "cloud_console_session";
export const CSRF_COOKIE = "cloud_console_csrf";
export const BIND_COOKIE = "oidc_bind";

// 綁定 Cookie 只能在回呼路徑讀取，縮小暴露面。
export const BIND_COOKIE_PATH = "/api/auth/callback";

export { fromBase64Url, toBase64Url } from "./bytes.js";

/** 常數時間比較：長度不同直接回 false，其餘逐位元 XOR 累積後一次判定。 */
export async function constantTimeCompare(a, b) {
  const aBytes = new TextEncoder().encode(String(a ?? ""));
  const bBytes = new TextEncoder().encode(String(b ?? ""));

  if (aBytes.length !== bBytes.length || aBytes.length === 0) {
    return false;
  }

  let result = 0;
  for (let i = 0; i < aBytes.length; i++) {
    result |= aBytes[i] ^ bBytes[i];
  }
  return result === 0;
}

/** UTF-8 文字 → SHA-256 十六進位（小寫）。 */
export async function sha256Hex(value) {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(String(value)));
  return Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, "0")).join("");
}

/** 產生 256-bit（預設 32 bytes）密碼學隨機、base64url 無 padding 的字串。 */
export function randomToken(byteLength = 32) {
  const bytes = crypto.getRandomValues(new Uint8Array(byteLength));
  // 必須以「二進位 bytes → base64」處理；不可先轉成字串再以 TextEncoder
  // 編碼，否則 0x80 以上位元組會被 UTF-8 展開成兩位元組，長度與熵都不符預期。
  return bytesToBase64(bytes)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/g, "");
}

/** email 正規化：去除前後空白並轉小寫；非字串一律回空字串。 */
export function normalizeEmail(value) {
  return typeof value === "string" ? value.trim().toLowerCase() : "";
}

/** 自 Cookie 標頭解析指定名稱的值（decodeURIComponent 還原簽章內的特殊字元）。 */
export function getCookieFromRequest(request, name) {
  const cookieHeader = getHeaderValue(request?.headers, "cookie");
  if (!cookieHeader) {
    return null;
  }
  const cookies = cookieHeader.split(/;\s*/).filter(Boolean);
  for (const cookie of cookies) {
    const [key, ...rest] = cookie.split("=");
    if (key === name) {
      try {
        return decodeURIComponent(rest.join("="));
      } catch {
        return null;
      }
    }
  }
  return null;
}

/** 讀取請求攜帶的 session token（未驗證；驗證由 auth-session.js 負責）。 */
export function getSessionFromRequest(request) {
  return getCookieFromRequest(request, SESSION_COOKIE);
}

/**
 * 用戶端 IP：Cloudflare Worker 以 cf-connecting-ip 為準；其餘執行期退回
 * x-forwarded-for 第一個值。僅保留字元白名單與長度上限，避免寫入任意字串。
 */
export function getClientIp(request) {
  const cfIp = getHeaderValue(request?.headers, "cf-connecting-ip").trim();
  const forwarded = getHeaderValue(request?.headers, "x-forwarded-for").split(",")[0].trim();
  const candidate = cfIp || forwarded || "unknown";
  return candidate.replace(/[^0-9a-fA-F:.]/g, "").slice(0, 64) || "unknown";
}

/**
 * 檢查請求 Origin 是否同源；缺少 Origin 時回 "missing" 供呼叫端決定政策。
 * @returns {"missing" | "match" | "mismatch"}
 */
export function checkRequestOrigin(request) {
  const origin = getHeaderValue(request?.headers, "origin").trim();
  if (!origin) {
    return "missing";
  }
  try {
    return new URL(origin).origin === new URL(request.url).origin ? "match" : "mismatch";
  } catch {
    return "mismatch";
  }
}

/** session Cookie：值為不透明隨機 token；Max-Age 依登入方式（SSO 24h / 應急 2h）。 */
export function buildSessionCookie(token, maxAgeSeconds) {
  return `${SESSION_COOKIE}=${encodeURIComponent(token)}; Path=/; HttpOnly; SameSite=Lax; Secure; Max-Age=${Math.max(1, Math.floor(maxAgeSeconds))}`;
}

/** 非 HttpOnly 的 CSRF Cookie：供前端 apiFetch 自動帶 X-CSRF-Token。 */
export function buildCsrfCookie(csrfToken, maxAgeSeconds) {
  return `${CSRF_COOKIE}=${encodeURIComponent(csrfToken)}; Path=/; SameSite=Lax; Secure; Max-Age=${Math.max(1, Math.floor(maxAgeSeconds))}`;
}

export function buildClearedSessionCookie() {
  return `${SESSION_COOKIE}=; Path=/; HttpOnly; SameSite=Lax; Secure; Max-Age=0`;
}

export function buildClearedCsrfCookie() {
  return `${CSRF_COOKIE}=; Path=/; SameSite=Lax; Secure; Max-Age=0`;
}

/** 瀏覽器端短效綁定 Cookie：只存放 state 的 SHA-256，10 分鐘後失效。 */
export function buildBindCookie(stateHash) {
  return `${BIND_COOKIE}=${encodeURIComponent(stateHash)}; Path=${BIND_COOKIE_PATH}; HttpOnly; SameSite=Lax; Secure; Max-Age=600`;
}

export function buildClearedBindCookie() {
  return `${BIND_COOKIE}=; Path=${BIND_COOKIE_PATH}; HttpOnly; SameSite=Lax; Secure; Max-Age=0`;
}
