// CLI 應急登入測試：DB 只存 SHA-256、TTL、原子單次消耗（含併發）、
// OIDC 完全故障時仍可登入、Origin/Content-Type 防護與 CLI 參數驗證。
import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { createTestD1, findCookie, getSetCookies } from "./helpers/d1-sqlite.mjs";
import {
  EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES,
  buildEmergencyToken,
  consumeEmergencyToken,
  issueEmergencyToken,
  revokePendingEmergencyTokens,
} from "../src/server/utils/emergency.js";
import { runEmergencyLoginRoute, runSessionRoute } from "../src/server/utils/auth-routes.js";
import { authorizeApiRequest } from "../src/server/utils/guard.js";
import { parseArgs, parseBaseUrl, parseDurationMinutes, safeInteger, sqlString } from "../scripts/admin.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const MIGRATIONS = [
  "0005_sso_config.sql",
  "0007_pending_sso_setup.sql",
  "0025_pure_sso_and_emergency.sql",
].map(file => fs.readFileSync(path.join(HERE, "..", "server", "db", "migrations", file), "utf8"));

const ORIGIN = "https://cloud-console.gakiyukr.workers.dev";

function makeDb() {
  const db = createTestD1(MIGRATIONS);
  return db;
}

function envFor(db) {
  return { DB: db };
}

function emergencyRequest(body, headers = {}) {
  return new Request(`${ORIGIN}/api/auth/emergency`, {
    method: "POST",
    headers: {
      "content-type": "application/json",
      origin: ORIGIN,
      "cf-connecting-ip": "203.0.113.9",
      ...headers,
    },
    body: JSON.stringify(body),
  });
}

// ─── token 產生與儲存 ────────────────────────────────────

test("應急 token 為 256-bit、DB 只存 SHA-256 且不保存明文", async () => {
  const db = makeDb();
  const now = Date.now();
  const record = await buildEmergencyToken({ now, ttlMinutes: EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES });
  assert.match(record.token, /^[A-Za-z0-9_-]{43}$/);
  assert.match(record.tokenHash, /^[0-9a-f]{64}$/);
  assert.equal(record.expiresAt, now + EMERGENCY_TOKEN_DEFAULT_TTL_MINUTES * 60 * 1000);
  assert.equal(
    record.tokenHash,
    crypto.createHash("sha256").update(record.token).digest("hex"),
    "hash 必須是 token 的 SHA-256",
  );

  await issueEmergencyToken(db, { ...record, createdBy: "cli:test" });
  const rows = (await db.prepare("SELECT * FROM emergency_login_tokens").all()).results;
  assert.equal(rows.length, 1);
  const serialized = JSON.stringify(rows);
  assert.equal(serialized.includes(record.token), false, "DB 不得出現明文 token");
  assert.equal(rows[0].token_hash, record.tokenHash);
  assert.equal(rows[0].created_by, "cli:test");

  const audit = (await db.prepare("SELECT event, detail_json AS detail FROM auth_audit_log").all()).results;
  assert.equal(audit.length, 0, "issueEmergencyToken 不應自行寫審計（由 CLI/Router 負責）");
});

test("過期 token 無法使用", async () => {
  const db = makeDb();
  const now = Date.now();
  const record = await buildEmergencyToken({ now: now - 60_000, ttlMinutes: 10 });
  await issueEmergencyToken(db, record);
  await db.prepare("UPDATE emergency_login_tokens SET expires_at = ?1 WHERE token_hash = ?2")
    .bind(now - 1, record.tokenHash)
    .run();
  assert.equal(await consumeEmergencyToken(db, record.token, "203.0.113.9", now), null);
});

test("同一 token 二次使用被拒絕，used_at 與 used_ip 有記錄", async () => {
  const db = makeDb();
  const now = Date.now();
  const record = await buildEmergencyToken({ now });
  await issueEmergencyToken(db, record);

  const first = await consumeEmergencyToken(db, record.token, "203.0.113.9", now + 1000);
  assert.ok(first);
  assert.equal(first.id, record.id);

  const second = await consumeEmergencyToken(db, record.token, "203.0.113.9", now + 2000);
  assert.equal(second, null);

  const row = await db.prepare("SELECT used_at AS usedAt, used_ip AS usedIp FROM emergency_login_tokens WHERE id = ?1")
    .bind(record.id)
    .first();
  assert.equal(row.usedAt, now + 1000);
  assert.equal(row.usedIp, "203.0.113.9");
});

