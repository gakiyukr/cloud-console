// POST /api/settings/oidc/test：以表單值測試 IdP 連線（不寫入設定）。
import { getEnv } from "@/server/env";
import { runOidcSettingsTestRoute } from "@/server/utils/settings-routes.js";

export const dynamic = "force-dynamic";

export async function POST(request: Request): Promise<Response> {
  return runOidcSettingsTestRoute({ request, env: await getEnv() });
}
