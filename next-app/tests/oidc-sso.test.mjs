// OIDC 純 SSO 全流程測試：以 node:sqlite 模擬 D1、以本地 RSA 金鑰模擬
// authentik 的 discovery / JWKS / token endpoint，端對端驗證 302、
// Set-Cookie、state 單次消費、雙鎖、舊 session 撤銷與錯誤導向。
import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { createTestD1, findCookie, getSetCookies } from "./helpers/d1-sqlite.mjs";
import { sanitizeNext } from "../src/lib/sanitize-next.js";
import { encryptOidcClientSecret } from "../src/server/utils/credential-crypto.js";
import { createAuthSession } from "../src/server/utils/auth-session.js";
import { authorizeApiRequest } from "../src/server/utils/guard.js";
import {
  buildDiscoveryUrl,
  normalizeIssuerInput,
  normalizeScopes,
  isStrictEmailVerified,
  probeOidcSetup,
} from "../src/server/utils/oidc.js";
import { runOidcCallbackRoute, runOidcStartRoute, runSessionRoute } from "../src/server/utils/auth-routes.js";
import { activatePendingSsoConfig, readSsoConfigRow, upsertSsoConfig } from "../src/server/utils/sso-store.js";
import { resolveOidcConfig } from "../src/server/utils/oidc.js";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const MIGRATIONS = [
  "0005_sso_config.sql",
  "0007_pending_sso_setup.sql",
  "0025_pure_sso_and_emergency.sql",
].map(file => fs.readFileSync(path.join(HERE, "..", "server", "db", "migrations", file), "utf8"));

const ENCRYPTION_KEY = Buffer.alloc(32, 7).toString("base64");
const ISSUER = "https://auth.nekomusume.uk/application/o/cloud-console";
const DISCOVERY = {
  issuer: `${ISSUER}/`,
  authorization_endpoint: `${ISSUER}/authorize/`,
  token_endpoint: `${ISSUER}/token/`,
  jwks_uri: `${ISSUER}/jwks/`,
  userinfo_endpoint: `${ISSUER}/userinfo/`,
  response_types_supported: ["code"],
  subject_types_supported: ["public"],
  id_token_signing_alg_values_supported: ["RS256"],
};
const ORIGIN = "https://cloud-console.gakiyukr.workers.dev";
const CLIENT_ID = "test-client-id";
const OWNER_EMAIL = "owner@example.com";
const OWNER_SUB = "hashed-user-id-owner";

const keyPair = crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });
const publicJwk = {
  ...keyPair.publicKey.export({ format: "jwk" }),
  kid: "test-key",
  use: "sig",
  alg: "RS256",
};

function base64urlJson(value) {
  return Buffer.from(JSON.stringify(value)).toString("base64url");
}

function signIdToken(overrides = {}) {
  const now = Math.floor(Date.now() / 1000);
  const header = { alg: "RS256", typ: "JWT", kid: "test-key" };
  const payload = {
    iss: DISCOVERY.issuer,
    aud: CLIENT_ID,
    sub: OWNER_SUB,
    email: OWNER_EMAIL,
    email_verified: true,
    nonce: overrides.nonce,
    preferred_username: "owner",
    iat: now,
    exp: now + 600,
    ...overrides,
  };
  const input = `${base64urlJson(header)}.${base64urlJson(payload)}`;
  const signature = crypto.sign("RSA-SHA256", Buffer.from(input), keyPair.privateKey).toString("base64url");
  return `${input}.${signature}`;
}

function jsonResponse(body, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

/** 依 URL pathname 回應 discovery / JWKS / token；token 回應使用傳入的 idToken。 */
function createIdpFetch(idToken) {
  return async (input) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/.well-known/openid-configuration")) {
      return jsonResponse(DISCOVERY);
    }
    if (url.pathname === new URL(DISCOVERY.jwks_uri).pathname) {
      return jsonResponse({ keys: [publicJwk] });
    }
    if (url.pathname === new URL(DISCOVERY.token_endpoint).pathname) {
      return jsonResponse({
        access_token: "test-access-token",
        token_type: "Bearer",
        expires_in: 300,
        id_token: idToken,
      });
    }
    if (url.pathname === new URL(DISCOVERY.userinfo_endpoint).pathname) {
      return jsonResponse({ sub: OWNER_SUB, email: OWNER_EMAIL, email_verified: true });
    }
    return new Response("not found", { status: 404 });
  };
}

