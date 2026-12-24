// POST /api/auth/emergency：CLI 應急登入的 token 消耗端點。
// 獨立於 OIDC 設定狀態運作（authentik 掛掉、secret 錯誤、SSO 停用時仍可用）；
// 嚴格驗證同源 Origin 與 JSON Content-Type，token 以原子 UPDATE ... RETURNING
// 單次消耗，成功後簽發 2 小時、auth_method = emergency 的 session。
import { getEnv } from "@/server/env";
import { runEmergencyLoginRoute } from "@/server/utils/auth-routes.js";

export const dynamic = "force-dynamic";

export async function POST(request: Request): Promise<Response> {
  return runEmergencyLoginRoute({ request, env: await getEnv() });
}
