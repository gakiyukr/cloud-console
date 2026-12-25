"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { Loader2, Plus, RefreshCw, Shield, Trash2 } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CustomSelect } from "@/components/ui/select";
import { Label } from "@/components/ui/label";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { KNOWN_PROTOCOLS, normalizeProtocol } from "@/lib/security-group-protocol.js";
import { regionLabel } from "@/lib/regions";

type Direction = "ingress" | "egress";
type TargetType = "ipv4" | "ipv6" | "prefix-list" | "security-group";

interface AwsAccountOption {
  id: number
  name: string
  enabled: boolean
  isDefault: boolean
}

interface SelectOption {
  value: string
  label: string
}

interface SecurityGroupRule {
  ruleId: string
  direction: Direction
  protocol: string
  fromPort: number | null
  toPort: number | null
  targetType: TargetType
  target: string
  ownerId: string
  description: string
}

interface SecurityGroup {
  groupId: string
  name: string
  description: string
  vpcId: string
  isDefault: boolean
  rules: SecurityGroupRule[]
}

interface AwsNetworkInterface {
  networkInterfaceId: string
  vpcId: string
  subnetId: string
  instanceId: string
  description: string
  status: string
  requesterManaged: boolean
  interfaceType: string
  deviceIndex: number | null
  groups: Array<{ id: string, name: string }>
}

interface RuleDraft {
  groupId: string
  direction: Direction
  ruleId: string | null
  targetType: TargetType
  protocol: string
  customProtocol: string
  fromPort: string
  toPort: string
  target: string
  ownerId: string
  description: string
}


function effectiveProtocol(draft: RuleDraft) {
  if (draft.protocol === "custom") return normalizeProtocol(draft.customProtocol);
  return normalizeProtocol(draft.protocol);
}

function protocolLabel(protocol: string) {
  const labels: Record<string, string> = {
    "-1": "全部協定",
    all: "全部協定",
    "1": "ICMP",
    "6": "TCP",
    "17": "UDP",
    "58": "ICMPv6",
    tcp: "TCP",
    udp: "UDP",
    icmp: "ICMP",
    icmpv6: "ICMPv6",
  };
  return labels[protocol.toLowerCase()] || `協定 ${protocol}`;
}

function rulePortText(rule: SecurityGroupRule) {
  const protocol = normalizeProtocol(rule.protocol);
  if (protocol === "tcp" || protocol === "udp") {
    if (rule.fromPort === null || rule.toPort === null) return "全部埠";
    return rule.fromPort === rule.toPort ? String(rule.fromPort) : `${rule.fromPort}–${rule.toPort}`;
  }
  if (protocol === "icmp" || protocol === "icmpv6") {
    if (rule.fromPort === null || rule.toPort === null) return "全部類型／代碼";
    return `${rule.fromPort}/${rule.toPort}`;
  }
  return "—";
}

function targetLabel(rule: SecurityGroupRule) {
  if (rule.targetType === "security-group") {
    return rule.ownerId ? `${rule.target}（帳號 ${rule.ownerId}）` : rule.target;
  }
  if (rule.targetType === "prefix-list") return `Prefix List ${rule.target}`;
  return rule.target || "—";
}