async function seedSsoConfig(db, overrides = {}) {
  const encrypted = await encryptOidcClientSecret("test-client-secret", ENCRYPTION_KEY);
  await db
    .prepare(`INSERT INTO sso_config
      (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
       client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub,
       owner_email, scopes, username_claim, redirect_url)
      VALUES (1, ?1, '', '', '', ?2, ?3, ?4, ?5, ?6, ?7, ?5, 'openid profile email', 'preferred_username', '')`)
    .bind(
      overrides.issuer ?? ISSUER,
      overrides.clientId ?? CLIENT_ID,
      encrypted.clientSecretCiphertext,
      encrypted.clientSecretIv,
      overrides.ownerEmail ?? OWNER_EMAIL,
      overrides.enabled === false ? 0 : 1,
      overrides.ownerSub ?? "",
    )
    .run();
}

function makeDb() {
  return createTestD1(MIGRATIONS);
}

function envFor(db) {
  return { DB: db, CREDENTIAL_ENCRYPTION_KEY: ENCRYPTION_KEY };
}

function startRequest(query = "") {
  return new Request(`${ORIGIN}/api/auth/oidc/start${query}`);
}

function startStateFrom(location) {
  return new URL(location).searchParams.get("state");
}

// ─── sanitizeNext ─────────────────────────────────────────

test("sanitizeNext 接受正常路徑並剝除 fragment", () => {
  assert.equal(sanitizeNext("/lightsail?region=ap-northeast-1"), "/lightsail?region=ap-northeast-1");
  assert.equal(sanitizeNext("/instances/new#section"), "/instances/new");
  assert.equal(sanitizeNext("/"), "/");
  assert.equal(sanitizeNext(null), "/");
  assert.equal(sanitizeNext(""), "/");
});

test("sanitizeNext 拒絕開放重導與所有編碼繞過", () => {
  const bad = [
    "https://evil.com",
    "//evil.com",
    "///evil.com",
    "/\\evil.com",
    "/%5cevil.com",
    "/%5Cevil.com",
    "/%2f%2fevil.com",
    "/%252f%252fevil.com",
    "/%255cevil.com",
    "/\t/evil.com",
    "/\n/evil.com",
    "/ javascript:alert(1)",
    "javascript:alert(1)",
    "data:text/html,x",
    "/a/../b",
    "/%2e%2e/b",
    "/%00",
  ];
  for (const value of bad) {
    assert.equal(sanitizeNext(value), "/", `應拒絕 ${JSON.stringify(value)}`);
  }
});

test("sanitizeNext 拒絕登入流程自身（含尾斜線與 query 變體）", () => {
  const forbidden = [
    "/api/auth/oidc/start",
    "/api/auth/oidc/start/",
    "/api/auth/oidc/start?next=/x",
    "/API/Auth/OIDC/Start/",
    "/api/auth/callback",
    "/api/auth/callback/?code=x",
    "/api/auth/login",
    "/api/auth/login/",
    "/api/auth/emergency",
    "/emergency",
    "/emergency/",
    "/emergency?token=x",
  ];
  for (const value of forbidden) {
    assert.equal(sanitizeNext(value), "/", `應拒絕 ${JSON.stringify(value)}`);
  }
});

// ─── issuer / scope 正規化 ───────────────────────────────

test("issuer 支援完整 discovery 網址與尾斜線容錯", () => {
  const fromIssuer = normalizeIssuerInput("https://auth.nekomusume.uk/application/o/cloud-console/");
  const fromDiscovery = normalizeIssuerInput(
    "https://auth.nekomusume.uk/application/o/cloud-console/.well-known/openid-configuration",
  );
  assert.equal(fromIssuer.issuer, ISSUER);
  assert.equal(fromDiscovery.issuer, ISSUER);
  assert.equal(
    buildDiscoveryUrl(ISSUER),
    "https://auth.nekomusume.uk/application/o/cloud-console/.well-known/openid-configuration",
  );
  assert.equal(normalizeIssuerInput("http://auth.example.com").error, "Issuer URL 必須以 https:// 開頭");
  assert.equal(normalizeIssuerInput("javascript:alert(1)").error, "Issuer URL 必須以 https:// 開頭");
  assert.ok(normalizeIssuerInput("http://localhost:3000/oidc").issuer.startsWith("http://localhost"));
  assert.equal(normalizeScopes("profile email"), "openid profile email");
  assert.equal(normalizeScopes("openid profile profile"), "openid profile");
  assert.equal(isStrictEmailVerified({ email_verified: true }), true);
  assert.equal(isStrictEmailVerified({ email_verified: "true" }), false);
  assert.equal(isStrictEmailVerified({}), false);
});

