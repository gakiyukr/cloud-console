// API 與頁面守衛的核心邏輯（純函式，接收 env，不依賴 Next 執行期）。
// 認證順序很重要：先驗本地 D1 session，再看 SSO 設定。
// 這樣即使 OIDC 設定損毀、SSO 被停用、authentik 完全連不上，
// auth_method = 'emergency' 的應急 session 仍可進入後台修復設定。
import { getSessionFromRequest } from "./auth.js";
import {
  lookupAuthSession,
  methodRequiresCsrf,
  sessionMatchesSsoConfig,
  verifyCsrf,
} from "./auth-session.js";
import { errorResponse } from "./http.js";
import { getOidcConfigurationStatus } from "./oidc.js";
import { readSsoGuardState } from "./sso-store.js";

/**
 * 驗證請求並回傳 session（供需要 session 資訊的 API 使用）。
 * @returns {Promise<{ok:true, session:object} | {ok:false, response:Response}>}
 */
export async function authenticateRequest(request, env) {
  if (!env?.DB) {
    return { ok: false, response: errorResponse(503, "認證服務目前無法使用") };
  }

  let session;
  try {
    session = await lookupAuthSession(env.DB, getSessionFromRequest(request));
  } catch {
    return { ok: false, response: errorResponse(503, "認證服務目前無法使用") };
  }
  if (!session) {
    return { ok: false, response: errorResponse(401, "未登入或 session 已失效") };
  }

  if (session.authMethod !== "emergency") {
    let sso = null;
    try {
      sso = await readSsoGuardState(env.DB);
    } catch {
      sso = null;
    }
    if (!sessionMatchesSsoConfig(session, sso)) {
      return { ok: false, response: errorResponse(401, "未登入或 session 已失效") };
    }
  }

  if (methodRequiresCsrf(request.method) && !(await verifyCsrf(request, session))) {
    return { ok: false, response: errorResponse(403, "CSRF 驗證失敗，請重新整理頁面後再試") };
  }
  return { ok: true, session };
}

/** 受保護 API 的共用守衛：通過回 null，否則回可直接回傳的 Response。 */
export async function authorizeApiRequest(request, env) {
  const result = await authenticateRequest(request, env);
  return result.ok ? null : result.response;
}

/**
 * 受保護頁面的守衛判斷。
 * @returns {Promise<{ ok:true, session:object } | { ok:false, reason:"login"|"unconfigured"|"error", detail?:string }>}
 */
export async function authorizePageRequest(env, token) {
  if (!env?.DB) {
    return { ok: false, reason: "error", detail: "d1_binding_missing" };
  }

  let session;
  try {
    session = await lookupAuthSession(env.DB, token);
  } catch {
    return { ok: false, reason: "error", detail: "d1_unavailable" };
  }
  if (session) {
    if (session.authMethod === "emergency") {
      return { ok: true, session };
    }
    let sso = null;
    try {
      sso = await readSsoGuardState(env.DB);
    } catch {
      sso = null;
    }
    if (sessionMatchesSsoConfig(session, sso)) {
      return { ok: true, session };
    }
  }

  let status;
  try {
    status = await getOidcConfigurationStatus(env);
  } catch {
    return { ok: false, reason: "error", detail: "d1_unavailable" };
  }
  if (status.state === "error") {
    return { ok: false, reason: "error", detail: status.reason };
  }
  if (status.state === "unconfigured") {
    return { ok: false, reason: "unconfigured" };
  }
  return { ok: false, reason: "login" };
}
