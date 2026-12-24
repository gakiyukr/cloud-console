// 認證相關路由的核心流程（純函式，回傳標準 Response，供 Next route.ts 薄包裝）。
// 將流程放在純 ESM 模組可讓 node --test 以真實 SQLite 模擬 D1，端對端驗證
// 302 Location、Set-Cookie、session 撤銷與 D1 狀態變化。
import {
  checkRequestOrigin,
  buildCsrfCookie,
  buildClearedCsrfCookie,
  buildClearedSessionCookie,
  buildSessionCookie,
  constantTimeCompare,
  getClientIp,
  getSessionFromRequest,
} from "./auth.js";
import {
  EMERGENCY_SESSION_TTL_MS,
  SSO_SESSION_TTL_MS,
  createAuthSession,
  lookupAuthSession,
  revokeAuthSession,
} from "./auth-session.js";
import {
  EMERGENCY_INVALID_MESSAGE,
  auditEmergencyLogin,
  consumeEmergencyToken,
  resolveEmergencyEmail,
} from "./emergency.js";
import { authenticateRequest } from "./guard.js";
import { getOidcConfigurationStatus, handleOidcCallback, buildOidcStart, clearedBindCookie } from "./oidc.js";
import { appendAuthAudit, readSsoGuardState } from "./sso-store.js";
import { readJsonBody } from "./http.js";

const LOGIN_ERROR_CODES = new Set([
  "access_denied",
  "login_required",
  "owner_mismatch",
  "email_unverified",
  "sso_disabled",
  "oidc_failed",
  "configuration",
]);

function loginRedirect(code) {
  const safeCode = LOGIN_ERROR_CODES.has(code) ? code : "oidc_failed";
  const headers = new Headers({
    Location: `/login?login_error=${encodeURIComponent(safeCode)}`,
    "Cache-Control": "no-store",
  });
  headers.append("Set-Cookie", clearedBindCookie());
  return new Response(null, { status: 302, headers });
}

function redirectNoStore(location, cookies = []) {
  const headers = new Headers({ Location: location, "Cache-Control": "no-store" });
  for (const cookie of cookies) {
    headers.append("Set-Cookie", cookie);
  }
  return new Response(null, { status: 302, headers });
}

function noStoreJson(data, init = {}) {
  const headers = new Headers(init.headers);
  headers.set("Content-Type", "application/json; charset=utf-8");
  headers.set("Cache-Control", "no-store");
  headers.set("Referrer-Policy", "no-referrer");
  return new Response(JSON.stringify(data), { ...init, headers });
}

/** GET /api/auth/oidc/start（以及舊 /api/auth/login 轉呼）：一律 302 導向 IdP。 */
export async function runOidcStartRoute({ request, env, fetchImpl = fetch }) {
  const url = new URL(request.url);
  try {
    const { redirectUrl, bindCookie } = await buildOidcStart(env, {
      request,
      next: url.searchParams.get("next"),
      fetchImpl,
    });
    return redirectNoStore(redirectUrl, [bindCookie]);
  } catch (error) {
    if (error instanceof Error) {
      const code = String(error.code || "");
      if (code === "sso_disabled") {
        return loginRedirect("sso_disabled");
      }
      if (code === "configuration") {
        return loginRedirect("configuration");
      }
    }
    return loginRedirect("oidc_failed");
  }
}

/** GET /api/auth/callback：完成登入、撤銷舊 session、簽發新 session 與 CSRF。 */
export async function runOidcCallbackRoute({ request, env, fetchImpl = fetch, now = Date.now() }) {
  try {
    const result = await handleOidcCallback(env, { request, fetchImpl, now });

    // 撤銷請求所帶的舊 session（僅該筆；其他裝置不受影響）
    const oldToken = getSessionFromRequest(request);
    if (oldToken) {
      try {
        await revokeAuthSession(env.DB, oldToken, now);
      } catch {
        // 舊 session 撤銷失敗不應阻擋新登入
      }
    }

    const session = await createAuthSession(env.DB, {
      authMethod: "sso",
      subject: result.sub,
      email: result.email,
      username: result.username,
      ip: getClientIp(request),
      ttlMs: SSO_SESSION_TTL_MS,
      now,
    });

    await appendAuthAudit(env.DB, {
      now,
      level: "info",
      event: "auth_oidc_login",
      ip: getClientIp(request),
      authMethod: "sso",
      email: result.email,
      detail: { subject_prefix: result.sub.slice(0, 8), oobe: result.isOobe },
    });

    const maxAge = Math.floor(SSO_SESSION_TTL_MS / 1000);
    return redirectNoStore(result.redirectTo, [
      buildSessionCookie(session.token, maxAge),
      buildCsrfCookie(session.csrfToken, maxAge),
      clearedBindCookie(),
    ]);
  } catch (error) {
    const code = typeof error?.code === "string" ? error.code : "oidc_failed";
    return loginRedirect(code);
  }
}