// ─── /start ──────────────────────────────────────────────

test("GET /start 一律 302 導向 IdP：無 prompt、S256、寫入 D1 state 與綁定 Cookie", async () => {
  const db = makeDb();
  await seedSsoConfig(db);
  const env = envFor(db);
  const idpFetch = createIdpFetch(signIdToken({ nonce: "unused" }));

  // 即使已帶有效本地 session，方案 B 仍重新走 IdP（利於切換帳號同步）
  const existing = await createAuthSession(db, {
    authMethod: "sso",
    subject: OWNER_SUB,
    email: OWNER_EMAIL,
    username: "owner",
    now: Date.now(),
  });

  const response = await runOidcStartRoute({
    request: new Request(`${ORIGIN}/api/auth/oidc/start?next=/lightsail%3Fregion%3Dx%23frag`, {
      headers: { cookie: `cloud_console_session=${existing.token}` },
    }),
    env,
    fetchImpl: idpFetch,
  });

  assert.equal(response.status, 302);
  assert.equal(response.headers.get("cache-control"), "no-store");
  const location = response.headers.get("location");
  const url = new URL(location);
  assert.equal(url.origin, "https://auth.nekomusume.uk");
  assert.equal(url.pathname, "/application/o/cloud-console/authorize/");
  assert.equal(url.searchParams.get("response_type"), "code");
  assert.equal(url.searchParams.get("client_id"), CLIENT_ID);
  assert.equal(url.searchParams.get("code_challenge_method"), "S256");
  assert.ok(url.searchParams.get("code_challenge"));
  assert.ok(url.searchParams.get("state"));
  assert.ok(url.searchParams.get("nonce"));
  assert.ok(url.searchParams.get("scope").split(" ").includes("openid"));
  assert.equal(url.searchParams.has("prompt"), false);
  assert.equal(url.searchParams.get("redirect_uri"), `${ORIGIN}/api/auth/callback`);

  const cookies = getSetCookies(response);
  const bindHash = findCookie(cookies, "oidc_bind");
  assert.ok(bindHash, "應設定 oidc_bind");
  assert.ok(cookies.some(cookie => cookie.includes("Path=/api/auth/callback")));
  assert.ok(cookies.some(cookie => cookie.includes("Max-Age=600")));
  assert.ok(cookies.some(cookie => cookie.includes("HttpOnly")));

  const state = url.searchParams.get("state");
  const expectedHash = crypto.createHash("sha256").update(state).digest("hex");
  assert.equal(bindHash, expectedHash, "綁定 Cookie 應為 state 的 SHA-256");

  const row = await db.prepare("SELECT next_path AS nextPath, pending_id AS pendingId FROM oidc_auth_states").first();
  assert.equal(row.nextPath, "/lightsail?region=x");
  assert.equal(row.pendingId, "");
});

test("GET /start 在 SSO 停用或設定不存在時停在登入頁", async () => {
  const db = makeDb();
  await seedSsoConfig(db, { enabled: false });
  const env = envFor(db);
  const disabled = await runOidcStartRoute({
    request: startRequest(),
    env,
    fetchImpl: createIdpFetch(signIdToken({ nonce: "x" })),
  });
  assert.equal(disabled.status, 302);
  assert.equal(disabled.headers.get("location"), "/login?login_error=sso_disabled");

  await db.prepare("DELETE FROM sso_config").run();
  const unconfigured = await runOidcStartRoute({
    request: startRequest(),
    env,
    fetchImpl: createIdpFetch(signIdToken({ nonce: "x" })),
  });
  assert.equal(unconfigured.headers.get("location"), "/login?login_error=configuration");
});

// ─── /callback 成功路徑 ──────────────────────────────────

