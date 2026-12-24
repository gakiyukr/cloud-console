'use client'

// Lightsail 機器總覽：D1 清單 × GetInstances 即時狀態。
// 換 IP 由後端 rotateLightsailPublicIp 處理：動態 IP 走 stop→start，Static IP
// 走 Detach→Release→Allocate→Attach；兩種都會短暫中斷服務。
// 新增機器可從既有執行個體挑選，或前往「新增 Lightsail」部署一台新機。
import Link from "next/link";
import { useState } from "react";
import { Loader2, Plus, RefreshCw, Trash2, Zap } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Modal } from "@heroui/react/modal";
import { ConfirmDialog, MachineName } from "@/components/confirm-dialog";
import { MachineTable, type MachineRow } from "@/components/machine-table";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { useMachines } from "@/lib/use-machines";
import { CustomSelect } from "@/components/ui/select";

interface AwsAccountOption {
  id: number
  name: string
  enabled: boolean
  isDefault: boolean
}

interface LightsailInstanceOption {
  instanceId: string
  name: string
  state: string
  publicIpAddress: string
}

interface LightsailFirewallRule {
  key: string
  fromPort: number
  toPort: number
  protocol: string
  cidrs: string[]
  ipv6Cidrs: string[]
  cidrListAliases: string[]
  state: string
}

interface FirewallRuleForm {
  editKey: string | null
  protocol: string
  fromPort: string
  toPort: string
  ipv4Cidr: string
  ipv6Cidr: string
}

const FIREWALL_PROTOCOL_OPTIONS = [
  { value: "tcp", label: "TCP" },
  { value: "udp", label: "UDP" },
  { value: "icmp", label: "ICMP" },
  { value: "icmpv6", label: "ICMPv6" },
  { value: "all", label: "全部協定" },
];

function firewallProtocolLabel(protocol: string) {
  return FIREWALL_PROTOCOL_OPTIONS.find(option => option.value === protocol)?.label || protocol;
}

function firewallRulePorts(rule: Pick<LightsailFirewallRule, "protocol" | "fromPort" | "toPort">) {
  if (rule.protocol === "all") {
    return rule.fromPort === 0 && rule.toPort === 65535
      ? "全部埠"
      : `${rule.fromPort}–${rule.toPort}`;
  }
  if (rule.protocol === "icmp" || rule.protocol === "icmpv6") {
    return `type ${rule.fromPort} / code ${rule.toPort}`;
  }
  return rule.fromPort === rule.toPort ? String(rule.fromPort) : `${rule.fromPort}–${rule.toPort}`;
}

function firewallRuleSources(rule: Pick<LightsailFirewallRule, "cidrs" | "ipv6Cidrs" | "cidrListAliases">) {
  const parts = [
    ...(rule.cidrs || []).map(cidr => `IPv4 ${cidr}`),
    ...(rule.ipv6Cidrs || []).map(cidr => `IPv6 ${cidr}`),
    ...(rule.cidrListAliases || []).map(alias => `別名 ${alias}`),
  ];
  return parts.length > 0 ? parts.join("、") : "—";
}

const EMPTY_ADD_FORM = {
  awsAccountId: null as number | null,
  region: "",
  instanceId: "",
  name: "",
};

