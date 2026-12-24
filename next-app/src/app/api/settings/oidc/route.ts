// GET/PUT /api/settings/oidc：帳戶安全的單一登入（OIDC SSO）設定。
// GET 只回 clientSecretSet 布林（永不回傳 secret）；PUT 啟用時先做
// discovery + JWKS + client 認證預檢，失敗不寫入；關閉 SSO 允許存草稿。
import { getEnv } from "@/server/env";
import { runOidcSettingsGetRoute, runOidcSettingsPutRoute } from "@/server/utils/settings-routes.js";

export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  return runOidcSettingsGetRoute({ request, env: await getEnv() });
}

export async function PUT(request: Request): Promise<Response> {
  return runOidcSettingsPutRoute({ request, env: await getEnv() });
}