test("callback 成功：撤銷舊 session、簽發新 session/CSRF、雙鎖 TOFU、導向消毒後的 next", async () => {
  const db = makeDb();
  await seedSsoConfig(db);
  const env = envFor(db);

  const oldSession = await createAuthSession(db, {
    authMethod: "sso",
    subject: "old-sub",
    email: OWNER_EMAIL,
    username: "old",
    now: Date.now(),
  });

  // 先走 start 取得 state、nonce 與綁定 Cookie
  const idpFetch = createIdpFetch("placeholder");
  const start = await runOidcStartRoute({
    request: new Request(`${ORIGIN}/api/auth/oidc/start?next=/lightsail`, {
      headers: { cookie: `cloud_console_session=${oldSession.token}` },
    }),
    env,
    fetchImpl: idpFetch,
  });
  const startUrl = new URL(start.headers.get("location"));
  const state = startStateFrom(start.headers.get("location"));
  const nonceFromStart = startUrl.searchParams.get("nonce");
  const bindCookie = findCookie(getSetCookies(start), "oidc_bind");

  const callbackFetch = createIdpFetch(signIdToken({ nonce: nonceFromStart }));
  const callback = await runOidcCallbackRoute({
    request: new Request(`${ORIGIN}/api/auth/callback?state=${state}&code=auth-code`, {
      headers: {
        cookie: `cloud_console_session=${oldSession.token}; oidc_bind=${bindCookie}`,
        origin: ORIGIN,
        "cf-connecting-ip": "203.0.113.7",
      },
    }),
    env,
    fetchImpl: callbackFetch,
  });

  assert.equal(callback.status, 302);
  assert.equal(callback.headers.get("location"), "/lightsail");
  const cookies = getSetCookies(callback);
  const newToken = findCookie(cookies, "cloud_console_session");
  const csrfToken = findCookie(cookies, "cloud_console_csrf");
  assert.ok(newToken, "應簽發新 session");
  assert.notEqual(newToken, oldSession.token, "session ID 必須不同（防 fixation）");
  assert.ok(csrfToken, "應簽發 CSRF token");
  assert.equal(findCookie(cookies, "oidc_bind"), "", "綁定 Cookie 應被清除");

  const oldRow = await db.prepare("SELECT revoked_at AS revokedAt FROM auth_sessions WHERE token_hash = ?1")
    .bind(crypto.createHash("sha256").update(oldSession.token).digest("hex"))
    .first();
  assert.ok(oldRow.revokedAt, "舊 session 應被撤銷");

  const newRow = await db.prepare("SELECT auth_method AS authMethod, subject, email, username FROM auth_sessions WHERE token_hash = ?1")
    .bind(crypto.createHash("sha256").update(newToken).digest("hex"))
    .first();
  assert.equal(newRow.authMethod, "sso");
  assert.equal(newRow.subject, OWNER_SUB);
  assert.equal(newRow.email, OWNER_EMAIL);
  assert.equal(newRow.username, "owner");

  const sso = await db.prepare("SELECT owner_sub AS ownerSub FROM sso_config WHERE id = 1").first();
  assert.equal(sso.ownerSub, OWNER_SUB, "首次登入應 TOFU 鎖定 owner_sub");

  const sessionInfo = await runSessionRoute({
    request: new Request(`${ORIGIN}/api/session`, { headers: { cookie: `cloud_console_session=${newToken}` } }),
    env,
  });
  const payload = await sessionInfo.json();
  assert.equal(payload.authenticated, true);
  assert.equal(payload.auth_method, "sso");
  assert.equal(payload.csrf_token, csrfToken);

  const audit = await db.prepare("SELECT event FROM auth_audit_log WHERE event = 'auth_oidc_login'").first();
  assert.ok(audit, "應寫入 SSO 登入審計");
});

// ─── /callback 失敗路徑（不迴圈、固定錯誤碼） ────────────

async function startFlow(env, { fetchImpl } = {}) {
  const start = await runOidcStartRoute({
    request: startRequest(),
    env,
    fetchImpl: fetchImpl || createIdpFetch(signIdToken({ nonce: "placeholder" })),
  });
  const location = new URL(start.headers.get("location"));
  return {
    state: startStateFrom(start.headers.get("location")),
    nonce: location.searchParams.get("nonce"),
    bindCookie: findCookie(getSetCookies(start), "oidc_bind"),
  };
}

