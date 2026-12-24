// /api/** 認證守衛：對應 Nuxt 版 server/middleware/auth.ts 的 API 分支。
// Next.js App Router 沒有能在 Node 執行期存取 D1 的全域中介層，改由各
// 受保護路由在開頭呼叫 requireApiSession；回傳 Response 時路由應直接
// 回傳該回應，回傳 null 表示已通過驗證。核心邏輯在 utils/guard.js，
// 以便以 node:test 直接驗證（含 D1 session、SSO 雙鎖與 CSRF）。
// 公開路徑（oidc/start、callback、session、emergency、setup、share）不經此函式。
import { getEnv } from "./env";
import { authorizeApiRequest } from "./utils/guard.js";

/**
 * 受保護 /api/* 路由的共用守衛：
 * - 無效 session → 401
 * - SSO session 不符主管者條件（email/sub）或 SSO 已停用 → 401
 * - 狀態變更請求缺少／錯誤 X-CSRF-Token 或跨源 → 403
 * - 基礎設施故障 → 503（message 不含內部診斷細節）
 * 應急 session（auth_method = emergency）不檢查 SSO 設定，確保 OIDC 故障時
 * 仍可登入後台修復。
 */
export async function requireApiSession(request: Request): Promise<Response | null> {
  return authorizeApiRequest(request, await getEnv());
}
