'use client'

// OCI 監控：流量（Monitoring）、成本（Usage API）與配額（Limits）查詢。
// 流量以時間序列表格與純 CSS 長條呈現，不引入圖表庫。
import { useCallback, useEffect, useState } from "react";
import { Loader2, RefreshCw } from "lucide-react";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { NoSsr } from "@/components/no-ssr";
import { Table } from "@/components/table-lazy";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { idTail, withDuplicateSuffix } from "@/lib/label-dedupe";
import { ociRegionLabel } from "@/lib/oci-regions";
import { CustomSelect } from "@/components/ui/select";
import { Label } from "@/components/ui/label";

interface OciAccountOption {
  id: number
  name: string
  region: string
}

interface InstanceOption {
  id: string
  displayName: string
  region?: string
}

interface SubscribedRegionOption {
  region: string
  isHomeRegion: boolean
  status: string
}

interface VnicOption {
  vnicId: string
  displayName: string
  publicIp: string
  hostname: string
}

interface TrafficPoints {
  time: string[]
  inbound: number[]
  outbound: number[]
}

interface CostItem {
  service: string
  description: string
  skuName: string
  compartmentName: string
  region: string
  date: string
  cost: number
  quantity: number
  currency: string
  unit: string
}

interface LimitRow {
  serviceName: string
  name: string
  description: string
  scopeType: string
  availabilityDomain: string
  value: number
  used: number | null
  available: number | null
}

const REPORT_TYPES = [
  { value: "COST_BY_SERVICE", label: "按服務" },
  { value: "COST_BY_COMPARTMENT", label: "按區間" },
  { value: "COST_BY_SERVICE_AND_SKU", label: "按服務 + SKU" },
  { value: "MONTHLY_COST", label: "月度費用" },
];

/** bytes 人性化（B/KB/MB/GB/TB）。 */
function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let size = value;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index += 1;
  }
  return `${size >= 100 ? size.toFixed(0) : size.toFixed(2)} ${units[index]}`;
}

function formatMoney(value: number, currency: string): string {
  return `${Number.isFinite(value) ? value.toFixed(2) : "0.00"} ${currency || ""}`.trim();
}

/** datetime-local 值 → ISO 字串（本地時區）。 */
function toIso(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : date.toISOString();
}

