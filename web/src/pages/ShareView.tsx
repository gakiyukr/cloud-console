'use client'

// 訪客分享頁：列出連結綁定機器的名稱、即時狀態與公網 IP，
// 每台機器一個「一鍵換 IP」按鈕。換 IP 為非同步任務：POST /rotate
// 取得 jobId 後每 3 秒輪詢進度直到完成（AWS 為 stop → start，約需
// 1–2 分鐘且期間服務中斷；OCI 為重新指派臨時公網 IP）；冷卻由伺服端
// 按「連結×機器」強制，前端另以 cooldownUntil 倒數主動停用按鈕。
// 後台啟用人機驗證時，需先通過 Cap widget（PoW）才能觸發換 IP；
// 兌換憑證為一次性，每次更換後 widget 會重置待重新驗證。
import { memo, useCallback, useEffect, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { Loader2, RefreshCw, ShieldCheck, Zap } from "lucide-react";
import { toast } from "@heroui/react/toast";
import Script from "next/script";
import { Chip } from "@/components/chip";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Modal } from "@heroui/react/modal";
import { readError, readJson, toastDanger } from "@/lib/api-client";
import { stateBadgeVariant, stateLabel } from "@/lib/machine-display";

// Cap widget 以 CDN 載入；內建翻譯不含 zh-TW，
// 以 11 個 data-cap-i18n-* 屬性明確指定介面文字。
const CAP_WIDGET_SRC = "https://cdn.jsdelivr.net/npm/cap-widget@latest";

const CAP_WIDGET_I18N: Record<string, string> = {
  "data-cap-i18n-initial-state": "確認你是真人",
  "data-cap-i18n-verifying-label": "正在驗證…",
  "data-cap-i18n-solved-label": "你是真人",
  "data-cap-i18n-error-label": "出錯了，請重試",
  "data-cap-i18n-troubleshooting-label": "疑難排解",
  "data-cap-i18n-wasm-disabled": "啟用 WASM 以大幅加快驗證速度",
  "data-cap-i18n-verify-aria-label": "點擊以驗證你是真人",
  "data-cap-i18n-verifying-aria-label": "正在驗證，請稍候",
  "data-cap-i18n-verified-aria-label": "已驗證",
  "data-cap-i18n-required-label": "請先驗證你是真人",
  "data-cap-i18n-error-aria-label": "發生錯誤，請重試",
};

interface CapWidgetBoxProps {
  endpoint: string
  siteKey: string
  onSolve: (token: string) => void
  onReset: () => void
}

// Cap widget 容器組件：掛載自訂元素，使用 stable ref 監聽事件，避免定時器刷新重置 widget
const CapWidgetBox = memo(function CapWidgetBox({
  endpoint,
  siteKey,
  onSolve,
  onReset,
}: CapWidgetBoxProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const onSolveRef = useRef(onSolve);
  const onResetRef = useRef(onReset);

  useEffect(() => {
    onSolveRef.current = onSolve;
    onResetRef.current = onReset;
  }, [onSolve, onReset]);

  useEffect(() => {
    const host = containerRef.current;
    if (!host) return;
    host.innerHTML = "";

    const widget = document.createElement("cap-widget");
    const normalizedEndpoint = endpoint.replace(/\/+$/, "");
    widget.setAttribute("endpoint", normalizedEndpoint);
    widget.setAttribute("site-key", siteKey);
    widget.setAttribute("sitekey", siteKey);
    widget.setAttribute("data-cap-api-endpoint", `${normalizedEndpoint}/${siteKey}/`);

    for (const [attribute, value] of Object.entries(CAP_WIDGET_I18N)) {
      widget.setAttribute(attribute, value);
    }
    const handleSolve = (event: Event) => {
      const token = (event as CustomEvent<{ token?: string }>).detail?.token;
      if (token) onSolveRef.current(token);
    };
    const handleReset = () => {
      onResetRef.current();
    };

    widget.addEventListener("solve", handleSolve);
    widget.addEventListener("reset", handleReset);
    widget.addEventListener("error", handleReset);
    host.appendChild(widget);

    return () => {
      widget.removeEventListener("solve", handleSolve);
      widget.removeEventListener("reset", handleReset);
      widget.removeEventListener("error", handleReset);
      widget.remove();
    };
  }, [endpoint, siteKey]);

  return <div ref={containerRef} className="flex min-h-[56px] items-center justify-center" />;
});

