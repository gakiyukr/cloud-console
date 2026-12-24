// POST /api/logout：撤銷目前 D1 session 並清除 session／csrf cookie。
// 只撤銷本地會話，不導向 IdP logout（讓使用者在 authentik 端自行選擇帳號）。
import { getEnv } from "@/server/env";
import { runLogoutRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function POST(request: Request): Promise<Response> {
  return runLogoutRoute({ request, env: await getEnv() });
}