export default function LightsailOverviewPage() {
  const { machines, loading, refreshing, actionPendingId, busyPending, refresh, actions, dialogs } =
    useMachines("lightsail");

  const [addOpen, setAddOpen] = useState(false);
  const [addForm, setAddForm] = useState(EMPTY_ADD_FORM);
  const [adding, setAdding] = useState(false);
  const [accounts, setAccounts] = useState<AwsAccountOption[]>([]);
  const [regions, setRegions] = useState<string[]>([]);
  const [instances, setInstances] = useState<LightsailInstanceOption[]>([]);
  const [loadingRegions, setLoadingRegions] = useState(false);
  const [loadingInstances, setLoadingInstances] = useState(false);
  const [firewallManager, setFirewallManager] = useState<MachineRow | null>(null);
  const [firewallRules, setFirewallRules] = useState<LightsailFirewallRule[]>([]);
  const [firewallRulesLoading, setFirewallRulesLoading] = useState(false);
  const [firewallRulesError, setFirewallRulesError] = useState<string | null>(null);
  const [firewallRuleForm, setFirewallRuleForm] = useState<FirewallRuleForm | null>(null);
  const [firewallRuleSaving, setFirewallRuleSaving] = useState(false);
  const [firewallRuleDelete, setFirewallRuleDelete] = useState<LightsailFirewallRule | null>(null);
  const [firewallRuleDeleting, setFirewallRuleDeleting] = useState(false);

  const stats = {
    running: machines.filter(machine => machine.state === "running").length,
    stopped: machines.filter(machine => machine.state === "stopped").length,
    regions: new Set(machines.map(machine => machine.region)).size,
  };

  async function openAddDialog() {
    setAddForm(EMPTY_ADD_FORM);
    setRegions([]);
    setInstances([]);
    setAddOpen(true);
    try {
      const response = await apiFetch("/api/accounts");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ accounts?: AwsAccountOption[] }>(response);
      const enabled = (payload.accounts || []).filter(account => account.enabled);
      setAccounts(enabled);
      const preferred = enabled.find(account => account.isDefault) || enabled[0];
      if (preferred) {
        setAddForm(previous => ({ ...previous, awsAccountId: preferred.id }));
        await loadRegions(preferred.id);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入帳號失敗");
    }
  }

  async function loadRegions(accountId: number) {
    setLoadingRegions(true);
    try {
      // 讀帳號的區域快取；快取為空會自動回填
      const response = await apiFetch(`/api/accounts/${accountId}/regions/cache?platform=lightsail`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ regions?: string[] }>(response);
      setRegions(payload.regions || []);
    } catch {
      toastDanger("載入地區失敗");
    } finally {
      setLoadingRegions(false);
    }
  }

  async function loadInstances(accountId: number, region: string) {
    if (!region) return;
    setLoadingInstances(true);
    try {
      const response = await apiFetch(
        `/api/lightsail/instances?account_id=${accountId}&region=${encodeURIComponent(region)}`,
      );
      if (!response.ok) throw new Error(await readError(response));
      setInstances(await readJson<LightsailInstanceOption[]>(response));
    } catch {
      toastDanger("載入執行個體失敗");
    } finally {
      setLoadingInstances(false);
    }
  }

  async function submitAdd() {
    setAdding(true);
    try {
      const response = await apiFetch("/api/machines", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...addForm, platform: "lightsail", isWavelength: false }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("機器已新增");
      setAddOpen(false);
      await refresh();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "新增失敗");
    } finally {
      setAdding(false);
    }
  }

  async function loadFirewallRules(machine: MachineRow) {
    setFirewallRulesLoading(true);
    setFirewallRulesError(null);
    try {
      const response = await apiFetch(`/api/machines/${machine.id}/firewall/rules`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ rules?: LightsailFirewallRule[] }>(response);
      setFirewallRules(Array.isArray(payload.rules) ? payload.rules : []);
    } catch (error) {
      setFirewallRulesError(error instanceof Error ? error.message : "載入防火牆規則失敗");
      setFirewallRules([]);
    } finally {
      setFirewallRulesLoading(false);
    }
  }

  function openFirewallManager(machine: MachineRow) {
    setFirewallManager(machine);
    setFirewallRules([]);
    setFirewallRuleForm(null);
    setFirewallRuleDelete(null);
    void loadFirewallRules(machine);
  }

  function closeFirewallManager() {
    setFirewallManager(null);
    setFirewallRules([]);
    setFirewallRulesError(null);
    setFirewallRuleForm(null);
    setFirewallRuleDelete(null);
  }

  function startAddFirewallRule() {
    const ipv6Enabled = Boolean(firewallManager?.ipv6Address);
    setFirewallRuleForm({
      editKey: null,
      protocol: "tcp",
      fromPort: "22",
      toPort: "22",
      ipv4Cidr: "0.0.0.0/0",
      ipv6Cidr: ipv6Enabled ? "::/0" : "",
    });
  }

  function startEditFirewallRule(rule: LightsailFirewallRule) {
    setFirewallRuleForm({
      editKey: rule.key,
      protocol: rule.protocol,
      fromPort: String(rule.fromPort),
      toPort: String(rule.toPort),
      ipv4Cidr: (rule.cidrs || []).join(", "),
      ipv6Cidr: (rule.ipv6Cidrs || []).join(", "),
    });
  }

  function changeFirewallProtocol(protocol: string) {
    setFirewallRuleForm(previous => {
      if (!previous) return previous;
      if (protocol === "all") {
        return { ...previous, protocol, fromPort: "0", toPort: "65535" };
      }
      if (protocol === "icmp" || protocol === "icmpv6") {
        return { ...previous, protocol, fromPort: "-1", toPort: "-1" };
      }
      const genericPorts = (previous.fromPort === "0" && previous.toPort === "65535")
        || previous.fromPort === "-1";
      return genericPorts
        ? { ...previous, protocol, fromPort: "22", toPort: "22" }
        : { ...previous, protocol };
    });
  }

  function splitCidrList(value: string) {
    return value.split(/[\s,]+/).map(item => item.trim()).filter(Boolean);
  }

  async function saveFirewallRule() {
    if (!firewallManager || !firewallRuleForm) return;
    const body: Record<string, unknown> = {
      protocol: firewallRuleForm.protocol,
      cidrs: splitCidrList(firewallRuleForm.ipv4Cidr),
      ipv6Cidrs: splitCidrList(firewallRuleForm.ipv6Cidr),
    };
    if (firewallRuleForm.fromPort.trim() !== "") body.fromPort = Number(firewallRuleForm.fromPort);
    if (firewallRuleForm.toPort.trim() !== "") body.toPort = Number(firewallRuleForm.toPort);
    if (firewallRuleForm.editKey) body.key = firewallRuleForm.editKey;
    setFirewallRuleSaving(true);
    try {
      const response = await apiFetch(`/api/machines/${firewallManager.id}/firewall/rules`, {
        method: firewallRuleForm.editKey ? "PATCH" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success(firewallRuleForm.editKey ? "防火牆規則已更新" : "防火牆規則已新增");
      setFirewallRuleForm(null);
      await loadFirewallRules(firewallManager);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存防火牆規則失敗");
    } finally {
      setFirewallRuleSaving(false);
    }
  }

  async function confirmDeleteFirewallRule() {
    if (!firewallManager || !firewallRuleDelete) return;
    setFirewallRuleDeleting(true);
    try {
      const response = await apiFetch(`/api/machines/${firewallManager.id}/firewall/rules`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ key: firewallRuleDelete.key }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("防火牆規則已刪除");
      setFirewallRuleDelete(null);
      await loadFirewallRules(firewallManager);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除防火牆規則失敗");
    } finally {
      setFirewallRuleDeleting(false);
    }
  }

  return (
    <div className="flex w-full flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">Lightsail</h2>
          <p className="text-sm text-muted">管理 Lightsail 執行個體的電源狀態與防火牆</p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="sm" onPress={openAddDialog}>
            <Plus aria-hidden size={16} />
            加入既有機器
          </Button>
          <Link
            href="/lightsail/new"
            className="inline-flex h-8 items-center gap-2 rounded-md bg-[var(--accent)] px-3 text-sm font-medium text-[var(--accent-foreground)] transition-opacity hover:opacity-90"
          >
            <Zap aria-hidden size={16} />
            新增 Lightsail
          </Link>
          <Button variant="secondary" size="sm" isDisabled={refreshing} onPress={refresh}>
            {refreshing ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
            重新整理
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        {[
          { label: "運行中", value: stats.running },
          { label: "已停止", value: stats.stopped },
          { label: "涵蓋地區", value: stats.regions },
        ].map(stat => (
          <Card key={stat.label}>
            <Card.Content className="grid gap-1 p-6">
              <p className="text-sm text-muted">{stat.label}</p>
              <p className="text-3xl font-semibold tabular-nums">{stat.value}</p>
            </Card.Content>
          </Card>
        ))}
      </div>

      <Card>
        <Card.Content className="p-6">
          <MachineTable
            machines={machines}
            loading={loading}
            refreshing={refreshing}
            actionPendingId={actionPendingId}
            busyPending={busyPending}
            platform="lightsail"
            emptyText="清單中還沒有 Lightsail 機器。"
            onRefresh={refresh}
            actions={{
              onStart: actions.onStart, onStop: actions.onStop,
              onReboot: actions.onReboot, onTerminate: actions.onTerminate,
              onOpenFirewall: actions.onOpenFirewall,
              onManageFirewall: openFirewallManager,
            }}
          />
        </Card.Content>
      </Card>

      {/* 加入既有機器 */}
      <Modal.Root isOpen={addOpen} onOpenChange={setAddOpen}>
        <Modal.Backdrop>
          <Modal.Container size="md">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>加入既有 Lightsail 機器</Modal.Heading>
              </Modal.Header>
              <Modal.Body className="grid gap-4">
                <div className="grid gap-2">
                  <label htmlFor="ls-add-account" className="text-sm font-medium">AWS 帳號</label>
                  <CustomSelect
                    id="ls-add-account"
                    value={addForm.awsAccountId}
                    placeholder="請選擇 AWS 帳號"
                    options={accounts.map(account => ({
                      value: String(account.id),
                      label: `${account.name}${account.isDefault ? "（預設）" : ""}`,
                    }))}
                    onChange={val => {
                      const accountId = Number(val);
                      setAddForm({ ...EMPTY_ADD_FORM, awsAccountId: accountId });
                      setInstances([]);
                      void loadRegions(accountId);
                    }}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="ls-add-region" className="text-sm font-medium">地區</label>
                  <CustomSelect
                    id="ls-add-region"
                    value={addForm.region}
                    placeholder={loadingRegions ? "載入地區中..." : "請選擇地區"}
                    disabled={loadingRegions || !addForm.awsAccountId}
                    options={regions.map(region => ({ value: region, label: region }))}
                    onChange={region => {
                      setAddForm(previous => ({ ...previous, region, instanceId: "" }));
                      if (addForm.awsAccountId) void loadInstances(addForm.awsAccountId, region);
                    }}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="ls-add-instance" className="text-sm font-medium">執行個體</label>
                  <CustomSelect
                    id="ls-add-instance"
                    value={addForm.instanceId}
                    placeholder={loadingInstances ? "載入中…" : (instances.length === 0 ? "無可用執行個體" : "請選擇執行個體")}
                    disabled={loadingInstances || instances.length === 0}
                    options={instances.map(instance => ({
                      value: instance.instanceId,
                      label: `${instance.name}（${instance.state}）`,
                    }))}
                    onChange={val => {
                      const selected = instances.find(item => item.instanceId === val);
                      setAddForm(previous => ({
                        ...previous,
                        instanceId: val,
                        name: selected?.name || val,
                      }));
                    }}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="ls-add-name" className="text-sm font-medium">顯示名稱</label>
                  <Input
                    id="ls-add-name"
                    value={addForm.name}
                    onChange={event => setAddForm(previous => ({ ...previous, name: event.target.value }))}
                  />
                </div>
              </Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => setAddOpen(false)}>取消</Button>
                <Button
                  isDisabled={adding || !addForm.awsAccountId || !addForm.region || !addForm.instanceId || !addForm.name}
                  onPress={submitAdd}
                >
                  {adding ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : null}
                  加入
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>

      {/* 確認對話框（無「更換 IP」：Lightsail 不支援） */}
      <ConfirmDialog
        open={dialogs.stop.open}
        onOpenChange={dialogs.stop.setOpen}
        title="確認關閉機器"
        confirmLabel="關閉"
        onConfirm={dialogs.stop.confirm}
      >
        確定要關閉 <MachineName machine={dialogs.stop.target} /> 嗎？關機後 SSH 連線會中斷。
      </ConfirmDialog>

      <ConfirmDialog
        open={dialogs.reboot.open}
        onOpenChange={dialogs.reboot.setOpen}
        title="確認重啟機器"
        confirmLabel="重啟"
        onConfirm={dialogs.reboot.confirm}
      >
        確定要重啟 <MachineName machine={dialogs.reboot.target} /> 嗎？
      </ConfirmDialog>

      <ConfirmDialog
        open={dialogs.terminate.open}
        onOpenChange={dialogs.terminate.setOpen}
        title="確認刪除執行個體"
        confirmLabel="刪除"
        danger
        onConfirm={dialogs.terminate.confirm}
      >
        確定要刪除 <MachineName machine={dialogs.terminate.target} /> 嗎？Lightsail 執行個體將被永久刪除，此操作無法復原。
      </ConfirmDialog>

      <ConfirmDialog
        open={dialogs.rebootIp.open}
        onOpenChange={dialogs.rebootIp.setOpen}
        title="確認更換公網 IP"
        confirmLabel="更換 IP"
        pending={dialogs.rebootIp.pending}
        onConfirm={dialogs.rebootIp.confirm}
      >
        確定要更換 <MachineName machine={dialogs.rebootIp.target} /> 的公網 IP 嗎？此操作將：
        <br />
        • 停止並重新啟動執行個體（中斷 SSH 連線）
        <br />
        • 動態 IP 會重新配置；綁定 Static IP 時會釋放並重配
        <br />
        • 勾選 IPv6 時會切換位址類型以開通／更換 IPv6
        <div className="mt-3 flex items-center gap-2">
          <input
            id="lightsail-reboot-ip-include-ipv6"
            type="checkbox"
            className="h-4 w-4"
            checked={dialogs.rebootIp.includeIpv6}
            onChange={event => dialogs.rebootIp.setIncludeIpv6(event.target.checked)}
          />
          <label htmlFor="lightsail-reboot-ip-include-ipv6" className="text-sm">同時開通／更換 IPv6 位址</label>
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={dialogs.firewall.open}
        onOpenChange={dialogs.firewall.setOpen}
        title="確認一鍵開全部防火牆"
        confirmLabel={dialogs.firewall.pending ? "開啟中…" : "全開防火牆"}
        danger
        pending={dialogs.firewall.pending}
        onConfirm={dialogs.firewall.confirm}
      >
        確定要為 <MachineName machine={dialogs.firewall.target} /> 一鍵開啟全部防火牆嗎？此操作將：
        <br />
        • 以「全部協定、全部埠（0–65535）」取代目前所有 Lightsail 防火牆規則
        <br />
        • 允許所有來源連線（IPv4 0.0.0.0/0；已啟用 IPv6 時同時開放 ::/0）
        <br />
        • 立即生效，等於把公網主機的所有服務開放給整個網際網路
        <div className="mt-2 text-xs text-muted">
          Lightsail 防火牆只管控公網 IP 的入站流量、不支援拒絕規則，出站一律允許；作業系統內的防火牆（如 ufw／firewalld）仍可能阻擋連線。
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={dialogs.ipv6.open}
        onOpenChange={dialogs.ipv6.setOpen}
        title="確認開通 IPv6"
        confirmLabel="開通 IPv6"
        pending={dialogs.ipv6.pending}
        onConfirm={dialogs.ipv6.confirm}
      >
        確定要為 <MachineName machine={dialogs.ipv6.target} /> 開通 IPv6 嗎？
        Lightsail 會自動指派 IPv6 位址並開放 IPv6 防火牆，不需要重新開機。
      </ConfirmDialog>

      <ConfirmDialog
        open={firewallRuleDelete !== null}
        onOpenChange={open => { if (!open && !firewallRuleDeleting) setFirewallRuleDelete(null); }}
        title="刪除防火牆規則"
        confirmLabel={firewallRuleDeleting ? "刪除中…" : "刪除規則"}
        danger
        pending={firewallRuleDeleting}
        onConfirm={() => void confirmDeleteFirewallRule()}
      >
        確定要刪除規則「
        {firewallRuleDelete
          ? `${firewallProtocolLabel(firewallRuleDelete.protocol)} ${firewallRulePorts(firewallRuleDelete)} → ${firewallRuleSources(firewallRuleDelete)}`
          : ""}
        」嗎？此規則會立即停止允許對應流量。
      </ConfirmDialog>

      {/* 防火牆規則管理 */}
      <Modal.Root
        isOpen={firewallManager !== null}
        onOpenChange={open => { if (!open) closeFirewallManager(); }}
      >
        <Modal.Backdrop>
          <Modal.Container size="md">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>
                  防火牆規則：{firewallManager?.name || firewallManager?.instanceId}
                </Modal.Heading>
              </Modal.Header>
              <Modal.Body className="grid gap-4">
                <p className="text-xs text-muted">
                  Lightsail 防火牆只管控公網 IP 的入站流量、不支援拒絕規則，出站一律允許；規則會立即生效。
                </p>

                {firewallRulesLoading ? (
                  <p className="py-4 text-center text-sm text-muted">載入規則中…</p>
                ) : firewallRulesError ? (
                  <div className="grid gap-2 rounded-md border border-danger/40 p-3 text-sm">
                    <p className="text-danger">{firewallRulesError}</p>
                    {firewallManager ? (
                      <Button size="sm" variant="secondary" onPress={() => void loadFirewallRules(firewallManager)}>
                        重試
                      </Button>
                    ) : null}
                  </div>
                ) : firewallRules.length === 0 ? (
                  <p className="rounded-md border border-divider p-4 text-center text-sm text-muted">
                    目前沒有任何允許規則（所有公網入站流量都會被阻擋）。
                  </p>
                ) : (
                  <div className="max-h-64 space-y-2 overflow-y-auto">
                    {firewallRules.map(rule => (
                      <div key={rule.key} className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-divider p-3">
                        <div className="min-w-0 flex-1">
                          <p className="text-sm font-medium">
                            {firewallProtocolLabel(rule.protocol)} · {firewallRulePorts(rule)}
                          </p>
                          <p className="mt-1 break-all text-xs text-muted">
                            來源：{firewallRuleSources(rule)}
                          </p>
                        </div>
                        <div className="flex gap-2">
                          <Button size="sm" variant="secondary" onPress={() => startEditFirewallRule(rule)}>
                            編輯
                          </Button>
                          <Button
                            size="sm"
                            variant="danger"
                            aria-label="刪除規則"
                            onPress={() => setFirewallRuleDelete(rule)}
                          >
                            <Trash2 aria-hidden size={14} />
                          </Button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}

                {firewallRuleForm ? (
                  <div className="grid gap-3 rounded-md border border-divider p-3">
                    <p className="text-sm font-medium">
                      {firewallRuleForm.editKey ? "編輯規則" : "新增規則"}
                    </p>
                    <div className="grid gap-3 sm:grid-cols-2">
                      <div className="grid gap-1">
                        <label htmlFor="ls-fw-protocol" className="text-xs font-medium">協定</label>
                        <CustomSelect
                          id="ls-fw-protocol"
                          value={firewallRuleForm.protocol}
                          options={FIREWALL_PROTOCOL_OPTIONS}
                          onChange={changeFirewallProtocol}
                        />
                      </div>
                      <div className="grid gap-1">
                        <label htmlFor="ls-fw-from" className="text-xs font-medium">
                          {firewallRuleForm.protocol === "icmp" || firewallRuleForm.protocol === "icmpv6"
                            ? "ICMP Type"
                            : "起始埠"}
                        </label>
                        <Input
                          id="ls-fw-from"
                          type="number"
                          min={-1}
                          max={65535}
                          value={firewallRuleForm.fromPort}
                          onChange={event => setFirewallRuleForm(previous => previous ? { ...previous, fromPort: event.target.value } : previous)}
                        />
                      </div>
                      <div className="grid gap-1">
                        <label htmlFor="ls-fw-to" className="text-xs font-medium">
                          {firewallRuleForm.protocol === "icmp" || firewallRuleForm.protocol === "icmpv6"
                            ? "ICMP Code"
                            : "結束埠"}
                        </label>
                        <Input
                          id="ls-fw-to"
                          type="number"
                          min={-1}
                          max={65535}
                          value={firewallRuleForm.toPort}
                          onChange={event => setFirewallRuleForm(previous => previous ? { ...previous, toPort: event.target.value } : previous)}
                        />
                      </div>
                      <div className="grid gap-1 sm:col-span-2">
                        <label htmlFor="ls-fw-ipv4" className="text-xs font-medium">
                          IPv4 來源 CIDR（可逗號分隔）
                        </label>
                        <Input
                          id="ls-fw-ipv4"
                          placeholder="0.0.0.0/0"
                          value={firewallRuleForm.ipv4Cidr}
                          onChange={event => setFirewallRuleForm(previous => previous ? { ...previous, ipv4Cidr: event.target.value } : previous)}
                        />
                      </div>
                      <div className="grid gap-1 sm:col-span-2">
                        <label htmlFor="ls-fw-ipv6" className="text-xs font-medium">
                          IPv6 來源 CIDR（可選，可逗號分隔）
                        </label>
                        <Input
                          id="ls-fw-ipv6"
                          placeholder="::/0"
                          value={firewallRuleForm.ipv6Cidr}
                          onChange={event => setFirewallRuleForm(previous => previous ? { ...previous, ipv6Cidr: event.target.value } : previous)}
                        />
                      </div>
                    </div>
                    <div className="flex justify-end gap-2">
                      <Button size="sm" variant="secondary" onPress={() => setFirewallRuleForm(null)}>
                        取消
                      </Button>
                      <Button size="sm" variant="primary" isDisabled={firewallRuleSaving} onPress={() => void saveFirewallRule()}>
                        {firewallRuleSaving ? "儲存中…" : "儲存規則"}
                      </Button>
                    </div>
                  </div>
                ) : null}
              </Modal.Body>
              <Modal.Footer>
                {!firewallRuleForm ? (
                  <Button
                    variant="secondary"
                    onPress={startAddFirewallRule}
                    isDisabled={firewallRulesLoading || firewallRulesError !== null}
                  >
                    <Plus aria-hidden size={16} className="mr-2" />
                    新增規則
                  </Button>
                ) : null}
                <Button variant="secondary" onPress={closeFirewallManager}>關閉</Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>

    </div>
  );
}
