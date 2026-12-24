// 受保護頁面的伺服器端守衛：對應 Nuxt 版 server/middleware/auth.ts 的
// 頁面分支。Next.js 無法在全域中介層存取 D1（middleware 跑在邊緣執行期），
// 改在 (console) layout 這類 Server Component 呼叫，以 next/headers 讀取
// cookie 後查 D1 session，不經內部子請求——與 Nuxt 版相同的 CPU 節約考量。
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { SESSION_COOKIE } from "./utils/auth.js";
import { authorizePageRequest } from "./utils/guard.js";
import { getEnv } from "./env";

/**
 * (console) layout 的守衛：
 * - 有效 session（含應急 session）→ 放行
 * - 基礎設施故障 → /503?reason=
 * - 完全沒有 SSO 設定 → /setup（OOBE）
 * - 其餘 → /login（純 SSO 登入頁，不自動強跳 IdP）
 */
export async function requireConsolePage(): Promise<void> {
  const env = await getEnv();
  const token = (await cookies()).get(SESSION_COOKIE)?.value ?? null;
  const result = await authorizePageRequest(env, token);
  if (result.ok) {
    return;
  }
  if (result.reason === "unconfigured") {
    redirect("/setup");
  }
  if (result.reason === "error") {
    redirect(`/503?reason=${encodeURIComponent(result.detail || "d1_unavailable")}`);
  }
  redirect("/login");
}
