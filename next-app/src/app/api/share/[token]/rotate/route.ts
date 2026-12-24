// POST /api/share/:token/rotate：公開觸發更換公網 IP（SSE 進度串流）。
// token 即憑證，目標必須為連結綁定對象。支援兩類目標：
// - AWS（EC2／Lightsail）：body.machineId；EC2 stop→start、Lightsail 動態 IP
//   stop→start 或 Static IP 重配。
// - OCI 執行個體：body.ociTargetId；釋放並重新指派臨時公網 IP（Reserved IP 拒絕）。
// 進入雲端流程前先以條件式 UPDATE 原子搶取「連結×目標」冷卻鎖（搶鎖即寫入
// last_triggered_at），防止併發連點造成重複操作；搶鎖失敗一律 429 並回報剩餘時間。
// 換 IP 途中失敗時冷卻仍生效——操作已實際擾動機器，不應被連續重試。
import {
  appendOperationLog,
  claimShareDailyQuota,
  claimShareOciRotation,
  claimShareRotation,
  cleanupOldDailyUsage,
  getMachineById,
  getShareLinkByToken,
  getShareLinkMachineBinding,
  getShareLinkOciTargetBinding,
  getShareLinkDailyUsage,
  shareQuotaDay,
  touchShareLinkUsed,
} from "@/server/utils/db.js";
import { errorResponse, readJsonBody, sseResponse, toHttpError } from "@/server/utils/http.js";
import { isShareCaptchaEnabled, verifyCaptchaToken } from "@/server/utils/cap.js";
import { rotateIpFailureMessage, rotatePublicIp } from "@/server/utils/power.js";
import { rotateLightsailPublicIp } from "@/server/utils/lightsail-power.js";
import { rotateEphemeralPublicIp, getPrimaryVnic } from "@/server/utils/oci-network.js";
import { getInstance } from "@/server/utils/oci-compute.js";
import { resolveOciAccount, toOciAccountHttpError } from "@/server/utils/oci-account.js";
import { resolveInstanceContext } from "@/server/utils/oci-regions.js";
import { ociFailureMessage } from "@/server/utils/oci-error.js";
import { syncMachineDdns } from "@/server/utils/ddns.js";
import { resolveAwsAccount } from "@/server/utils/aws-account.js";
import type { AwsEnv } from "@/server/utils/aws-account.js";
import { getEnv } from "@/server/env";

const MAX_BODY_BYTES = 10240;

interface ShareMachineRecord {
  id: number
  region: string
  instanceId: string
  platform: string
  isWavelength: boolean
  awsAccountId: number | null
  name?: string
}

interface ShareOciTargetRecord {
  id: number
  ociAccountId: number
  region: string
  instanceId: string
  displayName: string
}

interface ShareOciContext {
  account: { id: number; region: string; compartmentOcid: string }
  privateKeyPem: string
  vnicId: string
  displayName: string
}

