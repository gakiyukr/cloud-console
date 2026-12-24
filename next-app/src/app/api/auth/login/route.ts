// GET /api/auth/login：舊啟動入口的相容別名。
// 直接轉呼 /api/auth/oidc/start 的同一 handler，不維護第二套 state 流程；
// 舊書籤與既有連結仍可運作，authentik Launch URL 統一指向 oidc/start。
import { getEnv } from "@/server/env";
import { runOidcStartRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  return runOidcStartRoute({ request, env: await getEnv() });
}