test("callback 失敗一律回 /login?login_error=<固定碼>，不導向啟動端點", async () => {
  const db = makeDb();
  await seedSsoConfig(db);
  const env = envFor(db);

  // IdP 帶回 error
  {
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?error=access_denied&state=${flow.state}`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=access_denied");
  }

  // 缺少綁定 Cookie（Login CSRF）
  {
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=oidc_failed");
  }

  // 綁定 Cookie 不符
  {
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${"0".repeat(64)}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=oidc_failed");
  }

  // state 重放：第一次成功、第二次同 state 必須失敗
  {
    const flow = await startFlow(env);
    const first = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(first.status, 302);
    assert.equal(first.headers.get("location"), "/");
    const replay = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(replay.headers.get("location"), "/login?login_error=oidc_failed");
  }

  for (const location of ["/login?login_error=access_denied", "/login?login_error=oidc_failed"]) {
    assert.ok(!location.includes("/api/auth/oidc/start"), "不得導回啟動端點");
  }
});

test("callback 帳號不符與未驗證 email 被雙鎖攔截", async () => {
  const db = makeDb();
  await seedSsoConfig(db);
  const env = envFor(db);

  // email 不符
  {
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce, email: "other@example.com" })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=owner_mismatch");
  }

  // email_verified 非 true
  {
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce, email_verified: false })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=email_unverified");
  }

  // owner_sub 已鎖定為其他值
  {
    await db.prepare("UPDATE sso_config SET owner_sub = 'another-sub' WHERE id = 1").run();
    const flow = await startFlow(env);
    const response = await runOidcCallbackRoute({
      request: new Request(`${ORIGIN}/api/auth/callback?state=${flow.state}&code=x`, {
        headers: { cookie: `oidc_bind=${flow.bindCookie}` },
      }),
      env,
      fetchImpl: createIdpFetch(signIdToken({ nonce: flow.nonce })),
    });
    assert.equal(response.headers.get("location"), "/login?login_error=owner_mismatch");
    const locked = await db.prepare("SELECT owner_sub AS ownerSub FROM sso_config WHERE id = 1").first();
    assert.equal(locked.ownerSub, "another-sub", "不符時不得改寫既有鎖定值");
  }
});

// ─── 守衛：應急 session 不受 SSO 設定影響、CSRF ─────────

test("應急 session 在 SSO 設定毀損時仍可通過 API 守衛，且非 GET 必須帶 CSRF", async () => {
  const db = makeDb();
  await seedSsoConfig(db);
  // 模擬 OIDC 設定完全損毀：清空 sso_config
  await db.prepare("DELETE FROM sso_config").run();
  const env = envFor(db);

  const emergency = await createAuthSession(db, {
    authMethod: "emergency",
    subject: "cli-emergency",
    email: "",
    username: "CLI 應急登入",
    now: Date.now(),
  });

  const withoutCsrf = await authorizeApiRequest(
    new Request(`${ORIGIN}/api/settings/oidc`, {
      method: "PUT",
      headers: { cookie: `cloud_console_session=${emergency.token}`, origin: ORIGIN },
    }),
    env,
  );
  assert.equal(withoutCsrf.status, 403);

  const withCsrf = await authorizeApiRequest(
    new Request(`${ORIGIN}/api/settings/oidc`, {
      method: "PUT",
      headers: {
        cookie: `cloud_console_session=${emergency.token}`,
        origin: ORIGIN,
        "x-csrf-token": emergency.csrfToken,
      },
    }),
    env,
  );
  assert.equal(withCsrf, null, "應急 session 應通過守衛（即使 SSO 設定不存在）");

  const sessionInfo = await runSessionRoute({
    request: new Request(`${ORIGIN}/api/session`, { headers: { cookie: `cloud_console_session=${emergency.token}` } }),
    env,
  });
  const payload = await sessionInfo.json();
  assert.equal(payload.authenticated, true);
  assert.equal(payload.auth_method, "emergency");
});

test("SSO session 在 owner_sub 不符或 SSO 停用時失效", async () => {
  const db = makeDb();
  await seedSsoConfig(db, { ownerSub: OWNER_SUB });
  const env = envFor(db);
  const session = await createAuthSession(db, {
    authMethod: "sso",
    subject: "different-sub",
    email: OWNER_EMAIL,
    username: "owner",
    now: Date.now(),
  });
  const denied = await authorizeApiRequest(
    new Request(`${ORIGIN}/api/machines`, {
      headers: { cookie: `cloud_console_session=${session.token}` },
    }),
    env,
  );
  assert.equal(denied.status, 401);

  await db.prepare("UPDATE sso_config SET owner_sub = ?1, enabled = 0 WHERE id = 1").bind(OWNER_SUB).run();
  const disabled = await authorizeApiRequest(
    new Request(`${ORIGIN}/api/machines`, {
      headers: { cookie: `cloud_console_session=${session.token}` },
    }),
    env,
  );
  assert.equal(disabled.status, 401);
});

// ─── 舊 schema 降級（migration 0025 尚未套用） ───────────

test("未套用 0025 的舊 sso_config 仍可降級讀取（enabled/ownerEmail 有預設值）", async () => {
  // 只載入 0005（舊 schema），模擬使用者尚未執行 migration
  const db = createTestD1([MIGRATIONS[0]]);
  const encrypted = await encryptOidcClientSecret("test-client-secret", ENCRYPTION_KEY);
  await db.prepare(`INSERT INTO sso_config
    (id, issuer, allowed_email, client_id, client_secret_ciphertext, client_secret_iv)
    VALUES (1, ?1, ?2, ?3, ?4, ?5)`)
    .bind(ISSUER, OWNER_EMAIL, CLIENT_ID, encrypted.clientSecretCiphertext, encrypted.clientSecretIv)
    .run();

  const row = await readSsoConfigRow(db);
  assert.equal(row.enabled, true);
  assert.equal(row.ownerEmail, OWNER_EMAIL);
  assert.equal(row.ownerSub, "");
  assert.equal(row.scopes, "openid profile email");

  const config = await resolveOidcConfig({ DB: db, CREDENTIAL_ENCRYPTION_KEY: ENCRYPTION_KEY });
  assert.equal(config.enabled, true);
  assert.equal(config.ownerEmail, OWNER_EMAIL);
  assert.equal(config.clientSecret, "test-client-secret");
});

// ─── OOBE pending 設定啟用 ──────────────────────────────

test("OOBE pending 設定可啟用為正式 sso_config（owner_sub 初始未鎖定）", async () => {
  const db = makeDb();
  const activated = await activatePendingSsoConfig(
    db,
    ENCRYPTION_KEY,
    {
      issuer: ISSUER,
      authorizationEndpoint: "",
      tokenEndpoint: "",
      jwksUri: "",
      clientId: CLIENT_ID,
      clientSecret: "oobe-secret",
      allowedEmail: OWNER_EMAIL,
    },
    "pending-id",
  );
  assert.equal(activated, true);
  const row = await db.prepare("SELECT owner_email AS ownerEmail, owner_sub AS ownerSub, enabled, allowed_email AS allowedEmail FROM sso_config WHERE id = 1").first();
  assert.equal(row.ownerEmail, OWNER_EMAIL);
  assert.equal(row.allowedEmail, OWNER_EMAIL);
  assert.equal(row.ownerSub, "");
  assert.equal(row.enabled, 1);
});

test("owner_email 未變但 issuer 僅尾斜線不同時，保存不會清除 owner_sub", async () => {
  const db = makeDb();
  await seedSsoConfig(db, { ownerSub: OWNER_SUB });
  const result = await upsertSsoConfig(db, ENCRYPTION_KEY, {
    enabled: true,
    ownerEmail: OWNER_EMAIL,
    issuer: ISSUER,
    clientId: CLIENT_ID,
    clientSecret: "",
    redirectUrl: "",
    scopes: "openid profile email",
    usernameClaim: "preferred_username",
  });
  assert.equal(result.clearSub, false);
  const row = await db.prepare("SELECT owner_sub AS ownerSub FROM sso_config WHERE id = 1").first();
  assert.equal(row.ownerSub, OWNER_SUB);
});

// ─── 預檢必須使用實際註冊的 redirect_uri ───────────────

test("probeOidcSetup 的 client 認證使用傳入的註冊 callback（非 localhost）", async () => {
  let capturedRedirect = "";
  const mockFetch = async (input, init) => {
    const url = new URL(String(input));
    if (url.pathname.endsWith("/.well-known/openid-configuration")) {
      return jsonResponse({
        issuer: "https://idp.example/",
        authorization_endpoint: "https://idp.example/authorize",
        token_endpoint: "https://idp.example/token",
        jwks_uri: "https://idp.example/jwks",
      });
    }
    if (url.pathname === "/jwks") {
      return jsonResponse({ keys: [publicJwk] });
    }
    if (url.pathname === "/token") {
      const body = new URLSearchParams(String(init?.body || ""));
      capturedRedirect = body.get("redirect_uri") || "";
      return jsonResponse({ error: "invalid_grant" }, 400);
    }
    return new Response("not found", { status: 404 });
  };

  const result = await probeOidcSetup(
    {
      email: OWNER_EMAIL,
      issuer: "https://idp.example",
      clientId: "test-client",
      clientSecret: "test-secret",
    },
    mockFetch,
    { redirectUri: "https://app.example/api/auth/callback" },
  );
  assert.equal(result.ok, true);
  assert.equal(capturedRedirect, "https://app.example/api/auth/callback");
});
