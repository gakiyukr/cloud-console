// GET /api/session：公開回報目前 session 狀態（未登入回 authenticated: false）。
// 已登入時附上 auth_method 與同步器 csrf_token，供前端 apiFetch 自動帶
// X-CSRF-Token；此端點本身不依賴 OIDC 設定狀態，確保應急 session 可正常讀取。
import { getEnv } from "@/server/env";
import { runSessionRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  return runSessionRoute({ request, env: await getEnv() });
}
