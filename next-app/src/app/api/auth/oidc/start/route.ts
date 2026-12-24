// GET /api/auth/oidc/start：純 SSO 啟動入口（方案 B，瀏覽器直接開啟回 302）。
// 不檢查本地 session，每次造訪都重新產生 state/nonce/PKCE 並導向 IdP，
// 讓使用者於 authentik 切換帳號後點卡片能立即同步身分。
import { getEnv } from "@/server/env";
import { runOidcStartRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  return runOidcStartRoute({ request, env: await getEnv() });
}
