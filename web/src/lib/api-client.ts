// 各頁面共用的 API 互動小工具：錯誤訊息擷取、JSON 解析與 toast 提示。
// 另提供 apiFetch：對同源受保護 API 的狀態變更請求自動附上 X-CSRF-Token，
// 並保留呼叫端既有的 headers（FormData／串流請求不覆寫 Content-Type）。
import { toast } from "@heroui/react/toast";

let lastToastMessage = "";
let lastToastTime = 0;

let cachedCsrfToken: string | null = null;
let csrfInflight: Promise<string | null> | null = null;

/** 以紅色 toast 顯示錯誤訊息（含短時間防抖，避免多個非同步請求同時失敗時堆疊重複提示） */
export function toastDanger(message: string) {
  const now = Date.now();
  if (message === lastToastMessage && now - lastToastTime < 1000) {
    return;
  }
  lastToastMessage = message;
  lastToastTime = now;
  toast(message, { variant: "danger" });
}

/**
 * 解析 JSON 回應並套用呼叫端宣告的形狀。
 *
 * `Response.json()` 回傳 `unknown`，呼叫端需要明確描述預期欄位。
 * 此函式把斷言集中在一處並以 `T` 參數化，避免每個呼叫點各寫一次
 * `as`；資料形狀由後端 API 契約保證。
 */
export async function readJson<T>(response: Response): Promise<T> {
  return await response.json() as T;
}

/**
 * 自 API 錯誤回應取出訊息。後端錯誤一律以 { error: string } 回傳，
 * 解析失敗或格式不符時退回通用文案。
 */
export async function readError(response: Response): Promise<string> {
  try {
    const body = await readJson<{ error?: unknown }>(response);
    return typeof body?.error === "string" ? body.error : "操作失敗";
  } catch {
    return "操作失敗";
  }
}

/** 由 /api/session 回應預熱 CSRF token（AppShell 載入時呼叫，避免第一次 POST 多一次往返）。 */
export function primeCsrfToken(token: unknown) {
  if (typeof token === "string" && token) {
    cachedCsrfToken = token;
  }
}

/** 清除記憶體中的 CSRF token（登出或 session 失效時呼叫）。 */
export function clearCsrfToken() {
  cachedCsrfToken = null;
}

/**
 * 取得 CSRF token；記憶體沒有時以 single-flight 方式查一次 /api/session。
 * 未登入或查詢失敗回 null，請求仍會照發（後端會回 401）。
 */
async function ensureCsrfToken(forceRefresh = false): Promise<string | null> {
  if (cachedCsrfToken && !forceRefresh) {
    return cachedCsrfToken;
  }
  if (csrfInflight) {
    return csrfInflight;
  }
  csrfInflight = (async () => {
    try {
      const response = await fetch("/api/session", {
        credentials: "same-origin",
        cache: "no-store",
      });
      if (!response.ok) {
        return null;
      }
      const payload = await response.json() as { authenticated?: boolean; csrf_token?: unknown };
      if (payload.authenticated && typeof payload.csrf_token === "string") {
        cachedCsrfToken = payload.csrf_token;
        return cachedCsrfToken;
      }
      return null;
    } catch {
      return null;
    } finally {
      csrfInflight = null;
    }
  })();
  return csrfInflight;
}

function isProtectedApiRequest(input: RequestInfo | URL, method: string): boolean {
  if (typeof window === "undefined") {
    return false;
  }
  if (["GET", "HEAD", "OPTIONS"].includes(method)) {
    return false;
  }
  let url: URL;
  try {
    url = new URL(
      typeof input === "string" || input instanceof URL ? String(input) : input.url,
      window.location.origin,
    );
  } catch {
    return false;
  }
  if (url.origin !== window.location.origin || !url.pathname.startsWith("/api/")) {
    return false;
  }
  // 公開端點：不要求 session，也不該為它們先查 /api/session
  if (
    url.pathname === "/api/auth/emergency"
    || url.pathname === "/api/auth/oidc/start"
    || url.pathname === "/api/auth/callback"
    || url.pathname === "/api/auth/login"
    || url.pathname.startsWith("/api/setup/")
    || url.pathname.startsWith("/api/share/")
  ) {
    return false;
  }
  return true;
}

function bodyCanRetry(body: BodyInit | null | undefined): boolean {
  return body === undefined
    || body === null
    || typeof body === "string"
    || body instanceof FormData
    || body instanceof Blob
    || body instanceof URLSearchParams
    || body instanceof ArrayBuffer;
}

/**
 * 包裝 fetch：同源受保護 API 的狀態變更請求自動帶 X-CSRF-Token。
 * - 不改寫、不覆蓋呼叫端 headers 與 Content-Type（FormData 的 multipart
 *   boundary 由瀏覽器自動產生）。
 * - 403（token 過期／切換 session）時刷新 token 並重試一次；串流 body 不重試。
 * - GET/HEAD/OPTIONS 與公開端點直接透傳，維持原有行為。
 */
export async function apiFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const method = String(init?.method || "GET").toUpperCase();
  if (!isProtectedApiRequest(input, method)) {
    return fetch(input, init);
  }

  const token = await ensureCsrfToken();
  const headers = new Headers(init?.headers);
  if (token) {
    headers.set("X-CSRF-Token", token);
  }
  const response = await fetch(input, { ...init, method, headers });

  if (response.status === 403 && token && bodyCanRetry(init?.body)) {
    const refreshed = await ensureCsrfToken(true);
    if (refreshed) {
      const retryHeaders = new Headers(init?.headers);
      retryHeaders.set("X-CSRF-Token", refreshed);
      return fetch(input, { ...init, method, headers: retryHeaders });
    }
  }
  return response;
}