// Cloudflare Turnstile widget 容器組件
const TurnstileWidgetBox = memo(function TurnstileWidgetBox({
  siteKey,
  onSolve,
  onReset,
}: {
  siteKey: string
  onSolve: (token: string) => void
  onReset: () => void
}) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const widgetIdRef = useRef<string | null>(null);
  const onSolveRef = useRef(onSolve);
  const onResetRef = useRef(onReset);

  useEffect(() => {
    onSolveRef.current = onSolve;
    onResetRef.current = onReset;
  }, [onSolve, onReset]);

  useEffect(() => {
    const host = containerRef.current;
    if (!host) return;

    let timer: ReturnType<typeof setInterval> | null = null;
    let cancelled = false;

    const renderWidget = () => {
      const turnstile = (window as unknown as { turnstile?: {
        render: (container: HTMLElement, options: Record<string, unknown>) => string;
        remove: (id: string) => void;
      } }).turnstile;
      if (!turnstile) return false;
      if (cancelled) return true;
      host.innerHTML = "";
      try {
        widgetIdRef.current = turnstile.render(host, {
          sitekey: siteKey,
          callback: (token: string) => onSolveRef.current(token),
          "error-callback": () => onResetRef.current(),
          "expired-callback": () => onResetRef.current(),
        });
      } catch {
        // 渲染失敗略過
      }
      return true;
    };

    if (!renderWidget()) {
      timer = setInterval(() => {
        if (renderWidget()) {
          if (timer) clearInterval(timer);
        }
      }, 100);
    }

    return () => {
      cancelled = true;
      if (timer) clearInterval(timer);
      if (widgetIdRef.current) {
        try {
          const turnstile = (window as unknown as { turnstile?: { remove: (id: string) => void } }).turnstile;
          turnstile?.remove(widgetIdRef.current);
        } catch {
          // 略過
        }
        widgetIdRef.current = null;
      }
    };
  }, [siteKey]);

  return <div ref={containerRef} className="flex min-h-[65px] items-center justify-center" />;
});

// hCaptcha widget 容器組件
const HcaptchaWidgetBox = memo(function HcaptchaWidgetBox({
  siteKey,
  onSolve,
  onReset,
}: {
  siteKey: string
  onSolve: (token: string) => void
  onReset: () => void
}) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const widgetIdRef = useRef<string | null>(null);
  const onSolveRef = useRef(onSolve);
  const onResetRef = useRef(onReset);

  useEffect(() => {
    onSolveRef.current = onSolve;
    onResetRef.current = onReset;
  }, [onSolve, onReset]);

  useEffect(() => {
    const host = containerRef.current;
    if (!host) return;

    let timer: ReturnType<typeof setInterval> | null = null;
    let cancelled = false;

    const renderWidget = () => {
      const hcaptcha = (window as unknown as { hcaptcha?: {
        render: (container: HTMLElement, options: Record<string, unknown>) => string;
        reset: (id?: string) => void;
      } }).hcaptcha;
      if (!hcaptcha) return false;
      if (cancelled) return true;
      host.innerHTML = "";
      try {
        widgetIdRef.current = hcaptcha.render(host, {
          sitekey: siteKey,
          callback: (token: string) => onSolveRef.current(token),
          "error-callback": () => onResetRef.current(),
          "expired-callback": () => onResetRef.current(),
        });
      } catch {
        // 渲染失敗略過
      }
      return true;
    };

    if (!renderWidget()) {
      timer = setInterval(() => {
        if (renderWidget()) {
          if (timer) clearInterval(timer);
        }
      }, 100);
    }

    return () => {
      cancelled = true;
      if (timer) clearInterval(timer);
      if (widgetIdRef.current) {
        try {
          const hcaptcha = (window as unknown as { hcaptcha?: { reset: (id?: string) => void } }).hcaptcha;
          hcaptcha?.reset(widgetIdRef.current);
        } catch {
          // 略過
        }
        widgetIdRef.current = null;
      }
    };
  }, [siteKey]);

  return <div ref={containerRef} className="flex min-h-[78px] items-center justify-center" />;
});

// 連結失效（被刪除或停用）時的畫面：與頁面 404 一致的文案
function LinkGone() {
  return (
    <div className="text-center">
      <p className="text-5xl font-bold tracking-tight">404</p>
      <p className="mt-3 text-sm text-muted">此分享連結不存在，或已被擁有者停用。</p>
    </div>
  );
}