test("併發消耗同一 token 僅一次成功", async () => {
  const db = makeDb();
  const record = await buildEmergencyToken({ now: Date.now() });
  await issueEmergencyToken(db, record);
  const now = Date.now();
  const results = await Promise.all([
    consumeEmergencyToken(db, record.token, "203.0.113.9", now),
    consumeEmergencyToken(db, record.token, "203.0.113.10", now),
    consumeEmergencyToken(db, record.token, "203.0.113.11", now),
  ]);
  assert.equal(results.filter(Boolean).length, 1, "併發下只能有一個請求成功");
});

test("新 token 會撤銷舊的未使用 token；revokePendingEmergencyTokens 可全部撤銷", async () => {
  const db = makeDb();
  const now = Date.now();
  const first = await buildEmergencyToken({ now });
  await issueEmergencyToken(db, first);
  const second = await buildEmergencyToken({ now: now + 1000 });
  await issueEmergencyToken(db, second);

  assert.equal(await consumeEmergencyToken(db, first.token, "203.0.113.9", now + 2000), null);
  assert.ok(await consumeEmergencyToken(db, second.token, "203.0.113.9", now + 2000));

  const third = await buildEmergencyToken({ now: now + 3000 });
  await issueEmergencyToken(db, third);
  const revoked = await revokePendingEmergencyTokens(db, now + 4000);
  assert.ok(revoked >= 1);
  assert.equal(await consumeEmergencyToken(db, third.token, "203.0.113.9", now + 5000), null);
});

// ─── HTTP 端點 ──────────────────────────────────────────

test("OIDC 完全故障（設定指向壞 issuer）時，應急登入仍成功並標記 emergency", async () => {
  const db = makeDb();
  // 指向不存在的 IdP；runEmergencyLoginRoute 完全不應呼叫 discovery
  await db.prepare(`INSERT INTO sso_config
    (id, issuer, authorization_endpoint, token_endpoint, jwks_uri, client_id,
     client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_sub,
     owner_email, scopes, username_claim, redirect_url)
    VALUES (1, 'https://auth.invalid.example/application/o/cloud-console', '', '', '', 'client',
      'ciphertext', 'iv', 'owner@example.com', 1, '', 'owner@example.com',
      'openid profile email', 'preferred_username', '')`).run();

  const record = await buildEmergencyToken({ now: Date.now() });
  await issueEmergencyToken(db, record);
  const env = envFor(db);

  const response = await runEmergencyLoginRoute({
    request: emergencyRequest({ token: record.token }),
    env,
    now: Date.now() + 1000,
  });
  assert.equal(response.status, 200);
  assert.equal(response.headers.get("cache-control"), "no-store");
  assert.equal(response.headers.get("referrer-policy"), "no-referrer");
  const payload = await response.json();
  assert.equal(payload.ok, true);
  assert.equal(payload.auth_method, "emergency");
  assert.ok(payload.csrf_token);

  const cookies = getSetCookies(response);
  const sessionToken = findCookie(cookies, "cloud_console_session");
  assert.ok(sessionToken);
  assert.ok(cookies.some(cookie => cookie.includes("Max-Age=7200")));

  const row = await db.prepare("SELECT auth_method AS authMethod, subject, email, expires_at AS expiresAt FROM auth_sessions WHERE token_hash = ?1")
    .bind(crypto.createHash("sha256").update(sessionToken).digest("hex"))
    .first();
  assert.equal(row.authMethod, "emergency");
  assert.equal(row.subject, "cli-emergency");
  assert.equal(row.email, "owner@example.com");

  const sessionInfo = await runSessionRoute({
    request: new Request(`${ORIGIN}/api/session`, { headers: { cookie: `cloud_console_session=${sessionToken}` } }),
    env,
  });
  assert.equal((await sessionInfo.json()).auth_method, "emergency");

  const authorized = await authorizeApiRequest(
    new Request(`${ORIGIN}/api/settings/oidc`, {
      method: "PUT",
      headers: {
        cookie: `cloud_console_session=${sessionToken}`,
        origin: ORIGIN,
        "x-csrf-token": payload.csrf_token,
      },
    }),
    env,
  );
  assert.equal(authorized, null, "應急 session 即使 SSO 設定故障仍須能操作設定");

  const audit = await db.prepare("SELECT event, detail_json AS detail FROM auth_audit_log WHERE event = 'auth_emergency_login'").first();
  assert.ok(audit);
  assert.equal(String(audit.detail).includes(record.token), false, "審計不得包含明文 token");
});

