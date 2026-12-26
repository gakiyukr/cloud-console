'use client'

// 機器總覽的共用邏輯：載入清單、電源操作、IPv6、終止、移除與確認對話框
// 狀態。EC2 與 Lightsail 兩個頁面只負責各自的標題、統計卡與新增流程，
// 其餘行為在此統一，避免兩份 300 行的重複程式碼各自漂移。
import { useCallback, useEffect, useRef, useState } from "react";
import { toast } from "@heroui/react/toast";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { readDeploymentStream } from "@/lib/deployment-stream";
import type { MachineRow } from "@/components/machine-table";

export type Platform = "ec2" | "lightsail";
export type PowerAction = "start" | "stop" | "reboot" | "terminate";

// 換 IP SSE 的 stage → 繁中標籤（EC2 與 Lightsail 共用）
const REBOOT_IP_STAGE_LABELS: Record<string, string> = {
  pre_check: "檢查執行個體狀態",
  stopping: "送出停止請求",
  waiting_stopped: "等待執行個體停止",
  starting: "送出啟動請求",
  started: "執行個體啟動中",
  waiting_ip: "等待新公網 IP",
  completed: "已取得新公網 IP",
  delete: "釋放舊 IP／停止執行個體",
  create: "配置新 IP／啟動執行個體",
  ipv6: "輪換 IPv6",
  ddns: "同步 DNS",
  heartbeat: "處理中",
};

const POWER_ACTION_TOASTS: Record<PowerAction, string> = {
  start: "已送出啟動請求",
  stop: "已送出關機請求",
  reboot: "已送出重啟請求",
  terminate: "已終止並自清單移除",
};

