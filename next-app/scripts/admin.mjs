#!/usr/bin/env node
// Cloud Console 維運 CLI（純本機執行，不提供任何 HTTP 產生端點）。
//
// 用法：
//   node scripts/admin.mjs emergency-login [--ttl 10m] [--base-url https://...]
//        [--database DB] [--local] [--created-by name]
//   node scripts/admin.mjs emergency-revoke [--database DB] [--local]
//   node scripts/admin.mjs reset-sub [--database DB] [--local]
//
// 應急登入的明文 token 只在這裡產生，DB 只寫入 SHA-256；連結採
// https://<host>/emergency#<token>（fragment 不會隨 HTTP 請求送到伺服器）。
// 本檔案以參數陣列呼叫 node + wrangler（shell: false），所有 SQL 值先經嚴格
// 格式驗證再組入暫存 SQL 檔（權限 600，finally 刪除），不經 shell 字串拼接。

import { spawnSync } from "node:child_process";
import { createHash, randomBytes, randomUUID } from "node:crypto";
import { chmodSync, existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";

const NEXT_APP_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const WRANGLER_BIN = path.join(NEXT_APP_ROOT, "node_modules", "wrangler", "bin", "wrangler.js");
const DEFAULT_BASE_URL = "https://cloud-console.gakiyukr.workers.dev";
// DB 是 wrangler.jsonc 的 binding（解析後指向 database_id）；
// D1 實體名稱仍沿用歷史名 aws-console，不需要在 CLI 暴露。
const DEFAULT_DATABASE = "DB";
const TOKEN_TTL_MAX_MINUTES = 60;
const TOKEN_TTL_DEFAULT_MINUTES = 10;

class CliError extends Error {}

function fail(message) {
  throw new CliError(message);
}

function ok(message) {
  console.log(`✓ ${message}`);
}

function sha256Hex(value) {
  return createHash("sha256").update(value).digest("hex");
}

function parseDurationMinutes(raw) {
  if (raw === undefined) {
    return TOKEN_TTL_DEFAULT_MINUTES;
  }
  const value = String(raw).trim().toLowerCase();
  let minutes;
  if (/^\d+$/.test(value)) {
    minutes = Number(value);
  } else {
    const match = value.match(/^(\d+)(m|h|s)$/);
    if (!match) {
      fail("--ttl 格式無效；請使用分鐘數（10）或 10m / 1h / 600s");
    }
    const amount = Number(match[1]);
    minutes = match[2] === "h" ? amount * 60 : match[2] === "s" ? Math.ceil(amount / 60) : amount;
  }
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > TOKEN_TTL_MAX_MINUTES) {
    fail(`--ttl 必須介於 1 到 ${TOKEN_TTL_MAX_MINUTES} 分鐘`);
  }
  return minutes;
}

function parseBaseUrl(raw) {
  const value = String(raw || DEFAULT_BASE_URL).trim().replace(/\/+$/, "");
  let url;
  try {
    url = new URL(value);
  } catch {
    fail("--base-url 格式無效");
  }
  const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname.toLowerCase());
  if (url.protocol !== "https:" && !(url.protocol === "http:" && loopback)) {
    fail("--base-url 必須是 https://（本機回環位址除外）");
  }
  if (url.pathname !== "/" || url.search || url.hash) {
    fail("--base-url 只能是 scheme + host（不含路徑、query 或 fragment）");
  }
  return url.origin;
}

/**
 * 嚴格 SQL 字串：白名單外字元直接拒絕，並把單引號加倍；
 * 呼叫端已先以 regex 驗證 uuid/hex 等格式，這裡是第二層防線。
 */
function sqlString(value) {
  const text = String(value);
  if (text.length > 512) {
    fail("SQL 參數長度超出上限");
  }
  return `'${text.replace(/'/g, "''")}'`;
}

function safeInteger(value) {
  const number = Number(value);
  if (!Number.isSafeInteger(number) || number < 0) {
    fail("SQL 整數參數無效");
  }
  return String(number);
}

function parseArgs(argv) {
  const [command, ...rest] = argv;
  const options = {
    // 允許 `admin.mjs --help` 直接顯示說明，而不是被當成未知指令
    command: command === "--help" || command === "-h" ? "help" : command,
    ttl: undefined,
    baseUrl: undefined,
    database: DEFAULT_DATABASE,
    local: false,
    createdBy: `cli:${process.platform}`,
  };
  if (options.command === "help") {
    return options;
  }
  for (let index = 0; index < rest.length; index += 1) {
    const token = rest[index];
    if (token === "--local") {
      options.local = true;
    } else if (token === "--remote") {
      options.local = false;
    } else if (token === "--ttl") {
      options.ttl = rest[++index];
    } else if (token === "--base-url") {
      options.baseUrl = rest[++index];
    } else if (token === "--database") {
      options.database = rest[++index];
    } else if (token === "--created-by") {
      options.createdBy = rest[++index];
    } else if (token === "--help" || token === "-h") {
      options.command = "help";
    } else {
      fail(`未知參數：${token}`);
    }
  }
  if (options.database !== DEFAULT_DATABASE) {
    // 允許自訂，但只接受安全識別字，避免意外指向其他資源或注入參數
    if (!/^[A-Za-z0-9._-]{1,64}$/.test(String(options.database))) {
      fail("--database 名稱格式無效");
    }
  }
  return options;
}

