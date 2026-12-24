import { base64ToBytes, bytesToBase64 } from "./bytes.js";

const KEY_VERSION = 1;
// 注意：AAD 前綴含歷史品牌名 aws-console，屬於資料格式的一部分。
// 既有 D1 密文都以這些字串加密；即使 Worker/品牌已改名為 cloud-console，
// 這些前綴也必須永久保留，否則所有既有憑證與 secret 將無法解密。
const AAD = new TextEncoder().encode(`aws-console-credentials:v${KEY_VERSION}`);

async function importEncryptionKey(base64Key) {
  const keyBytes = base64ToBytes(base64Key, "憑證加密主金鑰格式無效");
  if (keyBytes.byteLength !== 32) {
    throw new Error("CREDENTIAL_ENCRYPTION_KEY 必須是 32 位元組的 Base64 值");
  }
  return crypto.subtle.importKey("raw", keyBytes, "AES-GCM", false, ["encrypt", "decrypt"]);
}

/** 將 AWS 憑證加密為可寫入 D1 的欄位；回傳值不包含明文。 */
export async function encryptAwsCredentials(credentials, base64Key) {
  const payload = {
    accessKeyId: String(credentials.accessKeyId || "").trim(),
    secretAccessKey: String(credentials.secretAccessKey || ""),
    sessionToken: String(credentials.sessionToken || ""),
  };
  if (!payload.accessKeyId || !payload.secretAccessKey) {
    throw new Error("Access Key ID 與 Secret Access Key 為必填");
  }

  const iv = crypto.getRandomValues(new Uint8Array(12));
  const key = await importEncryptionKey(base64Key);
  const encrypted = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: AAD, tagLength: 128 },
    key,
    new TextEncoder().encode(JSON.stringify(payload)),
  );
  return {
    credentialCiphertext: bytesToBase64(new Uint8Array(encrypted)),
    credentialIv: bytesToBase64(iv),
    accessKeyHint: payload.accessKeyId.slice(-4),
    encryptionKeyVersion: KEY_VERSION,
  };
}

/** 解密 D1 帳號資料；只有伺服器端 AWS 呼叫可使用此函式。 */
export async function decryptAwsCredentials(account, base64Key) {
  if (Number(account.encryptionKeyVersion) !== KEY_VERSION) {
    throw new Error("不支援此 AWS 憑證的加密版本");
  }
  try {
    const key = await importEncryptionKey(base64Key);
    const decrypted = await crypto.subtle.decrypt(
      {
        name: "AES-GCM",
        iv: base64ToBytes(account.credentialIv),
        additionalData: AAD,
        tagLength: 128,
      },
      key,
      base64ToBytes(account.credentialCiphertext),
    );
    return JSON.parse(new TextDecoder().decode(decrypted));
  } catch (error) {
    if (String(error?.message || "").includes("CREDENTIAL_ENCRYPTION_KEY"))
      throw error;
    throw new Error("AWS 憑證解密失敗，請確認加密主金鑰未被更換");
  }
}

// OCI 憑證獨立 AAD 網域
const OCI_CREDENTIALS_AAD = new TextEncoder().encode(`oci-console-credentials:v${KEY_VERSION}`);

/** 將 OCI API 簽章私鑰（PEM）加密為可寫入 D1 的欄位；回傳值不包含明文。 */
export async function encryptOciCredentials(credentials, base64Key) {
  const payload = {
    privateKeyPem: String(credentials.privateKeyPem || "").trim(),
  };
  if (!payload.privateKeyPem) {
    throw new Error("PEM 私鑰為必填");
  }

  const iv = crypto.getRandomValues(new Uint8Array(12));
  const key = await importEncryptionKey(base64Key);
  const encrypted = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: OCI_CREDENTIALS_AAD, tagLength: 128 },
    key,
    new TextEncoder().encode(JSON.stringify(payload)),
  );
  return {
    keyCiphertext: bytesToBase64(new Uint8Array(encrypted)),
    keyIv: bytesToBase64(iv),
    encryptionKeyVersion: KEY_VERSION,
  };
}

/** 解密 D1 帳號資料；只有伺服器端 OCI 呼叫可使用此函式。 */
export async function decryptOciCredentials(account, base64Key) {
  if (Number(account.encryptionKeyVersion) !== KEY_VERSION) {
    throw new Error("不支援此 OCI 憑證的加密版本");
  }
  try {
    const key = await importEncryptionKey(base64Key);
    const decrypted = await crypto.subtle.decrypt(
      {
        name: "AES-GCM",
        iv: base64ToBytes(account.keyIv),
        additionalData: OCI_CREDENTIALS_AAD,
        tagLength: 128,
      },
      key,
      base64ToBytes(account.keyCiphertext),
    );
    return JSON.parse(new TextDecoder().decode(decrypted));
  } catch (error) {
    if (String(error?.message || "").includes("CREDENTIAL_ENCRYPTION_KEY"))
      throw error;
    throw new Error("OCI 憑證解密失敗，請確認加密主金鑰未被更換");
  }
}

