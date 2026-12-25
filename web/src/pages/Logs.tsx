'use client'

// 操作日誌：檢視 AWS／OCI／阿里雲的電源操作、守護開關機、Wavelength 初始化與部署，
// 支援平台／帳號／操作／結果／筆數篩選，可下載 JSON。
import { useEffect, useState } from "react";
import { Download, Loader2, RefreshCw } from "lucide-react";
import { Chip } from "@/components/chip";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Table } from "@/components/table-lazy";
import { NoSsr } from "@/components/no-ssr";
import { apiFetch, readJson, toastDanger } from "@/lib/api-client";
import { CustomSelect } from "@/components/ui/select";
import { regionLabel } from "@/lib/regions";
import { ociRegionLabel } from "@/lib/oci-regions";
import { aliyunRegionLabel } from "@/lib/aliyun-regions";

type Platform = "aws" | "oci" | "aliyun"

interface OperationLog {
  id: number
  createdAt: string
  action: string
  region: string | null
  instanceId: string | null
  status: "success" | "failure"
  detail: string | null
  awsAccountId: number | null
  ociAccountId: number | null
  aliyunAccountId: number | null
  displayName: string | null
}

interface AccountOption {
  id: number
  name: string
  platform: Platform
}

const PLATFORM_LABELS: Record<Platform, string> = {
  aws: "AWS",
  oci: "Oracle Cloud",
  aliyun: "阿里雲",
}

const ACTION_LABELS: Record<string, string> = {
  start: "啟動執行個體",
  stop: "停止執行個體",
  reboot: "重啟執行個體",
  terminate: "終止執行個體",
  schedule_start: "排程開機",
  schedule_stop: "排程關機",
  "reboot-ip": "更換公網 IP",
  "open-firewall": "開防火牆",
  "update-firewall": "更新防火牆規則",
  "enable-ipv6": "開通 IPv6",
  machine_remove: "自清單移除機器",
  init_zone: "初始化 WL Zone",
  deploy_wavelength: "部署 Wavelength EC2",
  deploy_regional: "部署一般 EC2",
  deploy_forwarder: "部署 SSH forwarder",
  deploy_lightsail: "部署 Lightsail 執行個體",
  share_link_create: "建立分享連結",
  share_link_delete: "刪除分享連結",
  share_setting_update: "更新分享設定",
  "share-reboot-ip": "訪客更換公網 IP",
  enable_region: "開通 Region",
};


// D1 datetime('now') 為 UTC 且無時區標記，補成 ISO 格式再轉本地時間；
// 直接 new Date() 會把「YYYY-MM-DD HH:MM:SS」當本地時間（UTC+8 少 8 小時），
// Safari 更會解析失敗顯示 Invalid Date。
function formatCreatedAt(value: string) {
  if (!value) return "—";
  const date = new Date(`${value.replace(" ", "T")}Z`);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString("zh-TW");
}

// detail 多為 JSON 字串，能解析就美化顯示
function displayDetail(detail: string | null) {
  if (!detail) return "—";
  try {
    return JSON.stringify(JSON.parse(detail), null, 2);
  } catch {
    return detail;
  }
}

// 依日誌上的帳號欄位判斷平台；三者互斥。
function logAccountRef(entry: OperationLog): { platform: Platform; id: number } | null {
  if (entry.awsAccountId) return { platform: "aws", id: entry.awsAccountId };
  if (entry.ociAccountId) return { platform: "oci", id: entry.ociAccountId };
  if (entry.aliyunAccountId) return { platform: "aliyun", id: entry.aliyunAccountId };
  return null;
}

function logRegionLabel(entry: OperationLog, region: string) {
  if (entry.aliyunAccountId) return aliyunRegionLabel(region);
  if (entry.ociAccountId) return ociRegionLabel(region);
  return regionLabel(region);
}

