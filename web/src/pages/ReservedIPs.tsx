'use client'

// 保留公網 IP 管理（Phase 2）：清單、申請、綁定、解綁與釋放（支援單帳號多區域）。
import { useCallback, useEffect, useRef, useState } from "react";
import {
  Copy,
  Globe,
  Loader2,
  Plus,
  RefreshCw,
} from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { useConfirm } from "@/components/confirm-provider";
import { NoSsr } from "@/components/no-ssr";
import { Table } from "@/components/table-lazy";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { idTail, withDuplicateSuffix } from "@/lib/label-dedupe";
import { truncateOcid } from "@/lib/ocid";
import { ociRegionLabel } from "@/lib/oci-regions";
import { CustomSelect } from "@/components/ui/select";

interface OciAccountOption {
  id: number
  name: string
  region: string
}

interface SubscribedRegionOption {
  region: string
  isHomeRegion: boolean
  status: string
}

interface OciInstanceOption {
  id: string
  displayName: string
  region?: string
}

interface VnicOption {
  vnicId: string
  displayName: string
  publicIp: string
  privateIpId: string | null
}

interface ReservedIpRow {
  id: string
  ipAddress: string
  displayName: string
  lifecycleState: string
  assignedEntityId: string | null
  assignedEntityType: string | null
  privateIpId: string | null
  timeCreated: string | null
  region?: string
}

