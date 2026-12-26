'use client'

// 執行個體總覽（MVP 核心）：狀態統計卡、表格（名稱／OCID 截斷／shape／AD／
// 狀態／公網 IP／IPv6）與六大操作。電源操作送出後輪詢單台狀態；
// 換 IP、IPv6、防火牆為 SSE 進度卡（沿用部署頁模式）。
import { useCallback, useEffect, useRef, useState } from "react";
import {
  Copy,
  Loader2,
  Plus,
  RefreshCw,
  Tag,
} from "lucide-react";
import Link from "next/link";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { NoSsr } from "@/components/no-ssr";
import { Table } from "@/components/table-lazy";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { readDeploymentStream } from "@/lib/deployment-stream";
import { isTransitionState, lifecycleLabel, truncateOcid } from "@/lib/ocid";
import { CustomSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { ociRegionLabel } from "@/lib/oci-regions";

interface OciAccountOption {
  id: number
  name: string
  region: string
  compartmentOcid: string
}

interface InstanceRow {
  id: string
  displayName: string
  alias?: string | null
  notes?: string | null
  lifecycleState: string
  shape: string
  region: string
  availabilityDomain: string
  timeCreated: string | null
  publicIp: string | null
  ipv6Address: string | null
}

// 換 IP／IPv6／防火牆／主機 Agent SSE 的 stage 代碼 → 繁中標籤
const OPERATION_STAGE_LABELS: Record<string, string> = {
  vcn: "VCN IPv6 CIDR",
  subnet: "子網 IPv6 CIDR",
  igw: "Internet Gateway",
  route: "路由表",
  "security-list": "安全清單",
  assign: "指派位址",
  lookup: "查詢現有 IP",
  list: "檢查現有 IPv6",
  release: "釋放舊 IPv6",
  enable: "執行 IPv6 開通",
  delete: "刪除舊 IP",
  create: "配置新 IP",
  "agent-submit": "送出 Agent 指令",
  "agent-exec": "主機端執行中",
  retry: "網段重試",
  dns: "同步 DNS",
  done: "完成",
};

const POWER_POLL_INTERVAL_MS = 3_000;
const POWER_POLL_MAX_ATTEMPTS = 40;

type PendingPowerAction = "start" | "stop" | "force-stop" | "reboot" | "force-reboot";

interface PendingOperation {
  kind: "reboot-ip" | "ipv6" | "rotate-ipv6" | "firewall" | "host-firewall"
  instance: InstanceRow
}

export default function InstancesPage() {
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState<string>("");
  const [instances, setInstances] = useState<InstanceRow[]>([]);
  const [nextPage, setNextPage] = useState<string | null>(null);
  const [region, setRegion] = useState<string>("");
  // 多區域：訂閱區域快取（帳號選定後載入）與篩選值（空字串＝全部區域）
  const [subscribedRegions, setSubscribedRegions] = useState<string[]>([]);
  const [regionFilter, setRegionFilter] = useState<string>("");
  const regionFilterRef = useRef<string>("");
  // 帳號/區域快速切換時丟棄過期回應的序號
  const loadSequenceRef = useRef(0);
  // 快取同步時間（列表預設讀 D1 快取，不每次呼叫 OCI）
  const [cachedAt, setCachedAt] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  // 電源操作後輪詢中的執行個體 OCID 集合
  const [pollingIds, setPollingIds] = useState<Set<string>>(new Set());
  const pollingIdsRef = useRef<Set<string>>(new Set());
  // 單台「重新整理狀態」中的 OCID 集合
  const [refreshingIds, setRefreshingIds] = useState<Set<string>>(new Set());
  const refreshingIdsRef = useRef<Set<string>>(new Set());
  const [pendingPower, setPendingPower] = useState<{ instance: InstanceRow, action: PendingPowerAction } | null>(null);
  const [powerSubmitting, setPowerSubmitting] = useState(false);
  const [stopForce, setStopForce] = useState(false);
  const [forceReboot, setForceReboot] = useState(false);
  const [cleanHost, setCleanHost] = useState(true);
  const [operation, setOperation] = useState<PendingOperation | null>(null);
  const [operationRunning, setOperationRunning] = useState(false);
  const pollTimersRef = useRef<Map<string, number>>(new Map());
  const pollInstanceStatusRef = useRef<(instanceId: string, targetStates: string[], attempt?: number, instanceRegion?: string) => void>(() => {});

  // 終止主機對話框狀態
  const [terminatingInstance, setTerminatingInstance] = useState<InstanceRow | null>(null);
  const [preserveBootVolume, setPreserveBootVolume] = useState(true);
  const [terminating, setTerminating] = useState(false);

  // 自訂別名對話框狀態
  const [editingAliasInstance, setEditingAliasInstance] = useState<InstanceRow | null>(null);
  const [aliasValue, setAliasValue] = useState("");
  const [notesValue, setNotesValue] = useState("");
  const [savingAlias, setSavingAlias] = useState(false);

  // 更多設定對話框（改規格／改名／root 密碼／關閉 IPv6）
  const [settingsTarget, setSettingsTarget] = useState<InstanceRow | null>(null);
  const [settingsTab, setSettingsTab] = useState<"spec" | "rename" | "password" | "ipv6">("spec");
  const [specOcpus, setSpecOcpus] = useState("");
  const [specMemory, setSpecMemory] = useState("");
  const [renameValue, setRenameValue] = useState("");
  const [rootPassword, setRootPassword] = useState("");
  const [settingsPending, setSettingsPending] = useState(false);

  // 換 IP 進階選項：目標網段與 DNS 同步
  const [cidrInput, setCidrInput] = useState("");
  const [cidrList, setCidrList] = useState<string[]>([]);
  const [cidrsLoading, setCidrsLoading] = useState(false);
  const [cidrSuggestions, setCidrSuggestions] = useState<string[]>([]);
  const [dnsRecord, setDnsRecord] = useState("");
  const [dnsProxied, setDnsProxied] = useState(false);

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

  const loadInstances = useCallback(async (targetAccountId: string, page: string | null = null, filterRegion: string | null = null, refresh = false) => {
    // 序號防護：快速切換帳號/區域時丟棄舊請求的慢回應，
    // 避免畫面顯示 A 的機器、state 卻是 B 的帳號。
    const sequence = ++loadSequenceRef.current;
    setLoading(true);
    try {
      const query = new URLSearchParams();
      if (targetAccountId) query.set("account_id", targetAccountId);
      if (page) query.set("page", page);
      const activeFilter = filterRegion ?? regionFilterRef.current;
      if (activeFilter) query.set("region", activeFilter);
      // 預設讀後端快取；只有「重新整理」才即時呼叫 OCI 並回寫
      if (refresh) query.set("refresh", "1");
      const response = await apiFetch(`/api/instances?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{
        instances: InstanceRow[],
        nextPage: string | null,
        region: string,
        warnings?: string[],
        cached?: boolean,
        cachedAt?: string | null,
      }>(response);
      if (sequence !== loadSequenceRef.current) return;
      setInstances(payload.instances);
      setNextPage(payload.nextPage);
      setRegion(payload.region || "");
      setCachedAt(payload.cachedAt || null);
      for (const warning of payload.warnings || []) {
        toastDanger(warning);
      }
      // 過渡態（佈建中／啟動中／關機中）自動輪詢至目標態
      for (const row of payload.instances) {
        if (!pollingIdsRef.current.has(row.id) && isTransitionState(row.lifecycleState)) {
          const targets = row.lifecycleState === "STOPPING" ? ["STOPPED"] : ["RUNNING"];
          setPollingIds(previous => new Set(previous).add(row.id));
          pollInstanceStatusRef.current(row.id, targets, 0, row.region);
        }
      }
    } catch (error) {
      if (sequence !== loadSequenceRef.current) return;
      toastDanger(error instanceof Error ? error.message : "載入執行個體失敗");
    } finally {
      if (sequence === loadSequenceRef.current) setLoading(false);
    }
  }, []);

  // 載入帳號的訂閱區域快取（快取空時由後端自動回填一次）
  const loadSubscribedRegions = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) {
      setSubscribedRegions([]);
      return;
    }
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/regions`);
      if (!response.ok) return;
      const payload = await readJson<{ regions?: Array<{ region: string, status?: string }> }>(response);
      const raw = payload.regions || [];
      const ready = raw.filter(item => item.status === "READY");
      const list = ready.length > 0 ? ready : raw;
      setSubscribedRegions(list.map(item => item.region));
    } catch {
      // 區域清單失敗不影響列表（僅少了篩選選項）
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
        await loadSubscribedRegions(idStr);
        if (cancelled) return;
        await loadInstances(idStr, null, "");
      } else {
        setLoading(false);
      }
    }
    void init();
    const timers = pollTimersRef.current;
    return () => {
      cancelled = true;
      timers.forEach(timer => window.clearTimeout(timer));
      timers.clear();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 電源操作送出後：輪詢單台狀態直到目標態（3s × 40）。
  // pendingFromState：目標態與操作前相同時（重啟）必須先離開此狀態，
  // 避免 OCI 尚未轉態就被誤判為已完成。
  function pollInstanceStatus(instanceId: string, targetStates: string[], attempt = 0, instanceRegion = "", pendingFromState = "") {
    if (attempt >= POWER_POLL_MAX_ATTEMPTS) {
      pollingIdsRef.current.delete(instanceId);
      setPollingIds(previous => {
        const next = new Set(previous);
        next.delete(instanceId);
        return next;
      });
      toastDanger("狀態更新逾時，請手動重新整理。");
      return;
    }
    pollingIdsRef.current.add(instanceId);
    const timer = window.setTimeout(async () => {
      try {
        const params = new URLSearchParams();
        if (accountId) params.set("account_id", accountId);
        if (instanceRegion) params.set("region", instanceRegion);
        const qs = params.toString();
        const response = await apiFetch(`/api/instances/${encodeURIComponent(instanceId)}${qs ? `?${qs}` : ""}`);
        if (response.ok) {
          const payload = await readJson<{ instance: { lifecycleState: string } }>(response);
          setInstances(previous => previous.map(row => row.id === instanceId
            ? { ...row, lifecycleState: payload.instance.lifecycleState }
            : row));
          const state = payload.instance.lifecycleState;
          const stillSameAsBefore = pendingFromState !== "" && state === pendingFromState;
          if (targetStates.includes(state) && !stillSameAsBefore) {
            pollingIdsRef.current.delete(instanceId);
            setPollingIds(previous => {
              const next = new Set(previous);
              next.delete(instanceId);
              return next;
            });
            toast.success(`狀態已更新：${lifecycleLabel(state)}`);
            return;
          }
          pollInstanceStatus(
            instanceId,
            targetStates,
            attempt + 1,
            instanceRegion,
            stillSameAsBefore ? pendingFromState : "",
          );
          return;
        }
        pollInstanceStatus(instanceId, targetStates, attempt + 1, instanceRegion, pendingFromState);
      } catch {
        pollInstanceStatus(instanceId, targetStates, attempt + 1, instanceRegion, pendingFromState);
      }
    }, POWER_POLL_INTERVAL_MS);
    pollTimersRef.current.set(instanceId, timer);
  }
  pollInstanceStatusRef.current = pollInstanceStatus;

  // 單台重新整理：立即向 OCI 取最新狀態與 IP，不動其他列
  async function refreshInstanceRow(instance: InstanceRow) {
    if (refreshingIdsRef.current.has(instance.id)) return;
    refreshingIdsRef.current.add(instance.id);
    setRefreshingIds(previous => new Set(previous).add(instance.id));
    try {
      const params = new URLSearchParams();
      if (accountId) params.set("account_id", accountId);
      if (instance.region) params.set("region", instance.region);
      const qs = params.toString();
      const response = await apiFetch(`/api/instances/${encodeURIComponent(instance.id)}${qs ? `?${qs}` : ""}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ instance: { lifecycleState: string, displayName?: string, shape?: string, availabilityDomain?: string } }>(response);
      setInstances(previous => previous.map(row => row.id === instance.id
        ? {
          ...row,
          lifecycleState: payload.instance.lifecycleState,
          displayName: payload.instance.displayName || row.displayName,
          shape: payload.instance.shape || row.shape,
          availabilityDomain: payload.instance.availabilityDomain || row.availabilityDomain,
        }
        : row));
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "重新整理狀態失敗");
    } finally {
      refreshingIdsRef.current.delete(instance.id);
      setRefreshingIds(previous => {
        const next = new Set(previous);
        next.delete(instance.id);
        return next;
      });
    }
  }

  async function submitPowerAction() {
    if (!pendingPower) return;
    const { instance, action } = pendingPower;
    const resolvedAction = action === "stop" && stopForce
      ? "force-stop"
      : action === "reboot" && forceReboot
        ? "force-reboot"
        : action;
    setPowerSubmitting(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(instance.id)}/action`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: resolvedAction, accountId, region: instance.region || undefined }),
      });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ targetStates: string[] }>(response);
      toast.success(`${lifecycleLabel(instance.lifecycleState)} → 操作已送出`);
      setPendingPower(null);
      setStopForce(false);
      setForceReboot(false);
      setPollingIds(previous => new Set(previous).add(instance.id));
      // 重啟前後同為 RUNNING：必須先觀察到離開 RUNNING 才接受回到 RUNNING，
      // 否則送出後第一次輪詢就會誤判完成、UI 停在舊狀態。
      const pendingFromState = resolvedAction === "reboot" || resolvedAction === "force-reboot" ? "RUNNING" : "";
      pollInstanceStatus(instance.id, payload.targetStates, 0, instance.region, pendingFromState);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "電源操作失敗");
    } finally {
      setPowerSubmitting(false);
    }
  }

  // 換 IP／IPv6／防火牆／主機 Agent：SSE 進度
  async function runOperation() {
    if (!operation || operationRunning) return;
    setOperationRunning(true);
    try {
      const payload: Record<string, unknown> = {
        accountId,
        region: operation.instance.region || undefined,
      };
      if (operation.kind === "firewall") {
        payload.cleanHost = cleanHost;
      }
      if (operation.kind === "reboot-ip") {
        if (cidrList.length > 0) payload.cidrs = cidrList;
        if (dnsRecord.trim()) payload.dnsRecord = dnsRecord.trim();
        if (dnsRecord.trim() && dnsProxied) payload.dnsProxied = true;
      }
      const response = await apiFetch(`/api/instances/${encodeURIComponent(operation.instance.id)}/${operation.kind}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const result = await readDeploymentStream(response, { stageLabels: OPERATION_STAGE_LABELS, onProgress: message => toast.success(message) });
      const message = typeof result.message === "string" ? result.message : "操作完成";
      toast.success(message);
      if (Array.isArray(result.warnings)) {
        for (const warning of result.warnings) {
          toast.warning(String(warning));
        }
      }
      setOperation(null);
      if (operation.kind === "reboot-ip") {
        setCidrList([]);
        setCidrInput("");
        setCidrSuggestions([]);
        setDnsRecord("");
        setDnsProxied(false);
      }
      await loadInstances(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "操作失敗");
    } finally {
      setOperationRunning(false);
    }
  }

  function copyText(value: string) {
    void navigator.clipboard.writeText(value).then(
      () => toast.success("已複製"),
      () => toastDanger("複製失敗"),
    );
  }

  // 開啟「更多設定」對話框並初始化表單
  function openSettings(instance: InstanceRow) {
    setSettingsTarget(instance);
    setSettingsTab("spec");
    setSpecOcpus("");
    setSpecMemory("");
    setRenameValue(instance.displayName || "");
    setRootPassword("");
  }

  // 改規格（Flex shape）
  async function submitSpec() {
    if (!settingsTarget) return;
    setSettingsPending(true);
    try {
      const body: Record<string, unknown> = {
        accountId,
        region: settingsTarget.region || undefined,
      };
      if (specOcpus.trim()) body.ocpus = Number(specOcpus);
      if (specMemory.trim()) body.memoryInGBs = Number(specMemory);
      const response = await apiFetch(`/api/instances/${encodeURIComponent(settingsTarget.id)}/spec`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("規格已更新（OCI 幾分鐘內生效）");
      setSettingsTarget(null);
      await loadInstances(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新規格失敗");
    } finally {
      setSettingsPending(false);
    }
  }

  // 改顯示名稱
  async function submitRename() {
    if (!settingsTarget) return;
    setSettingsPending(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(settingsTarget.id)}/name`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: settingsTarget.region || undefined,
          name: renameValue.trim(),
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("名稱已更新");
      setSettingsTarget(null);
      await loadInstances(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新名稱失敗");
    } finally {
      setSettingsPending(false);
    }
  }

  // 透過 Cloud Agent 重置 root 密碼（SSE）
  async function submitRootPassword() {
    if (!settingsTarget) return;
    setSettingsPending(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(settingsTarget.id)}/root-password`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: settingsTarget.region || undefined,
          password: rootPassword,
        }),
      });
      await readDeploymentStream(response, {
        stageLabels: OPERATION_STAGE_LABELS,
        onProgress: message => toast.success(message),
      });
      toast.success("root 密碼已更新");
      setSettingsTarget(null);
      setRootPassword("");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "重置 root 密碼失敗");
    } finally {
      setSettingsPending(false);
    }
  }

  // 關閉 IPv6（刪除 VNIC 全部 IPv6 位址）
  async function submitDisableIpv6() {
    if (!settingsTarget) return;
    setSettingsPending(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(settingsTarget.id)}/ipv6`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, region: settingsTarget.region || undefined }),
      });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ removed: number }>(response);
      toast.success(payload.removed > 0 ? `已移除 ${payload.removed} 個 IPv6 位址` : "沒有可移除的 IPv6 位址");
      setSettingsTarget(null);
      await loadInstances(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "關閉 IPv6 失敗");
    } finally {
      setSettingsPending(false);
    }
  }

  // 載入目前區域的 OCI 官方網段清單
  async function loadCidrSuggestions() {
    const targetRegion = operation?.instance.region || regionFilter || region || selectedAccount?.region || "";
    if (!targetRegion) {
      toastDanger("無法判定區域，請先選擇區域");
      return;
    }
    setCidrsLoading(true);
    try {
      const response = await apiFetch(`/api/instances/oci-cidrs?region=${encodeURIComponent(targetRegion)}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ cidrs: string[] }>(response);
      setCidrSuggestions(payload.cidrs);
      if (payload.cidrs.length === 0) {
        toastDanger("此區域沒有可用的官方網段資料");
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入網段清單失敗");
    } finally {
      setCidrsLoading(false);
    }
  }

  // 終止執行個體（Phase 2）
  async function submitTerminate() {
    if (!terminatingInstance) return;
    setTerminating(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(terminatingInstance.id)}`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, preserveBootVolume, region: terminatingInstance.region || undefined }),
      });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ targetStates: string[], message: string }>(response);
      toast.success(payload.message || "終止指令已送出");
      const targetId = terminatingInstance.id;
      const targetRegion = terminatingInstance.region;
      setTerminatingInstance(null);
      setPollingIds(previous => new Set(previous).add(targetId));
      pollInstanceStatus(targetId, payload.targetStates, 0, targetRegion);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "終止執行個體失敗");
    } finally {
      setTerminating(false);
    }
  }

  // 儲存別名與備註（Phase 2）
  async function submitSaveAlias() {
    if (!editingAliasInstance) return;
    setSavingAlias(true);
    try {
      const response = await apiFetch(`/api/instances/${encodeURIComponent(editingAliasInstance.id)}/alias`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ alias: aliasValue, notes: notesValue }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("別名已更新");
      setEditingAliasInstance(null);
      await loadInstances(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存別名失敗");
    } finally {
      setSavingAlias(false);
    }
  }

  const runningCount = instances.filter(row => row.lifecycleState === "RUNNING").length;
  const stoppedCount = instances.filter(row => row.lifecycleState === "STOPPED").length;

  const selectedAccount = accounts.find(account => String(account.id) === accountId);
  const busyStates = pollingIds;

  return (
    <div className="flex w-full flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">執行個體</h2>
          <p className="text-sm text-muted">
            {selectedAccount
              ? (!regionFilter && subscribedRegions.length > 1
                  ? `快取清單 · 全部已訂閱區域（共 ${subscribedRegions.length} 區）`
                  : `快取清單 · ${ociRegionLabel(regionFilter || region || selectedAccount.region)}`)
              : "快取列出 compartment 內的執行個體"}
            {cachedAt ? ` · 同步於 ${new Date(cachedAt.replace(" ", "T") + "Z").toLocaleString("zh-TW")}` : ""}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Link href={`/oci/instances/new${accountId ? `?account_id=${encodeURIComponent(accountId)}` : ""}${accountId && regionFilter ? `&region=${encodeURIComponent(regionFilter)}` : ""}`}>
            <Button size="sm" variant="secondary">
              <Plus aria-hidden size={16} />
              新增執行個體
            </Button>
          </Link>
          <div className="w-48">
            <CustomSelect
              value={accountId}
              placeholder="選擇 OCI 帳號"
              options={accounts.map(account => ({
                value: String(account.id),
                label: account.name,
              }))}
              onChange={async val => {
                pollTimersRef.current.forEach(timer => window.clearTimeout(timer));
                pollTimersRef.current.clear();
                pollingIdsRef.current.clear();
                setPollingIds(new Set());
                setAccountId(val);
                setRegionFilter("");
                regionFilterRef.current = "";
                await loadSubscribedRegions(val);
                await loadInstances(val, null, "");
              }}
            />
          </div>
          {subscribedRegions.length > 1 ? (
            <div className="w-44">
              <CustomSelect
                value={regionFilter}
                placeholder="全部區域"
                options={[
                  { value: "", label: "全部區域" },
                  ...subscribedRegions.map(item => ({ value: item, label: ociRegionLabel(item) })),
                ]}
                onChange={val => {
                  setRegionFilter(val);
                  regionFilterRef.current = val;
                  void loadInstances(accountId, null, val);
                }}
              />
            </div>
          ) : null}
          <Button size="sm" isDisabled={loading} onPress={() => loadInstances(accountId, null, null, true)}>
            {loading ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
            從 OCI 重新整理
          </Button>
        </div>
      </div>

      {accounts.length === 0 && !loading ? (
        <Card>
          <Card.Content className="grid gap-2 p-8 text-center">
            <p className="text-sm text-muted">尚未設定 OCI 帳號。</p>
            <div>
              <a href="/accounts" className="text-sm underline underline-offset-4">前往帳號管理新增</a>
            </div>
          </Card.Content>
        </Card>
      ) : (
        <>
          {/* 狀態統計卡 */}
          <div className="grid grid-cols-3 gap-3">
            <StatCard label="執行中" value={runningCount} tone="primary" />
            <StatCard label="已停止" value={stoppedCount} />
            <StatCard label="總數" value={instances.length} />
          </div>

          <Card>
            <Card.Content className="p-6">
              {loading ? (
                <div className="flex items-center justify-center py-12 text-muted">
                  <Loader2 aria-hidden size={20} className="mr-2 animate-spin" />
                  載入中...
                </div>
              ) : instances.length === 0 ? (
                <div className="py-12 text-center text-sm text-muted">此 compartment 沒有執行個體</div>
              ) : (
                <div className="overflow-x-auto">
                  <NoSsr>
                  <Table.Root>
                    <Table.ScrollContainer>
                      <Table.Content aria-label="執行個體清單" className="min-w-[1500px] table-fixed">
                        <Table.Header>
                          <Table.Column isRowHeader className="w-[220px]">名稱</Table.Column>
                          <Table.Column className="w-[150px]">OCID</Table.Column>
                          <Table.Column className="w-[170px]">Shape</Table.Column>
                          <Table.Column className="w-[200px]">AD</Table.Column>
                          <Table.Column className="w-[90px]">狀態</Table.Column>
                          <Table.Column className="w-[130px]">公網 IP</Table.Column>
                          <Table.Column className="w-[210px]">IPv6</Table.Column>
                          <Table.Column className="w-[380px]">操作</Table.Column>
                        </Table.Header>
                        <Table.Body>
                          {instances.map(row => {
                            const busy = busyStates.has(row.id) || isTransitionState(row.lifecycleState);
                            const running = row.lifecycleState === "RUNNING";
                            return (
                              <Table.Row id={row.id} key={row.id}>
                                <Table.Cell className="overflow-hidden">
                                  <div className="flex min-w-0 items-center gap-1.5">
                                    <div className="min-w-0 flex-1">
                                      <div className="flex min-w-0 items-center gap-1.5">
                                        {/* 點名稱即複製（與公網 IP 一致的互動） */}
                                        <button
                                          type="button"
                                          className="min-w-0 flex-1 truncate text-left font-medium hover:text-[var(--accent)]"
                                          title={`點擊複製：${row.alias || row.displayName || "（未命名）"}`}
                                          onClick={() => copyText(row.alias || row.displayName || "")}
                                        >
                                          {row.alias || row.displayName || "（未命名）"}
                                        </button>
                                        {row.alias ? (
                                          <span className="shrink-0 truncate rounded bg-default px-1.5 py-0.5 text-[10px] text-muted" title={row.displayName}>
                                            {row.displayName}
                                          </span>
                                        ) : null}
                                      </div>
                                      {row.notes ? <p className="truncate text-[11px] text-muted" title={row.notes}>{row.notes}</p> : null}
                                    </div>
                                    <button
                                      type="button"
                                      className="shrink-0 text-muted hover:text-foreground"
                                      title="修改別名與備註"
                                      onClick={() => {
                                        setEditingAliasInstance(row);
                                        setAliasValue(row.alias || "");
                                        setNotesValue(row.notes || "");
                                      }}
                                    >
                                      <Tag size={12} />
                                    </button>
                                  </div>
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  <button
                                    type="button"
                                    title={`點擊複製：${row.id}`}
                                    className="flex w-full min-w-0 items-center gap-1 font-mono text-xs text-muted hover:text-foreground"
                                    onClick={() => copyText(row.id)}
                                  >
                                    <span className="min-w-0 flex-1 truncate">{truncateOcid(row.id, 24, 0)}</span>
                                    <Copy aria-hidden size={12} className="shrink-0" />
                                  </button>
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  <span className="block max-w-full truncate text-xs" title={row.shape || undefined}>{row.shape || "—"}</span>
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  <div className="min-w-0">
                                    <span className="block max-w-full truncate text-xs" title={row.availabilityDomain || undefined}>
                                      {row.availabilityDomain || "—"}
                                    </span>
                                    {row.region ? (
                                      <span className="block truncate text-[11px] text-muted" title={ociRegionLabel(row.region)}>
                                        {ociRegionLabel(row.region)}
                                      </span>
                                    ) : null}
                                  </div>
                                </Table.Cell>
                                <Table.Cell>
                                  <Chip variant={running ? "primary" : row.lifecycleState === "STOPPED" ? "soft" : "secondary"}>
                                    {busy ? <Loader2 aria-hidden size={10} className="mr-1 animate-spin" /> : null}
                                    {lifecycleLabel(row.lifecycleState)}
                                  </Chip>
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  {row.publicIp ? (
                                    <button
                                      type="button"
                                      title={`點擊複製：${row.publicIp}`}
                                      className="block max-w-full truncate font-mono text-xs text-muted hover:text-foreground"
                                      onClick={() => copyText(row.publicIp!)}
                                    >
                                      {row.publicIp}
                                    </button>
                                  ) : (
                                    <span className="text-muted">—</span>
                                  )}
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  {row.ipv6Address ? (
                                    <button
                                      type="button"
                                      title={`點擊複製：${row.ipv6Address}`}
                                      className="block max-w-full truncate font-mono text-xs text-muted hover:text-foreground"
                                      onClick={() => copyText(row.ipv6Address!)}
                                    >
                                      {row.ipv6Address}
                                    </button>
                                  ) : (
                                    <span className="text-muted">—</span>
                                  )}
                                </Table.Cell>
                                <Table.Cell className="overflow-hidden">
                                  {/* 操作按鈕樣式與 AWS 機器表一致：文字按鈕、
                                      依狀態顯示（關機狀態只顯示「開機」），細節
                                      操作以圖示輔助但一律帶文字。 */}
                                  <div className="flex flex-nowrap items-center gap-1">
                                    <Button
                                      size="sm"
                                      variant="ghost"
                                      aria-label="重新整理狀態"
                                      isDisabled={busy || refreshingIds.has(row.id)}
                                      onPress={() => void refreshInstanceRow(row)}
                                    >
                                      <RefreshCw aria-hidden size={14} className={refreshingIds.has(row.id) ? "animate-spin" : ""} />
                                    </Button>
                                    {running ? (
                                      <>
                                        <Button
                                          size="sm"
                                          variant="secondary"
                                          isDisabled={busy}
                                          onPress={() => setPendingPower({ instance: row, action: "reboot" })}
                                        >
                                          重啟
                                        </Button>
                                        <Button
                                          size="sm"
                                          variant="secondary"
                                          isDisabled={busy}
                                          onPress={() => setOperation({ kind: "reboot-ip", instance: row })}
                                        >
                                          更換 IP
                                        </Button>
                                        <Button
                                          size="sm"
                                          variant="secondary"
                                          isDisabled={busy}
                                          onPress={() => setOperation({ kind: "rotate-ipv6", instance: row })}
                                        >
                                          IPv6
                                        </Button>
                                        <Button
                                          size="sm"
                                          variant="secondary"
                                          isDisabled={busy}
                                          onPress={() => { setStopForce(false); setPendingPower({ instance: row, action: "stop" }); }}
                                        >
                                          關閉
                                        </Button>
                                      </>
                                    ) : (
                                      <Button
                                        size="sm"
                                        variant="secondary"
                                        isDisabled={busy || row.lifecycleState === "TERMINATED" || row.lifecycleState === "TERMINATING"}
                                        onPress={() => setPendingPower({ instance: row, action: "start" })}
                                      >
                                        啟動
                                      </Button>
                                    )}
                                    <Button
                                      size="sm"
                                      variant="secondary"
                                      isDisabled={busy}
                                      onPress={() => setOperation({ kind: "firewall", instance: row })}
                                    >
                                      開防火牆
                                    </Button>
                                    <Button
                                      size="sm"
                                      variant="secondary"
                                      isDisabled={busy || !running}
                                      onPress={() => setOperation({ kind: "host-firewall", instance: row })}
                                    >
                                      主機防火牆
                                    </Button>
                                    <Button
                                      size="sm"
                                      variant="secondary"
                                      isDisabled={busy || row.lifecycleState === "TERMINATED" || row.lifecycleState === "TERMINATING"}
                                      onPress={() => openSettings(row)}
                                    >
                                      設定
                                    </Button>
                                    <Button
                                      size="sm"
                                      variant="danger"
                                      isDisabled={busy || row.lifecycleState === "TERMINATED" || row.lifecycleState === "TERMINATING"}
                                      onPress={() => {
                                        setTerminatingInstance(row);
                                        setPreserveBootVolume(true);
                                      }}
                                    >
                                      終止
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
                </div>
              )}
              {nextPage ? (
                <div className="mt-4 flex justify-end">
                  <Button size="sm" variant="secondary" isDisabled={loading} onPress={() => loadInstances(accountId, nextPage)}>
                    下一頁
                  </Button>
                </div>
              ) : null}
            </Card.Content>
          </Card>
        </>
      )}

      {/* 開機／關機／重啟確認 */}
      <ConfirmDialog
        open={pendingPower !== null}
        onOpenChange={open => { if (!open) { setPendingPower(null); setStopForce(false); setForceReboot(false); } }}
        title={powerDialogTitle(pendingPower?.action)}
        confirmLabel="確認執行"
        pending={powerSubmitting}
        onConfirm={submitPowerAction}
      >
        {pendingPower ? (
          <div className="grid gap-2 text-sm">
            <p>對「{pendingPower.instance.displayName || "（未命名）"}」執行{powerDialogTitle(pendingPower.action)}？</p>
            {pendingPower.action === "stop" ? (
              <div className="flex items-center justify-between rounded-md border border-danger/40 bg-danger/10 p-3">
                <div className="space-y-0.5 pr-2">
                  <Label htmlFor="force-stop-switch" className="text-sm font-medium text-danger cursor-pointer">強制關機（STOP）</Label>
                  <p className="text-xs text-danger/80">略過作業系統關機程序，有檔案系統損壞風險</p>
                </div>
                <Switch
                  id="force-stop-switch"
                  checked={stopForce}
                  onCheckedChange={setStopForce}
                />
              </div>
            ) : null}
            {pendingPower.action === "reboot" ? (
              <div className="flex items-center justify-between rounded-md border border-divider p-3">
                <div className="space-y-0.5 pr-2">
                  <Label htmlFor="force-reboot-switch" className="text-sm font-medium cursor-pointer">強制重啟（RESET）</Label>
                  <p className="text-xs text-muted">
                    優雅重啟（SOFTRESET）無反應時使用；相當於斷電重啟，未寫入磁碟的資料可能遺失
                  </p>
                </div>
                <Switch
                  id="force-reboot-switch"
                  checked={forceReboot}
                  onCheckedChange={setForceReboot}
                />
              </div>
            ) : null}
          </div>
        ) : null}
      </ConfirmDialog>

      {/* 換 IP／IPv6／防火牆／主機清理確認 */}
      <ConfirmDialog
        open={operation !== null}
        onOpenChange={open => { if (!open && !operationRunning) setOperation(null); }}
        title={operationTitle(operation?.kind)}
        confirmLabel="開始操作"
        pending={operationRunning}
        onConfirm={runOperation}
      >
        {operation ? (
          <div className="grid gap-4">
            <OperationWarning
              kind={operation.kind}
              cleanHost={cleanHost}
              setCleanHost={setCleanHost}
              isInstanceRunning={operation.instance.lifecycleState === "RUNNING"}
            />
            {operation.kind === "reboot-ip" ? (
              <div className="grid gap-4 border-t border-divider pt-4">
                <div className="grid gap-2">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-xs font-medium">目標網段（可選）</p>
                    <Button size="sm" variant="ghost" isDisabled={cidrsLoading} onPress={() => void loadCidrSuggestions()}>
                      {cidrsLoading ? <Loader2 aria-hidden size={12} className="animate-spin" /> : null}
                      載入此區域網段
                    </Button>
                  </div>
                  <div className="flex gap-2">
                    <Input
                      value={cidrInput}
                      placeholder="例：203.0.113.0/24"
                      onChange={event => setCidrInput(event.target.value)}
                      onKeyDown={event => {
                        if (event.key === "Enter") {
                          event.preventDefault();
                          const value = cidrInput.trim();
                          if (value && !cidrList.includes(value) && cidrList.length < 10) {
                            setCidrList(prev => [...prev, value]);
                            setCidrInput("");
                          }
                        }
                      }}
                    />
                    <Button
                      size="sm"
                      variant="secondary"
                      isDisabled={!cidrInput.trim() || cidrList.length >= 10}
                      onPress={() => {
                        const value = cidrInput.trim();
                        if (!value || cidrList.includes(value) || cidrList.length >= 10) return;
                        setCidrList(prev => [...prev, value]);
                        setCidrInput("");
                      }}
                    >
                      加入
                    </Button>
                  </div>
                  {cidrList.length > 0 ? (
                    <div className="flex flex-wrap gap-1.5">
                      {cidrList.map(cidr => (
                        <button
                          key={cidr}
                          type="button"
                          className="rounded-full border border-divider px-2 py-0.5 font-mono text-[11px] text-muted hover:border-danger hover:text-danger"
                          onClick={() => setCidrList(prev => prev.filter(item => item !== cidr))}
                        >
                          {cidr} ✕
                        </button>
                      ))}
                    </div>
                  ) : null}
                  {cidrSuggestions.length > 0 ? (
                    <div className="max-h-32 overflow-y-auto rounded-md border border-divider p-2">
                      <div className="flex flex-wrap gap-1">
                        {cidrSuggestions
                          .filter(cidr => !cidrList.includes(cidr))
                          .slice(0, 60)
                          .map(cidr => (
                            <button
                              key={cidr}
                              type="button"
                              className="rounded border border-divider px-1.5 py-0.5 font-mono text-[11px] text-muted hover:border-accent hover:text-foreground"
                              onClick={() => setCidrList(prev => (prev.length >= 10 || prev.includes(cidr) ? prev : [...prev, cidr]))}
                            >
                              {cidr}
                            </button>
                          ))}
                      </div>
                    </div>
                  ) : null}
                  <p className="text-[11px] text-muted">
                    不選則完全隨機；選了會反覆重建 IP 至多 8 次，直到落在任一網段內。
                  </p>
                </div>
                <div className="grid gap-2">
                  <p className="text-xs font-medium">同步 Cloudflare DNS（可選）</p>
                  <Input
                    value={dnsRecord}
                    placeholder="完整 FQDN，例：host.example.com"
                    onChange={event => setDnsRecord(event.target.value)}
                  />
                  <div className="flex items-center justify-between rounded-md border border-divider p-3">
                    <div className="space-y-0.5">
                      <Label htmlFor="dns-proxied-switch" className="text-sm font-medium cursor-pointer">開啟 Cloudflare 代理（橙色雲朵）</Label>
                      <p className="text-xs text-muted">關閉時為 DNS-only、TTL 60；域名需先在「設定 → DDNS」登錄</p>
                    </div>
                    <Switch
                      id="dns-proxied-switch"
                      checked={dnsProxied}
                      onCheckedChange={setDnsProxied}
                    />
                  </div>
                </div>
              </div>
            ) : null}
          </div>
        ) : null}
      </ConfirmDialog>

      {/* 終止執行個體確認（Phase 2） */}
      <ConfirmDialog
        open={terminatingInstance !== null}
        onOpenChange={open => { if (!open && !terminating) setTerminatingInstance(null); }}
        title={`終止執行個體：${terminatingInstance?.displayName || ""}`}
        confirmLabel="確認終止（不可逆）"
        pending={terminating}
        onConfirm={submitTerminate}
      >
        <div className="grid gap-3 text-sm">
          <p className="text-danger font-semibold">
            警告：此操作將永久銷毀此執行個體，該主機將進入 TERMINATING 狀態！
          </p>
          <div className="flex items-center justify-between rounded-md border border-divider bg-surface-secondary/50 p-3">
            <div className="space-y-0.5 pr-3">
              <Label htmlFor="preserve-boot-volume-switch" className="text-sm font-medium text-foreground cursor-pointer">
                保留開機磁碟 (preserveBootVolume)
              </Label>
              <p className="text-muted text-xs">
                啟用後將保留該主機的開機磁碟區（Boot Volume），後續可用於掛載或建立新機器；關閉則開機磁碟一併被永久刪除。
              </p>
            </div>
            <Switch
              id="preserve-boot-volume-switch"
              checked={preserveBootVolume}
              onCheckedChange={setPreserveBootVolume}
            />
          </div>
        </div>
      </ConfirmDialog>

      {/* 自訂別名與備註對話框（Phase 2） */}
      <ConfirmDialog
        open={editingAliasInstance !== null}
        onOpenChange={open => { if (!open) setEditingAliasInstance(null); }}
        title="自訂主機別名與備註"
        confirmLabel="儲存設定"
        pending={savingAlias}
        onConfirm={submitSaveAlias}
      >
        <div className="grid gap-3 text-sm">
          <div>
            <label htmlFor="alias-input" className="text-xs font-medium">主機別名（Alias）</label>
            <Input
              id="alias-input"
              placeholder="例：個人網站伺服器"
              value={aliasValue}
              onChange={event => setAliasValue(event.target.value)}
              className="mt-1"
            />
            <p className="mt-1 text-[11px] text-muted">留空儲存可清除自訂別名，改還原為 OCI 原生名稱。</p>
          </div>
          <div>
            <label htmlFor="notes-input" className="text-xs font-medium">備註說明（選填）</label>
            <Input
              id="notes-input"
              placeholder="例：部署在 ap-tokyo-1，包含 Nginx 與 Docker"
              value={notesValue}
              onChange={event => setNotesValue(event.target.value)}
              className="mt-1"
            />
          </div>
        </div>
      </ConfirmDialog>

      {/* 更多設定：改規格／改名／root 密碼／關閉 IPv6 */}
      <ConfirmDialog
        open={settingsTarget !== null}
        onOpenChange={open => { if (!open && !settingsPending) setSettingsTarget(null); }}
        title={`執行個體設定：${settingsTarget?.displayName || ""}`}
        confirmLabel={
          settingsTab === "spec" ? "儲存規格"
            : settingsTab === "rename" ? "儲存名稱"
              : settingsTab === "password" ? "重置密碼"
                : "關閉 IPv6"
        }
        pending={settingsPending}
        danger={settingsTab === "ipv6"}
        onConfirm={() => {
          if (settingsTab === "spec") void submitSpec();
          else if (settingsTab === "rename") void submitRename();
          else if (settingsTab === "password") void submitRootPassword();
          else void submitDisableIpv6();
        }}
      >
        <div className="grid gap-4 text-sm">
          <div className="flex flex-wrap gap-1">
            <Button size="sm" variant={settingsTab === "spec" ? "primary" : "secondary"} onPress={() => setSettingsTab("spec")}>
              修改規格
            </Button>
            <Button size="sm" variant={settingsTab === "rename" ? "primary" : "secondary"} onPress={() => setSettingsTab("rename")}>
              修改名稱
            </Button>
            <Button size="sm" variant={settingsTab === "password" ? "primary" : "secondary"} onPress={() => setSettingsTab("password")}>
              root 密碼
            </Button>
            <Button size="sm" variant={settingsTab === "ipv6" ? "primary" : "secondary"} onPress={() => setSettingsTab("ipv6")}>
              關閉 IPv6
            </Button>
          </div>

          {settingsTab === "spec" ? (
            <div className="grid gap-3">
              <p className="text-xs text-muted">
                目前 shape：<span className="font-mono">{settingsTarget?.shape || "—"}</span>。
                只有 Flex shape 可調整 OCPU／記憶體；固定規格（如 E2.1.Micro）不支援。
              </p>
              <div className="grid grid-cols-2 gap-3">
                <div className="grid gap-1">
                  <Label htmlFor="spec-ocpus">OCPU</Label>
                  <Input
                    id="spec-ocpus"
                    type="number"
                    min={1}
                    max={64}
                    value={specOcpus}
                    placeholder="留空維持現值"
                    onChange={event => setSpecOcpus(event.target.value)}
                  />
                </div>
                <div className="grid gap-1">
                  <Label htmlFor="spec-memory">記憶體（GB）</Label>
                  <Input
                    id="spec-memory"
                    type="number"
                    min={1}
                    max={1024}
                    value={specMemory}
                    placeholder="留空維持現值"
                    onChange={event => setSpecMemory(event.target.value)}
                  />
                </div>
              </div>
              <p className="text-[11px] text-muted">
                A1.Flex 免費額度上限 4 OCPU／24GB；變更由 OCI 於幾分鐘內套用，可能觸發重啟。
              </p>
            </div>
          ) : null}

          {settingsTab === "rename" ? (
            <div className="grid gap-3">
              <div className="grid gap-1">
                <Label htmlFor="rename-input">顯示名稱（OCI displayName）</Label>
                <Input
                  id="rename-input"
                  value={renameValue}
                  maxLength={255}
                  onChange={event => setRenameValue(event.target.value)}
                />
              </div>
              <p className="text-[11px] text-muted">這會修改 OCI 端的執行個體名稱；D1 的自訂別名不受影響。</p>
            </div>
          ) : null}

          {settingsTab === "password" ? (
            <div className="grid gap-3">
              <div className="grid gap-1">
                <Label htmlFor="root-password-input">新的 root 密碼</Label>
                <Input
                  id="root-password-input"
                  type="password"
                  value={rootPassword}
                  placeholder="8-64 字元"
                  onChange={event => setRootPassword(event.target.value)}
                />
              </div>
              <p className="rounded-md border border-warning/40 bg-warning/10 p-3 text-xs text-warning">
                透過 Oracle Cloud Agent（Run Command）於主機執行 chpasswd 並啟用 SSH 密碼登入；
                執行個體必須為 RUNNING 且已啟用 Run Command 外掛。密碼不會寫入資料庫或日誌。
              </p>
            </div>
          ) : null}

          {settingsTab === "ipv6" ? (
            <div className="grid gap-3">
              <p>刪除此執行個體主要 VNIC 的全部 IPv6 位址。</p>
              <p className="rounded-md border border-danger/40 bg-danger/10 p-3 text-xs text-danger">
                使用中的 IPv6 連線會中斷；VCN／子網的 IPv6 CIDR 不受影響，公網 IPv4 也不受影響。
              </p>
            </div>
          ) : null}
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

function powerDialogTitle(action: PendingPowerAction | undefined) {
  switch (action) {
    case "start": return "開機";
    case "stop": return "關機";
    case "force-stop": return "強制關機";
    case "reboot": return "重啟";
    case "force-reboot": return "強制重啟";
    default: return "電源操作";
  }
}

function operationTitle(kind: PendingOperation["kind"] | undefined) {
  switch (kind) {
    case "reboot-ip": return "更換公網 IP";
    case "ipv6": return "一鍵加 IPv6";
    case "rotate-ipv6": return "一鍵換 IPv6";
    case "firewall": return "一鍵開防火牆";
    case "host-firewall": return "清理主機防火牆 (iptables)";
    default: return "操作確認";
  }
}

function OperationWarning({
  kind,
  cleanHost,
  setCleanHost,
  isInstanceRunning,
}: {
  kind: PendingOperation["kind"]
  cleanHost: boolean
  setCleanHost: (val: boolean) => void
  isInstanceRunning: boolean
}) {
  if (kind === "reboot-ip") {
    return (
      <div className="grid gap-2 text-sm">
        <p>刪除目前的臨時公網 IP 並配置新 IP，位址會立即改變。</p>
        <p className="text-xs text-muted">Reserved Public IP 不受影響（偵測到時將直接拒絕操作）；SSH 等既有連線會中斷。</p>
      </div>
    );
  }
  if (kind === "ipv6") {
    return (
      <div className="grid gap-2 text-sm">
        <p>將完整開通 IPv6：VCN /56 → 子網 /64 → ::/0 路由 → 安全清單 → VNIC 指派。</p>
        <p className="rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-xs">
          注意：IPv6 於 VCN／子網層級開通後即無法關閉。
        </p>
      </div>
    );
  }
  if (kind === "rotate-ipv6") {
    return (
      <div className="grid gap-2 text-sm">
        <p>刪除 VNIC 現有的 IPv6 位址並重新指派（Oracle 自子網 /64 選新址），不需重開機。</p>
        <p className="text-xs text-muted">若執行個體尚未指派 IPv6，將自動執行完整開通流程（等同「一鍵加 IPv6」）。使用中的 IPv6 連線會中斷。</p>
      </div>
    );
  }
  if (kind === "host-firewall") {
    return (
      <div className="grid gap-2 text-sm">
        <p>
          透過 <strong>Oracle Cloud Agent（Run Command API）</strong>向執行個體發送指令，
          自動註解 Ubuntu（<code>/etc/iptables/rules.v4 & rules.v6</code>）或 Oracle Linux 預設阻擋其他埠的 REJECT 鏈。
        </p>
        <p className="text-xs text-muted">
          本指令安全執行，絕不沖刷（flush）iSCSI 開機磁碟及系統核心規則；執行個體必須處於 <strong>RUNNING</strong> 開機狀態且已啟用 Cloud Agent。
        </p>
      </div>
    );
  }
  return (
    <div className="grid gap-3 text-sm">
      <p>將對子網的預設安全清單全開入站（TCP／UDP／ICMP，v4+v6）與出站；已存在相同規則時自動跳過。</p>
      <div className="flex items-center justify-between rounded-md border border-divider bg-surface-secondary/50 p-3">
        <div className="space-y-0.5 pr-3">
          <Label htmlFor="clean-host-switch" className="text-sm font-medium text-foreground cursor-pointer">
            同步清理主機層 iptables（OCI Cloud Agent）
          </Label>
          <p className="text-muted text-xs">
            自動透過 Cloud Agent 註解 Ubuntu／Oracle Linux 出廠預設擋掉 22 以外埠的 REJECT 規則。
          </p>
          {!isInstanceRunning && (
            <p className="text-warning text-xs mt-1">注意：目前主機非開機狀態，將僅處理雲層規則。</p>
          )}
        </div>
        <Switch
          id="clean-host-switch"
          checked={cleanHost}
          onCheckedChange={setCleanHost}
        />
      </div>
    </div>
  );
}
