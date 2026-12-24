// 「帳戶安全 / 單一登入（OIDC SSO）」設定 API 的核心流程。
// 保存前預檢（discovery + JWKS + client 認證）通過才寫入；關閉 SSO 時允許
// 略過預檢存草稿，避免應急修復時把自己完全鎖死。client secret 為寫入專用，
// GET 只回 clientSecretSet 布林，永不回傳明文。
import { normalizeEmail } from "./auth.js";
import { clearOwnerSub, readSsoConfigRow, readSsoConfigWithSecret, upsertSsoConfig } from "./sso-store.js";
import {
  assertSafeEndpointUrl,
  clearSsoConfigCache,
  fetchAuthorizationServer,
  normalizeIssuerInput,
  normalizeScopes,
  probeOidcSetup,
  resolveOidcConfig,
} from "./oidc.js";
import { authenticateRequest } from "./guard.js";
import { appendAuthAudit } from "./sso-store.js";
import { errorResponse, jsonResponse } from "./http.js";

const DEFAULT_SCOPES = "openid profile email";
const DEFAULT_USERNAME_CLAIM = "preferred_username";
const MAX_SECRET_LENGTH = 512;

function normalizeSettingsInput(body) {
  const ownerEmail = normalizeEmail(body?.ownerEmail);
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(ownerEmail)) {
    return { error: "owner_email 格式無效" };
  }
  const issuer = normalizeIssuerInput(body?.issuer);
  if (issuer.error) {
    return { error: issuer.error };
  }
  const clientId = String(body?.clientId || "").trim();
  if (!clientId) {
    return { error: "Client ID 為必填" };
  }
  const clientSecret = String(body?.clientSecret || "");
  if (clientSecret.length > MAX_SECRET_LENGTH) {
    return { error: "Client Secret 長度超出上限" };
  }
  const usernameClaim = String(body?.usernameClaim || DEFAULT_USERNAME_CLAIM).trim() || DEFAULT_USERNAME_CLAIM;
  if (!/^[A-Za-z0-9_.:-]{1,64}$/.test(usernameClaim)) {
    return { error: "Username claim 格式無效" };
  }
  const redirectUrl = String(body?.redirectUrl || "").trim();
  if (redirectUrl) {
    let parsed;
    try {
      parsed = assertSafeEndpointUrl(redirectUrl, "Redirect URL");
    } catch {
      return { error: "Redirect URL 必須使用 https://（本機回環位址除外）" };
    }
    if (parsed.pathname !== "/api/auth/callback") {
      return { error: "Redirect URL 路徑必須是 /api/auth/callback" };
    }
  }
  return {
    enabled: body?.enabled !== false,
    ownerEmail,
    issuer: issuer.issuer,
    clientId,
    clientSecret,
    scopes: normalizeScopes(body?.scopes || DEFAULT_SCOPES),
    usernameClaim,
    redirectUrl,
    authorizationEndpoint: String(body?.authorizationUrl || "").trim(),
    tokenEndpoint: String(body?.tokenUrl || "").trim(),
    jwksUri: String(body?.jwksUrl || "").trim(),
  };
}

/** GET /api/settings/oidc：回傳目前生效設定（不含 secret）。 */
export async function runOidcSettingsGetRoute({ request, env }) {
  const auth = await authenticateRequest(request, env);
  if (!auth.ok) {
    return auth.response;
  }

  let source = "none";
  let row = null;
  try {
    row = await readSsoConfigRow(env.DB);
    if (row) {
      source = "d1";
    } else {
      const envConfig = await resolveOidcConfig(env);
      if (envConfig) {
        source = "environment";
        row = {
          issuer: envConfig.issuer,
          clientId: envConfig.clientId,
          clientSecretCiphertext: envConfig.clientSecret ? "environment" : "",
          ownerEmail: envConfig.ownerEmail,
          ownerSub: envConfig.ownerSub || "",
          enabled: envConfig.enabled,
          redirectUrl: envConfig.redirectUrl || "",
          scopes: envConfig.scopes,
          usernameClaim: envConfig.usernameClaim,
          authorizationEndpoint: envConfig.authorizationEndpoint || "",
          tokenEndpoint: envConfig.tokenEndpoint || "",
          jwksUri: envConfig.jwksUri || "",
        };
      }
    }
  } catch {
    row = null;
  }

  return jsonResponse({
    configured: Boolean(row),
    source,
    enabled: row?.enabled ?? false,
    ownerEmail: row?.ownerEmail || "",
    ownerSubLocked: Boolean(row?.ownerSub),
    ownerSubPreview: row?.ownerSub ? row.ownerSub.slice(0, 8) : "",
    issuer: row?.issuer || "",
    clientId: row?.clientId || "",
    clientSecretSet: Boolean(row?.clientSecretCiphertext),
    redirectUrl: row?.redirectUrl || "",
    scopes: row?.scopes || DEFAULT_SCOPES,
    usernameClaim: row?.usernameClaim || DEFAULT_USERNAME_CLAIM,
    authMethod: auth.session.authMethod,
    email: auth.session.email,
  });
}