export default function ReservedIpsPage() {
  const confirm = useConfirm();
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState<string>("");
  const [subscribedRegions, setSubscribedRegions] = useState<SubscribedRegionOption[]>([]);
  const [regionFilter, setRegionFilter] = useState<string>("");
  const regionFilterRef = useRef<string>("");
  const [ips, setIps] = useState<ReservedIpRow[]>([]);
  const [region, setRegion] = useState<string>("");
  const [loading, setLoading] = useState(true);

  // 申請對話框狀態
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState("");
  const [createRegion, setCreateRegion] = useState("");
  const [creating, setCreating] = useState(false);
  // 執行個體選擇（申請／綁定時自動解析主要 private IP）
  const [instances, setInstances] = useState<OciInstanceOption[]>([]);
  const [createInstanceId, setCreateInstanceId] = useState("");
  const [createPrivateIpId, setCreatePrivateIpId] = useState("");
  const [attachInstanceId, setAttachInstanceId] = useState("");
  const [resolvingPrivateIp, setResolvingPrivateIp] = useState(false);

  // 綁定對話框狀態
  const [attachTarget, setAttachTarget] = useState<ReservedIpRow | null>(null);
  const [targetPrivateIpId, setTargetPrivateIpId] = useState("");
  const [attaching, setAttaching] = useState(false);

  // 釋放對話框狀態
  const [deleteTarget, setDeleteTarget] = useState<ReservedIpRow | null>(null);
  const [deleting, setDeleting] = useState(false);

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

  const loadSubscribedRegions = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) {
      setSubscribedRegions([]);
      return [];
    }
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/regions`);
      if (!response.ok) {
        setSubscribedRegions([]);
        return [];
      }
      const payload = await readJson<{ regions?: SubscribedRegionOption[] }>(response);
      const raw = payload.regions || [];
      const ready = raw.filter(item => item.status === "READY");
      const list = ready.length > 0 ? ready : raw;
      setSubscribedRegions(list);
      return list;
    } catch {
      setSubscribedRegions([]);
      return [];
    }
  }, []);

  const loadInstances = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) {
      setInstances([]);
      return [];
    }
    try {
      const response = await apiFetch(`/api/instances?account_id=${encodeURIComponent(targetAccountId)}`);
      if (!response.ok) {
        setInstances([]);
        return [];
      }
      const payload = await readJson<{ instances: OciInstanceOption[] }>(response);
      setInstances(payload.instances);
      return payload.instances;
    } catch {
      setInstances([]);
      return [];
    }
  }, []);

  /** 選定執行個體後取得其主要 private IP OCID（保留 IP 綁定必要欄位）。 */
  async function resolvePrivateIpId(instanceIdValue: string, targetRegion: string): Promise<string> {
    if (!instanceIdValue) return "";
    setResolvingPrivateIp(true);
    try {
      const query = new URLSearchParams({ instance_id: instanceIdValue });
      if (targetRegion) query.set("region", targetRegion);
      const response = await apiFetch(`/api/oci-accounts/${accountId}/vnics?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ items: VnicOption[] }>(response);
      const privateIpId = payload.items[0]?.privateIpId || "";
      if (!privateIpId) {
        toastDanger("此執行個體沒有可用的主要 private IP");
      }
      return privateIpId;
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "取得 private IP 失敗");
      return "";
    } finally {
      setResolvingPrivateIp(false);
    }
  }

  const loadReservedIps = useCallback(async (targetAccountId: string, filterRegion: string | null = null) => {
    setLoading(true);
    try {
      const query = new URLSearchParams();
      if (targetAccountId) query.set("account_id", targetAccountId);
      const activeFilter = filterRegion ?? regionFilterRef.current;
      if (activeFilter) query.set("region", activeFilter);
      const qs = query.toString();
      const response = await apiFetch(`/api/reserved-ips${qs ? `?${qs}` : ""}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ reservedIps: ReservedIpRow[], region: string, warnings?: string[] }>(response);
      setIps(payload.reservedIps);
      setRegion(payload.region || "");
      for (const warning of payload.warnings || []) {
        toastDanger(warning);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入保留 IP 失敗");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    let cancelled = false;
    async function init() {
      const loaded = await loadAccounts();
      if (cancelled) return;
      const defaultId = loaded.find(account => account.id)?.id;
      if (typeof defaultId === "number") {
        const idStr = String(defaultId);
        setAccountId(idStr);
        setRegionFilter("");
        regionFilterRef.current = "";
        await loadSubscribedRegions(idStr);
        if (cancelled) return;
        await Promise.all([loadInstances(idStr), loadReservedIps(idStr, "")]);
      } else {
        setLoading(false);
      }
    }
    void init();
    return () => {
      cancelled = true;
    };
  }, [loadAccounts, loadSubscribedRegions, loadInstances, loadReservedIps]);

  async function handleAccountChange(newId: string) {
    setAccountId(newId);
    setRegionFilter("");
    regionFilterRef.current = "";
    await loadSubscribedRegions(newId);
    await Promise.all([loadInstances(newId), loadReservedIps(newId, "")]);
  }

  function openCreateDialog() {
    const selected = accounts.find(account => String(account.id) === accountId);
    const homeRegion = subscribedRegions.find(item => item.isHomeRegion)?.region || subscribedRegions[0]?.region;
    setCreateName("");
    setCreateRegion(regionFilter || homeRegion || selected?.region || "");
    setCreateInstanceId("");
    setCreatePrivateIpId("");
    void loadInstances(accountId);
    setCreateOpen(true);
  }

  // 申請對話框：選執行個體後自動解析 private IP
  async function handleCreateInstanceChange(value: string) {
    setCreateInstanceId(value);
    if (!value) {
      setCreatePrivateIpId("");
      return;
    }
    const instance = instances.find(item => item.id === value);
    setCreatePrivateIpId(await resolvePrivateIpId(value, instance?.region || createRegion));
  }

  // 綁定對話框：選執行個體後自動填入 private IP
  async function handleAttachInstanceChange(value: string) {
    setAttachInstanceId(value);
    if (!value) return;
    const instance = instances.find(item => item.id === value);
    setTargetPrivateIpId(await resolvePrivateIpId(value, attachTarget?.region || instance?.region || ""));
  }

  // 建立保留 IP
  async function handleCreate() {
    setCreating(true);
    try {
      const response = await apiFetch("/api/reserved-ips", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: createRegion || undefined,
          displayName: createName.trim() || undefined,
          ...(createPrivateIpId ? { privateIpId: createPrivateIpId } : {}),
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("保留公網 IP 申請成功");
      setCreateOpen(false);
      setCreateName("");
      await loadReservedIps(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "申請保留 IP 失敗");
    } finally {
      setCreating(false);
    }
  }

  // 綁定保留 IP
  async function handleAttach() {
    if (!attachTarget) return;
    if (!targetPrivateIpId.trim()) {
      toastDanger("請輸入目標 Private IP OCID");
      return;
    }
    setAttaching(true);
    try {
      const response = await apiFetch(`/api/reserved-ips/${encodeURIComponent(attachTarget.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: attachTarget.region || undefined,
          privateIpId: targetPrivateIpId.trim(),
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("保留 IP 綁定成功");
      setAttachTarget(null);
      setTargetPrivateIpId("");
      await loadReservedIps(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "綁定失敗");
    } finally {
      setAttaching(false);
    }
  }

  // 解綁保留 IP
  async function handleDetach(row: ReservedIpRow) {
    if (!(await confirm({
      title: "解綁保留 IP",
      message: `確定解綁保留 IP ${row.ipAddress || row.id}？執行個體會改回臨時公網 IP。`,
      confirmLabel: "解綁",
      danger: true,
    }))) return;
    try {
      const response = await apiFetch(`/api/reserved-ips/${encodeURIComponent(row.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: row.region || undefined,
          privateIpId: "",
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("已成功解綁保留 IP");
      await loadReservedIps(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "解綁失敗");
    }
  }

  // 釋放保留 IP
  async function handleDelete() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      const query = new URLSearchParams({ account_id: accountId });
      if (deleteTarget.region) query.set("region", deleteTarget.region);
      const response = await apiFetch(`/api/reserved-ips/${encodeURIComponent(deleteTarget.id)}?${query.toString()}`, {
        method: "DELETE",
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("保留公網 IP 已成功釋放");
      setDeleteTarget(null);
      await loadReservedIps(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "釋放失敗");
    } finally {
      setDeleting(false);
    }
  }

  function copyText(value: string) {
    void navigator.clipboard.writeText(value).then(
      () => toast.success("已複製"),
      () => toastDanger("複製失敗"),
    );
  }

  const selectedAccount = accounts.find(account => String(account.id) === accountId);
  const assignedCount = ips.filter(ip => Boolean(ip.assignedEntityId || ip.privateIpId)).length;
  const unassignedCount = ips.length - assignedCount;

  return (
    <div className="flex w-full flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">保留公網 IP</h2>
          <p className="text-sm text-muted">
            {selectedAccount
              ? (!regionFilter && subscribedRegions.length > 1
                  ? `獨立於執行個體的靜態 IP 池 · 全部已訂閱區域（共 ${subscribedRegions.length} 區）`
                  : `獨立於執行個體的靜態 IP 池 · ${ociRegionLabel(regionFilter || region || selectedAccount.region)}`)
              : "管理 OCI 帳號的 Reserved Public IPs"}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="secondary" isDisabled={!accountId} onPress={openCreateDialog}>
            <Plus aria-hidden size={16} />
            申請保留 IP
          </Button>
          <Button
            size="sm"
            variant="ghost"
            isIconOnly
            aria-label="重新整理"
            isDisabled={loading}
            onPress={() => loadReservedIps(accountId, regionFilter)}
          >
            <RefreshCw aria-hidden size={16} className={loading ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>

      {accounts.length > 0 ? (
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex items-center gap-2">
            <label htmlFor="reserved-ip-account-select" className="text-xs font-medium text-muted shrink-0">OCI 帳號：</label>
            <div className="w-56">
              <CustomSelect
                id="reserved-ip-account-select"
                value={accountId}
                options={accounts.map(account => ({
                  value: String(account.id),
                  label: `${account.name} (${ociRegionLabel(account.region)})`,
                }))}
                onChange={val => void handleAccountChange(val)}
              />
            </div>
          </div>
          {subscribedRegions.length > 1 ? (
            <div className="flex items-center gap-2">
              <label htmlFor="reserved-ip-region-select" className="text-xs font-medium text-muted shrink-0">區域篩選：</label>
              <div className="w-52">
                <CustomSelect
                  id="reserved-ip-region-select"
                  value={regionFilter}
                  placeholder="全部區域"
                  options={[
                    { value: "", label: "全部區域" },
                    ...subscribedRegions.map(item => ({
                      value: item.region,
                      label: ociRegionLabel(item.region),
                    })),
                  ]}
                  onChange={val => {
                    setRegionFilter(val);
                    regionFilterRef.current = val;
                    void loadReservedIps(accountId, val);
                  }}
                />
              </div>
            </div>
          ) : null}
        </div>
      ) : null}

      <div className="grid grid-cols-2 gap-4 sm:grid-cols-3">
        <StatCard label="保留 IP 總數" value={ips.length} />
        <StatCard label="已指派" value={assignedCount} tone="primary" />
        <StatCard label="閒置未指派" value={unassignedCount} />
      </div>

      <Card>
        <Card.Content className="p-0">
          {loading ? (
            <div className="py-12 text-center text-sm text-muted">
              <Loader2 aria-hidden size={20} className="mx-auto animate-spin" />
              <p className="mt-2">正在載入保留 IP 清單…</p>
            </div>
          ) : ips.length === 0 ? (
            <div className="py-12 text-center text-sm text-muted">
              此 Compartment 內尚未配置保留公網 IP。
            </div>
          ) : (
            <NoSsr fallback={<div className="p-8 text-center text-sm text-muted">載入中…</div>}>
              <Table.Root>
                <Table.ScrollContainer>
                  <Table.Content aria-label="保留 IP 清單表格">
                    <Table.Header>
                      <Table.Column isRowHeader>IP 位址</Table.Column>
                      <Table.Column>名稱</Table.Column>
                      <Table.Column>區域</Table.Column>
                      <Table.Column>狀態</Table.Column>
                      <Table.Column>指派目標 (Private IP)</Table.Column>
                      <Table.Column>建立時間</Table.Column>
                      <Table.Column className="text-right">操作</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {ips.map(row => {
                        const isAssigned = Boolean(row.assignedEntityId || row.privateIpId);
                        return (
                          <Table.Row id={row.id} key={row.id}>
                            <Table.Cell className="font-mono text-xs font-semibold">
                              <div className="flex items-center gap-1.5">
                                <Globe size={13} className="text-muted" />
                                <span>{row.ipAddress}</span>
                                <button
                                  type="button"
                                  onClick={() => copyText(row.ipAddress)}
                                  className="text-muted hover:text-foreground"
                                  title="複製 IP"
                                >
                                  <Copy size={11} />
                                </button>
                              </div>
                            </Table.Cell>
                            <Table.Cell className="text-xs">
                              {row.displayName || <span className="text-muted">（未命名）</span>}
                            </Table.Cell>
                            <Table.Cell className="text-xs text-muted">
                              {row.region ? ociRegionLabel(row.region) : "—"}
                            </Table.Cell>
                            <Table.Cell>
                              <Chip size="sm" variant={isAssigned ? "primary" : "secondary"}>
                                {row.lifecycleState}
                              </Chip>
                            </Table.Cell>
                            <Table.Cell className="font-mono text-xs text-muted">
                              {row.privateIpId ? (
                                <span title={row.privateIpId}>{truncateOcid(row.privateIpId, 16)}</span>
                              ) : (
                                <span>未指派</span>
                              )}
                            </Table.Cell>
                            <Table.Cell className="text-xs text-muted">
                              {row.timeCreated ? new Date(row.timeCreated).toLocaleString("zh-TW", { hour12: false }) : "—"}
                            </Table.Cell>
                            <Table.Cell className="text-right">
                              <div className="flex items-center justify-end gap-1">
                                {isAssigned ? (
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    onPress={() => handleDetach(row)}
                                  >
                                    解綁
                                  </Button>
                                ) : (
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    onPress={() => {
                                      setAttachTarget(row);
                                      setAttachInstanceId("");
                                      setTargetPrivateIpId("");
                                      void loadInstances(accountId);
                                    }}
                                  >
                                    綁定
                                  </Button>
                                )}
                                <Button
                                  size="sm"
                                  variant="danger"
                                  onPress={() => setDeleteTarget(row)}
                                >
                                  釋放
                                </Button>
                              </div>
                            </Table.Cell>
                          </Table.Row>
                        );
                      })}
                    </Table.Body>
                  </Table.Content>
                </Table.ScrollContainer>
              </Table.Root>
            </NoSsr>
          )}
        </Card.Content>
      </Card>

      {/* 申請對話框 */}
      <ConfirmDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        title="申請新的保留公網 IP"
        confirmLabel="立即申請"
        pending={creating}
        onConfirm={handleCreate}
      >
        <div className="grid gap-3 text-sm">
          <p className="text-muted text-xs">
            將在當前 Compartment 內分配一個獨立於任何執行個體的靜態 Public IP，可長期保留並隨時綁定至主機。
          </p>
          {subscribedRegions.length > 1 ? (
            <div>
              <label htmlFor="create-reserved-ip-region" className="text-xs font-medium">目標區域</label>
              <div className="mt-1">
                <CustomSelect
                  id="create-reserved-ip-region"
                  value={createRegion}
                  placeholder="請選擇區域"
                  options={subscribedRegions.map(item => ({
                    value: item.region,
                    label: ociRegionLabel(item.region),
                  }))}
                  onChange={value => {
                    setCreateRegion(value);
                    setCreateInstanceId("");
                    setCreatePrivateIpId("");
                  }}
                />
              </div>
            </div>
          ) : null}
          <div>
            <label htmlFor="create-reserved-ip-name" className="text-xs font-medium">顯示名稱（選填）</label>
            <Input
              id="create-reserved-ip-name"
              placeholder="例：prod-web-ip"
              value={createName}
              onChange={event => setCreateName(event.target.value)}
              className="mt-1"
            />
          </div>
          <div>
            <label htmlFor="create-reserved-ip-instance" className="text-xs font-medium">綁定到執行個體（選填）</label>
            <div className="mt-1">
              <CustomSelect
                id="create-reserved-ip-instance"
                value={createInstanceId}
                placeholder="先不綁定，稍後再指派"
                options={[
                  { value: "", label: "先不綁定" },
                  ...withDuplicateSuffix(
                    instances
                      .filter(instance => !createRegion || instance.region === createRegion)
                      .map(instance => ({
                        value: instance.id,
                        label: instance.displayName || instance.id,
                      })),
                    option => idTail(option.value),
                  ),
                ]}
                onChange={value => void handleCreateInstanceChange(value)}
              />
            </div>
            {resolvingPrivateIp ? (
              <p className="mt-1 text-[11px] text-muted">解析主要 private IP…</p>
            ) : createPrivateIpId ? (
              <p className="mt-1 break-all font-mono text-[11px] text-muted">Private IP：{createPrivateIpId}</p>
            ) : null}
            <p className="mt-1 text-[11px] text-muted">
              選擇後會把該主機目前的臨時公網 IP 換成這顆保留 IP（同一位址入口不中斷太久）。
            </p>
            {createRegion && !instances.some(instance => instance.region === createRegion) ? (
              <p className="mt-1 text-[11px] text-muted">此區域目前沒有執行個體可綁定。</p>
            ) : null}
          </div>
        </div>
      </ConfirmDialog>

      {/* 綁定對話框 */}
      <ConfirmDialog
        open={attachTarget !== null}
        onOpenChange={open => { if (!open) setAttachTarget(null); }}
        title={`綁定保留 IP (${attachTarget?.ipAddress || ""})`}
        confirmLabel="確認綁定"
        pending={attaching}
        onConfirm={handleAttach}
      >
        <div className="grid gap-3 text-sm">
          <div>
            <label htmlFor="attach-target-instance" className="text-xs font-medium">目標執行個體（建議）</label>
            <div className="mt-1">
              <CustomSelect
                id="attach-target-instance"
                value={attachInstanceId}
                placeholder="選擇執行個體自動填入"
                options={[
                  { value: "", label: "手動輸入 Private IP" },
                  ...withDuplicateSuffix(
                    instances
                      .filter(instance => !attachTarget?.region || instance.region === attachTarget.region)
                      .map(instance => ({
                        value: instance.id,
                        label: instance.displayName || instance.id,
                      })),
                    option => idTail(option.value),
                  ),
                ]}
                onChange={value => void handleAttachInstanceChange(value)}
              />
            </div>
          </div>
          <div>
            <label htmlFor="attach-target-private-ip" className="text-xs font-medium">Private IP OCID</label>
            <Input
              id="attach-target-private-ip"
              placeholder="ocid1.privateip.oc1..."
              value={targetPrivateIpId}
              onChange={event => setTargetPrivateIpId(event.target.value)}
              className="mt-1"
            />
            {resolvingPrivateIp ? (
              <p className="mt-1 text-[11px] text-muted">解析主要 private IP…</p>
            ) : null}
          </div>
          <p className="text-[11px] text-muted">
            若該主機目前使用臨時公網 IP，會先自動釋放再由保留 IP 接手；已綁其他保留 IP 時會要求先解綁。
          </p>
        </div>
      </ConfirmDialog>

      {/* 釋放對話框 */}
      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={open => { if (!open) setDeleteTarget(null); }}
        title={`確認釋放保留 IP (${deleteTarget?.ipAddress || ""})`}
        confirmLabel="確認釋放"
        pending={deleting}
        onConfirm={handleDelete}
      >
        <div className="grid gap-2 text-sm">
          <p>確定要釋放此保留公網 IP 嗎？</p>
          <p className="text-xs text-danger">
            此操作不可逆。該 IP 將歸還至 Oracle 資源池，之後將無法重新取回相同的 IP 位址。
          </p>
        </div>
      </ConfirmDialog>
    </div>
  );
}

function StatCard({ label, value, tone }: { label: string, value: number, tone?: "primary" }) {
  return (
    <Card>
      <Card.Content className="p-4">
        <p className="text-xs text-muted">{label}</p>
        <p className={`text-2xl font-bold ${tone === "primary" ? "text-[var(--accent)]" : ""}`}>{value}</p>
      </Card.Content>
    </Card>
  );
}