/** POST /api/auth/emergency：消耗應急 token，建立 2 小時 emergency session。 */
export async function runEmergencyLoginRoute({ request, env, now = Date.now() }) {
  // 狀態變更端點即使不需登入，仍嚴格要求同源 Origin 與 JSON Content-Type；
  // 瀏覽器對同源 JSON POST 一定會帶 Origin，缺少者一律拒絕。
  const originStatus = checkRequestOrigin(request);
  if (originStatus !== "match") {
    return noStoreJson({ error: "請求來源驗證失敗" }, { status: 403 });
  }
  const contentType = String(request.headers.get("content-type") || "").toLowerCase();
  if (!contentType.startsWith("application/json")) {
    return noStoreJson({ error: "Content-Type 必須為 application/json" }, { status: 415 });
  }

  const body = await readJsonBody(request, { maxBytes: 10240 });
  if (!body || typeof body !== "object" || typeof body.token !== "string") {
    return noStoreJson({ error: "請求內容無效" }, { status: 400 });
  }

  let consumed;
  try {
    consumed = await consumeEmergencyToken(env.DB, body.token, getClientIp(request), now);
  } catch {
    return noStoreJson({ error: "認證服務目前無法使用" }, { status: 503 });
  }
  if (!consumed) {
    return noStoreJson({ error: EMERGENCY_INVALID_MESSAGE }, { status: 401 });
  }

  const email = await resolveEmergencyEmail(env.DB);
  const session = await createAuthSession(env.DB, {
    authMethod: "emergency",
    subject: "cli-emergency",
    email,
    username: "CLI 應急登入",
    ip: getClientIp(request),
    ttlMs: EMERGENCY_SESSION_TTL_MS,
    now,
  });
  await auditEmergencyLogin(env.DB, {
    tokenId: consumed.id,
    ip: getClientIp(request),
    email,
    now,
  });

  const maxAge = Math.floor(EMERGENCY_SESSION_TTL_MS / 1000);
  const headers = new Headers({
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
    "Referrer-Policy": "no-referrer",
  });
  headers.append("Set-Cookie", buildSessionCookie(session.token, maxAge));
  headers.append("Set-Cookie", buildCsrfCookie(session.csrfToken, maxAge));
  return new Response(JSON.stringify({
    ok: true,
    auth_method: "emergency",
    expires_in: maxAge,
    csrf_token: session.csrfToken,
  }), { status: 200, headers });
}

/** GET /api/session：公開回報目前 session 狀態、登入方式與同步器 CSRF token。 */
export async function runSessionRoute({ request, env }) {
  let session = null;
  try {
    session = await lookupAuthSession(env.DB, getSessionFromRequest(request));
  } catch {
    session = null;
  }

  if (!session) {
    let configurationState = "unconfigured";
    try {
      const status = await getOidcConfigurationStatus(env);
      configurationState = status.state;
    } catch {
      configurationState = "error";
    }
    return noStoreJson({ authenticated: false, user: null, configurationState });
  }

  if (session.authMethod !== "emergency") {
    let sso = null;
    try {
      sso = await readSsoGuardState(env.DB);
    } catch {
      sso = null;
    }
    const emailMatches = Boolean(sso?.enabled && sso.ownerEmail === session.email);
    const subMatches = !sso?.ownerSub || sso.ownerSub === session.subject;
    if (!emailMatches || !subMatches) {
      return noStoreJson({ authenticated: false, user: null, configurationState: "configured" });
    }
  }

  return noStoreJson({
    authenticated: true,
    user: { email: session.email, username: session.username },
    auth_method: session.authMethod,
    csrf_token: session.csrfToken,
  });
}

/** POST /api/logout：撤銷目前 session 並清除 cookie（只撤本地，不動 IdP session）。 */
export async function runLogoutRoute({ request, env, now = Date.now() }) {
  if (checkRequestOrigin(request) === "mismatch") {
    return noStoreJson({ error: "請求來源驗證失敗" }, { status: 403 });
  }
  const token = getSessionFromRequest(request);
  if (token) {
    let session = null;
    try {
      session = await lookupAuthSession(env.DB, token, now);
    } catch {
      session = null;
    }
    if (session) {
      const provided = request.headers.get("x-csrf-token") || "";
      if (!(await constantTimeCompare(provided, session.csrfToken))) {
        return noStoreJson({ error: "CSRF 驗證失敗" }, { status: 403 });
      }
      try {
        await revokeAuthSession(env.DB, token, now);
      } catch {
        // 撤銷失敗仍清 cookie；session 到期後自然失效
      }
    }
  }

  const headers = new Headers({
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
  });
  headers.append("Set-Cookie", buildClearedSessionCookie());
  headers.append("Set-Cookie", buildClearedCsrfCookie());
  return new Response(JSON.stringify({ ok: true }), { status: 200, headers });
}

/** 給設定頁路由使用：回傳已驗證的 session 或錯誤 Response。 */
export async function requireSessionForRoute(request, env) {
  return authenticateRequest(request, env);
}