// OIDC client secret 使用獨立 AAD 網域，與 AWS 憑證密文隔離；
// 正式設定與 pending 暫存各一組，避免密文跨用途重放。
const OIDC_SECRET_AAD = `aws-console-oidc-secret:v${KEY_VERSION}`;
const PENDING_OIDC_SECRET_AAD = `aws-console-pending-oidc-secret:v${KEY_VERSION}`;
// DDNS（Cloudflare API Token）同樣獨立成網域
const DDNS_TOKEN_AAD = `aws-console-ddns-token:v${KEY_VERSION}`;
// 人機驗證（Cap）簽章密鑰
const CAPTCHA_SECRET_AAD = `aws-console-captcha-secret:v${KEY_VERSION}`;
// API 出口代理密碼
const PROXY_PASSWORD_AAD = `aws-console-proxy-password:v${KEY_VERSION}`;

async function encryptSecretValue(secret, base64Key, aadDomain, requiredMessage) {
  if (typeof secret !== "string" || !secret) {
    throw new Error(requiredMessage);
  }
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const key = await importEncryptionKey(base64Key);
  const encrypted = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: new TextEncoder().encode(aadDomain), tagLength: 128 },
    key,
    new TextEncoder().encode(secret),
  );
  return {
    clientSecretCiphertext: bytesToBase64(new Uint8Array(encrypted)),
    clientSecretIv: bytesToBase64(iv),
  };
}

async function decryptSecretValue(record, base64Key, aadDomain, failureMessage) {
  try {
    const ciphertext = record?.clientSecretCiphertext || record?.tokenCiphertext || record?.secretCiphertext;
    const iv = record?.clientSecretIv || record?.tokenIv || record?.secretIv;
    if (!ciphertext || !iv) {
      throw new Error("缺少密文或 IV");
    }
    const key = await importEncryptionKey(base64Key);
    const decrypted = await crypto.subtle.decrypt(
      {
        name: "AES-GCM",
        iv: base64ToBytes(iv),
        additionalData: new TextEncoder().encode(aadDomain),
        tagLength: 128,
      },
      key,
      base64ToBytes(ciphertext),
    );
    return new TextDecoder().decode(decrypted);
  } catch (error) {
    if (String(error?.message || "").includes("CREDENTIAL_ENCRYPTION_KEY"))
      throw error;
    throw new Error(failureMessage);
  }
}

/** 將 OIDC client secret 加密為可寫入 D1 的欄位；回傳值不包含明文。 */
export function encryptOidcClientSecret(secret, base64Key) {
  return encryptSecretValue(secret, base64Key, OIDC_SECRET_AAD, "client secret 為必填");
}

/** 解密 D1 內的 OIDC client secret；只有伺服器端登入流程可使用。 */
export function decryptOidcClientSecret(record, base64Key) {
  return decryptSecretValue(
    record,
    base64Key,
    OIDC_SECRET_AAD,
    "OIDC client secret 解密失敗，請確認加密主金鑰未被更換",
  );
}

/** 將尚未完成驗證的 OIDC Client Secret 加密，供 pending_sso_setup 使用。 */
export function encryptPendingOidcClientSecret(secret, base64Key) {
  return encryptSecretValue(secret, base64Key, PENDING_OIDC_SECRET_AAD, "Client Secret 必須填寫");
}

/** 解密 pending_sso_setup 中的 OIDC Client Secret。 */
export function decryptPendingOidcClientSecret(record, base64Key) {
  return decryptSecretValue(
    record,
    base64Key,
    PENDING_OIDC_SECRET_AAD,
    "暫存 OIDC Client Secret 解密失敗，請確認加密主金鑰未被更換",
  );
}

/** 將 DDNS（Cloudflare API Token）加密為可寫入 D1 的欄位；回傳值不含明文。 */
export function encryptDdnsToken(token, base64Key) {
  return encryptSecretValue(token, base64Key, DDNS_TOKEN_AAD, "DDNS API Token 為必填");
}

/** 解密 ddns_settings 的 API Token；只有伺服器端 CF 呼叫可使用。 */
export function decryptDdnsToken(record, base64Key) {
  return decryptSecretValue(
    record,
    base64Key,
    DDNS_TOKEN_AAD,
    "DDNS API Token 解密失敗，請確認加密主金鑰未被更換",
  );
}

/** 將人機驗證（Cap）簽章密鑰加密為可寫入 D1 的欄位；回傳值不含明文。 */
export function encryptCaptchaSecret(secret, base64Key) {
  return encryptSecretValue(secret, base64Key, CAPTCHA_SECRET_AAD, "人機驗證密鑰為必填");
}

/** 解密 captcha_settings 的簽章密鑰；只有伺服器端 Cap 呼叫可使用。 */
export function decryptCaptchaSecret(record, base64Key) {
  return decryptSecretValue(
    record,
    base64Key,
    CAPTCHA_SECRET_AAD,
    "人機驗證密鑰解密失敗，請確認加密主金鑰未被更換",
  );
}

/** 將出口代理密碼加密為可寫入 D1 的欄位；回傳值不含明文。 */
export function encryptProxyPassword(password, base64Key) {
  return encryptSecretValue(password, base64Key, PROXY_PASSWORD_AAD, "代理密碼為必填");
}

/** 解密 proxy_settings 的代理密碼；只有伺服器端連線可使用。 */
export function decryptProxyPassword(record, base64Key) {
  return decryptSecretValue(
    record,
    base64Key,
    PROXY_PASSWORD_AAD,
    "代理密碼解密失敗，請確認加密主金鑰未被更換",
  );
}