/** PUT /api/settings/oidc：保存前預檢，通過後寫入；變更 email/issuer 會清 owner_sub。 */
export async function runOidcSettingsPutRoute({ request, env, now = Date.now() }) {
  const auth = await authenticateRequest(request, env);
  if (!auth.ok) {
    return auth.response;
  }

  let body;
  try {
    body = await request.json();
  } catch {
    return errorResponse(400, "請求內容無效");
  }
  const input = normalizeSettingsInput(body);
  if (input.error) {
    return errorResponse(400, input.error);
  }

  let existing = null;
  try {
    existing = await readSsoConfigWithSecret(env.DB, env.CREDENTIAL_ENCRYPTION_KEY);
  } catch {
    existing = null;
  }
  const effectiveSecret = input.clientSecret || existing?.clientSecret || "";
  if (input.enabled && !effectiveSecret) {
    return errorResponse(400, "啟用 SSO 時 Client Secret 為必填");
  }

  if (input.enabled) {
    // 保存前預檢：discovery + JWKS + client 認證；失敗不寫入任何欄位。
    // token 預檢必須使用實際註冊的 redirect_uri，否則部分 IdP 會回 invalid_client。
    const redirectUri = input.redirectUrl
      || `${new URL(request.url).origin}/api/auth/callback`;
    const probe = await probeOidcSetup(
      {
        email: input.ownerEmail,
        issuer: input.issuer,
        clientId: input.clientId,
        clientSecret: effectiveSecret,
        authorizationUrl: input.authorizationEndpoint,
        tokenUrl: input.tokenEndpoint,
        jwksUrl: input.jwksUri,
      },
      fetch,
      { redirectUri },
    );
    if (!probe.ok) {
      return errorResponse(400, `設定未保存：連線測試失敗 — ${probe.error}`);
    }
  }

  let result;
  try {
    result = await upsertSsoConfig(env.DB, env.CREDENTIAL_ENCRYPTION_KEY, {
      ...input,
      clientSecret: effectiveSecret,
    });
  } catch (error) {
    const message = String(error?.message || "");
    if (message.toLowerCase().includes("no such column")) {
      return errorResponse(
        503,
        "資料庫尚未套用 migration 0025；請先執行 pnpm exec wrangler d1 migrations apply DB --remote 再保存。",
      );
    }
    return errorResponse(
      500,
      message.includes("Client secret") ? "Client Secret 寫入失敗" : "SSO 設定儲存失敗",
    );
  }
  clearSsoConfigCache();

  await appendAuthAudit(env.DB, {
    now,
    level: "warn",
    event: "auth_oidc_config_changed",
    authMethod: auth.session.authMethod,
    email: auth.session.email,
    detail: {
      enabled: input.enabled,
      source: "d1",
      owner_email: input.ownerEmail,
      issuer: input.issuer,
      cleared_owner_sub: result.clearSub,
    },
  });
  if (result.clearSub) {
    await appendAuthAudit(env.DB, {
      now,
      level: "warn",
      event: "auth_owner_sub_cleared",
      authMethod: auth.session.authMethod,
      email: auth.session.email,
      detail: { reason: result.subClearReason },
    });
  }

  return jsonResponse({
    ok: true,
    enabled: input.enabled,
    clearedOwnerSub: result.clearSub,
    subClearReason: result.subClearReason,
  });
}

/** POST /api/settings/oidc/test：以表單值測試連線（不寫入）。 */
export async function runOidcSettingsTestRoute({ request, env }) {
  const auth = await authenticateRequest(request, env);
  if (!auth.ok) {
    return auth.response;
  }

  let body;
  try {
    body = await request.json();
  } catch {
    return errorResponse(400, "請求內容無效");
  }
  const input = normalizeSettingsInput(body);
  if (input.error) {
    return errorResponse(400, input.error);
  }

  let existing = null;
  try {
    existing = await readSsoConfigWithSecret(env.DB, env.CREDENTIAL_ENCRYPTION_KEY);
  } catch {
    existing = null;
  }
  const effectiveSecret = input.clientSecret || existing?.clientSecret || "";
  if (!effectiveSecret) {
    return errorResponse(400, "Client Secret 為必填（若已保存過可留空沿用）");
  }

  const redirectUri = input.redirectUrl
    || `${new URL(request.url).origin}/api/auth/callback`;
  const result = await probeOidcSetup(
    {
      email: input.ownerEmail,
      issuer: input.issuer,
      clientId: input.clientId,
      clientSecret: effectiveSecret,
      authorizationUrl: input.authorizationEndpoint,
      tokenUrl: input.tokenEndpoint,
      jwksUrl: input.jwksUri,
    },
    fetch,
    { redirectUri },
  );
  if (!result.ok) {
    return jsonResponse({ ok: false, error: result.error }, { status: 400 });
  }
  return jsonResponse({ ok: true, ...result });
}

/** POST /api/settings/owner-sub/reset：手動清除 owner_sub 鎖定。 */
export async function runOwnerSubResetRoute({ request, env, now = Date.now() }) {
  const auth = await authenticateRequest(request, env);
  if (!auth.ok) {
    return auth.response;
  }
  const cleared = await clearOwnerSub(env.DB);
  if (cleared) {
    await appendAuthAudit(env.DB, {
      now,
      level: "warn",
      event: "auth_owner_sub_cleared",
      authMethod: auth.session.authMethod,
      email: auth.session.email,
      detail: { reason: "manual_reset" },
    });
  }
  return jsonResponse({ ok: true, cleared });
}

/** 供測試與預檢使用的 discovery 直查（不寫入）。 */
export async function testDiscovery(issuerInput, fetchImpl = fetch) {
  const issuer = normalizeIssuerInput(issuerInput);
  if (issuer.error) {
    return { ok: false, error: issuer.error };
  }
  try {
    const as = await fetchAuthorizationServer(
      {
        issuer: issuer.issuer,
        clientId: "test",
        authorizationEndpoint: "",
        tokenEndpoint: "",
        jwksUri: "",
      },
      { fetchImpl, forceRefresh: true },
    );
    return { ok: true, issuer: as.issuer };
  } catch (error) {
    return { ok: false, error: error?.message || "discovery 失敗" };
  }
}