function defaultRangeStart(): string {
  const date = new Date(Date.now() - 24 * 60 * 60 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function defaultRangeEnd(): string {
  const date = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export default function ObservabilityPage() {
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [region, setRegion] = useState("");

  // 流量
  const [instances, setInstances] = useState<InstanceOption[]>([]);
  const [instanceId, setInstanceId] = useState("");
  // 選定執行個體所在區域：VNIC／流量查詢必須打該區域端點
  const [instanceRegion, setInstanceRegion] = useState("");
  const [vnics, setVnics] = useState<VnicOption[]>([]);
  const [vnicId, setVnicId] = useState("");
  const [trafficStart, setTrafficStart] = useState(defaultRangeStart());
  const [trafficEnd, setTrafficEnd] = useState(defaultRangeEnd());
  const [trafficInterval, setTrafficInterval] = useState("5m");
  const [traffic, setTraffic] = useState<TrafficPoints | null>(null);
  const [trafficLoading, setTrafficLoading] = useState(false);
  const [monthly, setMonthly] = useState<{ inbound: number, outbound: number, warnings?: string[] } | null>(null);
  const [monthlyLoading, setMonthlyLoading] = useState(false);
  const [monthlyYear, setMonthlyYear] = useState(String(new Date().getFullYear()));
  const [monthlyMonth, setMonthlyMonth] = useState(String(new Date().getMonth() + 1));

  // 成本
  const [costStart, setCostStart] = useState(() => {
    const now = new Date();
    return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-01`;
  });
  const [costEnd, setCostEnd] = useState(() => {
    const now = new Date();
    return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-${String(now.getDate()).padStart(2, "0")}`;
  });
  const [costGranularity, setCostGranularity] = useState("DAILY");
  const [costReportType, setCostReportType] = useState("COST_BY_SERVICE");
  const [cost, setCost] = useState<{ items: CostItem[], totalCost: number, currency: string, total: number } | null>(null);
  const [costLoading, setCostLoading] = useState(false);

  // 配額
  const [limitService, setLimitService] = useState("compute");
  // 配額為區域層級：多區域帳號必須指定查詢區域
  const [subscribedRegions, setSubscribedRegions] = useState<SubscribedRegionOption[]>([]);
  const [limitsRegion, setLimitsRegion] = useState("");
  const [limitServices, setLimitServices] = useState<string[]>([]);
  const [limits, setLimits] = useState<{ rows: LimitRow[], services: string[], warnings: string[] } | null>(null);
  const [limitsLoading, setLimitsLoading] = useState(false);
  const [limitsFilter, setLimitsFilter] = useState("");

  const loadAccounts = useCallback(async () => {
    try {
      const response = await apiFetch("/api/oci-accounts");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ accounts: OciAccountOption[] }>(response);
      setAccounts(payload.accounts);
      return payload.accounts;
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入 OCI 帳號失敗");
      return [];
    }
  }, []);

  const loadRegions = useCallback(async (targetAccountId: string, fallbackRegion: string) => {
    if (!targetAccountId) {
      setSubscribedRegions([]);
      return "";
    }
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/regions`);
      if (!response.ok) {
        setSubscribedRegions([]);
        return fallbackRegion;
      }
      const payload = await readJson<{ regions?: SubscribedRegionOption[] }>(response);
      const raw = payload.regions || [];
      const ready = raw.filter(item => item.status === "READY");
      const list = ready.length > 0 ? ready : raw;
      setSubscribedRegions(list);
      return list.find(item => item.isHomeRegion)?.region || list[0]?.region || fallbackRegion;
    } catch {
      setSubscribedRegions([]);
      return fallbackRegion;
    }
  }, []);

  const loadVnics = useCallback(async (targetAccountId: string, targetInstanceId: string, targetRegion: string) => {
    if (!targetAccountId || !targetInstanceId) return;
    try {
      const query = new URLSearchParams({ instance_id: targetInstanceId });
      if (targetRegion) query.set("region", targetRegion);
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/vnics?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ items: VnicOption[], region: string }>(response);
      setVnics(payload.items);
      setVnicId(payload.items[0]?.vnicId || "");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入 VNIC 失敗");
    }
  }, []);

  const loadInstances = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) return;
    try {
      const response = await apiFetch(`/api/instances?account_id=${encodeURIComponent(targetAccountId)}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ instances: InstanceOption[], region: string }>(response);
      setInstances(payload.instances);
      setRegion(payload.region || "");
      const first = payload.instances[0];
      const firstInstanceId = first?.id || "";
      const firstRegion = first?.region || "";
      setInstanceId(firstInstanceId);
      setInstanceRegion(firstRegion);
      setVnics([]);
      setVnicId("");
      setTraffic(null);
      setMonthly(null);
      if (firstInstanceId) {
        await loadVnics(targetAccountId, firstInstanceId, firstRegion);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入執行個體失敗");
    }
  }, [loadVnics]);

  useEffect(() => {
    void (async () => {
      const loaded = await loadAccounts();
      if (loaded.length > 0) {
        const first = String(loaded[0].id);
        const fallbackRegion = loaded[0].region || "";
        setAccountId(first);
        const homeRegion = await loadRegions(first, fallbackRegion);
        setLimitsRegion(homeRegion);
        await loadInstances(first);
      }
    })();
  }, [loadAccounts, loadRegions, loadInstances]);

  async function handleAccountChange(value: string) {
    setAccountId(value);
    setTraffic(null);
    setMonthly(null);
    setCost(null);
    setLimits(null);
    const fallbackRegion = accounts.find(account => String(account.id) === value)?.region || "";
    const homeRegion = await loadRegions(value, fallbackRegion);
    setLimitsRegion(homeRegion);
    await loadInstances(value);
  }

  async function queryTraffic() {
    if (!accountId || !vnicId) {
      toastDanger("請先選擇執行個體與 VNIC");
      return;
    }
    const start = toIso(trafficStart);
    const end = toIso(trafficEnd);
    if (!start || !end) {
      toastDanger("時間格式不正確");
      return;
    }
    setTrafficLoading(true);
    try {
      const query = new URLSearchParams({
        vnic_id: vnicId,
        start,
        end,
        interval: trafficInterval,
      });
      if (instanceRegion) query.set("region", instanceRegion);
      const response = await apiFetch(`/api/oci-accounts/${accountId}/traffic?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ points: TrafficPoints }>(response);
      setTraffic(payload.points);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "查詢流量失敗");
    } finally {
      setTrafficLoading(false);
    }
  }

  async function queryMonthly() {
    if (!accountId) return;
    setMonthlyLoading(true);
    try {
      const query = new URLSearchParams({
        year: monthlyYear,
        month: monthlyMonth,
      });
      if (vnicId) query.set("vnic_id", vnicId);
      if (instanceRegion) query.set("region", instanceRegion);
      const response = await apiFetch(`/api/oci-accounts/${accountId}/traffic/summary?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ inbound: number, outbound: number, warnings?: string[] }>(response);
      setMonthly(payload);
      for (const warning of payload.warnings || []) {
        toastDanger(warning);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "查詢月度流量失敗");
    } finally {
      setMonthlyLoading(false);
    }
  }

  async function queryCost() {
    if (!accountId) return;
    setCostLoading(true);
    try {
      const query = new URLSearchParams({
        start: costStart,
        end: costEnd,
        granularity: costGranularity,
        query_type: "COST",
        report_type: costReportType,
      });
      const response = await apiFetch(`/api/oci-accounts/${accountId}/cost?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ items: CostItem[], totalCost: number, currency: string, total: number }>(response);
      setCost(payload);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "查詢成本失敗");
    } finally {
      setCostLoading(false);
    }
  }

  async function queryLimits(targetService?: string) {
    if (!accountId) return;
    setLimitsLoading(true);
    try {
      const query = new URLSearchParams();
      const service = targetService ?? limitService;
      if (service) query.set("service", service);
      if (limitsRegion) query.set("region", limitsRegion);
      const response = await apiFetch(`/api/oci-accounts/${accountId}/limits?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ rows: LimitRow[], services: string[], warnings: string[] }>(response);
      setLimits(payload);
      if (payload.services.length > 0) {
        setLimitServices(payload.services);
      }
      for (const warning of payload.warnings || []) {
        toastDanger(warning);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "查詢配額失敗");
    } finally {
      setLimitsLoading(false);
    }
  }

  const filteredLimits = (limits?.rows || []).filter(row => {
    const keyword = limitsFilter.trim().toLowerCase();
    if (!keyword) return true;
    return `${row.name} ${row.description}`.toLowerCase().includes(keyword);
  });

  const maxTraffic = traffic
    ? Math.max(1, ...traffic.inbound, ...traffic.outbound)
    : 1;
  const recentTraffic = traffic
    ? traffic.time.slice(-24).map((time, index) => ({
      time,
      inbound: traffic.inbound.slice(-24)[index] ?? 0,
      outbound: traffic.outbound.slice(-24)[index] ?? 0,
    }))
    : [];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold">OCI 監控</h1>
          <p className="text-sm text-muted">
            流量、成本與配額查詢{region ? `｜${ociRegionLabel(region)}` : ""}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="w-56">
            <CustomSelect
              id="oci-observability-account"
              value={accountId}
              options={accounts.map(account => ({
                value: String(account.id),
                label: `${account.name} (${ociRegionLabel(account.region)})`,
              }))}
              onChange={value => void handleAccountChange(value)}
            />
          </div>
          <Button
            size="sm"
            variant="secondary"
            isDisabled={!accountId}
            onPress={() => void loadInstances(accountId)}
          >
            <RefreshCw aria-hidden size={14} />
            重新載入
          </Button>
        </div>
      </div>

      <Card>
        <Card.Header>
          <Card.Title>流量統計</Card.Title>
        </Card.Header>
        <Card.Content>
          <div className="grid gap-4">
            <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-4">
              <div className="grid gap-1">
                <Label htmlFor="traffic-instance">執行個體</Label>
                <CustomSelect
                  id="traffic-instance"
                  value={instanceId}
                  options={withDuplicateSuffix(
                    instances.map(instance => ({
                      value: instance.id,
                      label: instance.displayName || instance.id,
                    })),
                    option => idTail(option.value),
                  )}
                  onChange={value => {
                    const selected = instances.find(instance => instance.id === value);
                    const targetRegion = selected?.region || "";
                    setInstanceId(value);
                    setInstanceRegion(targetRegion);
                    setTraffic(null);
                    setMonthly(null);
                    void loadVnics(accountId, value, targetRegion);
                  }}
                />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="traffic-vnic">VNIC</Label>
                <CustomSelect
                  id="traffic-vnic"
                  value={vnicId}
                  options={vnics.map(vnic => ({
                    value: vnic.vnicId,
                    label: `${vnic.displayName || vnic.vnicId.slice(-12)}${vnic.publicIp ? ` (${vnic.publicIp})` : ""}`,
                  }))}
                  onChange={value => setVnicId(value)}
                />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="traffic-start">開始</Label>
                <Input id="traffic-start" type="datetime-local" value={trafficStart} onChange={event => setTrafficStart(event.target.value)} />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="traffic-end">結束</Label>
                <Input id="traffic-end" type="datetime-local" value={trafficEnd} onChange={event => setTrafficEnd(event.target.value)} />
              </div>
            </div>
            <div className="flex flex-wrap items-end gap-2">
              <div className="grid w-40 gap-1">
                <Label htmlFor="traffic-interval">間隔</Label>
                <CustomSelect
                  id="traffic-interval"
                  value={trafficInterval}
                  options={[
                    { value: "1m", label: "1 分鐘" },
                    { value: "5m", label: "5 分鐘" },
                    { value: "60m", label: "60 分鐘" },
                  ]}
                  onChange={value => setTrafficInterval(value)}
                />
              </div>
              <Button size="sm" variant="secondary" isDisabled={trafficLoading} onPress={() => void queryTraffic()}>
                {trafficLoading ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                查詢流量
              </Button>
              <div className="grid w-28 gap-1">
                <Label htmlFor="monthly-year">年</Label>
                <Input id="monthly-year" type="number" value={monthlyYear} onChange={event => setMonthlyYear(event.target.value)} />
              </div>
              <div className="grid w-24 gap-1">
                <Label htmlFor="monthly-month">月</Label>
                <Input id="monthly-month" type="number" min={1} max={12} value={monthlyMonth} onChange={event => setMonthlyMonth(event.target.value)} />
              </div>
              <Button size="sm" variant="secondary" isDisabled={monthlyLoading} onPress={() => void queryMonthly()}>
                {monthlyLoading ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                月度合計
              </Button>
            </div>

            {monthly ? (
              <div className="flex flex-wrap gap-3">
                <Chip variant="soft">本月入站：{formatBytes(monthly.inbound)}</Chip>
                <Chip variant="soft">本月出站：{formatBytes(monthly.outbound)}</Chip>
              </div>
            ) : null}

            {traffic && traffic.time.length > 0 ? (
              <div className="grid gap-4">
                <div className="space-y-2">
                  {recentTraffic.map(point => (
                    <div key={point.time} className="grid grid-cols-[150px_1fr_1fr] items-center gap-2 text-xs">
                      <span className="text-muted">{point.time.slice(5, 16).replace("T", " ")}</span>
                      <div className="flex items-center gap-2">
                        <div className="h-2 rounded bg-accent" style={{ width: `${Math.max(1, (point.inbound / maxTraffic) * 100)}%` }} />
                        <span className="shrink-0 text-muted">{formatBytes(point.inbound)}</span>
                      </div>
                      <div className="flex items-center gap-2">
                        <div className="h-2 rounded bg-warning" style={{ width: `${Math.max(1, (point.outbound / maxTraffic) * 100)}%` }} />
                        <span className="shrink-0 text-muted">{formatBytes(point.outbound)}</span>
                      </div>
                    </div>
                  ))}
                  <p className="text-[11px] text-muted">藍：入站　橘：出站（顯示最近 {recentTraffic.length} 個資料點）</p>
                </div>
                <NoSsr>
                  <Table.Root>
                    <Table.Content aria-label="流量時間序列">
                      <Table.Header>
                        <Table.Column isRowHeader>時間</Table.Column>
                        <Table.Column>入站</Table.Column>
                        <Table.Column>出站</Table.Column>
                      </Table.Header>
                      <Table.Body>
                        {traffic.time.map((time, index) => (
                          <Table.Row key={time}>
                            <Table.Cell className="text-xs">{time.replace("T", " ").slice(0, 19)}</Table.Cell>
                            <Table.Cell className="text-xs">{formatBytes(traffic.inbound[index] ?? 0)}</Table.Cell>
                            <Table.Cell className="text-xs">{formatBytes(traffic.outbound[index] ?? 0)}</Table.Cell>
                          </Table.Row>
                        ))}
                      </Table.Body>
                    </Table.Content>
                  </Table.Root>
                </NoSsr>
              </div>
            ) : (
              <p className="py-3 text-center text-xs text-muted">
                {trafficLoading ? "查詢中…" : "查詢後顯示時間序列；請先選擇執行個體與 VNIC"}
              </p>
            )}
          </div>
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>成本分析</Card.Title>
        </Card.Header>
        <Card.Content>
          <div className="grid gap-4">
            <div className="grid gap-3 md:grid-cols-2 lg:grid-cols-4">
              <div className="grid gap-1">
                <Label htmlFor="cost-start">開始日期</Label>
                <Input id="cost-start" type="date" value={costStart} onChange={event => setCostStart(event.target.value)} />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="cost-end">結束日期</Label>
                <Input id="cost-end" type="date" value={costEnd} onChange={event => setCostEnd(event.target.value)} />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="cost-granularity">粒度</Label>
                <CustomSelect
                  id="cost-granularity"
                  value={costGranularity}
                  options={[
                    { value: "DAILY", label: "按天" },
                    { value: "MONTHLY", label: "按月" },
                  ]}
                  onChange={value => setCostGranularity(value)}
                />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="cost-report">報表類型</Label>
                <CustomSelect
                  id="cost-report"
                  value={costReportType}
                  options={REPORT_TYPES}
                  onChange={value => setCostReportType(value)}
                />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Button size="sm" variant="secondary" isDisabled={costLoading} onPress={() => void queryCost()}>
                {costLoading ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                查詢成本
              </Button>
              {cost ? (
                <Chip variant="primary">總計：{formatMoney(cost.totalCost, cost.currency)}（{cost.total} 筆）</Chip>
              ) : null}
            </div>
            {cost && cost.items.length > 0 ? (
              <NoSsr>
                <Table.Root>
                  <Table.Content aria-label="成本明細">
                    <Table.Header>
                      <Table.Column isRowHeader>日期</Table.Column>
                      <Table.Column>服務</Table.Column>
                      <Table.Column>區間</Table.Column>
                      <Table.Column>描述</Table.Column>
                      <Table.Column>用量</Table.Column>
                      <Table.Column>費用</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {cost.items.slice(0, 100).map((item, index) => (
                        <Table.Row key={`${item.date}-${item.service}-${index}`}>
                          <Table.Cell className="text-xs">{item.date || "—"}</Table.Cell>
                          <Table.Cell className="max-w-[180px] text-xs"><span className="block truncate" title={item.service}>{item.service || "—"}</span></Table.Cell>
                          <Table.Cell className="max-w-[140px] text-xs"><span className="block truncate" title={item.compartmentName}>{item.compartmentName || "—"}</span></Table.Cell>
                          <Table.Cell className="max-w-[200px] text-xs"><span className="block truncate" title={item.description}>{item.description || item.skuName || "—"}</span></Table.Cell>
                          <Table.Cell className="text-xs">{item.quantity || 0} {item.unit || ""}</Table.Cell>
                          <Table.Cell className="text-xs">{formatMoney(item.cost, item.currency || cost.currency)}</Table.Cell>
                        </Table.Row>
                      ))}
                    </Table.Body>
                  </Table.Content>
                </Table.Root>
                {cost.items.length > 100 ? (
                  <p className="text-xs text-muted">僅顯示前 100 筆（共 {cost.items.length} 筆）</p>
                ) : null}
              </NoSsr>
            ) : (
              <p className="py-3 text-center text-xs text-muted">
                {costLoading ? "查詢中…" : "查詢後顯示成本明細與總計"}
              </p>
            )}
          </div>
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>配額查詢</Card.Title>
        </Card.Header>
        <Card.Content>
          <div className="grid gap-4">
            <div className="flex flex-wrap items-end gap-2">
              {subscribedRegions.length > 1 ? (
                <div className="grid w-48 gap-1">
                  <Label htmlFor="limits-region">區域</Label>
                  <CustomSelect
                    id="limits-region"
                    value={limitsRegion}
                    placeholder="請選擇區域"
                    options={subscribedRegions.map(item => ({
                      value: item.region,
                      label: ociRegionLabel(item.region),
                    }))}
                    onChange={value => {
                      setLimitsRegion(value);
                      setLimits(null);
                    }}
                  />
                </div>
              ) : null}
              <div className="grid w-56 gap-1">
                <Label htmlFor="limits-service">服務</Label>
                <CustomSelect
                  id="limits-service"
                  value={limitService}
                  options={(limitServices.length > 0 ? limitServices : ["compute"]).map(name => ({
                    value: name,
                    label: name,
                  }))}
                  onChange={value => {
                    setLimitService(value);
                    void queryLimits(value);
                  }}
                />
              </div>
              <Button size="sm" variant="secondary" isDisabled={limitsLoading} onPress={() => void queryLimits()}>
                {limitsLoading ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                查詢配額
              </Button>
              <div className="grid w-56 gap-1">
                <Label htmlFor="limits-filter">過濾（名稱／描述）</Label>
                <Input id="limits-filter" value={limitsFilter} onChange={event => setLimitsFilter(event.target.value)} />
              </div>
              {limits ? <Chip variant="soft">{filteredLimits.length} 條</Chip> : null}
            </div>
            {limits && filteredLimits.length > 0 ? (
              <NoSsr>
                <Table.Root>
                  <Table.Content aria-label="配額清單">
                    <Table.Header>
                      <Table.Column isRowHeader>服務</Table.Column>
                      <Table.Column>名稱</Table.Column>
                      <Table.Column>描述</Table.Column>
                      <Table.Column>範圍</Table.Column>
                      <Table.Column>可用域</Table.Column>
                      <Table.Column>上限</Table.Column>
                      <Table.Column>已用</Table.Column>
                      <Table.Column>剩餘</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {filteredLimits.map((row, index) => (
                        <Table.Row key={`${row.name}-${row.availabilityDomain}-${index}`}>
                          <Table.Cell className="text-xs">{row.serviceName}</Table.Cell>
                          <Table.Cell className="max-w-[180px] text-xs"><span className="block truncate" title={row.name}>{row.name}</span></Table.Cell>
                          <Table.Cell className="max-w-[200px] text-xs"><span className="block truncate" title={row.description}>{row.description || "—"}</span></Table.Cell>
                          <Table.Cell className="text-xs">{row.scopeType || "—"}</Table.Cell>
                          <Table.Cell className="max-w-[100px] text-xs"><span className="block truncate" title={row.availabilityDomain}>{row.availabilityDomain || "全域"}</span></Table.Cell>
                          <Table.Cell className="text-xs">{row.value}</Table.Cell>
                          <Table.Cell className="text-xs">{row.used === null ? "—" : row.used}</Table.Cell>
                          <Table.Cell className="text-xs">{row.available === null ? "—" : row.available}</Table.Cell>
                        </Table.Row>
                      ))}
                    </Table.Body>
                  </Table.Content>
                </Table.Root>
              </NoSsr>
            ) : (
              <p className="py-3 text-center text-xs text-muted">
                {limitsLoading ? "查詢中…" : "查詢後顯示配額上限與使用量"}
              </p>
            )}
          </div>
        </Card.Content>
      </Card>
    </div>
  );
}
