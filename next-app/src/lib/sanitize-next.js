// OIDC 登入後導向目標的消毒：只允許同源相對路徑（path + query），
// 剝除 fragment，並拒絕所有可能造成開放重導或自我迴圈的變體。
// 此模組同時供伺服器（oidc.js）與登入頁（client component）使用，
// 不依賴任何執行期 API，方便以 node --test 直接驗證。

// 登入流程自身與應急登入路由：即使 sanitize 後仍等於這些路徑，也必須退回 `/`，
// 避免 callback 導回啟動端點形成無限迴圈。
const FORBIDDEN_PATHS = new Set([
  "/api/auth/oidc/start",
  "/api/auth/oidc/callback",
  "/api/auth/login",
  "/api/auth/callback",
  "/api/auth/emergency",
  "/emergency",
]);

const BASE_ORIGIN = "https://sanitize-next.invalid";

/** 解碼失敗回 null；成功回傳解碼後字串。 */
function decodeSafely(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return null;
  }
}

/**
 * 檢查單一候選字串（原始值或任一層解碼值）是否為安全相對路徑。
 * @param {string} candidate
 * @returns {boolean}
 */
function isSafeRelativePath(candidate) {
  if (!candidate.startsWith("/") || candidate.startsWith("//") || candidate.includes("\\")) {
    return false;
  }
  for (const character of candidate) {
    const code = character.codePointAt(0);
    // 控制字元與所有空白（含 tab、換行）一律拒絕
    if (code <= 0x20 || code === 0x7f) {
      return false;
    }
  }
  // 明確拒絕任何 scheme（javascript:、data:、https: 等）
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(candidate)) {
    return false;
  }
  // 解碼後才出現的斜線／反斜線編碼（例如 /%2f%2f、/%5c）一律拒絕
  const lowered = candidate.toLowerCase();
  if (lowered.startsWith("/%2f") || lowered.startsWith("/%5c") || lowered.includes("/%5c")) {
    return false;
  }
  // 路徑穿越段（. / ..）一律拒絕；query 中的 .. 不影響路徑，不在此檢查
  const pathPart = candidate.split("?")[0];
  for (const segment of pathPart.split("/")) {
    const decodedSegment = decodeSafely(segment);
    if (decodedSegment === null) {
      return false;
    }
    if (decodedSegment === "." || decodedSegment === "..") {
      return false;
    }
  }
  return true;
}

/**
 * 消毒登入後導向路徑。
 * - 僅接受以單一 `/` 開頭的同源相對路徑；保留 path + query，丟棄 fragment。
 * - 拒絕 `//`、`///`、`\`、`/\`、大小寫／URL 編碼繞過（如 `%5c`、`%2f%2f`）、
 *   控制字元、空白、scheme/host、`javascript:`，以及啟動／回呼／應急登入路由本身。
 * - 任何不合規一律回 `/`。
 * @param {unknown} raw
 * @returns {string}
 */
export function sanitizeNext(raw) {
  if (typeof raw !== "string") {
    return "/";
  }
  const value = raw.trim();
  if (!value || value === "/") {
    return "/";
  }

  // 對原始值與最多三層解碼後的值做檢查，攔阻 %252f%252f 這類多層編碼繞過。
  const candidates = new Set([value]);
  let current = value;
  for (let depth = 0; depth < 3; depth += 1) {
    const decoded = decodeSafely(current);
    if (decoded === null) {
      return "/";
    }
    if (decoded === current) {
      break;
    }
    candidates.add(decoded);
    current = decoded;
  }
  for (const candidate of candidates) {
    if (!isSafeRelativePath(candidate)) {
      return "/";
    }
  }

  let url;
  try {
    url = new URL(value, BASE_ORIGIN);
  } catch {
    return "/";
  }
  // 任何會改變 origin 的輸入（scheme、host、userinfo、\\host 等）都是開放重導
  if (url.origin !== BASE_ORIGIN || url.username || url.password) {
    return "/";
  }
  if (!url.pathname.startsWith("/") || url.pathname.startsWith("//") || url.pathname.includes("\\")) {
    return "/";
  }

  const decodedPath = decodeSafely(url.pathname);
  if (decodedPath === null) {
    return "/";
  }
  // 拒絕路徑穿越段（瀏覽器導航時會解碼 %2e%2e，可能繞過前綴假設）
  if (decodedPath.split("/").some(segment => segment === ".." || segment === ".")) {
    return "/";
  }
  const normalizedPath = decodedPath.replace(/\/+$/, "").toLowerCase() || "/";
  if (FORBIDDEN_PATHS.has(normalizedPath)) {
    return "/";
  }

  const result = `${url.pathname}${url.search}`;
  if (!result.startsWith("/") || result.startsWith("//") || result.includes("\\")) {
    return "/";
  }
  return result;
}