export default function SecurityGroupsPage() {
  const [accounts, setAccounts] = useState<AwsAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [regions, setRegions] = useState<string[]>([]);
  const [region, setRegion] = useState("");
  const [vpcs, setVpcs] = useState<SelectOption[]>([]);
  const [vpcId, setVpcId] = useState("");
  const [groups, setGroups] = useState<SecurityGroup[]>([]);
  const [networkInterfaces, setNetworkInterfaces] = useState<AwsNetworkInterface[]>([]);
  const [interfaceSelections, setInterfaceSelections] = useState<Record<string, string[]>>({});
  const [loadingInterfaces, setLoadingInterfaces] = useState(false);
  const [interfaceToSave, setInterfaceToSave] = useState<AwsNetworkInterface | null>(null);
  const [savingInterfaceId, setSavingInterfaceId] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [expandedGroupId, setExpandedGroupId] = useState<string | null>(null);
  const [ruleDraft, setRuleDraft] = useState<RuleDraft | null>(null);
  const [savingRule, setSavingRule] = useState(false);
  const [ruleToDelete, setRuleToDelete] = useState<{ group: SecurityGroup, rule: SecurityGroupRule } | null>(null);
  const [deletingRule, setDeletingRule] = useState(false);
  const [groupToDelete, setGroupToDelete] = useState<SecurityGroup | null>(null);
  const [deletingGroup, setDeletingGroup] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [newGroupName, setNewGroupName] = useState("");
  const [newGroupDescription, setNewGroupDescription] = useState("");
  const [newGroupVpcId, setNewGroupVpcId] = useState("");
  const [creatingGroup, setCreatingGroup] = useState(false);

  // 快速切換帳號／Region／VPC 時，較慢的舊回應會蓋掉新選擇；以遞增序號
  // 只讓最新一次請求寫入 state，selectionRequestId 則中止過期的切換流程。
  const regionsRequestId = useRef(0);
  const vpcsRequestId = useRef(0);
  const groupsRequestId = useRef(0);
  const interfacesRequestId = useRef(0);
  const selectionRequestId = useRef(0);

  const loadRegions = useCallback(async (targetAccountId: string) => {
    const requestId = ++regionsRequestId.current;
    if (!targetAccountId) {
      setRegions([]);
      return [];
    }
    const response = await apiFetch(`/api/accounts/${encodeURIComponent(targetAccountId)}/regions/cache?platform=ec2`);
    if (!response.ok) throw new Error(await readError(response));
    const payload = await readJson<{ regions?: string[] }>(response);
    const items = Array.isArray(payload.regions) ? payload.regions : [];
    if (requestId === regionsRequestId.current) setRegions(items);
    return items;
  }, []);

  const loadVpcs = useCallback(async (targetAccountId: string, targetRegion: string) => {
    const requestId = ++vpcsRequestId.current;
    if (!targetAccountId || !targetRegion) {
      setVpcs([]);
      return [];
    }
    const query = new URLSearchParams({ account_id: targetAccountId, region: targetRegion });
    const response = await apiFetch(`/api/ec2/vpcs?${query.toString()}`);
    if (!response.ok) throw new Error(await readError(response));
    const payload = await readJson<{ vpcs?: SelectOption[] }>(response);
    const items = Array.isArray(payload.vpcs) ? payload.vpcs : [];
    if (requestId === vpcsRequestId.current) setVpcs(items);
    return items;
  }, []);

  const loadGroups = useCallback(async (targetAccountId: string, targetRegion: string, targetVpcId: string, isRefresh = false) => {
    const requestId = ++groupsRequestId.current;
    if (!targetAccountId || !targetRegion) {
      setGroups([]);
      setLoading(false);
      setRefreshing(false);
      return;
    }
    if (isRefresh) setRefreshing(true);
    else setLoading(true);
    try {
      const query = new URLSearchParams({ account_id: targetAccountId, region: targetRegion });
      if (targetVpcId) query.set("vpc_id", targetVpcId);
      const response = await apiFetch(`/api/ec2/security-groups?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ groups?: SecurityGroup[] }>(response);
      const items = (Array.isArray(payload.groups) ? payload.groups : []).map(group => ({
        ...group,
        rules: Array.isArray(group.rules) ? group.rules : [],
      }));
      if (requestId !== groupsRequestId.current) return;
      setGroups(items);
      setExpandedGroupId(current => current && items.some(group => group.groupId === current) ? current : null);
    } catch (error) {
      if (requestId !== groupsRequestId.current) return;
      setGroups([]);
      setExpandedGroupId(null);
      toastDanger(error instanceof Error ? error.message : "載入安全群組失敗");
    } finally {
      if (requestId === groupsRequestId.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, []);

  const loadInterfaces = useCallback(async (targetAccountId: string, targetRegion: string, targetVpcId: string) => {
    const requestId = ++interfacesRequestId.current;
    if (!targetAccountId || !targetRegion || !targetVpcId) {
      setNetworkInterfaces([]);
      setInterfaceSelections({});
      setLoadingInterfaces(false);
      return;
    }
    setLoadingInterfaces(true);
    try {
      const query = new URLSearchParams({ account_id: targetAccountId, region: targetRegion, vpc_id: targetVpcId });
      const response = await apiFetch(`/api/ec2/network-interfaces?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ interfaces?: AwsNetworkInterface[] }>(response);
      const items = (Array.isArray(payload.interfaces) ? payload.interfaces : []).map(item => ({
        ...item,
        groups: Array.isArray(item.groups) ? item.groups : [],
      }));
      if (requestId !== interfacesRequestId.current) return;
      setNetworkInterfaces(items);
      setInterfaceSelections(Object.fromEntries(items.map(item => [item.networkInterfaceId, item.groups.map(group => group.id)])));
    } catch (error) {
      if (requestId !== interfacesRequestId.current) return;
      toastDanger(error instanceof Error ? error.message : "載入網路介面失敗");
      setNetworkInterfaces([]);
      setInterfaceSelections({});
    } finally {
      if (requestId === interfacesRequestId.current) setLoadingInterfaces(false);
    }
  }, []);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      setLoading(true);
      try {
        const response = await apiFetch("/api/accounts");
        if (!response.ok) throw new Error(await readError(response));
        const payload = await readJson<{ accounts?: AwsAccountOption[] }>(response);
        const enabled = (Array.isArray(payload.accounts) ? payload.accounts : []).filter(account => account.enabled);
        if (cancelled) return;
        setAccounts(enabled);
        const first = enabled.find(account => account.isDefault) || enabled[0];
        if (!first) return;
        const accountValue = String(first.id);
        setAccountId(accountValue);
        const availableRegions = await loadRegions(accountValue);
        if (cancelled) return;
        const initialRegion = availableRegions[0] || "";
        setRegion(initialRegion);
        const availableVpcs = await loadVpcs(accountValue, initialRegion);
        if (cancelled) return;
        setNewGroupVpcId(availableVpcs[0]?.value || "");
        await loadGroups(accountValue, initialRegion, "");
      } catch (error) {
        if (!cancelled) toastDanger(error instanceof Error ? error.message : "載入 AWS 網路選項失敗");
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => { cancelled = true; };
  }, [loadGroups, loadRegions, loadVpcs]);

  async function handleAccountChange(value: string) {
    const requestId = ++selectionRequestId.current;
    // 清除資料前先作廢進行中的群組／介面請求，避免它們在清空後才回寫舊資料。
    groupsRequestId.current += 1;
    interfacesRequestId.current += 1;
    setAccountId(value);
    setRegion("");
    setVpcId("");
    setGroups([]);
    setNetworkInterfaces([]);
    setInterfaceSelections({});
    setNewGroupVpcId("");
    setRuleDraft(null);
    setInterfaceToSave(null);
    setExpandedGroupId(null);
    // 舊請求已被作廢，不再負責收尾，這裡直接重置載入狀態。
    setLoading(false);
    setRefreshing(false);
    setLoadingInterfaces(false);
    if (!value) return;
    try {
      const availableRegions = await loadRegions(value);
      if (requestId !== selectionRequestId.current) return;
      const nextRegion = availableRegions[0] || "";
      setRegion(nextRegion);
      const availableVpcs = await loadVpcs(value, nextRegion);
      if (requestId !== selectionRequestId.current) return;
      setNewGroupVpcId(availableVpcs[0]?.value || "");
      await loadGroups(value, nextRegion, "");
    } catch (error) {
      if (requestId !== selectionRequestId.current) return;
      toastDanger(error instanceof Error ? error.message : "切換 AWS 帳號失敗");
    }
  }

  async function handleRegionChange(value: string) {
    const requestId = ++selectionRequestId.current;
    groupsRequestId.current += 1;
    interfacesRequestId.current += 1;
    setRegion(value);
    setVpcId("");
    setGroups([]);
    setNetworkInterfaces([]);
    setInterfaceSelections({});
    setNewGroupVpcId("");
    setRuleDraft(null);
    setInterfaceToSave(null);
    try {
      const availableVpcs = await loadVpcs(accountId, value);
      if (requestId !== selectionRequestId.current) return;
      setNewGroupVpcId(availableVpcs[0]?.value || "");
      await loadGroups(accountId, value, "");
    } catch (error) {
      if (requestId !== selectionRequestId.current) return;
      toastDanger(error instanceof Error ? error.message : "切換 AWS 區域失敗");
    }
  }

  async function handleVpcChange(value: string) {
    ++selectionRequestId.current;
    groupsRequestId.current += 1;
    interfacesRequestId.current += 1;
    setVpcId(value);
    setGroups([]);
    setNetworkInterfaces([]);
    setInterfaceSelections({});
    setExpandedGroupId(null);
    setRuleDraft(null);
    setInterfaceToSave(null);
    await Promise.all([
      loadGroups(accountId, region, value),
      loadInterfaces(accountId, region, value),
    ]);
  }

  function startRuleForm(group: SecurityGroup, direction: Direction, rule?: SecurityGroupRule) {
    const rawProtocol = rule?.protocol || "tcp";
    const protocol = normalizeProtocol(rawProtocol);
    const known = KNOWN_PROTOCOLS.includes(protocol);
    setExpandedGroupId(group.groupId);
    setRuleDraft({
      groupId: group.groupId,
      direction: rule?.direction || direction,
      ruleId: rule?.ruleId || null,
      targetType: rule?.targetType || "ipv4",
      protocol: known ? protocol : "custom",
      customProtocol: known ? "" : rawProtocol,
      fromPort: rule?.fromPort === null || rule?.fromPort === undefined ? "" : String(rule.fromPort),
      toPort: rule?.toPort === null || rule?.toPort === undefined ? "" : String(rule.toPort),
      target: rule?.target || "0.0.0.0/0",
      ownerId: rule?.ownerId || "",
      description: rule?.description || "",
    });
  }

  async function submitRule() {
    if (!ruleDraft) return;
    const protocol = effectiveProtocol(ruleDraft);
    const body: Record<string, unknown> = {
      accountId: Number(accountId),
      region,
      direction: ruleDraft.direction,
      protocol,
      targetType: ruleDraft.targetType,
      target: ruleDraft.target.trim(),
      description: ruleDraft.description.trim(),
    };
    if (ruleDraft.targetType === "security-group" && ruleDraft.ownerId.trim()) {
      body.ownerId = ruleDraft.ownerId.trim();
    }
    if (["tcp", "udp", "icmp", "icmpv6"].includes(protocol)) {
      if (ruleDraft.fromPort !== "") body.fromPort = Number(ruleDraft.fromPort);
      if (ruleDraft.toPort !== "") body.toPort = Number(ruleDraft.toPort);
    }
    if (ruleDraft.ruleId) body.ruleId = ruleDraft.ruleId;
    setSavingRule(true);
    try {
      const response = await apiFetch(`/api/ec2/security-groups/${encodeURIComponent(ruleDraft.groupId)}/rules`, {
        method: ruleDraft.ruleId ? "PATCH" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success(ruleDraft.ruleId ? "安全群組規則已更新" : "安全群組規則已新增");
      setRuleDraft(null);
      await loadGroups(accountId, region, vpcId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存安全群組規則失敗");
    } finally {
      setSavingRule(false);
    }
  }

  async function submitCreateGroup() {
    if (!accountId || !region || !newGroupVpcId || !newGroupName.trim()) {
      toastDanger("請選擇 VPC 並填寫安全群組名稱");
      return;
    }
    if (!newGroupDescription.trim()) {
      toastDanger("請填寫安全群組描述（AWS 建立時必填）");
      return;
    }
    setCreatingGroup(true);
    try {
      const response = await apiFetch("/api/ec2/security-groups", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId: Number(accountId),
          region,
          vpcId: newGroupVpcId,
          name: newGroupName.trim(),
          description: newGroupDescription.trim(),
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("安全群組已建立");
      setCreateOpen(false);
      setNewGroupName("");
      setNewGroupDescription("");
      setVpcId(newGroupVpcId);
      await Promise.all([
        loadGroups(accountId, region, newGroupVpcId),
        loadInterfaces(accountId, region, newGroupVpcId),
      ]);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "建立安全群組失敗");
    } finally {
      setCreatingGroup(false);
    }
  }

  async function submitDeleteGroup() {
    if (!groupToDelete) return;
    setDeletingGroup(true);
    try {
      const response = await apiFetch(`/api/ec2/security-groups/${encodeURIComponent(groupToDelete.groupId)}`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId: Number(accountId), region }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("安全群組已刪除");
      setGroupToDelete(null);
      if (expandedGroupId === groupToDelete.groupId) setExpandedGroupId(null);
      if (ruleDraft?.groupId === groupToDelete.groupId) setRuleDraft(null);
      await loadGroups(accountId, region, vpcId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除安全群組失敗");
    } finally {
      setDeletingGroup(false);
    }
  }

  async function submitDeleteRule() {
    if (!ruleToDelete) return;
    setDeletingRule(true);
    try {
      const response = await apiFetch(`/api/ec2/security-groups/${encodeURIComponent(ruleToDelete.group.groupId)}/rules`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId: Number(accountId),
          region,
          direction: ruleToDelete.rule.direction,
          ruleId: ruleToDelete.rule.ruleId,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("安全群組規則已刪除");
      setRuleToDelete(null);
      await loadGroups(accountId, region, vpcId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除安全群組規則失敗");
    } finally {
      setDeletingRule(false);
    }
  }

  async function submitNetworkInterfaceGroups() {
    if (!interfaceToSave) return;
    const networkInterfaceId = interfaceToSave.networkInterfaceId;
    const groupIds = interfaceSelections[networkInterfaceId] || [];
    if (groupIds.length === 0) {
      toastDanger("每個網路介面至少必須保留一個 Security Group");
      return;
    }
    setSavingInterfaceId(networkInterfaceId);
    try {
      const response = await apiFetch(`/api/ec2/network-interfaces/${encodeURIComponent(networkInterfaceId)}/security-groups`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId: Number(accountId), region, groupIds }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("網路介面的 Security Groups 已更新");
      setInterfaceToSave(null);
      await loadInterfaces(accountId, region, vpcId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新網路介面 Security Groups 失敗");
    } finally {
      setSavingInterfaceId(null);
    }
  }

  const accountOptions = accounts.map(account => ({ value: account.id, label: `${account.name}${account.isDefault ? "（預設）" : ""}` }));
  const regionOptions = regions.map(item => ({ value: item, label: regionLabel(item) }));
  const vpcFilterOptions = [{ value: "", label: "所有 VPC" }, ...vpcs];
  const createVpcOptions = vpcs;
  const currentRuleGroup = groups.find(group => group.groupId === ruleDraft?.groupId) || null;
  const ruleProtocol = ruleDraft ? effectiveProtocol(ruleDraft).toLowerCase() : "";
  const usesPorts = ruleProtocol === "tcp" || ruleProtocol === "udp";
  const usesIcmp = ruleProtocol === "icmp" || ruleProtocol === "icmpv6";

  return (
    <div className="flex w-full flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">AWS 防火牆</h2>
          <p className="text-sm text-muted">管理 EC2 Security Groups 與入站、出站規則</p>
        </div>
        <div className="flex gap-2">
          <Button variant="secondary" size="sm" isDisabled={refreshing || loading || loadingInterfaces || !accountId || !region} onPress={() => void Promise.all([loadGroups(accountId, region, vpcId, true), loadInterfaces(accountId, region, vpcId)])}>
            {refreshing ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
            重新整理
          </Button>
          <Button variant="primary" size="sm" isDisabled={!accountId || !region || vpcs.length === 0} onPress={() => {
            setNewGroupVpcId(vpcId || vpcs[0]?.value || "");
            setCreateOpen(value => !value);
          }}>
            <Plus aria-hidden size={16} /> 新增安全群組
          </Button>
        </div>
      </div>

      <Card>
        <Card.Content className="grid gap-3 p-4 md:grid-cols-3">
          <div className="grid gap-1">
            <Label htmlFor="sg-account">AWS 帳號</Label>
            <CustomSelect id="sg-account" value={accountId} options={accountOptions} placeholder="選擇帳號" disabled={accounts.length === 0} onChange={value => void handleAccountChange(value)} />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="sg-region">Region</Label>
            <CustomSelect id="sg-region" value={region} options={regionOptions} placeholder="選擇 Region" disabled={!accountId || regions.length === 0} onChange={value => void handleRegionChange(value)} />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="sg-vpc">VPC</Label>
            <CustomSelect id="sg-vpc" value={vpcId} options={vpcFilterOptions} disabled={!region} onChange={value => void handleVpcChange(value)} />
          </div>
        </Card.Content>
      </Card>

      <Card>
        <Card.Content className="space-y-2 p-4 text-sm">
          <p className="font-medium">Security Group 是 stateful 防火牆；多個群組的允許規則會合併。</p>
          <p className="text-xs text-muted">新群組預設沒有入站規則，並預設允許所有出站流量。AWS 不支援 deny 規則；刪除仍被 ENI 或其他群組引用的群組時，AWS 會拒絕操作。群組名稱與描述建立後不可直接修改。</p>
        </Card.Content>
      </Card>

      {createOpen ? (
        <Card>
          <Card.Header><Card.Title>建立 Security Group</Card.Title></Card.Header>
          <Card.Content className="grid gap-3 p-4">
            <div className="grid gap-3 md:grid-cols-3">
              <div className="grid gap-1">
                <Label htmlFor="new-sg-vpc">VPC</Label>
                <CustomSelect id="new-sg-vpc" value={newGroupVpcId} options={createVpcOptions} placeholder="選擇 VPC" onChange={setNewGroupVpcId} />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="new-sg-name">名稱</Label>
                <Input id="new-sg-name" value={newGroupName} maxLength={255} onChange={event => setNewGroupName(event.target.value)} />
              </div>
              <div className="grid gap-1">
                <Label htmlFor="new-sg-description">描述</Label>
                <Input id="new-sg-description" value={newGroupDescription} maxLength={255} placeholder="必填，例如：Web 前端允許 HTTP/HTTPS" onChange={event => setNewGroupDescription(event.target.value)} />
              </div>
            </div>
            <div className="flex justify-end gap-2">
              <Button size="sm" variant="secondary" onPress={() => setCreateOpen(false)}>取消</Button>
              <Button size="sm" variant="primary" isDisabled={creatingGroup} onPress={() => void submitCreateGroup()}>{creatingGroup ? "建立中…" : "建立"}</Button>
            </div>
          </Card.Content>
        </Card>
      ) : null}

      <Card>
        <Card.Header>
          <Card.Title>Security Groups（{groups.length}）</Card.Title>
        </Card.Header>
        <Card.Content className="p-4">
          {loading ? (
            <p className="py-6 text-center text-sm text-muted">載入安全群組中…</p>
          ) : groups.length === 0 ? (
            <p className="py-6 text-center text-sm text-muted">此帳號與 Region 沒有安全群組。</p>
          ) : (
            <div className="space-y-3">
              {groups.map(group => {
                const expanded = expandedGroupId === group.groupId;
                const ingress = (group.rules ?? []).filter(rule => rule.direction === "ingress");
                const egress = (group.rules ?? []).filter(rule => rule.direction === "egress");
                return (
                  <section key={group.groupId} className="rounded-lg border border-divider">
                    <div className="flex flex-wrap items-center justify-between gap-3 p-3">
                      <button type="button" className="min-w-0 flex-1 text-left" onClick={() => setExpandedGroupId(expanded ? null : group.groupId)}>
                        <span className="flex flex-wrap items-center gap-2 font-medium">
                          <Shield aria-hidden size={16} />{group.name}
                          {group.isDefault ? <Chip size="sm" variant="soft">預設</Chip> : null}
                        </span>
                        <span className="mt-1 block break-all font-mono text-xs text-muted">{group.groupId} · {group.vpcId}</span>
                        {group.description ? <span className="mt-1 block text-xs text-muted">{group.description}</span> : null}
                      </button>
                      <div className="flex items-center gap-2">
                        <Chip size="sm" variant="soft">入站 {ingress.length}</Chip>
                        <Chip size="sm" variant="soft">出站 {egress.length}</Chip>
                        <Button size="sm" variant="secondary" onPress={() => setExpandedGroupId(expanded ? null : group.groupId)}>{expanded ? "收起" : "管理規則"}</Button>
                        <Button size="sm" variant="danger" isDisabled={group.isDefault} aria-label={`刪除 ${group.name}`} onPress={() => setGroupToDelete(group)}>
                          <Trash2 aria-hidden size={14} />
                        </Button>
                      </div>
                    </div>
                    {expanded ? (
                      <div className="border-t border-divider p-3">
                        {(["ingress", "egress"] as const).map(direction => {
                          const rules = direction === "ingress" ? ingress : egress;
                          return (
                            <div key={direction} className="mb-4 last:mb-0">
                              <div className="mb-2 flex items-center justify-between gap-2">
                                <h3 className="font-medium">{direction === "ingress" ? "入站規則" : "出站規則"}</h3>
                                <Button size="sm" variant="secondary" onPress={() => startRuleForm(group, direction)}><Plus aria-hidden size={14} />新增規則</Button>
                              </div>
                              {rules.length === 0 ? <p className="rounded-md bg-surface-secondary/40 p-3 text-xs text-muted">沒有{direction === "ingress" ? "入站" : "出站"}規則</p> : (
                                <div className="space-y-2">
                                  {rules.map(rule => (
                                    <div key={rule.ruleId} className="grid gap-2 rounded-md border border-divider p-3 md:grid-cols-[minmax(0,1fr)_auto]">
                                      <div className="min-w-0">
                                        <p className="font-mono text-sm">{protocolLabel(rule.protocol)} · {rulePortText(rule)}</p>
                                        <p className="mt-1 break-all text-xs text-muted">{direction === "ingress" ? "來源" : "目標"}：{targetLabel(rule)}</p>
                                        {rule.description ? <p className="mt-1 text-xs text-muted">{rule.description}</p> : null}
                                        <p className="mt-1 break-all font-mono text-[10px] text-muted">{rule.ruleId}</p>
                                      </div>
                                      <div className="flex gap-2 md:justify-end">
                                        <Button size="sm" variant="secondary" onPress={() => startRuleForm(group, direction, rule)}>編輯</Button>
                                        <Button size="sm" variant="danger" aria-label="刪除規則" onPress={() => setRuleToDelete({ group, rule })}><Trash2 aria-hidden size={14} /></Button>
                                      </div>
                                    </div>
                                  ))}
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    ) : null}
                  </section>
                );
              })}
            </div>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>網路介面 Security Group 關聯</Card.Title>
        </Card.Header>
        <Card.Content className="p-4">
          {!vpcId ? (
            <p className="py-4 text-center text-sm text-muted">選擇一個 VPC 後，才會載入該 VPC 的網路介面與群組關聯。</p>
          ) : loadingInterfaces ? (
            <p className="py-4 text-center text-sm text-muted">載入網路介面中…</p>
          ) : networkInterfaces.length === 0 ? (
            <p className="py-4 text-center text-sm text-muted">此 VPC 沒有可管理的網路介面。</p>
          ) : (
            <div className="space-y-3">
              <p className="text-xs text-muted">更新會以所選群組完整取代該介面目前的群組；至少保留一個。AWS 服務管理的介面僅供檢視。</p>
              {networkInterfaces.map(networkInterface => {
                const selected = interfaceSelections[networkInterface.networkInterfaceId] || [];
                const original = (networkInterface.groups ?? []).map(group => group.id);
                const unchanged = selected.length === original.length && selected.every(id => original.includes(id));
                // 空字串的 interfaceType 代表舊資料或未提供，視為可管理的一般介面。
                const readOnly = networkInterface.requesterManaged || Boolean(networkInterface.interfaceType && networkInterface.interfaceType !== "interface");
                const options = groups.filter(group => group.vpcId === networkInterface.vpcId);
                return (
                  <div key={networkInterface.networkInterfaceId} className="rounded-lg border border-divider p-3">
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0">
                        <p className="break-all font-mono text-sm">{networkInterface.networkInterfaceId}</p>
                        <p className="mt-1 text-xs text-muted">
                          {networkInterface.instanceId ? `執行個體 ${networkInterface.instanceId} · 裝置 ${networkInterface.deviceIndex ?? "—"}` : "未附加執行個體"}
                          {networkInterface.description ? ` · ${networkInterface.description}` : ""}
                        </p>
                      </div>
                      {readOnly ? <Chip size="sm" variant="soft">AWS 管理</Chip> : null}
                    </div>
                    <div className="mt-3 grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
                      {options.map(group => (
                        <label key={group.groupId} className="flex min-w-0 items-center gap-2 rounded-md border border-divider p-2 text-xs">
                          <input
                            type="checkbox"
                            className="h-4 w-4 shrink-0"
                            checked={selected.includes(group.groupId)}
                            disabled={readOnly}
                            onChange={event => setInterfaceSelections(previous => {
                              const current = previous[networkInterface.networkInterfaceId] || original;
                              const next = event.target.checked
                                ? [...current, group.groupId]
                                : current.filter(id => id !== group.groupId);
                              return { ...previous, [networkInterface.networkInterfaceId]: next };
                            })}
                          />
                          <span className="min-w-0 truncate" title={`${group.name} (${group.groupId})`}>{group.name} <span className="font-mono text-muted">{group.groupId}</span></span>
                        </label>
                      ))}
                    </div>
                    {options.length === 0 ? <p className="mt-2 text-xs text-warning">此 VPC 沒有可選的安全群組。</p> : null}
                    <div className="mt-3 flex justify-end">
                      <Button
                        size="sm"
                        variant="secondary"
                        isDisabled={readOnly || unchanged || selected.length === 0 || savingInterfaceId !== null}
                        onPress={() => setInterfaceToSave(networkInterface)}
                      >
                        套用群組變更
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </Card.Content>
      </Card>

      {ruleDraft && currentRuleGroup ? (
        <div
          className="fixed inset-0 z-50 grid place-items-center overflow-y-auto bg-black/40 p-4"
          role="dialog"
          aria-modal="true"
          onMouseDown={event => { if (event.target === event.currentTarget) setRuleDraft(null) }}
          onKeyDown={event => { if (event.key === "Escape") setRuleDraft(null) }}
        >
          <div className="w-full max-w-3xl">
            <Card className="shadow-xl">
              <Card.Header className="flex items-center justify-between gap-3">
                <Card.Title>{ruleDraft.ruleId ? "編輯" : "新增"}{ruleDraft.direction === "ingress" ? "入站" : "出站"}規則 · {currentRuleGroup.name}</Card.Title>
                <Button size="sm" variant="ghost" aria-label="關閉" onPress={() => setRuleDraft(null)}>關閉</Button>
              </Card.Header>
              <Card.Content className="grid max-h-[75vh] gap-3 overflow-y-auto p-4">
                <div className="grid gap-3 md:grid-cols-3">
                  <div className="grid gap-1">
                    <Label htmlFor="sg-rule-protocol">協定</Label>
                    <CustomSelect id="sg-rule-protocol" value={ruleDraft.protocol} options={[
                      { value: "tcp", label: "TCP" }, { value: "udp", label: "UDP" },
                      { value: "icmp", label: "ICMP" }, { value: "icmpv6", label: "ICMPv6" },
                      { value: "-1", label: "全部協定" }, { value: "custom", label: "IANA 協定號" },
                    ]} onChange={value => setRuleDraft(prev => prev ? { ...prev, protocol: value } : prev)} />
                  </div>
                  {ruleDraft.protocol === "custom" ? (
                    <div className="grid gap-1">
                      <Label htmlFor="sg-rule-custom-protocol">協定號碼（0–255）</Label>
                      <Input id="sg-rule-custom-protocol" type="number" min={0} max={255} value={ruleDraft.customProtocol} onChange={event => setRuleDraft(prev => prev ? { ...prev, customProtocol: event.target.value } : prev)} />
                    </div>
                  ) : null}
                  <div className="grid gap-1">
                    <Label htmlFor="sg-rule-target-type">{ruleDraft.direction === "ingress" ? "來源類型" : "目標類型"}</Label>
                    <CustomSelect id="sg-rule-target-type" value={ruleDraft.targetType} disabled={ruleDraft.ruleId !== null} options={[
                      { value: "ipv4", label: "IPv4 CIDR" }, { value: "ipv6", label: "IPv6 CIDR" },
                      { value: "prefix-list", label: "Managed Prefix List" }, { value: "security-group", label: "Security Group" },
                    ]} onChange={value => setRuleDraft(prev => prev ? { ...prev, targetType: value as TargetType } : prev)} />
                    {ruleDraft.ruleId ? <p className="text-xs text-muted">AWS 不允許修改規則的來源／目標類型；如需更換類型，請刪除後新增。</p> : null}
                  </div>
                  <div className="grid gap-1">
                    <Label htmlFor="sg-rule-target">{ruleDraft.targetType === "ipv4" ? "IPv4 CIDR" : ruleDraft.targetType === "ipv6" ? "IPv6 CIDR" : ruleDraft.targetType === "prefix-list" ? "Prefix List ID" : "Security Group ID"}</Label>
                    <Input id="sg-rule-target" value={ruleDraft.target} placeholder={ruleDraft.targetType === "ipv4" ? "203.0.113.0/24" : ruleDraft.targetType === "ipv6" ? "2001:db8::/64" : ruleDraft.targetType === "prefix-list" ? "pl-..." : "sg-..."} onChange={event => setRuleDraft(prev => prev ? { ...prev, target: event.target.value } : prev)} />
                  </div>
                  {ruleDraft.targetType === "security-group" ? (
                    <div className="grid gap-1">
                      <Label htmlFor="sg-rule-owner">來源帳號 ID（跨帳號選填）</Label>
                      <Input id="sg-rule-owner" value={ruleDraft.ownerId} maxLength={12} placeholder="123456789012" onChange={event => setRuleDraft(prev => prev ? { ...prev, ownerId: event.target.value } : prev)} />
                    </div>
                  ) : null}
                  {usesPorts || usesIcmp ? (
                    <>
                      <div className="grid gap-1">
                        <Label htmlFor="sg-rule-from">{usesIcmp ? "ICMP Type" : "起始埠"}</Label>
                        <Input id="sg-rule-from" type="number" min={usesIcmp ? -1 : 0} max={usesIcmp ? 255 : 65535} value={ruleDraft.fromPort} placeholder={usesIcmp ? "-1" : "0"} onChange={event => setRuleDraft(prev => prev ? { ...prev, fromPort: event.target.value } : prev)} />
                      </div>
                      <div className="grid gap-1">
                        <Label htmlFor="sg-rule-to">{usesIcmp ? "ICMP Code" : "結束埠"}</Label>
                        <Input id="sg-rule-to" type="number" min={usesIcmp ? -1 : 0} max={usesIcmp ? 255 : 65535} value={ruleDraft.toPort} placeholder={usesIcmp ? "-1" : "65535"} onChange={event => setRuleDraft(prev => prev ? { ...prev, toPort: event.target.value } : prev)} />
                      </div>
                    </>
                  ) : null}
                </div>
                <div className="grid gap-1">
                  <Label htmlFor="sg-rule-description">描述（選填）</Label>
                  <Input id="sg-rule-description" value={ruleDraft.description} maxLength={255} onChange={event => setRuleDraft(prev => prev ? { ...prev, description: event.target.value } : prev)} />
                </div>
                <div className="flex justify-end gap-2">
                  <Button size="sm" variant="secondary" onPress={() => setRuleDraft(null)}>取消</Button>
                  <Button size="sm" variant="primary" isDisabled={savingRule || !effectiveProtocol(ruleDraft) || !ruleDraft.target.trim()} onPress={() => void submitRule()}>{savingRule ? "儲存中…" : "儲存規則"}</Button>
                </div>
              </Card.Content>
            </Card>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={groupToDelete !== null}
        onOpenChange={open => { if (!open) setGroupToDelete(null); }}
        title="刪除 Security Group"
        confirmLabel={deletingGroup ? "刪除中…" : "刪除"}
        danger
        pending={deletingGroup}
        onConfirm={() => void submitDeleteGroup()}
      >
        將刪除 <strong>{groupToDelete?.name || ""}</strong>。若群組仍附加於網路介面或被其他群組規則引用，AWS 會拒絕刪除。
      </ConfirmDialog>

      <ConfirmDialog
        open={ruleToDelete !== null}
        onOpenChange={open => { if (!open) setRuleToDelete(null); }}
        title="刪除安全群組規則"
        confirmLabel={deletingRule ? "刪除中…" : "刪除規則"}
        danger
        pending={deletingRule}
        onConfirm={() => void submitDeleteRule()}
      >
        將從 <strong>{ruleToDelete?.group.name || ""}</strong> 刪除 {ruleToDelete ? (ruleToDelete.rule.direction === "ingress" ? "入站" : "出站") : ""} 規則「{ruleToDelete ? `${protocolLabel(ruleToDelete.rule.protocol)} ${rulePortText(ruleToDelete.rule)} → ${targetLabel(ruleToDelete.rule)}` : ""}」。此規則會套用於所有使用該群組的資源。
      </ConfirmDialog>

      <ConfirmDialog
        open={interfaceToSave !== null}
        onOpenChange={open => { if (!open) setInterfaceToSave(null); }}
        title="替換網路介面的安全群組"
        confirmLabel={savingInterfaceId ? "套用中…" : "套用"}
        danger
        pending={savingInterfaceId !== null}
        onConfirm={() => void submitNetworkInterfaceGroups()}
      >
        AWS 將以勾選的群組完整取代此網路介面目前的群組。若未保留 SSH／管理流量所需規則，可能立即中斷連線。介面：<span className="font-mono">{interfaceToSave?.networkInterfaceId || ""}</span>
      </ConfirmDialog>
    </div>
  );
}
