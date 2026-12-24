// POST /api/export：用 Worker 的 CREDENTIAL_ENCRYPTION_KEY 解密既有憑證，
// 匯出可搬遷到 Go 版 Cloud Console 的 JSON。
//
// 安全設計：
// - 需有效登入 session（requireApiSession；POST 另驗 CSRF 與 Origin）。
// - 回應 no-store + attachment；檔案含明文憑證，下載後應立即匯入並刪除。
// - 可選 body.reencrypt_key（Base64 32 bytes）：改用新金鑰重新加密憑證，
//   回應不含明文，適合金鑰輪換。
import { requireApiSession } from "@/server/api-guard";
import {
  decryptAwsCredentials,
  decryptOciCredentials,
  decryptOidcClientSecret,
  encryptAwsCredentials,
  encryptOciCredentials,
  encryptOidcClientSecret,
} from "@/server/utils/credential-crypto.js";
import { getEnv } from "@/server/env";
import { errorResponse, jsonResponse, readJsonBody } from "@/server/utils/http.js";

const EXPORT_TABLES = [
  "machines",
  "operation_log",
  "account_regions",
  "oci_account_regions",
  "oci_instance_cache",
  "instance_aliases",
  "ssh_public_keys",
  "share_links",
  "share_link_machines",
  "share_link_oci_targets",
  "share_link_daily_usage",
  "ddns_domains",
  "ddns_bindings",
  "proxies",
  "captcha_settings",
  "captcha_providers",
  "app_settings",
  "auth_audit_log",
];

function validBase64Key(value: unknown): boolean {
  if (typeof value !== "string" || !value) return false;
  try {
    return atob(value).length === 32;
  } catch {
    return false;
  }
}

async function fetchTable(db: D1Database, table: string): Promise<Record<string, any>[]> {
  try {
    const { results } = await db.prepare(`SELECT * FROM "${table}"`).all();
    return results ?? [];
  } catch {
    // 舊資料庫可能沒有某些表（例如尚未跑到的 migration）；略過而非中斷。
    return [];
  }
}

export async function POST(request: Request): Promise<Response> {
  const denied = await requireApiSession(request);
  if (denied) return denied;

  const env = await getEnv();
  const oldKey = env.CREDENTIAL_ENCRYPTION_KEY;
  if (!oldKey) {
    return errorResponse(503, "伺服器尚未設定憑證加密主金鑰");
  }

  const body = ((await readJsonBody(request)) ?? {}) as { reencrypt_key?: unknown };
  const newKey = typeof body.reencrypt_key === "string" ? body.reencrypt_key.trim() : "";
  if (newKey && !validBase64Key(newKey)) {
    return errorResponse(400, "reencrypt_key 必須是 32 bytes 的 Base64 值");
  }
  const targetKey = newKey || oldKey;
  const mode = newKey ? "reencrypted" : "plaintext";

  const out = {
    format: "cloud-console-export-v1",
    exported_at: new Date().toISOString(),
    source: "cloudflare-worker",
    credentials_mode: mode,
    tables: {} as Record<string, any[]>,
  };

  // AWS 帳號：解密後輸出明文，或以新金鑰重新加密。
  out.tables.aws_accounts = [];
  for (const account of await fetchTable(env.DB, "aws_accounts")) {
    const credentials = await decryptAwsCredentials({
      credentialCiphertext: account.credential_ciphertext,
      credentialIv: account.credential_iv,
      encryptionKeyVersion: account.encryption_key_version,
    }, oldKey);
    const base = {
      id: account.id,
      name: account.name,
      enabled: Boolean(account.enabled),
      is_default: Boolean(account.is_default),
      proxy_id: account.proxy_id ?? null,
      last_verified_at: account.last_verified_at ?? null,
      created_at: account.created_at,
      updated_at: account.updated_at,
    };
    if (newKey) {
      const encrypted = await encryptAwsCredentials(credentials, targetKey);
      out.tables.aws_accounts.push({
        ...base,
        credential_ciphertext: encrypted.credentialCiphertext,
        credential_iv: encrypted.credentialIv,
        access_key_hint: encrypted.accessKeyHint,
        encryption_key_version: encrypted.encryptionKeyVersion ?? 1,
      });
    } else {
      out.tables.aws_accounts.push({
        ...base,
        access_key_hint: account.access_key_hint,
        credentials,
      });
    }
  }

  // OCI 帳號：解密 PEM 後輸出明文，或以新金鑰重新加密。
  out.tables.oci_accounts = [];
  for (const account of await fetchTable(env.DB, "oci_accounts")) {
    const credentials = await decryptOciCredentials({
      keyCiphertext: account.key_ciphertext,
      keyIv: account.key_iv,
      encryptionKeyVersion: account.encryption_key_version,
    }, oldKey);
    const base = {
      id: account.id,
      name: account.name,
      tenancy_ocid: account.tenancy_ocid,
      user_ocid: account.user_ocid,
      fingerprint: account.fingerprint,
      region: account.region,
      compartment_ocid: account.compartment_ocid,
      enabled: Boolean(account.enabled),
      is_default: Boolean(account.is_default),
      proxy_id: account.proxy_id ?? null,
      plan_type: account.plan_type ?? null,
      last_verified_at: account.last_verified_at ?? null,
      created_at: account.created_at,
      updated_at: account.updated_at,
    };
    if (newKey) {
      const encrypted = await encryptOciCredentials(credentials, targetKey);
      out.tables.oci_accounts.push({
        ...base,
        key_ciphertext: encrypted.keyCiphertext,
        key_iv: encrypted.keyIv,
        key_hint: account.key_hint,
        encryption_key_version: encrypted.encryptionKeyVersion ?? 1,
      });
    } else {
      out.tables.oci_accounts.push({
        ...base,
        key_hint: account.key_hint,
        private_key_pem: credentials.privateKeyPem,
      });
    }
  }

  // SSO 設定：client secret 一併搬遷；其餘欄位原樣輸出。
  const ssoRows = await fetchTable(env.DB, "sso_config");
  out.tables.sso_config = [];
  for (const row of ssoRows) {
    const base = { ...row };
    delete base.client_secret_ciphertext;
    delete base.client_secret_iv;
    const clientSecret = await decryptOidcClientSecret({
      clientSecretCiphertext: row.client_secret_ciphertext,
      clientSecretIv: row.client_secret_iv,
    }, oldKey);
    if (newKey) {
      const encrypted = await encryptOidcClientSecret(clientSecret, targetKey);
      out.tables.sso_config.push({
        ...base,
        client_secret_ciphertext: encrypted.clientSecretCiphertext,
        client_secret_iv: encrypted.clientSecretIv,
      });
    } else {
      out.tables.sso_config.push({ ...base, client_secret: clientSecret });
    }
  }

  // 其餘業務表原樣輸出（DDNS/captcha/proxy 的密文仍以舊金鑰加密；
  // Go 版 M2 尚未使用這些功能，保留原值供未來遷移）。
  for (const table of EXPORT_TABLES) {
    out.tables[table] = await fetchTable(env.DB, table);
  }

  const stamp = new Date().toISOString().replace(/[:.]/g, "-");
  return jsonResponse(out, {
    headers: {
      "Content-Disposition": `attachment; filename="cloud-console-export-${stamp}.json"`,
      "X-Content-Type-Options": "nosniff",
    },
  });
}
