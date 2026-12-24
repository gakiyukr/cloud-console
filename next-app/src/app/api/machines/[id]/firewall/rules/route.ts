// /api/machines/:id/firewall/rules：Lightsail 防火牆細部規則管理。
// GET    列出目前開啟的規則（GetInstancePortStates）
// POST   新增一條規則（OpenInstancePublicPorts，保留其他規則）
// PATCH  以 { key, ...rule } 編輯規則（讀取全部規則後 PutInstancePublicPorts 完整替換）
// DELETE 以 { key } 刪除規則（CloseInstancePublicPorts）
// 僅支援 Lightsail 平台；規則編輯為樂觀鎖，規則已被背景變更時回 409。
// 成功與失敗皆寫入操作日誌（action: update-firewall）。
import { errorResponse, jsonResponse, readJsonBody, toHttpError } from "@/server/utils/http.js";
import { appendOperationLog, getMachineById } from "@/server/utils/db.js";
import {
  addLightsailFirewallRule,
  deleteLightsailFirewallRule,
  listLightsailFirewallRules,
  updateLightsailFirewallRule,
} from "@/server/utils/lightsail-firewall.js";
import { resolveAwsAccount } from "@/server/utils/aws-account.js";
import type { AwsEnv } from "@/server/utils/aws-account.js";
import { getEnv } from "@/server/env";
import { requireApiSession } from "@/server/api-guard";

const MAX_BODY_BYTES = 10240;

interface RouteMachine {
  id: number
  region: string
  instanceId: string
  platform: string
  awsAccountId: number | null
}

/** 解析並驗證目標機器與 AWS 憑證；失敗時回傳可立即回應的 Response。 */
async function resolveTarget(
  env: CloudflareEnv,
  rawId: string,
): Promise<{ machine: RouteMachine; awsEnv: AwsEnv } | { error: Response }> {
  const id = Number(rawId);
  const machine = Number.isInteger(id) && id > 0 ? await getMachineById(env.DB, id) : null;
  if (!machine) {
    return { error: errorResponse(400, "指定的機器不在清單內。") };
  }
  if (machine.platform !== "lightsail") {
    return { error: errorResponse(400, "Lightsail 防火牆規則僅支援 Lightsail 執行個體。") };
  }
  try {
    const { awsEnv } = await resolveAwsAccount(env, machine.awsAccountId);
    return { machine: machine as RouteMachine, awsEnv };
  } catch (error) {
    const httpError = toHttpError(error);
    return { error: errorResponse(httpError.status, httpError.body.error) };
  }
}

async function writeRuleLog(
  env: CloudflareEnv,
  machine: RouteMachine,
  status: "success" | "failure",
  detail: unknown,
): Promise<void> {
  try {
    await appendOperationLog(env.DB, {
      action: "update-firewall",
      region: machine.region,
      instanceId: machine.instanceId,
      status,
      detail,
      awsAccountId: machine.awsAccountId,
    });
  } catch {
    // 日誌寫入失敗不影響操作結果
  }
}

export async function GET(
  request: Request,
  { params }: { params: Promise<{ id: string }> },
): Promise<Response> {
  const denied = await requireApiSession(request);
  if (denied) return denied;
  const env = await getEnv();
  const { id } = await params;
  const target = await resolveTarget(env, id);
  if ("error" in target) return target.error;

  try {
    const rules = await listLightsailFirewallRules(target.awsEnv, target.machine);
    return jsonResponse({ ok: true, rules });
  } catch (error) {
    const httpError = toHttpError(error);
    return errorResponse(httpError.status, httpError.body.error);
  }
}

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
  const { id } = await params;
  const target = await resolveTarget(env, id);
  if ("error" in target) return target.error;

  const body = await readJsonBody(request, { maxBytes: MAX_BODY_BYTES });
  if (!body || typeof body !== "object") {
    return errorResponse(400, "請求內容無效。");
  }

  try {
    const result = await addLightsailFirewallRule(target.awsEnv, target.machine, body);
    await writeRuleLog(env, target.machine, "success", {
      operation: "add",
      key: result.key,
      rule: result.rule,
    });
    return jsonResponse({ ok: true, key: result.key, rule: result.rule });
  } catch (error) {
    const httpError = toHttpError(error);
    await writeRuleLog(env, target.machine, "failure", {
      operation: "add",
      error: httpError.body.error,
    });
    return errorResponse(httpError.status, httpError.body.error);
  }
}

export async function PATCH(
  request: Request,
  { params }: { params: Promise<{ id: string }> },
): Promise<Response> {
  const denied = await requireApiSession(request);
  if (denied) return denied;
  const env = await getEnv();

  if (Number(request.headers.get("content-length") || 0) > MAX_BODY_BYTES) {
    return errorResponse(413, "請求內容過大。");
  }
  const { id } = await params;
  const target = await resolveTarget(env, id);
  if ("error" in target) return target.error;

  const body = await readJsonBody(request, { maxBytes: MAX_BODY_BYTES });
  if (!body || typeof body !== "object") {
    return errorResponse(400, "請求內容無效。");
  }
  const { key, ...ruleInput } = body as Record<string, unknown>;
  if (typeof key !== "string" || !key) {
    return errorResponse(400, "缺少要編輯的規則 key。");
  }

  try {
    const result = await updateLightsailFirewallRule(target.awsEnv, target.machine, key, ruleInput);
    await writeRuleLog(env, target.machine, "success", {
      operation: "edit",
      previousKey: key,
      key: result.key,
      rule: result.rule,
    });
    return jsonResponse({ ok: true, key: result.key, rule: result.rule });
  } catch (error) {
    const httpError = toHttpError(error);
    await writeRuleLog(env, target.machine, "failure", {
      operation: "edit",
      error: httpError.body.error,
    });
    return errorResponse(httpError.status, httpError.body.error);
  }
}

export async function DELETE(
  request: Request,
  { params }: { params: Promise<{ id: string }> },
): Promise<Response> {
  const denied = await requireApiSession(request);
  if (denied) return denied;
  const env = await getEnv();

  if (Number(request.headers.get("content-length") || 0) > MAX_BODY_BYTES) {
    return errorResponse(413, "請求內容過大。");
  }
  const { id } = await params;
  const target = await resolveTarget(env, id);
  if ("error" in target) return target.error;

  const body = await readJsonBody(request, { maxBytes: MAX_BODY_BYTES });
  if (!body || typeof body !== "object") {
    return errorResponse(400, "請求內容無效。");
  }
  const key = (body as Record<string, unknown>).key;
  if (typeof key !== "string" || !key) {
    return errorResponse(400, "缺少要刪除的規則 key。");
  }

  try {
    const result = await deleteLightsailFirewallRule(target.awsEnv, target.machine, key);
    await writeRuleLog(env, target.machine, "success", {
      operation: "delete",
      key,
    });
    return jsonResponse({ ok: true, deleted: result.deleted });
  } catch (error) {
    const httpError = toHttpError(error);
    await writeRuleLog(env, target.machine, "failure", {
      operation: "delete",
      error: httpError.body.error,
    });
    return errorResponse(httpError.status, httpError.body.error);
  }
}
