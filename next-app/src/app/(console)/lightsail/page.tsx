'use client'

// Lightsail 機器總覽：D1 清單 × GetInstances 即時狀態。
// 換 IP 由後端 rotateLightsailPublicIp 處理：動態 IP 走 stop→start，Static IP
// 走 Detach→Release→Allocate→Attach；兩種都會短暫中斷服務。
// 新增機器可從既有執行個體挑選，或前往「新增 Lightsail」部署一台新機。
import Link from "next/link";
import { useState } from "react";
import { Loader2, Plus, RefreshCw, Zap } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Modal } from "@heroui/react/modal";
import { ConfirmDialog, MachineName } from "@/components/confirm-dialog";
import { MachineTable } from "@/components/machine-table";
import { readError, readJson, toastDanger } from "@/lib/api-client";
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
      const response = await fetch("/api/accounts");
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
      const response = await fetch(`/api/accounts/${accountId}/regions/cache?platform=lightsail`);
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
      const response = await fetch(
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
      const response = await fetch("/api/machines", {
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
            actions={actions}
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

    </div>
  );
}