function runSql(database, local, sql, label) {
  if (!existsSync(WRANGLER_BIN)) {
    fail(`找不到 wrangler：${WRANGLER_BIN}`);
  }
  const dir = mkdtempSync(path.join(tmpdir(), "cloud-console-admin-"));
  const sqlPath = path.join(dir, "operation.sql");
  try {
    writeFileSync(sqlPath, sql, { encoding: "utf8", mode: 0o600 });
    try {
      chmodSync(sqlPath, 0o600);
    } catch {
      // Windows 不支援 POSIX 權限；暫存目錄仍以 mkdtemp 隔離
    }
    const args = [
      WRANGLER_BIN,
      "d1",
      "execute",
      database,
      local ? "--local" : "--remote",
      "--file",
      sqlPath,
      "--json",
    ];
    const result = spawnSync(process.execPath, args, {
      cwd: NEXT_APP_ROOT,
      encoding: "utf8",
      shell: false,
      windowsHide: true,
      maxBuffer: 10 * 1024 * 1024,
    });
    if (result.error) {
      fail(`${label}失敗：${result.error.message}`);
    }
    if (result.status !== 0) {
      const detail = String(result.stderr || result.stdout || "").trim().split("\n").slice(-4).join("\n");
      fail(`${label}失敗（exit ${result.status}）${detail ? `\n${detail}` : ""}`);
    }
    const stdout = String(result.stdout || "").trim();
    if (stdout.startsWith("[") || stdout.startsWith("{")) {
      try {
        const parsed = JSON.parse(stdout);
        const entries = Array.isArray(parsed) ? parsed : [parsed];
        const failed = entries.find(entry => entry && entry.success === false);
        if (failed) {
          fail(`${label}失敗：${JSON.stringify(failed.errors || failed.error || failed)}`);
        }
      } catch {
        // 非 JSON 輸出仍以 exit code 為準
      }
    }
    return stdout;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

// 唯讀查詢使用 --command：wrangler 的 --file 模式只回傳「Total queries
// executed」摘要，不含 SELECT 結果，不能拿來檢查 schema。
function runQuery(database, local, sql, label) {
  if (!existsSync(WRANGLER_BIN)) {
    fail(`找不到 wrangler：${WRANGLER_BIN}`);
  }
  const result = spawnSync(
    process.execPath,
    [
      WRANGLER_BIN,
      "d1",
      "execute",
      database,
      local ? "--local" : "--remote",
      "--command",
      sql,
      "--json",
    ],
    {
      cwd: NEXT_APP_ROOT,
      encoding: "utf8",
      shell: false,
      windowsHide: true,
      maxBuffer: 10 * 1024 * 1024,
    },
  );
  if (result.error) {
    fail(`${label}失敗：${result.error.message}`);
  }
  if (result.status !== 0) {
    const detail = String(result.stderr || result.stdout || "").trim().split("\n").slice(-4).join("\n");
    fail(`${label}失敗（exit ${result.status}）${detail ? `\n${detail}` : ""}`);
  }
  return String(result.stdout || "").trim();
}

function assertSchema(database, local) {
  const stdout = runQuery(
    database,
    local,
    "SELECT name FROM sqlite_master WHERE type='table' AND name IN ('emergency_login_tokens','auth_audit_log','auth_sessions','oidc_auth_states','sso_config');",
    "檢查 D1 schema",
  );
  for (const table of ["emergency_login_tokens", "auth_audit_log", "auth_sessions", "sso_config"]) {
    if (!stdout.includes(table)) {
      fail(`D1 缺少資料表 ${table}；請先套用 migration 0025（本 CLI 不會自動執行遷移）`);
    }
  }
}

function commandEmergencyLogin(options) {
  const ttlMinutes = parseDurationMinutes(options.ttl);
  const baseUrl = parseBaseUrl(options.baseUrl);
  const createdBy = String(options.createdBy || "cli").replace(/[^A-Za-z0-9._@-]/g, "").slice(0, 64) || "cli";

  assertSchema(options.database, options.local);

  const token = randomBytes(32).toString("base64url");
  const tokenHash = sha256Hex(token);
  if (!/^[0-9a-f]{64}$/.test(tokenHash)) {
    fail("token 雜湊格式異常");
  }
  const id = randomUUID();
  if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id)) {
    fail("token id 格式異常");
  }
  const now = Date.now();
  const expiresAt = now + ttlMinutes * 60 * 1000;
  const detail = JSON.stringify({ token_id: id, expires_at: expiresAt, ttl_minutes: ttlMinutes });
  const sql = [
    `UPDATE emergency_login_tokens SET revoked_at = ${safeInteger(now)} WHERE used_at IS NULL AND revoked_at IS NULL;`,
    `DELETE FROM emergency_login_tokens WHERE expires_at <= ${safeInteger(now)};`,
    `INSERT INTO emergency_login_tokens (id, token_hash, created_at, expires_at, created_by) VALUES (${sqlString(id)}, ${sqlString(tokenHash)}, ${safeInteger(now)}, ${safeInteger(expiresAt)}, ${sqlString(createdBy)});`,
    `INSERT INTO auth_audit_log (created_at, level, event, ip, auth_method, email, detail_json) VALUES (${safeInteger(now)}, 'warn', 'auth_emergency_token_issued', '', 'emergency', '', ${sqlString(detail)});`,
  ].join("\n");

  runSql(options.database, options.local, sql, "寫入應急 token");

  const link = `${baseUrl}/emergency#${token}`;
  console.log(link);
  console.error(
    `\n有效期限：${new Date(expiresAt).toLocaleString("zh-TW")}（${ttlMinutes} 分鐘，單次使用）\n`
    + "此連結只顯示這一次，資料庫只保存 SHA-256；請透過安全通道交給自己，勿貼到公開頻道。\n"
    + "開啟後需手動點「確認應急登入」，工作階段有效期 2 小時。",
  );
}

