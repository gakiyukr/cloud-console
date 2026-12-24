// POST /api/setup/test：OOBE「測試連線」。以表單值執行 discovery + JWKS +
// client 認證預檢（不寫入、不發起登入）。僅在尚未設定時可用；
// https 以外的 URL 會被 normalizeSetupInput 拒絕。
import { errorResponse, jsonResponse, readJsonBody } from "@/server/utils/http.js";
import { getOidcConfigurationStatus, probeOidcSetup } from "@/server/utils/oidc.js";
import { getEnv } from "@/server/env";
import { checkSetupToken } from "@/server/utils/setup-token.js";

export async function POST(request: Request): Promise<Response> {
  const env = await getEnv();
  const tokenStatus = await checkSetupToken(request, env);
  if (tokenStatus === "unconfigured") {
    return jsonResponse({ error: "伺服器尚未設定 SETUP_TOKEN。", reason: "setup_token_missing" }, { status: 503 });
  }
  if (tokenStatus === "invalid") {
    return errorResponse(403, "Setup Token 無效。");
  }
  const oidcStatus = await getOidcConfigurationStatus(env);
  if (oidcStatus.state === "error") {
    return jsonResponse({
      error: "認證服務目前無法使用，請先修復部署設定。",
      reason: oidcStatus.reason,
    }, { status: 503 });
  }
  if (oidcStatus.state === "configured") {
    return errorResponse(409, "SSO 已完成設定；如需修改，請登入後使用「設定 → 帳戶安全」。");
  }

  const body = await readJsonBody(request);
  if (!body || typeof body !== "object") {
    return errorResponse(400, "請求內容無效。");
  }

  const result = await probeOidcSetup(body, fetch, {
    redirectUri: `${new URL(request.url).origin}/api/auth/callback`,
  });
  if (!result.ok) {
    return jsonResponse({ ok: false, error: result.error });
  }
  return jsonResponse({ ...result });
}
