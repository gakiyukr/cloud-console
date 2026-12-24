// GET /api/auth/callback：IdP 授權碼回調（D2 決定的回呼路徑）。
// 驗綁定 Cookie 與 D1 單次 state、交換授權碼並驗證 ID token，
// owner_email + owner_sub 雙鎖通過後撤銷舊 session、簽發新 session。
// 任何失敗一律 302 /login?login_error=<固定錯誤碼>，絕不導回啟動端點。
import { getEnv } from "@/server/env";
import { runOidcCallbackRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  return runOidcCallbackRoute({ request, env: await getEnv() });
}