function formatRemaining(ms: number) {
  const total = Math.max(0, Math.ceil(ms / 1000));
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

interface ShareMachine {
  key: string
  id: number | null
  ociTargetId?: number
  name: string
  state: string | null
  publicIpAddress: string | null
  cooldownUntil: number | null
  isWavelength?: boolean
}

interface CaptchaProviderInfo {
  provider: "cap" | "turnstile" | "hcaptcha"
  name: string
  endpoint?: string
  siteKey: string
}

interface ProgressEntry {
  time: string
  message: string
}

// 換 IP 非同步任務的最終狀態（GET /api/share/{token}/job/{jobId}）。
interface ShareJobResult {
  status: "running" | "success" | "failure"
  message: string
  publicIp?: string
  error?: string
}

export default function ShareView() {
  const params = useParams<{ token: string }>()
  const token = params.token || ""
  const [linkName, setLinkName] = useState("")
  const [machines, setMachines] = useState<ShareMachine[]>([]);
  const [loading, setLoading] = useState(true);
  const [gone, setGone] = useState(false);
  const [pendingKey, setPendingKey] = useState<string | null>(null);
  const [progress, setProgress] = useState<ProgressEntry[]>([]);
  // 機器 ID → 冷卻結束時間（epoch ms）；以每秒更新時鐘驅動倒數顯示
  const [cooldowns, setCooldowns] = useState<Record<string, number | null>>({});
  const [nowMs, setNowMs] = useState(() => Date.now());
  // 人機驗證：後台開關 + 多渠道配置 + 目前選擇渠道與已解決憑證
  const [captchaEnabled, setCaptchaEnabled] = useState(false);
  const [captchaProviders, setCaptchaProviders] = useState<CaptchaProviderInfo[]>([]);
  // 每日配額：limit=null 表示連結未啟用配額
  const [dailyUsage, setDailyUsage] = useState<{ limit: number; used: number } | null>(null);
  const [activeProviderId, setActiveProviderId] = useState<string>("cap");
  const [solvedCaptcha, setSolvedCaptcha] = useState<{ provider: string; token: string } | null>(null);
  // 換 IP 確認彈窗選取的目標機器；null 表示彈窗關閉
  const [confirmTarget, setConfirmTarget] = useState<ShareMachine | null>(null);

  const base = `/api/share/${encodeURIComponent(token)}`;

  const loadMachines = useCallback(async () => {
    const response = await fetch(`${base}/machines`);
    if (response.status === 404) {
      setGone(true);
      return;
    }
    if (!response.ok) {
      throw new Error(await readError(response));
    }
    const payload = await readJson<{
      link?: { name?: string };
      machines?: ShareMachine[];
      captchaEnabled?: boolean;
      captchaProviders?: CaptchaProviderInfo[];
      dailyUsage?: { limit: number; used: number } | null;
    }>(response);
    setLinkName(String(payload.link?.name ?? ""));
    const rows = payload.machines || [];
    setMachines(rows);
    const providers = payload.captchaProviders || [];
    const isCaptchaActive = Boolean(payload.captchaEnabled && providers.length > 0);
    setCaptchaEnabled(isCaptchaActive);
    setCaptchaProviders(providers);
    setDailyUsage(
      payload.dailyUsage && payload.dailyUsage.limit > 0
        ? { limit: payload.dailyUsage.limit, used: payload.dailyUsage.used }
        : null,
    );
    if (providers.length > 0) {
      setActiveProviderId(current => (providers.some(p => p.provider === current) ? current : providers[0].provider));
    }
    setCooldowns(Object.fromEntries(rows.map(machine => [machine.key, machine.cooldownUntil])));
  }, [base]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        await loadMachines();
      } catch {
        if (!cancelled) toastDanger("載入機器狀態失敗，請重新整理頁面");
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [loadMachines]);

  useEffect(() => {
    const timer = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);

  /** 清空憑證狀態。 */
  const resetWidget = useCallback(() => {
    setSolvedCaptcha(null);
  }, []);

  async function refresh() {
    try {
      await loadMachines();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入機器狀態失敗");
    }
  }

  function appendProgress(message: string) {
    setProgress(previous => [
      ...previous,
      { time: new Date().toLocaleTimeString("zh-TW"), message },
    ]);
  }

  /** 輪詢非同步換 IP 任務；後端單次任務最長 10 分鐘，超過即放棄輪詢。 */
  function pollShareJob(jobId: string): Promise<ShareJobResult> {
    return new Promise((resolve, reject) => {
      const deadline = Date.now() + 11 * 60 * 1000;
      const timer = setInterval(async () => {
        try {
          const response = await fetch(`${base}/job/${encodeURIComponent(jobId)}`);
          if (!response.ok) {
            // 任務可能已過期（伺服器重啟或超過保留期）：以機器狀態為準
            clearInterval(timer);
            reject(new Error("無法查詢任務進度，請稍後重新整理確認結果"));
            return;
          }
          const job = await readJson<ShareJobResult>(response);
          if (job.status === "running") {
            if (Date.now() > deadline) {
              clearInterval(timer);
              reject(new Error("等待更換逾時，請稍後重新整理確認結果"));
            }
            return;
          }
          clearInterval(timer);
          resolve(job);
        } catch (error) {
          if (Date.now() > deadline) {
            clearInterval(timer);
            reject(error instanceof Error ? error : new Error("輪詢任務進度失敗"));
          }
        }
      }, 3000);
    });
  }

  async function rotateMachine(machine: ShareMachine, token?: string | null, provider?: string | null) {
    if (pendingKey !== null) return;
    if (captchaEnabled && !token) {
      toastDanger("請先完成人機驗證");
      return;
    }
    setPendingKey(machine.key);
    setProgress([]);
    appendProgress("已送出更換請求，正在背景執行…");
    try {
      const response = await fetch(`${base}/rotate`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          ...(machine.ociTargetId != null ? { ociTargetId: machine.ociTargetId } : { machineKey: machine.key }),
          ...(captchaEnabled && token ? { captchaToken: token, captchaProvider: provider || "cap" } : {}),
        }),
      });
      if (response.status === 429) {
        const payload = await readJson<{ error?: string; cooldownUntil?: number }>(response)
          .catch(() => ({}) as { error?: string; cooldownUntil?: number });
        if (payload.error?.includes("上限") && dailyUsage) {
          setDailyUsage({ limit: dailyUsage.limit, used: dailyUsage.limit });
        }
        if (typeof payload.cooldownUntil === "number") {
          setCooldowns(previous => ({ ...previous, [machine.key]: payload.cooldownUntil as number }));
        }
        // 冷卻／配額：伺服端未消費憑證，保留現有驗證結果以便之後重試
        throw new Error(payload.error || "此機器仍在冷卻中，請稍後再試");
      }
      if (!response.ok) {
        // 憑證無效或已使用等錯誤：狀態不明，重置 widget 以策安全
        resetWidget();
        throw new Error(await readError(response));
      }
      const accepted = await readJson<{ jobId?: string }>(response);
      if (!accepted.jobId) throw new Error("伺服器未回傳任務 ID");
      const job = await pollShareJob(accepted.jobId);
      if (job.status === "failure") {
        throw new Error(job.error || job.message || "更換 IP 失敗");
      }
      appendProgress(job.publicIp ? `新公網 IP：${job.publicIp}` : "已更換公網 IP");
      toast.success("公網 IP 已更換");
      await loadMachines();
      resetWidget();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更換 IP 失敗");
    } finally {
      setPendingKey(null);
    }
  }

  if (gone) {
    return (
      <main className="grid min-h-dvh place-items-center px-6 py-12">
        <LinkGone />
      </main>
    );
  }

  const activeProvider = captchaProviders.find(p => p.provider === activeProviderId) || captchaProviders[0];

  return (
    <main className="mx-auto w-full max-w-3xl px-4 py-10 sm:px-6">
      {captchaEnabled && captchaProviders.some(p => p.provider === "cap") ? (
        <Script src={CAP_WIDGET_SRC} type="module" strategy="afterInteractive" />
      ) : null}
      {captchaEnabled && captchaProviders.some(p => p.provider === "turnstile") ? (
        <Script src="https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit" strategy="afterInteractive" />
      ) : null}
      {captchaEnabled && captchaProviders.some(p => p.provider === "hcaptcha") ? (
        <Script src="https://js.hcaptcha.com/1/api.js?render=explicit" strategy="afterInteractive" />
      ) : null}

      <div className="mb-8 text-center">
        <h1 className="text-2xl font-bold tracking-tight">{linkName}</h1>
        <p className="mt-2 text-sm text-muted">
          更換公網 IP 期間服務會短暫中斷（AWS 為關機再開機，OCI 為重新指派臨時公網 IP）。
        </p>
        {dailyUsage ? (
          <p className="mt-1 text-xs text-muted">
            今日已更換 {dailyUsage.used} / {dailyUsage.limit} 次
          </p>
        ) : null}
      </div>

      {loading ? (
        <div className="flex items-center justify-center py-16 text-muted">
          <Loader2 aria-hidden size={20} className="mr-2 animate-spin" />
          載入中…
        </div>
      ) : machines.length === 0 ? (
        <p className="py-16 text-center text-muted">此連結尚未綁定任何機器。</p>
      ) : (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          {machines.map(machine => {
            const cooldownUntil = cooldowns[machine.key] || null;
            const remainingMs = cooldownUntil ? cooldownUntil - nowMs : 0;
            const cooling = remainingMs > 0;
            const running = machine.state === "running";
            const busy = pendingKey !== null;
            const quotaExhausted = dailyUsage !== null && dailyUsage.used >= dailyUsage.limit;
            return (
              <Card key={machine.key} className="min-w-0">
                <Card.Content className="grid grid-cols-1 gap-3 p-6">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2">
                      <h2 className="min-w-0 truncate text-base font-semibold" title={machine.name}>
                        {machine.name}
                      </h2>
                      {machine.isWavelength ? <Chip variant="secondary" size="sm">Wavelength</Chip> : null}
                    </div>
                    <Chip variant={stateBadgeVariant(machine.state)} size="sm">
                      {stateLabel(machine.state)}
                    </Chip>
                  </div>
                  <div className="flex items-center justify-between gap-2 text-sm">
                    <span className="text-muted">公網 IP</span>
                    {machine.publicIpAddress ? (
                      <button
                        type="button"
                        title="點擊複製"
                        className="font-mono text-xs underline-offset-4 hover:underline"
                        onClick={() => {
                          void navigator.clipboard?.writeText(machine.publicIpAddress!);
                          toast.success("已複製公網 IP");
                        }}
                      >
                        {machine.publicIpAddress}
                      </button>
                    ) : (
                      <span className="font-mono text-xs text-muted">—</span>
                    )}
                  </div>
                  <div className="border-t pt-3">
                    <Button
                      className="w-full"
                      isDisabled={!running || busy || cooling || quotaExhausted}
                      onPress={() => {
                        setSolvedCaptcha(null);
                        setConfirmTarget(machine);
                      }}
                    >
                      {pendingKey === machine.key ? (
                        <>
                          <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />
                          換 IP 執行中…
                        </>
                      ) : quotaExhausted ? (
                        "今日額度已用完"
                      ) : cooling ? (
                        `冷卻中 ${formatRemaining(remainingMs)}`
                      ) : (
                        <>
                          <Zap aria-hidden size={16} className="mr-2" />
                          一鍵換 IP
                        </>
                      )}
                    </Button>
                    {quotaExhausted ? (
                      <p className="mt-2 text-center text-xs text-muted">
                        今日額度已用完（{dailyUsage!.limit} 次），請明天再試
                      </p>
                    ) : !running && !cooling ? (
                      <p className="mt-2 text-center text-xs text-muted">
                        機器須處於運行中狀態才能更換 IP
                      </p>
                    ) : null}
                  </div>
                </Card.Content>
              </Card>
            );
          })}
        </div>
      )}

      {pendingKey !== null || progress.length > 0 ? (
        <Card className="mt-6">
          <Card.Content className="grid grid-cols-1 gap-3 p-6">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold">執行進度</h3>
              <Button variant="ghost" size="sm" aria-label="重新整理狀態" isDisabled={pendingKey !== null} onPress={refresh}>
                <RefreshCw aria-hidden size={14} className="mr-1" />
                重新整理
              </Button>
            </div>
            <div className="max-h-48 overflow-y-auto rounded-md border divide-y text-xs">
              {progress.length === 0 ? (
                <p className="px-3 py-2 text-muted">正在建立連線…</p>
              ) : (
                progress.map((entry, index) => (
                  <div key={index} className="flex gap-3 px-3 py-2">
                    <span className="shrink-0 text-muted tabular-nums">{entry.time}</span>
                    <span>{entry.message}</span>
                  </div>
                ))
              )}
            </div>
          </Card.Content>
        </Card>
      ) : null}

      {/* 換 IP 確認與人機驗證彈窗 */}
      <Modal.Root
        isOpen={confirmTarget !== null}
        onOpenChange={open => {
          if (!open) {
            setConfirmTarget(null);
            setSolvedCaptcha(null);
          }
        }}
      >
        <Modal.Backdrop>
          <Modal.Container size="md" placement="center">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>確認更換公網 IP</Modal.Heading>
              </Modal.Header>
              <Modal.Body className="grid gap-3">
                <p className="text-sm">
                  確定要為機器{" "}
                  <span className="font-semibold text-foreground">
                    {confirmTarget?.name}
                  </span>{" "}
                  更換公網 IP 嗎？
                </p>
                <p className="text-xs text-muted">
                  {confirmTarget?.ociTargetId != null
                    ? "OCI 會釋放目前的臨時公網 IP 並重新指派新的臨時 IP，期間連線會短暫中斷（不重新開機）。"
                    : "更換公網 IP 會將機器關機後重新開機，約需 1–2 分鐘，期間連線將會短暫中斷。"}
                </p>
                {captchaEnabled && captchaProviders.length > 0 ? (
                  <div className="mt-2 rounded-lg border bg-surface-subtle p-4">
                    <div className="mb-3 flex items-center justify-between border-b pb-2">
                      <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
                        <ShieldCheck aria-hidden size={16} className="text-primary" />
                        <span>人機驗證</span>
                      </div>
                      {captchaProviders.length > 1 ? (
                        <div className="flex items-center gap-1 text-xs">
                          {captchaProviders.map((item, index) => {
                            const isActive = activeProvider?.provider === item.provider;
                            return (
                              <span key={item.provider} className="inline-flex items-center">
                                {index > 0 ? <span className="mx-1.5 text-muted">|</span> : null}
                                <button
                                  type="button"
                                  className={`cursor-pointer transition-colors hover:text-foreground ${
                                    isActive
                                      ? "font-bold text-foreground underline underline-offset-4"
                                      : "text-muted"
                                  }`}
                                  onClick={() => {
                                    if (activeProviderId !== item.provider) {
                                      setActiveProviderId(item.provider);
                                      setSolvedCaptcha(null);
                                    }
                                  }}
                                >
                                  {item.name}
                                </button>
                              </span>
                            );
                          })}
                        </div>
                      ) : null}
                    </div>

                    <div className="flex min-h-[75px] items-center justify-center">
                      {activeProvider?.provider === "cap" && activeProvider.endpoint ? (
                        <CapWidgetBox
                          endpoint={activeProvider.endpoint}
                          siteKey={activeProvider.siteKey}
                          onSolve={token => setSolvedCaptcha({ provider: "cap", token })}
                          onReset={resetWidget}
                        />
                      ) : activeProvider?.provider === "turnstile" ? (
                        <TurnstileWidgetBox
                          siteKey={activeProvider.siteKey}
                          onSolve={token => setSolvedCaptcha({ provider: "turnstile", token })}
                          onReset={resetWidget}
                        />
                      ) : activeProvider?.provider === "hcaptcha" ? (
                        <HcaptchaWidgetBox
                          siteKey={activeProvider.siteKey}
                          onSolve={token => setSolvedCaptcha({ provider: "hcaptcha", token })}
                          onReset={resetWidget}
                        />
                      ) : null}
                    </div>
                  </div>
                ) : null}
              </Modal.Body>
              <Modal.Footer>
                <Button
                  variant="secondary"
                  onPress={() => {
                    setConfirmTarget(null);
                    setSolvedCaptcha(null);
                  }}
                >
                  取消
                </Button>
                <Button
                  variant="primary"
                  isDisabled={captchaEnabled && !solvedCaptcha}
                  onPress={() => {
                    if (captchaEnabled && !solvedCaptcha) return;
                    const target = confirmTarget;
                    const captcha = solvedCaptcha;
                    setConfirmTarget(null);
                    setSolvedCaptcha(null);
                    if (target) {
                      void rotateMachine(target, captcha?.token, captcha?.provider);
                    }
                  }}
                >
                  <Zap aria-hidden size={16} className="mr-2" />
                  確定更換
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>
    </main>
  );
}