export default function LogsPage() {
  const [logs, setLogs] = useState<OperationLog[]>([]);
  const [accounts, setAccounts] = useState<AccountOption[]>([]);
  const [loading, setLoading] = useState(true);
  const [filters, setFilters] = useState({ platform: "" as Platform | "", accountId: "", action: "", status: "", limit: 200 });

  async function loadLogs() {
    setLoading(true);
    try {
      const query = new URLSearchParams({ limit: String(filters.limit) });
      // 帳號選項以 platform:id 編碼，避免不同雲端的同名數字 ID 混在一起。
      const [accountPlatform, accountID] = filters.accountId.split(":");
      if (accountPlatform && accountID) {
        query.set("platform", accountPlatform);
        query.set("account_id", accountID);
      } else if (filters.platform) {
        query.set("platform", filters.platform);
      }
      if (filters.action) query.set("action", filters.action);
      if (filters.status) query.set("status", filters.status);
      const response = await apiFetch(`/api/logs?${query.toString()}`);
      if (!response.ok) throw new Error("載入操作日誌失敗");
      const payload = await readJson<{ logs?: OperationLog[] }>(response);
      setLogs(payload.logs || []);
    } catch {
      toastDanger("載入操作日誌失敗");
    } finally {
      setLoading(false);
    }
  }

  function downloadLogs() {
    const blob = new Blob([JSON.stringify(logs, null, 2)], { type: "application/json;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `cloud-console-operation-logs-${new Date().toISOString().replaceAll(":", "-")}.json`;
    link.click();
    URL.revokeObjectURL(url);
  }

  async function loadAccounts() {
    const endpoints: Array<{ url: string; platform: Platform }> = [
      { url: "/api/accounts", platform: "aws" },
      { url: "/api/oci-accounts", platform: "oci" },
      { url: "/api/aliyun-accounts", platform: "aliyun" },
    ];
    const results = await Promise.allSettled(endpoints.map(async endpoint => {
      const response = await apiFetch(endpoint.url);
      if (!response.ok) throw new Error(endpoint.url);
      const payload = await readJson<{ accounts?: Array<{ id: number; name: string }> }>(response);
      return (payload.accounts || []).map(account => ({ ...account, platform: endpoint.platform }));
    }));
    const merged = results.flatMap(result => result.status === "fulfilled" ? result.value : []);
    setAccounts(merged);
    if (results.some(result => result.status === "rejected")) {
      toastDanger("部分雲端帳號載入失敗，帳號欄可能只顯示編號");
    }
  }

  useEffect(() => {
    let cancelled = false;
    async function init() {
      await Promise.all([loadAccounts(), loadLogs()]);
      if (cancelled) return;
    }
    void init();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const accountOptions = accounts.filter(account => !filters.platform || account.platform === filters.platform);

  return (
    <div className="flex w-full flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">操作日誌</h2>
          <p className="text-sm text-muted">查看 AWS、Oracle Cloud 與阿里雲的電源操作、守護開關機與部署稽核記錄</p>
        </div>
        <div className="flex gap-2">
          <Button variant="secondary" size="sm" isDisabled={loading || logs.length === 0} onPress={downloadLogs}>
            <Download aria-hidden size={16} />
            下載 JSON
          </Button>
          <Button size="sm" isDisabled={loading} onPress={loadLogs}>
            {loading ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
            重新整理
          </Button>
        </div>
      </div>

      <Card>
        <Card.Content className="grid gap-3 p-6 sm:grid-cols-2 lg:grid-cols-[1fr_1fr_1fr_1fr_140px_auto] lg:items-end">
          <div className="grid gap-2">
            <label htmlFor="log-platform" className="text-sm font-medium">平台</label>
            <CustomSelect
              id="log-platform"
              value={filters.platform}
              options={[
                { value: "", label: "全部平台" },
                { value: "aws", label: "AWS" },
                { value: "oci", label: "Oracle Cloud" },
                { value: "aliyun", label: "阿里雲" },
              ]}
              onChange={val => setFilters(previous => ({ ...previous, platform: val as Platform | "", accountId: "" }))}
            />
          </div>
          <div className="grid gap-2">
            <label htmlFor="log-account" className="text-sm font-medium">帳號</label>
            <CustomSelect
              id="log-account"
              value={filters.accountId}
              options={[
                { value: "", label: "全部帳號" },
                ...accountOptions.map(account => ({
                  value: `${account.platform}:${account.id}`,
                  label: `${PLATFORM_LABELS[account.platform]} · ${account.name}`,
                })),
              ]}
              onChange={val => setFilters(previous => ({ ...previous, accountId: val }))}
            />
          </div>
          <div className="grid gap-2">
            <label htmlFor="log-action" className="text-sm font-medium">操作</label>
            <CustomSelect
              id="log-action"
              value={filters.action}
              options={[
                { value: "", label: "全部操作" },
                ...Object.entries(ACTION_LABELS).map(([action, label]) => ({ value: action, label })),
              ]}
              onChange={val => setFilters(previous => ({ ...previous, action: val }))}
            />
          </div>
          <div className="grid gap-2">
            <label htmlFor="log-status" className="text-sm font-medium">結果</label>
            <CustomSelect
              id="log-status"
              value={filters.status}
              options={[
                { value: "", label: "全部結果" },
                { value: "success", label: "成功" },
                { value: "failure", label: "失敗" },
              ]}
              onChange={val => setFilters(previous => ({ ...previous, status: val }))}
            />
          </div>
          <div className="grid gap-2">
            <label htmlFor="log-limit" className="text-sm font-medium">筆數</label>
            <CustomSelect
              id="log-limit"
              value={String(filters.limit)}
              options={[50, 200, 500, 1000].map(limit => ({ value: String(limit), label: `${limit} 筆` }))}
              onChange={val => setFilters(previous => ({ ...previous, limit: Number(val) }))}
            />
          </div>
          <Button variant="secondary" isDisabled={loading} onPress={loadLogs}>
            套用篩選
          </Button>
        </Card.Content>
      </Card>

      <Card>
        <Card.Content className="p-6">
          {loading ? (
            <div className="flex items-center justify-center py-12 text-muted">
              <Loader2 aria-hidden size={20} className="mr-2 animate-spin" />
              載入中...
            </div>
          ) : logs.length === 0 ? (
            <div className="py-12 text-center text-sm text-muted">沒有符合條件的操作日誌</div>
          ) : (
            <div className="overflow-x-auto">
              <NoSsr>
              <Table.Root>
                <Table.ScrollContainer>
                  <Table.Content aria-label="操作日誌">
                    <Table.Header>
                      <Table.Column isRowHeader>時間</Table.Column>
                      <Table.Column>操作</Table.Column>
                      <Table.Column>雲端帳號</Table.Column>
                      <Table.Column>地區／執行個體</Table.Column>
                      <Table.Column>結果</Table.Column>
                      <Table.Column>詳細資料</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {logs.map(entry => {
                        const accountRef = logAccountRef(entry);
                        const account = accountRef
                          ? accounts.find(item => item.platform === accountRef.platform && item.id === accountRef.id)
                          : undefined;
                        return (
                          <Table.Row id={String(entry.id)} key={entry.id}>
                            <Table.Cell>
                              <span className="whitespace-nowrap text-xs">
                                {formatCreatedAt(entry.createdAt)}
                              </span>
                            </Table.Cell>
                            <Table.Cell>
                              <div className="font-medium">{ACTION_LABELS[entry.action] || entry.action}</div>
                              <div className="font-mono text-xs text-muted">{entry.action}</div>
                            </Table.Cell>
                            <Table.Cell>
                              {accountRef ? (
                                <div className="text-xs">
                                  <div className="font-medium">{account?.name || `#${accountRef.id}`}</div>
                                  <div className="text-muted">{PLATFORM_LABELS[accountRef.platform]}</div>
                                </div>
                              ) : (
                                <div className="text-xs text-muted">—</div>
                              )}
                            </Table.Cell>
                            <Table.Cell>
                              <div className="font-mono text-xs">{entry.region ? logRegionLabel(entry, entry.region) : "—"}</div>
                              <div className="font-mono text-xs text-muted">{entry.instanceId || "—"}</div>
                              {entry.displayName ? <div className="text-xs text-muted">{entry.displayName}</div> : null}
                            </Table.Cell>
                            <Table.Cell>
                              <div className="whitespace-nowrap">
                                <Chip variant={entry.status === "success" ? "primary" : "soft"} size="sm">
                                  {entry.status === "success" ? "成功" : "失敗"}
                                </Chip>
                              </div>
                            </Table.Cell>
                            <Table.Cell>
                              <pre className="max-h-48 max-w-2xl overflow-auto whitespace-pre-wrap break-all text-xs">
                                {displayDetail(entry.detail)}
                              </pre>
                            </Table.Cell>
                          </Table.Row>
                        );
                      })}
                    </Table.Body>
                  </Table.Content>
                </Table.ScrollContainer>
              </Table.Root>
              </NoSsr>
            </div>
          )}
        </Card.Content>
      </Card>
    </div>
  );
}
