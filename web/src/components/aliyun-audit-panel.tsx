'use client'

// 阿里雲隱形扣費體檢：六類風險（未開 CDT 高費、固定頻寬陷阱、保留停機、
// 閒置 EIP、未掛載雲碟、孤兒快照）＋實例清單與即時速率＋系統事件預警。
import { useCallback, useEffect, useState } from "react";
import { AlertTriangle, Loader2, RefreshCw } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Chip } from "@/components/chip";
import { useConfirm } from "@/components/confirm-provider";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { aliyunRegionLabel } from "@/lib/aliyun-regions";

interface AuditItem {
  type: string
  risk: "high" | "medium" | "low"
  region: string
  resourceId: string
  name: string
  detail: string
  instanceId?: string
  canFixStopMode?: boolean
  canCleanup?: boolean
  estimatedMonthlyCost: { amount: number; currency: string }
}

interface AuditInstance {
  region: string
  instanceId: string
  name: string
  status: string
  stoppedMode: string
  internetChargeType: string
  bandwidthMbps: number
  publicIp: string
  outMbps: number
  guarded: boolean
}

interface AuditData {
  account: { id: number; name: string; site: string }
  checkedAt: string
  cdt: { enabled: boolean; known: boolean; error: string }
  regionsScanned: number
  skipped: string[]
  errors: string[]
  instances: AuditInstance[]
  items: AuditItem[]
  summary: { high: number; medium: number; low: number }
  partialFailure: boolean
}

const TYPE_LABELS: Record<string, string> = {
  non_cdt_traffic: "未開 CDT 按量高費",
  pay_by_bandwidth: "固定頻寬 ≥5 Mbps",
  keep_charging_stopped: "停機仍扣費",
  idle_eip: "閒置 EIP",
  unattached_disk: "未掛載雲碟",
  old_snapshot: "孤兒快照",
}

const RISK_LABELS: Record<string, string> = { high: "高風險", medium: "中風險", low: "低風險" }

interface EventRow {
  region: string
  instanceId: string
  eventId: string
  type: string
  cycleStatus: string
  notBefore: string
  impactLevel: string
  reason: string
}

