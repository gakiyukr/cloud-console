// 公開分享路由回歸測試：純 SSO 改造不得把分享連結（token 即憑證）誤傷。
// 驗證範圍：
// 1. 所有 /api/share/** 路由不含 session 守衛與 CSRF 驗證。
// 2. 分享頁不在 (console) 受保護群組下。
// 3. 真實 SQLite 載入分享相關 migrations 後，db.js 的 getShareLinkByToken
//    仍能依 token 取回連結與綁定機器／OCI 目標。
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { createTestD1 } from "./helpers/d1-sqlite.mjs";
import { getShareLinkByToken } from "../src/server/utils/db.js";
import { runSessionRoute } from "../src/server/utils/auth-routes.js";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const NEXT_APP = path.join(HERE, "..");

function walk(dir) {
  const entries = fs.readdirSync(dir, { withFileTypes: true });
  const files = [];
  for (const entry of entries) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      files.push(...walk(full));
    } else if (/\.(tsx?|jsx?)$/.test(entry.name)) {
      files.push(full);
    }
  }
  return files;
}

const SHARE_API_DIR = path.join(NEXT_APP, "src", "app", "api", "share");
const shareApiFiles = walk(SHARE_API_DIR);
const shareRouteFiles = shareApiFiles.filter(file => path.basename(file) === "route.ts");

test("公開分享 API 不套用 session 守衛或 CSRF（避免改純 SSO 後誤擋）", () => {
  assert.ok(shareRouteFiles.length >= 4, "應找到分享 API 路由");
  for (const file of shareRouteFiles) {
    const source = fs.readFileSync(file, "utf8");
    const relative = path.relative(NEXT_APP, file).replace(/\\/g, "/");
    assert.equal(
      /requireApiSession|authorizeApiRequest|authenticateRequest/.test(source),
      false,
      `${relative} 不應呼叫 session 守衛`,
    );
    assert.equal(/X-CSRF-Token|verifyCsrf|x-csrf-token/i.test(source), false, `${relative} 不應要求 CSRF`);
    // 分享 token 路由以 token 為憑證；cap 路由以人機驗證自我保護
    const protectedByShareMechanism = relative.includes("/cap/")
      ? /capjs-core|getCapSecret|verifyCaptchaToken|CAP_SCOPE/.test(source)
      : /getShareLinkByToken|verifyCaptchaToken|claimShare/.test(source);
    assert.ok(protectedByShareMechanism, `${relative} 應以分享 token／人機驗證或冷卻鎖自我保護`);
  }
});

test("公開分享頁位於 (console) 之外（免登入）", () => {
  const publicPage = path.join(NEXT_APP, "src", "app", "share", "[token]", "page.tsx");
  assert.ok(fs.existsSync(publicPage), "公開分享頁應存在");
  const consoleLayout = path.join(NEXT_APP, "src", "app", "(console)", "layout.tsx");
  assert.ok(!publicPage.includes(`${path.sep}(console)${path.sep}`), "分享頁不得在受保護群組");
  assert.ok(fs.existsSync(consoleLayout));
});

test("分享連結資料層仍可依 token 取回機器與 OCI 目標（真實 SQLite）", async () => {
  const migrations = [
    "0001_init.sql",
    "0003_accounts_and_users.sql",
    "0008_share_links.sql",
    "0016_oci_accounts.sql",
    "0020_share_link_daily_quota.sql",
    "0024_share_link_oci_targets.sql",
  ].map(file => fs.readFileSync(path.join(NEXT_APP, "server", "db", "migrations", file), "utf8"));
  const db = createTestD1(migrations);

  await db.prepare(`INSERT INTO machines (id, aws_account_id, region, instance_id, name, is_wavelength)
    VALUES (1, NULL, 'ap-northeast-1', 'i-1234567890', 'share-machine', 0)`).run();
  await db.prepare(`INSERT INTO oci_accounts
    (id, name, tenancy_ocid, user_ocid, fingerprint, region, compartment_ocid, key_ciphertext, key_iv, key_hint)
    VALUES (1, 'oci-share', 'ocid1.tenancy.test', 'ocid1.user.test', 'aa:bb', 'ap-tokyo-1',
      'ocid1.compartment.test', 'ciphertext', 'iv', 'hint')`).run();
  await db.prepare(`INSERT INTO share_links (id, name, token, cooldown_minutes, enabled)
    VALUES (1, 'public-link', 'secret-share-token', 5, 1)`).run();
  await db.prepare(`INSERT INTO share_link_machines (share_link_id, machine_id) VALUES (1, 1)`).run();
  await db.prepare(`INSERT INTO share_link_oci_targets
    (share_link_id, oci_account_id, region, instance_id, display_name)
    VALUES (1, 1, 'ap-tokyo-1', 'ocid1.instance.test', 'oci-target')`).run();

  const link = await getShareLinkByToken(db, "secret-share-token");
  assert.ok(link, "有效 token 應取得分享連結");
  assert.equal(link.name, "public-link");
  assert.equal(link.cooldownMinutes, 5);
  assert.equal(link.machines.length, 1);
  assert.equal(link.machines[0].id, 1);
  assert.equal(link.ociTargets.length, 1);
  assert.equal(link.ociTargets[0].instanceId, "ocid1.instance.test");

  assert.equal(await getShareLinkByToken(db, "wrong-token"), null);
});

test("公開頁的 session 查詢不會以 401 誤擋（未登入回 authenticated:false）", async () => {
  const migrations = ["0005_sso_config.sql", "0025_pure_sso_and_emergency.sql"].map(file =>
    fs.readFileSync(path.join(NEXT_APP, "server", "db", "migrations", file), "utf8"));
  const db = createTestD1(migrations);
  const response = await runSessionRoute({
    request: new Request("https://cloud-console.gakiyukr.workers.dev/api/session"),
    env: { DB: db },
  });
  assert.equal(response.status, 200);
  const payload = await response.json();
  assert.equal(payload.authenticated, false);
});
