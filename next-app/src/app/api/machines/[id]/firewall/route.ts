// POST /api/machines/:id/firewall：Lightsail 一鍵開全部防火牆。
// 僅支援 Lightsail 平台；以 PutInstancePublicPorts 送出單一 protocol=all 規則
// （埠 0–65535、IPv4 來源 0.0.0.0/0；已啟用 IPv6 時一併開放 ::/0）取代現有規則。
// 該 API 會關閉未被列入請求的埠，因此此操作等於全面開放公網入站。
// 成功與失敗皆寫入操作日誌，供 /logs 頁稽核。
import { errorResponse, jsonResponse, toHttpError } from "@/server/utils/http.js";
import { appendOperationLog, getMachineById } from "@/server/utils/db.js";
import { openLightsailFirewall } from "@/server/utils/lightsail-firewall.js";
import { resolveAwsAccount } from "@/server/utils/aws-account.js";
import type { AwsEnv } from "@/server/utils/aws-account.js";
import { getEnv } from "@/server/env";
import { requireApiSession } from "@/server/api-guard";

const MAX_BODY_BYTES = 10240;

export async function POST(
  request: Request,
  { params }: { params: Promise<{ id: string }> },
): Promise<Response> {
  const denied = await requireApiSession(request);
  if (denied) return denied;
  const env = await getEnv();

  if (Number(request.headers.get("content-length") || 0) > MAX_BODY_BYTES) {
    return errorResponse(413, "請求內容過大。");
  }

  const { id: rawId } = await params;
  const id = Number(rawId);
  const machine = Number.isInteger(id) && id > 0 ? await getMachineById(env.DB, id) : null;
  if (!machine) {
    return errorResponse(400, "指定的機器不在清單內。");
  }
  if (machine.platform !== "lightsail") {
    return errorResponse(400, "一鍵開防火牆僅支援 Lightsail 執行個體。");
  }

  let awsEnv: AwsEnv;
  try {
    ({ awsEnv } = await resolveAwsAccount(env, machine.awsAccountId));
  } catch (error) {
    const httpError = toHttpError(error);
    return errorResponse(httpError.status, httpError.body.error);
  }

  try {
    const result = await openLightsailFirewall(awsEnv, machine);
    try {
      await appendOperationLog(env.DB, {
        action: "open-firewall",
        region: machine.region,
        instanceId: machine.instanceId,
        status: "success",
        detail: {
          protocol: "all",
          fromPort: 0,
          toPort: 65535,
          ipv4Cidrs: ["0.0.0.0/0"],
          ipv6Cidrs: result.ipv6Opened ? ["::/0"] : [],
        },
        awsAccountId: machine.awsAccountId,
      });
    } catch {
      // 日誌寫入失敗不影響成功回應
    }
    return jsonResponse({
      ok: true,
      message: result.ipv6Opened
        ? "已開啟全部防火牆（IPv4 與 IPv6）"
        : "已開啟全部防火牆（IPv4）",
      ipv6Opened: result.ipv6Opened,
    });
  } catch (error) {
    try {
      await appendOperationLog(env.DB, {
        action: "open-firewall",
        region: machine.region,
        instanceId: machine.instanceId,
        status: "failure",
        detail: String(error instanceof Error ? error.message : error),
        awsAccountId: machine.awsAccountId,
      });
    } catch {
      // 日誌寫入失敗不影響錯誤回應
    }
    const httpError = toHttpError(error);
    return errorResponse(httpError.status, httpError.body.error);
  }
}