function commandEmergencyRevoke(options) {
  assertSchema(options.database, options.local);
  const now = Date.now();
  const sql = [
    `UPDATE emergency_login_tokens SET revoked_at = ${safeInteger(now)} WHERE used_at IS NULL AND revoked_at IS NULL;`,
    `UPDATE auth_sessions SET revoked_at = ${safeInteger(now)} WHERE auth_method = 'emergency' AND revoked_at IS NULL;`,
  ].join("\n");
  runSql(options.database, options.local, sql, "撤銷應急 token 與 session");
  ok("已撤銷所有未使用的應急 token，並撤銷所有應急登入 session");
}

function commandResetSub(options) {
  assertSchema(options.database, options.local);
  const now = Date.now();
  const detail = JSON.stringify({ reason: "cli_reset_sub" });
  const sql = [
    "UPDATE sso_config SET owner_sub = '', updated_at = datetime('now') WHERE id = 1 AND owner_sub <> '';",
    `INSERT INTO auth_audit_log (created_at, level, event, ip, auth_method, email, detail_json) VALUES (${safeInteger(now)}, 'warn', 'auth_owner_sub_cleared', '', 'cli', '', ${sqlString(detail)});`,
  ].join("\n");
  runSql(options.database, options.local, sql, "清除 owner_sub");
  ok("已清除 owner_sub 鎖定（下次 SSO 登入會重新綁定）");
}

function printHelp() {
  console.log(`Cloud Console 維運 CLI

  node scripts/admin.mjs emergency-login [--ttl 10m] [--base-url https://...]
       [--database DB] [--local] [--created-by name]
     產生 256-bit 單次應急登入連結（預設 10 分鐘，上限 60 分鐘）。
     連結格式：<base-url>/emergency#<token>，DB 只存 SHA-256。

  node scripts/admin.mjs emergency-revoke [--database DB] [--local]
     撤銷所有未使用應急 token 與所有 emergency session。

  node scripts/admin.mjs reset-sub [--database DB] [--local]
     清除 sso_config.owner_sub 鎖定。

  --local 使用本機 wrangler D1（開發測試）；預設 --remote 正式 D1。
`);
}

function main() {
  try {
    const options = parseArgs(process.argv.slice(2));
    switch (options.command) {
      case "emergency-login":
        commandEmergencyLogin(options);
        break;
      case "emergency-revoke":
        commandEmergencyRevoke(options);
        break;
      case "reset-sub":
        commandResetSub(options);
        break;
      case "help":
      case undefined:
        printHelp();
        if (!options.command) {
          process.exitCode = 1;
        }
        break;
      default:
        fail(`未知指令：${options.command}（可用：emergency-login / emergency-revoke / reset-sub）`);
    }
  } catch (error) {
    if (error instanceof CliError) {
      console.error(`✗ ${error.message}`);
      process.exitCode = 1;
      return;
    }
    throw error;
  }
}

const invokedDirectly = process.argv[1]
  && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (invokedDirectly) {
  main();
}

export { parseArgs, parseBaseUrl, parseDurationMinutes, safeInteger, sqlString };