export function useMachines(platform: Platform) {
  const [machines, setMachines] = useState<MachineRow[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [actionPendingId, setActionPendingId] = useState<number | null>(null);
  const [rebootIpPending, setRebootIpPending] = useState(false);
  const [ipv6Pending, setIpv6Pending] = useState(false);
  // 頁面卸載後停止輪詢：離頁不再背景打 API，也不在別頁跳延遲 toast。
  const aliveRef = useRef(true);
  useEffect(() => () => {
    aliveRef.current = false;
  }, []);

  // 確認對話框：目標與開關分離保存，關閉動畫期間仍能顯示內容
  const [stopTarget, setStopTarget] = useState<MachineRow | null>(null);
  const [stopOpen, setStopOpen] = useState(false);
  const [rebootTarget, setRebootTarget] = useState<MachineRow | null>(null);
  const [rebootOpen, setRebootOpen] = useState(false);
  const [rebootIpTarget, setRebootIpTarget] = useState<MachineRow | null>(null);
  const [rebootIpOpen, setRebootIpOpen] = useState(false);
  const [rebootIpIncludeIpv6, setRebootIpIncludeIpv6] = useState(false);
  const [terminateTarget, setTerminateTarget] = useState<MachineRow | null>(null);
  const [terminateOpen, setTerminateOpen] = useState(false);
  const [ipv6Target, setIpv6Target] = useState<MachineRow | null>(null);
  const [ipv6Open, setIpv6Open] = useState(false);
  const [firewallTarget, setFirewallTarget] = useState<MachineRow | null>(null);
  const [firewallOpen, setFirewallOpen] = useState(false);
  const [firewallPending, setFirewallPending] = useState(false);

  const loadMachines = useCallback(async () => {
    try {
      const response = await apiFetch(`/api/machines?platform=${platform}`);
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      setMachines(await readJson<MachineRow[]>(response));
    } catch {
      toastDanger("載入機器清單失敗");
    }
  }, [platform]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      await loadMachines();
      if (!cancelled) setLoading(false);
    })();
    return () => {
      cancelled = true;
    };
  }, [loadMachines]);

  async function refresh() {
    setRefreshing(true);
    try {
      const response = await apiFetch(`/api/machines?platform=${platform}`);
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      setMachines(await readJson<MachineRow[]>(response));
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "重新整理失敗");
    } finally {
      setRefreshing(false);
    }
  }

  /**
   * 輪詢機器清單直到目標機器符合條件（3 秒 × 40，最多 2 分鐘）。
   * 每輪都是一次獨立請求，避免長操作把子請求塞進同一個 Worker 呼叫。
   */
  async function pollMachineUntil(
    machineId: number,
    done: (machine: MachineRow | null) => boolean,
    attempts = 40,
  ): Promise<void> {
    for (let attempt = 1; attempt <= attempts; attempt += 1) {
      if (!aliveRef.current) return;
      await new Promise(resolve => setTimeout(resolve, 3_000));
      if (!aliveRef.current) return;
      try {
        const response = await apiFetch(`/api/machines?platform=${platform}`);
        if (!response.ok) continue;
        const rows = await readJson<MachineRow[]>(response);
        setMachines(rows);
        if (done(rows.find(item => item.id === machineId) ?? null)) {
          return;
        }
      } catch {
        // 單次查詢失敗不中止整體輪詢
      }
    }
    if (aliveRef.current) toastDanger("狀態更新逾時，請手動重新整理。");
  }

  /** 直接執行的電源操作（start 不經確認；stop/reboot/terminate 先開對話框）。 */
  async function performAction(machine: MachineRow, action: PowerAction) {
    setActionPendingId(machine.id);
    try {
      const response = await apiFetch(`/api/machines/${machine.id}/action`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action }),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success(`${machine.name} ${POWER_ACTION_TOASTS[action]}`);
      if (action === "reboot") {
        // EC2／Lightsail 的 reboot 不改變 instance state，無法以狀態確認，
        // 延遲刷新一次取得最新資訊即可。
        await new Promise(resolve => setTimeout(resolve, 8_000));
        await loadMachines();
      } else {
        const reached = action === "start"
          ? (row: MachineRow | null) => row?.state === "running"
          : action === "stop"
            ? (row: MachineRow | null) => row?.state === "stopped"
            : (row: MachineRow | null) => !row || row.state === "terminated";
        await pollMachineUntil(machine.id, reached);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "操作失敗");
    } finally {
      setActionPendingId(null);
    }
  }

  function requestStart(machine: MachineRow) {
    void performAction(machine, "start");
  }

  function requestStop(machine: MachineRow) {
    setStopTarget(machine);
    setStopOpen(true);
  }

  function requestReboot(machine: MachineRow) {
    setRebootTarget(machine);
    setRebootOpen(true);
  }

  function requestTerminate(machine: MachineRow) {
    setTerminateTarget(machine);
    setTerminateOpen(true);
  }

  function requestRebootIp(machine: MachineRow) {
    setRebootIpTarget(machine);
    setRebootIpOpen(true);
    setRebootIpIncludeIpv6(false);
  }

  function requestIpv6(machine: MachineRow) {
    if (machine.isWavelength) return;
    setIpv6Target(machine);
    setIpv6Open(true);
  }

  function requestOpenFirewall(machine: MachineRow) {
    if (machine.platform !== "lightsail") return;
    setFirewallTarget(machine);
    setFirewallOpen(true);
  }


  async function confirmStop() {
    const machine = stopTarget;
    setStopOpen(false);
    setStopTarget(null);
    if (machine) await performAction(machine, "stop");
  }

  async function confirmReboot() {
    const machine = rebootTarget;
    setRebootOpen(false);
    setRebootTarget(null);
    if (machine) await performAction(machine, "reboot");
  }

  async function confirmTerminate() {
    const machine = terminateTarget;
    setTerminateOpen(false);
    setTerminateTarget(null);
    if (machine) await performAction(machine, "terminate");
  }

  async function confirmRebootIp() {
    const machine = rebootIpTarget;
    if (!machine || actionPendingId !== null || rebootIpPending) return;
    setRebootIpOpen(false);
    setRebootIpTarget(null);
    setRebootIpPending(true);
    setActionPendingId(machine.id);
    try {
      const response = await apiFetch(`/api/machines/${machine.id}/reboot-ip`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ includeIpv6: rebootIpIncludeIpv6 && !machine.isWavelength }),
      });
      // SSE 長查詢：逐階段顯示停止→等待→啟動→DNS，完成即帶新 IP
      const result = await readDeploymentStream(response, {
        stageLabels: REBOOT_IP_STAGE_LABELS,
        onProgress: message => toast.success(message),
      });
      toast.success(typeof result.message === "string" ? result.message : "已更換公網 IP");
      if (typeof result.ddnsWarning === "string" && result.ddnsWarning) {
        toastDanger(result.ddnsWarning);
      }
      await loadMachines();
      // EC2 的 SSE 在 start 送出後即結束；持續查詢直到回到 running
      await pollMachineUntil(machine.id, row => row?.state === "running");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更換 IP 失敗");
      await loadMachines();
    } finally {
      setRebootIpPending(false);
      setActionPendingId(null);
    }
  }

  async function confirmIpv6() {
    const machine = ipv6Target;
    if (!machine || actionPendingId !== null || ipv6Pending) return;
    setIpv6Open(false);
    setIpv6Target(null);
    setIpv6Pending(true);
    setActionPendingId(machine.id);
    try {
      const response = await apiFetch(`/api/machines/${machine.id}/ipv6`, { method: "POST" });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ message?: string; warnings?: string[] }>(response);
      toast.success(payload.message || "IPv6 已開通");
      for (const warning of payload.warnings || []) {
        toastDanger(warning);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "開通 IPv6 失敗");
    } finally {
      await loadMachines();
      setIpv6Pending(false);
      setActionPendingId(null);
    }
  }

  async function confirmOpenFirewall() {
    const machine = firewallTarget;
    if (!machine || actionPendingId !== null || firewallPending) return;
    setFirewallOpen(false);
    setFirewallTarget(null);
    setFirewallPending(true);
    setActionPendingId(machine.id);
    try {
      const response = await apiFetch(`/api/machines/${machine.id}/firewall`, { method: "POST" });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ message?: string; ipv6Opened?: boolean }>(response);
      toast.success(payload.message || "已開啟全部防火牆");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "開啟防火牆失敗");
    } finally {
      setFirewallPending(false);
      setActionPendingId(null);
    }
  }

  return {
    machines,
    loading,
    refreshing,
    actionPendingId,
    rebootIpPending,
    ipv6Pending,
    busyPending: rebootIpPending || ipv6Pending,
    loadMachines,
    refresh,
    actions: {
      onStart: requestStart,
      onStop: requestStop,
      onReboot: requestReboot,
      onRebootIp: requestRebootIp,
      onIpv6: requestIpv6,
      onOpenFirewall: requestOpenFirewall,
      onTerminate: requestTerminate,
    },
    dialogs: {
      stop: { target: stopTarget, open: stopOpen, setOpen: setStopOpen, confirm: confirmStop },
      reboot: { target: rebootTarget, open: rebootOpen, setOpen: setRebootOpen, confirm: confirmReboot },
      terminate: { target: terminateTarget, open: terminateOpen, setOpen: setTerminateOpen, confirm: confirmTerminate },
      rebootIp: {
        target: rebootIpTarget,
        open: rebootIpOpen,
        setOpen: setRebootIpOpen,
        confirm: confirmRebootIp,
        pending: rebootIpPending,
        includeIpv6: rebootIpIncludeIpv6,
        setIncludeIpv6: setRebootIpIncludeIpv6,
      },
      ipv6: { target: ipv6Target, open: ipv6Open, setOpen: setIpv6Open, confirm: confirmIpv6, pending: ipv6Pending },
      firewall: {
        target: firewallTarget,
        open: firewallOpen,
        setOpen: setFirewallOpen,
        confirm: confirmOpenFirewall,
        pending: firewallPending,
      },
    },
  };
}