test("應急端點嚴格檢查 Origin 與 Content-Type", async () => {
  const db = makeDb();
  const record = await buildEmergencyToken({ now: Date.now() });
  await issueEmergencyToken(db, record);
  const env = envFor(db);

  const missingOrigin = await runEmergencyLoginRoute({
    request: new Request(`${ORIGIN}/api/auth/emergency`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ token: record.token }),
    }),
    env,
  });
  assert.equal(missingOrigin.status, 403);

  const wrongOrigin = await runEmergencyLoginRoute({
    request: emergencyRequest({ token: record.token }, { origin: "https://evil.example" }),
    env,
  });
  assert.equal(wrongOrigin.status, 403);

  const wrongType = await runEmergencyLoginRoute({
    request: emergencyRequest("token", { "content-type": "text/plain" }),
    env,
  });
  assert.equal(wrongType.status, 415);

  const invalidToken = await runEmergencyLoginRoute({
    request: emergencyRequest({ token: "x".repeat(43) }),
    env,
  });
  assert.equal(invalidToken.status, 401);
  assert.equal((await invalidToken.json()).error, "應急登入連結無效或已過期");
});

test("缺少 sso_config（全新資料庫）時應急登入仍可建立 session", async () => {
  const db = makeDb();
  const record = await buildEmergencyToken({ now: Date.now() });
  await issueEmergencyToken(db, record);
  const response = await runEmergencyLoginRoute({
    request: emergencyRequest({ token: record.token }),
    env: envFor(db),
  });
  assert.equal(response.status, 200);
  const sessionToken = findCookie(getSetCookies(response), "cloud_console_session");
  const row = await db.prepare("SELECT email FROM auth_sessions WHERE token_hash = ?1")
    .bind(crypto.createHash("sha256").update(sessionToken).digest("hex"))
    .first();
  assert.equal(row.email, "", "讀不到 owner_email 時仍建立 session，email 留空");
});

// ─── CLI 參數與 SQL 安全 ────────────────────────────────

test("CLI --ttl 解析與上限", () => {
  assert.equal(parseDurationMinutes(undefined), 10);
  assert.equal(parseDurationMinutes("10"), 10);
  assert.equal(parseDurationMinutes("10m"), 10);
  assert.equal(parseDurationMinutes("1h"), 60);
  assert.equal(parseDurationMinutes("600s"), 10);
  assert.throws(() => parseDurationMinutes("0"));
  assert.throws(() => parseDurationMinutes("61"));
  assert.throws(() => parseDurationMinutes("abc"));
});

test("CLI --base-url 只接受站點 origin", () => {
  assert.equal(parseBaseUrl("https://example.com/"), "https://example.com");
  assert.equal(parseBaseUrl(undefined), "https://cloud-console.gakiyukr.workers.dev");
  assert.throws(() => parseBaseUrl("http://example.com"));
  assert.throws(() => parseBaseUrl("https://example.com/path"));
  assert.throws(() => parseBaseUrl("https://example.com?x=1"));
});

test("CLI SQL 值嚴格驗證與跳脫", () => {
  assert.equal(sqlString("O'Reilly"), "'O''Reilly'");
  assert.equal(safeInteger(123), "123");
  assert.throws(() => safeInteger(-1));
  assert.throws(() => safeInteger(1.5));
  const parsed = parseArgs(["emergency-login", "--ttl", "10m", "--local", "--created-by", "ops"]);
  assert.equal(parsed.command, "emergency-login");
  assert.equal(parsed.ttl, "10m");
  assert.equal(parsed.local, true);
  assert.equal(parsed.createdBy, "ops");
  assert.throws(() => parseArgs(["emergency-login", "--database", "bad name; DROP TABLE"]));
});