export async function POST(
  request: Request,
  { params }: { params: Promise<{ token: string }> },
): Promise<Response> {
  const { token } = await params;
  const env = await getEnv();
  const link = await getShareLinkByToken(env.DB, token);
  if (!link || !link.enabled) {
    return errorResponse(404, "找不到此分享連結，或連結已被停用。");
  }

  if (Number(request.headers.get("content-length") || 0) > MAX_BODY_BYTES) {
    return errorResponse(413, "請求內容過大。");
  }
  const body = await readJsonBody(request, { maxBytes: MAX_BODY_BYTES });

  // 目標判定：ociTargetId 走 OCI；否則沿用 machineId（AWS EC2／Lightsail）。
  const rawOciTargetId = body?.ociTargetId;
  const useOci = rawOciTargetId !== undefined && rawOciTargetId !== null && rawOciTargetId !== "";
  let ociTarget: ShareOciTargetRecord | null = null;
  let machine: ShareMachineRecord | null = null;
  if (useOci) {
    const ociTargetId = Number(rawOciTargetId);
    if (!Number.isInteger(ociTargetId) || ociTargetId <= 0) {
      return errorResponse(400, "請指定要更換 IP 的機器。");
    }
    const targets: ShareOciTargetRecord[] = Array.isArray(link.ociTargets) ? link.ociTargets : [];
    ociTarget = targets.find(target => target.id === ociTargetId) ?? null;
    if (!ociTarget) {
      return errorResponse(403, "此連結未綁定該機器。");
    }
  } else {
    const machineId = Number(body?.machineId);
    if (!Number.isInteger(machineId) || machineId <= 0) {
      return errorResponse(400, "請指定要更換 IP 的機器。");
    }
    if (!link.machines.some((bound: { id: number }) => bound.id === machineId)) {
      return errorResponse(403, "此連結未綁定該機器。");
    }
    machine = (await getMachineById(env.DB, machineId)) as ShareMachineRecord | null;
    if (!machine) {
      return errorResponse(404, "指定的機器不在清單內。");
    }
  }

  const now = Date.now();
  const cooldownMs = link.cooldownMinutes * 60_000;

  // 人機驗證閘門（後台開關開啟時）：伺服端驗證訪客提交的 token（支援 Cap、Turnstile、hCaptcha）
  const captchaEnabled = await isShareCaptchaEnabled(env.DB);
  if (captchaEnabled) {
    const captchaToken = typeof body?.captchaToken === "string" ? body.captchaToken.trim() : "";
    const provider = typeof body?.captchaProvider === "string" ? body.captchaProvider.trim().toLowerCase() : "cap";
    if (!captchaToken) {
      return errorResponse(403, "請先完成人機驗證。");
    }
    const verification = await verifyCaptchaToken(env, provider, captchaToken);
    if (!verification.success) {
      return errorResponse(403, verification.error || "人機驗證未通過或憑證已失效，請重新驗證。");
    }
  }

  // 每日配額預檢（唯讀）：額度滿直接 429，不觸發冷卻鎖
  const day = shareQuotaDay(now);
  if (link.dailyLimit > 0) {
    const usage = await getShareLinkDailyUsage(env.DB, link.id, day);
    if (usage.used >= link.dailyLimit) {
      return errorResponse(429, `此連結今日更換次數已達上限（${link.dailyLimit} 次），請明天再試。`);
    }
  }

  // 原子搶取冷卻鎖
  if (ociTarget) {
    const claimed = await claimShareOciRotation(env.DB, link.id, ociTarget.id, now, cooldownMs);
    if (!claimed) {
      const binding = await getShareLinkOciTargetBinding(env.DB, link.id, ociTarget.id);
      const remainingMs = binding?.lastTriggeredAt
        ? binding.lastTriggeredAt + cooldownMs - now
        : 0;
      return errorResponse(429, remainingMs > 0
        ? `更換太頻繁，請約 ${Math.max(1, Math.ceil(remainingMs / 60_000))} 分鐘後再試。`
        : "更換太頻繁，請稍後再試。");
    }
  } else if (machine) {
    const claimed = await claimShareRotation(env.DB, link.id, machine.id, now, cooldownMs);
    if (!claimed) {
      const binding = await getShareLinkMachineBinding(env.DB, link.id, machine.id);
      const remainingMs = binding?.lastTriggeredAt
        ? binding.lastTriggeredAt + cooldownMs - now
        : 0;
      return errorResponse(429, remainingMs > 0
        ? `更換太頻繁，請約 ${Math.max(1, Math.ceil(remainingMs / 60_000))} 分鐘後再試。`
        : "更換太頻繁，請稍後再試。");
    }
  }

  // 冷卻搶到後原子消耗每日配額；併發下被搶滿則 429
  //（此時冷卻已被觸發，屬罕見併發邊角，可接受）。
  if (link.dailyLimit > 0) {
    const quota = await claimShareDailyQuota(env.DB, link.id, day, link.dailyLimit);
    if (!quota.claimed) {
      return errorResponse(429, `此連結今日更換次數已達上限（${link.dailyLimit} 次），請明天再試。`);
    }
  }

  // 前置解析（憑證、VNIC／執行個體狀態）：失敗以一般 JSON 回應，不建立串流
  let awsEnv: AwsEnv | null = null;
  let ociCtx: ShareOciContext | null = null;
  if (ociTarget) {
    try {
      const resolved = await resolveOciAccount(env, ociTarget.ociAccountId, { region: ociTarget.region });
      const instanceCtx = await resolveInstanceContext(env, resolved, ociTarget.instanceId, ociTarget.region);
      const instance = await getInstance(instanceCtx, ociTarget.instanceId);
      const displayName = String(instance?.displayName || ociTarget.displayName || "");
      if (String(instance?.lifecycleState || "") !== "RUNNING") {
        return errorResponse(409, "執行個體不在 Running 狀態，無法更換公網 IP。");
      }
      const vnicInfo = await getPrimaryVnic(instanceCtx, {
        instanceId: ociTarget.instanceId,
        compartmentOcid: instanceCtx.account.compartmentOcid,
      });
      if (!vnicInfo) {
        return errorResponse(409, "此執行個體沒有附加的 VNIC。");
      }
      ociCtx = {
        account: {
          ...instanceCtx.account,
          id: Number(instanceCtx.account?.id ?? ociTarget.ociAccountId),
        },
        privateKeyPem: instanceCtx.privateKeyPem,
        vnicId: vnicInfo.vnicId,
        displayName,
      };
    } catch (error) {
      const httpError = toOciAccountHttpError(error);
      return errorResponse(httpError.status, httpError.body.error);
    }
  } else if (machine) {
    try {
      ({ awsEnv } = await resolveAwsAccount(env, machine.awsAccountId));
    } catch (error) {
      const httpError = toHttpError(error);
      return errorResponse(httpError.status, httpError.body.error);
    }
  }

  const cooldownUntil = cooldownMs > 0 ? now + cooldownMs : null;
  const targetMachine = machine;
  const targetOci = ociTarget;
  const targetOciCtx = ociCtx;
  const resolvedAwsEnv = awsEnv;

  return sseResponse(async (emit) => {
    try {
      let newIpAddress: string | null = null;
      let resultKey = "";
      if (targetOci && targetOciCtx) {
        resultKey = `oci:${targetOci.id}`;
        const result = await rotateEphemeralPublicIp(
          { account: targetOciCtx.account, privateKeyPem: targetOciCtx.privateKeyPem },
          {
            compartmentOcid: targetOciCtx.account.compartmentOcid,
            vnicId: targetOciCtx.vnicId,
            emit: ({ stage, message }: { stage: string; message?: string }) => emit("progress", { stage, message }),
          },
        );
        newIpAddress = result.newIp || null;
      } else if (targetMachine && resolvedAwsEnv) {
        resultKey = `aws:${targetMachine.id}`;
        if (targetMachine.platform === "lightsail") {
          const result = await rotateLightsailPublicIp(resolvedAwsEnv, targetMachine, {
            onProgress: ({ stage, message }: { stage: string; message?: string }) =>
              emit("progress", { stage, message }),
          });
          newIpAddress = result.newIp || null;
        } else {
          ({ newIpAddress } = await rotatePublicIp(resolvedAwsEnv, targetMachine, {
            onProgress: (stage, details = {}) => emit("progress", { stage, ...details }),
            waitForNewIp: true,
          }));
        }
      }

      try {
        await touchShareLinkUsed(env.DB, link.id);
        await cleanupOldDailyUsage(env.DB, shareQuotaDay(Date.now()));
      } catch {
        // 使用時間更新失敗不影響結果
      }

      // DDNS 同步僅 EC2（非 Wavelength）；Lightsail／OCI 不在分享流程自動同步
      if (targetMachine && targetMachine.platform === "ec2" && !targetMachine.isWavelength && resolvedAwsEnv) {
        try {
          const result = await syncMachineDdns(resolvedAwsEnv, env.DB, targetMachine, { knownIp: newIpAddress });
          if (result.results.some(item => item.status === "updated" || item.status === "created")) {
            try {
              await appendOperationLog(env.DB, {
                action: "ddns-sync",
                region: targetMachine.region,
                instanceId: targetMachine.instanceId,
                status: "success",
                detail: { bindings: result.results, trigger: "share-rotate" },
                awsAccountId: targetMachine.awsAccountId,
              });
            } catch {
              // 日誌失敗不影響回應
            }
          }
        } catch (error) {
          try {
            await appendOperationLog(env.DB, {
              action: "ddns-sync",
              region: targetMachine.region,
              instanceId: targetMachine.instanceId,
              status: "failure",
              detail: { trigger: "share-rotate", error: error instanceof Error ? error.message : String(error) },
              awsAccountId: targetMachine.awsAccountId,
            });
          } catch {
            // 日誌失敗不影響回應
          }
        }
      }

      if (targetOci && targetOciCtx) {
        try {
          await appendOperationLog(env.DB, {
            action: "share-reboot-ip",
            ociAccountId: Number(targetOciCtx.account.id),
            instanceId: targetOci.instanceId,
            displayName: targetOciCtx.displayName,
            status: "success",
            detail: { share_link_id: link.id, share_link_name: link.name, region: targetOciCtx.account.region },
          });
        } catch {
          // 稽核寫入失敗不掩蓋已完成的換 IP 結果
        }
        emit("result", {
          ok: true,
          key: resultKey,
          ociTargetId: targetOci.id,
          newIpAddress,
          cooldownUntil,
          message: newIpAddress
            ? `已更換公網 IP：${newIpAddress}`
            : "已重新指派公網 IP；新位址稍後重新整理即可查看。",
        });
      } else if (targetMachine) {
        try {
          await appendOperationLog(env.DB, {
            action: "share-reboot-ip",
            region: targetMachine.region,
            instanceId: targetMachine.instanceId,
            status: "success",
            detail: { share_link_id: link.id, share_link_name: link.name },
            awsAccountId: targetMachine.awsAccountId,
          });
        } catch {
          // 稽核寫入失敗不掩蓋已完成的換 IP 結果
        }
        emit("result", {
          ok: true,
          key: resultKey,
          machineId: targetMachine.id,
          newIpAddress,
          cooldownUntil,
          message: newIpAddress
            ? `已更換公網 IP：${newIpAddress}`
            : "已停止並重新啟動；新公網 IP 稍後重新整理即可查看。",
        });
      }
    } catch (error) {
      if (targetOci) {
        const message = ociFailureMessage(error);
        try {
          await appendOperationLog(env.DB, {
            action: "share-reboot-ip",
            ociAccountId: Number(targetOci.ociAccountId),
            instanceId: targetOci.instanceId,
            displayName: targetOci.displayName || "",
            status: "failure",
            detail: {
              share_link_id: link.id,
              share_link_name: link.name,
              error: message,
            },
          });
        } catch {
          // 稽核寫入失敗不影響錯誤回報
        }
        emit("error", { error: message });
      } else if (targetMachine) {
        const rotateError = error as { message?: string; recoveryRequested?: boolean } | null;
        try {
          await appendOperationLog(env.DB, {
            action: "share-reboot-ip",
            region: targetMachine.region,
            instanceId: targetMachine.instanceId,
            status: "failure",
            detail: {
              share_link_id: link.id,
              share_link_name: link.name,
              error: rotateError?.message || String(error),
              recovery_requested: Boolean(rotateError?.recoveryRequested),
            },
            awsAccountId: targetMachine.awsAccountId,
          });
        } catch {
          // 稽核寫入失敗不影響錯誤回報
        }
        emit("error", { error: rotateIpFailureMessage(error) });
      } else {
        emit("error", { error: "操作失敗" });
      }
    }
  });
}