export function AliyunAuditPanel({ accountId }: { accountId: number }) {
  const confirm = useConfirm();
  const [data, setData] = useState<AuditData | null>(null);
  const [events, setEvents] = useState<EventRow[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [bandwidthTarget, setBandwidthTarget] = useState<AuditInstance | null>(null);
  const [bandwidthInput, setBandwidthInput] = useState("10");

  const load = useCallback(async (refresh = false) => {
    setRefreshing(true);
    try {
      const suffix = refresh ? "?refresh=1" : "";
      const [auditRes, eventsRes] = await Promise.all([
        apiFetch(`/api/aliyun-accounts/${accountId}/audit${suffix}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/events${suffix}`),
      ]);
      if (!auditRes.ok) throw new Error(await readError(auditRes));
      setData(await readJson<AuditData>(auditRes));
      if (eventsRes.ok) {
        const payload = await readJson<{ events?: EventRow[] }>(eventsRes);
        setEvents(payload.events || []);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入體檢結果失敗");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [accountId]);

  useEffect(() => {
    setLoading(true);
    setData(null);
    void load();
  }, [load]);

  async function instanceAction(inst: AuditInstance, path: string, body: Record<string, unknown>, label: string, danger = false) {
    if (!(await confirm({
      title: label,
      message: `確定對 ${inst.name || inst.instanceId}（${aliyunRegionLabel(inst.region)}）執行「${label}」？${path.includes("stop-mode") ? "若此實例受守護管理，將自動暫停其監控以免被保活開回。" : ""}`,
      confirmLabel: "確定",
      danger,
    }))) return;
    setBusy(`${inst.instanceId}:${path}`);
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/instances/${encodeURIComponent(inst.region)}/${encodeURIComponent(inst.instanceId)}/${path}`, {
        method: path === "bandwidth" ? "PUT" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const payload = await readJson<{ message?: string }>(response).catch(() => ({ message: undefined as string | undefined }));
      if (!response.ok) throw new Error(payload.message || await readError(response));
      toast.success(payload.message || `${label}已送出`);
      await load(true);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : `${label}失敗`);
    } finally {
      setBusy(null);
    }
  }

  async function cleanupResource(item: AuditItem) {
    if (!(await confirm({
      title: `清理 ${TYPE_LABELS[item.type] || item.type}`,
      message: `確定永久刪除 ${aliyunRegionLabel(item.region)} 的 ${item.resourceId}？此操作無法復原，且會再次校驗地域與刪除保護。`,
      confirmLabel: "確認清理",
      danger: true,
    }))) return;
    setBusy(`cleanup:${item.resourceId}`);
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/audit/cleanup`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          type: item.type, region: item.region, resourceId: item.resourceId, confirm: true,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success(`已送出清理 ${item.resourceId}`);
      await load(true);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "清理失敗");
    } finally {
      setBusy(null);
    }
  }

  async function applyBandwidth() {
    if (!bandwidthTarget) return;
    const mbps = Number(bandwidthInput);
    if (!Number.isInteger(mbps) || mbps < 1 || mbps > 100) {
      toastDanger("頻寬須為 1–100 的整數");
      return;
    }
    const target = bandwidthTarget;
    setBandwidthTarget(null);
    await instanceAction(target, "bandwidth", { mbps }, `調整公網頻寬為 ${mbps} Mbps`);
  }

  if (loading) {
    return <div className="flex items-center py-10 text-sm text-muted"><Loader2 aria-hidden size={16} className="mr-2 animate-spin" />正在全地域掃描（最多約 60 秒）…</div>;
  }
  if (!data) return <p className="py-10 text-center text-sm text-muted">無法載入體檢結果。</p>;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm text-muted">
          {data.account.name}・掃描 {data.regionsScanned} 個地域・檢查於 {new Date(data.checkedAt).toLocaleString("zh-TW")}
        </div>
        <Button size="sm" variant="secondary" isDisabled={refreshing} onPress={() => void load(true)}>
          <RefreshCw aria-hidden size={14} className={refreshing ? "animate-spin" : ""} />
          重新體檢
        </Button>
      </div>

      {data.cdt.known && !data.cdt.enabled ? (
        <div className="flex items-start gap-2 rounded-lg border border-danger/40 bg-danger/10 p-3 text-sm">
          <AlertTriangle aria-hidden size={16} className="mt-0.5 shrink-0" />
          此帳號未開通 CDT：公網流量按一般高價計費且無免費額度，請至「帳號與費用」頁一鍵開通。
        </div>
      ) : null}

      <div className="grid grid-cols-3 gap-3">
        <Card><Card.Content className="p-4 text-center"><p className="text-xs text-muted">高風險</p><p className="text-2xl font-semibold text-danger">{data.summary.high}</p></Card.Content></Card>
        <Card><Card.Content className="p-4 text-center"><p className="text-xs text-muted">中風險</p><p className="text-2xl font-semibold text-warning">{data.summary.medium}</p></Card.Content></Card>
        <Card><Card.Content className="p-4 text-center"><p className="text-xs text-muted">低風險</p><p className="text-2xl font-semibold">{data.summary.low}</p></Card.Content></Card>
      </div>

      {(data.errors || []).length > 0 || (data.skipped || []).length > 0 ? (
        <p className="text-xs text-muted">
          部分地域未完整掃描（{(data.skipped || []).length} 個逾時略過、{(data.errors || []).length} 個查詢錯誤）；結果僅供參考，請至阿里雲主控台覆核。
        </p>
      ) : null}

      <Card>
        <Card.Content className="grid gap-2 p-5">
          <h3 className="font-semibold">隱形扣費風險（{(data.items || []).length}）</h3>
          {(data.items || []).length === 0 ? (
            <p className="py-4 text-center text-sm text-muted">未發現常見的隱形扣費項目。</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[800px] text-left text-sm">
                <thead className="border-b text-xs text-muted">
                  <tr><th className="py-2 pr-3">類型</th><th className="py-2 pr-3">風險</th><th className="py-2 pr-3">地域</th><th className="py-2 pr-3">資源</th><th className="py-2 pr-3">說明</th><th className="py-2 pr-3">預估月損</th><th className="py-2 pr-3">操作</th></tr>
                </thead>
                <tbody>
                  {data.items.map(item => (
                    <tr key={`${item.type}-${item.region}-${item.resourceId}`} className="border-b last:border-b-0">
                      <td className="py-2 pr-3 font-medium">{TYPE_LABELS[item.type] || item.type}</td>
                      <td className="py-2 pr-3"><Chip size="sm" variant={item.risk === "high" ? "primary" : "soft"}>{RISK_LABELS[item.risk] || item.risk}</Chip></td>
                      <td className="py-2 pr-3 text-xs">{aliyunRegionLabel(item.region)}</td>
                      <td className="py-2 pr-3 font-mono text-xs" title={item.resourceId}>{item.name || item.resourceId}</td>
                      <td className="py-2 pr-3 text-xs text-muted">{item.detail}</td>
                      <td className="py-2 pr-3 font-mono text-xs">{item.estimatedMonthlyCost.amount.toFixed(2)} {item.estimatedMonthlyCost.currency}</td>
                      <td className="py-2 pr-3">
                        {item.canCleanup && ["idle_eip", "unattached_disk", "old_snapshot"].includes(item.type) ? (
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void cleanupResource(item)}>一鍵清理</Button>
                        ) : item.canFixStopMode ? (
                          <Button size="sm" variant="secondary" isDisabled={busy !== null}
                            onPress={() => void instanceAction({ region: item.region, instanceId: item.resourceId, name: item.name, status: "", stoppedMode: "", internetChargeType: "", bandwidthMbps: 0, publicIp: "", outMbps: 0, guarded: false }, "stop-mode", { mode: "StopCharging" }, "改為不保留停機")}>改停機模式</Button>
                        ) : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Content className="grid gap-2 p-5">
          <h3 className="font-semibold">ECS 實例與即時出向（{(data.instances || []).length}）</h3>
          {(data.instances || []).length === 0 ? (
            <p className="py-4 text-center text-sm text-muted">尚無實例。</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[900px] text-left text-sm">
                <thead className="border-b text-xs text-muted">
                  <tr><th className="py-2 pr-3">實例</th><th className="py-2 pr-3">地域</th><th className="py-2 pr-3">狀態</th><th className="py-2 pr-3">公網 IP / IPv6</th><th className="py-2 pr-3">計費 / 頻寬</th><th className="py-2 pr-3">即時出向</th><th className="py-2 pr-3">操作</th></tr>
                </thead>
                <tbody>
                  {data.instances.map(inst => (
                    <tr key={`${inst.region}-${inst.instanceId}`} className="border-b last:border-b-0">
                      <td className="py-2 pr-3"><div className="font-medium">{inst.name || inst.instanceId}</div><div className="font-mono text-xs text-muted">{inst.instanceId}{inst.guarded ? " · 守護中" : ""}</div></td>
                      <td className="py-2 pr-3 text-xs">{aliyunRegionLabel(inst.region)}</td>
                      <td className="py-2 pr-3 text-xs">{inst.status}{inst.stoppedMode ? ` (${inst.stoppedMode})` : ""}</td>
                      <td className="py-2 pr-3 font-mono text-xs">{inst.publicIp || "—"}</td>
                      <td className="py-2 pr-3 text-xs">{inst.internetChargeType || "—"} / {inst.bandwidthMbps} Mbps</td>
                      <td className="py-2 pr-3 font-mono text-xs">{inst.outMbps.toFixed(1)} Mbps</td>
                      <td className="py-2 pr-3">
                        <div className="flex flex-wrap gap-1">
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void instanceAction(inst, "reboot", { forceStop: false }, "重開實例", true)}>重開</Button>
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void instanceAction(inst, "stop-mode", { mode: "StopCharging" }, "省錢停機", true)}>省錢停機</Button>
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => { setBandwidthTarget(inst); setBandwidthInput(String(inst.bandwidthMbps || 10)); }}>調頻寬</Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Content className="grid gap-2 p-5">
          <h3 className="font-semibold">系統事件預警（{events.length}）</h3>
          {events.length === 0 ? <p className="py-4 text-center text-sm text-muted">無排程中／執行中的系統事件。</p> : (
            <div className="grid gap-1 text-xs">
              {events.map(event => (
                <div key={event.eventId} className="flex flex-wrap items-center justify-between gap-2 border-b py-2 last:border-b-0">
                  <span>{aliyunRegionLabel(event.region)} · {event.instanceId} · {event.type}</span>
                  <span className="text-muted">{event.cycleStatus} · {event.notBefore || event.reason}</span>
                </div>
              ))}
            </div>
          )}
        </Card.Content>
      </Card>

      {bandwidthTarget ? (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/50 p-4" onClick={() => setBandwidthTarget(null)}>
          <div className="w-full max-w-sm rounded-xl bg-background p-5 shadow-xl" onClick={event => event.stopPropagation()}>
            <h3 className="font-semibold">調整公網頻寬</h3>
            <p className="mt-1 text-xs text-muted">{bandwidthTarget.name || bandwidthTarget.instanceId}（{aliyunRegionLabel(bandwidthTarget.region)}）・1–100 Mbps</p>
            <input className="mt-3 w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm font-mono"
              type="number" min={1} max={100} value={bandwidthInput} onChange={e => setBandwidthInput(e.target.value)} />
            <div className="mt-4 flex justify-end gap-2">
              <Button size="sm" variant="secondary" onPress={() => setBandwidthTarget(null)}>取消</Button>
              <Button size="sm" onPress={() => void applyBandwidth()}>套用</Button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
