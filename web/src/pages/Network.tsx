'use client'

// OCI 虛擬網路管理：安全清單規則（入站/出站）的檢視與 CRUD、VCN 刪除。
// 規則的新增/刪除以整份安全清單更新送回 OCI（OCI 無單條規則 API）。
import { useCallback, useEffect, useState } from "react";
import { RefreshCw, Plus, Trash2, Pencil } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormModal } from "@/components/form-modal";
import { NoSsr } from "@/components/no-ssr";
import { Table } from "@/components/table-lazy";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { idTail, withDuplicateSuffix } from "@/lib/label-dedupe";
import { ociRegionLabel } from "@/lib/oci-regions";
import { CustomSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";

interface OciAccountOption {
  id: number
  name: string
  region: string
}

interface RuleView {
  ruleKey: string
  protocol: string
  source: string
  destination: string
  portMin: number | null
  portMax: number | null
  icmpType: number | null
  icmpCode: number | null
  description: string
  targetType: string
  stateless: boolean
  direction: "ingress" | "egress"
}

interface SubscribedRegionOption {
  region: string
  isHomeRegion: boolean
  status: string
}

interface SecurityListRow {
  id: string
  name: string
  vcnId: string
  vcnName: string
  ingress: RuleView[]
  egress: RuleView[]
  subnets: Array<{ id: string, name: string, primary: boolean }>
}

interface SubnetRow {
  id: string
  name: string
  vcnId: string
  vcnName: string
  cidrBlock: string
  availabilityDomain: string
  securityListIds: string[]
  securityListNames: string[]
}

interface VcnRow {
  id: string
  name: string
  cidrBlock: string
  state: string
  subnetCount: number
  securityListCount: number
}

const PROTOCOL_LABELS: Record<string, string> = {
  "6": "TCP",
  "17": "UDP",
  "1": "ICMP",
  "58": "ICMPv6",
  all: "全部",
};

const EMPTY_RULE_FORM = {
  protocol: "6",
  protocolNumber: "",
  targetType: "CIDR_BLOCK",
  cidr: "0.0.0.0/0",
  portMin: "",
  portMax: "",
  icmpType: "",
  icmpCode: "",
  description: "",
  stateless: false,
};

function protocolLabel(protocol: string) {
  return PROTOCOL_LABELS[protocol] || (protocol ? `協議 ${protocol}` : "—");
}

function rulePortText(rule: RuleView) {
  if (rule.portMin === null || rule.portMax === null) return "—";
  return rule.portMin === rule.portMax ? String(rule.portMin) : `${rule.portMin}-${rule.portMax}`;
}

function ruleTarget(rule: RuleView) {
  return rule.source || rule.destination || "—";
}

export default function NetworkPage() {
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [loading, setLoading] = useState(false);
  const [lists, setLists] = useState<SecurityListRow[]>([]);
  const [vcns, setVcns] = useState<VcnRow[]>([]);
  const [subnets, setSubnets] = useState<SubnetRow[]>([]);
  const [region, setRegion] = useState("");
  // 區域篩選：多區域帳號的操作與查詢都必須指定區域
  const [subscribedRegions, setSubscribedRegions] = useState<SubscribedRegionOption[]>([]);
  const [regionFilter, setRegionFilter] = useState("");
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [ruleTab, setRuleTab] = useState<"ingress" | "egress">("ingress");

  // 新增規則表單（行內展開；不用 Modal，避免下拉選單被 Modal 焦點鎖擋住）
  const [ruleFormListId, setRuleFormListId] = useState<string | null>(null);
  const [ruleForm, setRuleForm] = useState(EMPTY_RULE_FORM);
  const [savingRule, setSavingRule] = useState(false);
  const [editingRuleKey, setEditingRuleKey] = useState<string | null>(null);
  const [renameListId, setRenameListId] = useState<string | null>(null);
  const [renameName, setRenameName] = useState("");
  const [savingListName, setSavingListName] = useState(false);

  // 子網安全清單變更
  const [subnetTarget, setSubnetTarget] = useState<SubnetRow | null>(null);
  const [selectedSecurityListIds, setSelectedSecurityListIds] = useState<string[]>([]);
  const [savingSubnet, setSavingSubnet] = useState(false);

  // 新增／刪除安全清單
  const [createListOpen, setCreateListOpen] = useState(false);
  const [createListName, setCreateListName] = useState("");
  const [createListVcnId, setCreateListVcnId] = useState("");
  const [creatingList, setCreatingList] = useState(false);
  const [listToDelete, setListToDelete] = useState<SecurityListRow | null>(null);
  const [deletingList, setDeletingList] = useState(false);

  // 刪除規則確認
  const [ruleToDelete, setRuleToDelete] = useState<{ list: SecurityListRow, direction: "ingress" | "egress", ruleKey: string } | null>(null);
  const [deletingRule, setDeletingRule] = useState(false);

  // 刪除 VCN 確認
  const [vcnToDelete, setVcnToDelete] = useState<VcnRow | null>(null);
  const [deletingVcn, setDeletingVcn] = useState(false);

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

  const loadRegions = useCallback(async (targetAccountId: string) => {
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

  const loadNetwork = useCallback(async (targetAccountId: string, filterRegion: string) => {
    if (!targetAccountId) return;
    setLoading(true);
    try {
      const query = new URLSearchParams({ account_id: targetAccountId });
      if (filterRegion) query.set("region", filterRegion);
      const [listsResponse, vcnsResponse, subnetsResponse] = await Promise.all([
        apiFetch(`/api/network/security-lists?${query.toString()}`),
        apiFetch(`/api/network/vcns?${query.toString()}`),
        apiFetch(`/api/network/subnets?${query.toString()}`),
      ]);
      if (!listsResponse.ok) throw new Error(await readError(listsResponse));
      if (!vcnsResponse.ok) throw new Error(await readError(vcnsResponse));
      if (!subnetsResponse.ok) throw new Error(await readError(subnetsResponse));
      const listsPayload = await readJson<{ items: SecurityListRow[], region: string }>(listsResponse);
      const vcnsPayload = await readJson<{ items: VcnRow[], region: string }>(vcnsResponse);
      const subnetsPayload = await readJson<{ items: SubnetRow[], region: string }>(subnetsResponse);
      // 部署切換期間可能取得舊版回應（缺少 items/subnets 欄位），一律退化為空清單避免整頁崩潰
      setLists(Array.isArray(listsPayload.items) ? listsPayload.items : []);
      setVcns(Array.isArray(vcnsPayload.items) ? vcnsPayload.items : []);
      setSubnets(Array.isArray(subnetsPayload.items) ? subnetsPayload.items : []);
      setRegion(listsPayload.region || vcnsPayload.region || subnetsPayload.region || "");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入網路資源失敗");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void (async () => {
      const loaded = await loadAccounts();
      if (loaded.length > 0) {
        const first = String(loaded[0].id);
        setAccountId(first);
        const regions = await loadRegions(first);
        const homeRegion = regions.find(item => item.isHomeRegion)?.region || regions[0]?.region || "";
        setRegionFilter(homeRegion);
        await loadNetwork(first, homeRegion);
      } else {
        setLoading(false);
      }
    })();
  }, [loadAccounts, loadRegions, loadNetwork]);

  async function handleAccountChange(value: string) {
    setAccountId(value);
    setExpandedId(null);
    const regions = await loadRegions(value);
    const homeRegion = regions.find(item => item.isHomeRegion)?.region || regions[0]?.region || "";
    setRegionFilter(homeRegion);
    await loadNetwork(value, homeRegion);
  }

  async function handleRegionChange(value: string) {
    setRegionFilter(value);
    setExpandedId(null);
    await loadNetwork(accountId, value);
  }

  function currentRules(list: SecurityListRow): RuleView[] {
    return ruleTab === "ingress" ? list.ingress : list.egress;
  }

  function openSubnetLists(subnet: SubnetRow) {
    setSubnetTarget(subnet);
    setSelectedSecurityListIds([...(subnet.securityListIds ?? [])]);
  }

  function toggleSubnetSecurityList(id: string) {
    setSelectedSecurityListIds(previous => (
      previous.includes(id)
        ? previous.filter(item => item !== id)
        : [...previous, id]
    ));
  }

  async function submitSubnetSecurityLists() {
    if (!subnetTarget) return;
    if (selectedSecurityListIds.length === 0) {
      toastDanger("至少選擇一份安全清單");
      return;
    }
    setSavingSubnet(true);
    try {
      const response = await apiFetch(`/api/network/subnets/${encodeURIComponent(subnetTarget.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: regionFilter || undefined,
          securityListIds: selectedSecurityListIds,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("子網安全清單已更新");
      setSubnetTarget(null);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新子網安全清單失敗");
    } finally {
      setSavingSubnet(false);
    }
  }

  function openCreateListDialog() {
    setCreateListName("");
    setCreateListVcnId(vcns[0]?.id || "");
    setCreateListOpen(true);
  }

  async function submitCreateList() {
    if (!createListVcnId) {
      toastDanger("請選擇要綁定的 VCN");
      return;
    }
    setCreatingList(true);
    try {
      const response = await apiFetch("/api/network/security-lists", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: regionFilter || undefined,
          vcnId: createListVcnId,
          name: createListName.trim(),
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("安全清單已建立");
      setCreateListOpen(false);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "建立安全清單失敗");
    } finally {
      setCreatingList(false);
    }
  }

  async function submitRenameList(list: SecurityListRow) {
    const name = renameName.trim();
    if (!name || name.length > 255) {
      toastDanger("安全清單名稱必須為 1 至 255 個字元。");
      return;
    }
    setSavingListName(true);
    try {
      const response = await apiFetch(`/api/network/security-lists/${encodeURIComponent(list.id)}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, region: regionFilter || undefined, name }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("安全清單名稱已更新");
      setRenameListId(null);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新安全清單名稱失敗");
    } finally {
      setSavingListName(false);
    }
  }

  function beginEditRule(list: SecurityListRow, direction: "ingress" | "egress", rule: RuleView) {
    setRuleTab(direction);
    setRuleFormListId(list.id);
    setEditingRuleKey(rule.ruleKey);
    setRuleForm({
      protocol: !["6", "17", "1", "58", "all"].includes(rule.protocol) ? "custom" : rule.protocol,
      protocolNumber: !["6", "17", "1", "58", "all"].includes(rule.protocol) ? rule.protocol : "",
      targetType: rule.targetType || "CIDR_BLOCK",
      cidr: direction === "ingress" ? rule.source : rule.destination,
      portMin: rule.portMin === null ? "" : String(rule.portMin),
      portMax: rule.portMax === null ? "" : String(rule.portMax),
      icmpType: rule.icmpType === null ? "" : String(rule.icmpType),
      icmpCode: rule.icmpCode === null ? "" : String(rule.icmpCode),
      description: "",
      stateless: rule.stateless,
    });
  }

  async function submitDeleteList() {
    if (!listToDelete) return;
    setDeletingList(true);
    try {
      const response = await apiFetch(`/api/network/security-lists/${encodeURIComponent(listToDelete.id)}`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, region: regionFilter || undefined }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("安全清單已刪除");
      if (expandedId === listToDelete.id) setExpandedId(null);
      if (ruleFormListId === listToDelete.id) setRuleFormListId(null);
      setListToDelete(null);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除安全清單失敗");
    } finally {
      setDeletingList(false);
    }
  }

  async function submitAddRule() {
    if (!ruleFormListId) return;
    setSavingRule(true);
    try {
      const protocol = ruleForm.protocol === "custom" ? ruleForm.protocolNumber.trim() : ruleForm.protocol;
      const body: Record<string, unknown> = {
        accountId,
        region: regionFilter || undefined,
        direction: ruleTab,
        protocol,
        cidr: ruleForm.cidr.trim(),
        targetType: ruleForm.targetType,
        stateless: ruleForm.stateless,
      };
      if (editingRuleKey !== null) body.ruleKey = editingRuleKey;
      if (protocol === "6" || protocol === "17") {
        if (ruleForm.portMin) body.portMin = Number(ruleForm.portMin);
        if (ruleForm.portMax) body.portMax = Number(ruleForm.portMax);
        if (!ruleForm.portMin && !ruleForm.portMax) {
          body.portMin = 0;
          body.portMax = 65535;
        }
      }
      if (protocol === "1" || protocol === "58") {
        if (ruleForm.icmpType) body.icmpType = Number(ruleForm.icmpType);
        if (ruleForm.icmpCode) body.icmpCode = Number(ruleForm.icmpCode);
      }
      const response = await apiFetch(`/api/network/security-lists/${encodeURIComponent(ruleFormListId)}/rules`, {
        method: editingRuleKey === null ? "POST" : "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) throw new Error(await readError(response));
      if (editingRuleKey === null) {
        const payload = await readJson<{ added: boolean }>(response);
        toast(payload.added ? "規則已新增" : "相同規則已存在，未重複新增");
      } else toast("規則已更新");
      setRuleFormListId(null);
      setEditingRuleKey(null);
      setRuleForm(EMPTY_RULE_FORM);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存規則失敗");
    } finally {
      setSavingRule(false);
    }
  }

  async function submitDeleteRule() {
    if (!ruleToDelete) return;
    setDeletingRule(true);
    try {
      const response = await apiFetch(`/api/network/security-lists/${encodeURIComponent(ruleToDelete.list.id)}/rules`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region: regionFilter || undefined,
          direction: ruleToDelete.direction,
          ruleKey: ruleToDelete.ruleKey,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("規則已刪除");
      setRuleToDelete(null);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除規則失敗");
    } finally {
      setDeletingRule(false);
    }
  }

  async function submitDeleteVcn() {
    if (!vcnToDelete) return;
    setDeletingVcn(true);
    try {
      const response = await apiFetch(`/api/network/vcns/${encodeURIComponent(vcnToDelete.id)}`, {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, region: regionFilter || undefined }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("VCN 已刪除");
      setVcnToDelete(null);
      await loadNetwork(accountId, regionFilter);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除 VCN 失敗");
    } finally {
      setDeletingVcn(false);
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold">OCI 網路</h1>
          <p className="text-sm text-muted">
            安全清單規則管理與 VCN 刪除；共 {lists.length} 份安全清單、{vcns.length} 個 VCN
            {region ? `（${ociRegionLabel(region)}）` : ""}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="w-56">
            <CustomSelect
              id="oci-network-account"
              value={accountId}
              options={accounts.map(account => ({
                value: String(account.id),
                label: `${account.name} (${ociRegionLabel(account.region)})`,
              }))}
              onChange={value => void handleAccountChange(value)}
            />
          </div>
          {subscribedRegions.length > 1 ? (
            <div className="w-48">
              <CustomSelect
                id="oci-network-region"
                value={regionFilter}
                placeholder="請選擇區域"
                options={subscribedRegions.map(item => ({
                  value: item.region,
                  label: ociRegionLabel(item.region),
                }))}
                onChange={value => void handleRegionChange(value)}
              />
            </div>
          ) : null}
          <Button size="sm" variant="secondary" isDisabled={loading || !accountId} onPress={() => void loadNetwork(accountId, regionFilter)}>
            <RefreshCw aria-hidden size={14} className={loading ? "animate-spin" : ""} />
            重新整理
          </Button>
        </div>
      </div>

      <Card>
        <Card.Header>
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <Card.Title>安全清單</Card.Title>
            <Button size="sm" variant="secondary" isDisabled={vcns.length === 0} onPress={openCreateListDialog}>
              <Plus aria-hidden size={14} />
              新增安全清單
            </Button>
          </div>
        </Card.Header>
        <Card.Content>
          {lists.length === 0 ? (
            <p className="py-6 text-center text-sm text-muted">
              {loading ? "載入中…" : "此區域沒有安全清單"}
            </p>
          ) : (
            <div className="space-y-3">
              {lists.map(list => {
                const expanded = expandedId === list.id;
                const rules = currentRules(list);
                // 舊版回應可能沒有 subnets 欄位，缺省視為未被引用
                const usedSubnets = list.subnets ?? [];
                return (
                  <div key={list.id} className="rounded-lg border border-divider">
                    <button
                      type="button"
                      className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left"
                      onClick={() => setExpandedId(expanded ? null : list.id)}
                    >
                      <div className="min-w-0">
                        <p className="truncate text-sm font-medium">{list.name}</p>
                        <p className="truncate text-xs text-muted">{list.vcnName || list.vcnId}</p>
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        <Chip variant="soft">入站 {list.ingress.length}</Chip>
                        <Chip variant="soft">出站 {list.egress.length}</Chip>
                        <span className="text-xs text-muted">{expanded ? "收起" : "展開"}</span>
                      </div>
                    </button>
                    {expanded ? (
                      <div className="border-t border-divider px-4 py-3">
                        <p className={`mb-3 text-xs ${usedSubnets.length === 0 ? "text-warning" : "text-muted"}`}>
                          {usedSubnets.length === 0
                            ? "未被任何子網使用：此清單的規則目前不生效。"
                            : `使用中的子網：${usedSubnets.map(subnet => `${subnet.name}${subnet.primary ? "（主要）" : ""}`).join("、")}`}
                        </p>
                        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                          <div className="flex gap-1">
                            <Button
                              size="sm"
                              variant={ruleTab === "ingress" ? "primary" : "secondary"}
                              onPress={() => setRuleTab("ingress")}
                            >
                              入站規則
                            </Button>
                            <Button
                              size="sm"
                              variant={ruleTab === "egress" ? "primary" : "secondary"}
                              onPress={() => setRuleTab("egress")}
                            >
                              出站規則
                            </Button>
                          </div>
                          <div className="flex flex-wrap gap-1">
                            <Button size="sm" variant="secondary" onPress={() => { setRenameName(list.name); setRenameListId(list.id); }}>
                              改名
                            </Button>
                            <Button
                              size="sm"
                              variant="secondary"
                              onPress={() => {
                                if (ruleFormListId === list.id) {
                                  setRuleFormListId(null);
                                  setEditingRuleKey(null);
                                  return;
                                }
                                setRuleForm(EMPTY_RULE_FORM);
                                setEditingRuleKey(null);
                                setRuleFormListId(list.id);
                              }}
                            >
                              <Plus aria-hidden size={14} />
                              {ruleFormListId === list.id ? "取消新增" : "新增規則"}
                            </Button>
                            <Button size="sm" variant="danger" onPress={() => setListToDelete(list)}>刪除此清單</Button>
                          </div>
                        </div>

                        {ruleFormListId === list.id ? (
                          <div className="fixed inset-0 z-50 grid place-items-center overflow-y-auto bg-black/40 p-4" role="dialog" aria-modal="true">
                            <div className="grid max-h-[85vh] w-full max-w-2xl gap-3 overflow-y-auto rounded-xl border border-divider bg-white p-4 shadow-xl dark:bg-zinc-900">
                            <div className="grid gap-3 md:grid-cols-2">
                              <div className="grid gap-1">
                                <CustomSelect
                                  id="rule-protocol"
                                  value={ruleForm.protocol}
                                  options={[
                                    { value: "6", label: "TCP" },
                                    { value: "17", label: "UDP" },
                                    { value: "1", label: "ICMP" },
                                    { value: "58", label: "ICMPv6" },
                                    { value: "all", label: "全部" },
                                    { value: "custom", label: "自訂協議編號" },
                                  ]}
                                  onChange={value => setRuleForm(prev => ({ ...prev, protocol: value }))}
                                />
                              </div>
                              {ruleForm.protocol === "custom" ? (
                                <div className="grid gap-1">
                                  <Label htmlFor="rule-protocol-number">協議編號（0-255）</Label>
                                  <Input id="rule-protocol-number" type="number" min={0} max={255} value={ruleForm.protocolNumber} onChange={event => setRuleForm(prev => ({ ...prev, protocolNumber: event.target.value }))} />
                                </div>
                              ) : null}
                              <div className="grid gap-1">
                                <Label htmlFor="rule-target-type">目標類型</Label>
                                <CustomSelect
                                  id="rule-target-type"
                                  value={ruleForm.targetType}
                                  options={[
                                    { value: "CIDR_BLOCK", label: "CIDR（IPv4／IPv6）" },
                                    { value: "SERVICE_CIDR_BLOCK", label: "OCI Service CIDR" },
                                  ]}
                                  onChange={value => setRuleForm(prev => ({ ...prev, targetType: value }))}
                                />
                              </div>
                              <div className="grid gap-1">
                                <Label htmlFor="rule-cidr">{ruleTab === "ingress" ? "來源" : "目標"}{ruleForm.targetType === "SERVICE_CIDR_BLOCK" ? " OCI Service CIDR 標籤" : " CIDR"}</Label>
                                <Input
                                  id="rule-cidr"
                                  value={ruleForm.cidr}
                                  placeholder={ruleForm.targetType === "SERVICE_CIDR_BLOCK" ? "All <region> Services in Oracle Services Network" : "0.0.0.0/0 或 ::/0"}
                                  onChange={event => setRuleForm(prev => ({ ...prev, cidr: event.target.value }))}
                                />
                              </div>
                              </div>
                            {ruleForm.protocol === "6" || ruleForm.protocol === "17" ? (
                              <div className="grid gap-3 md:grid-cols-2">
                                <div className="grid gap-1">
                                  <Label htmlFor="rule-port-min">起始埠</Label>
                                  <Input
                                    id="rule-port-min"
                                    type="number"
                                    min={0}
                                    max={65535}
                                    value={ruleForm.portMin}
                                    placeholder="0"
                                    onChange={event => setRuleForm(prev => ({ ...prev, portMin: event.target.value }))}
                                  />
                                </div>
                                <div className="grid gap-1">
                                  <Label htmlFor="rule-port-max">結束埠</Label>
                                  <Input
                                    id="rule-port-max"
                                    type="number"
                                    min={0}
                                    max={65535}
                                    value={ruleForm.portMax}
                                    placeholder="65535"
                                    onChange={event => setRuleForm(prev => ({ ...prev, portMax: event.target.value }))}
                                  />
                                </div>
                              </div>
                            ) : null}
                            {ruleForm.protocol === "1" || ruleForm.protocol === "58" || (ruleForm.protocol === "custom" && ruleForm.protocolNumber === "58") ? (
                              <div className="grid gap-3 md:grid-cols-2">
                                <div className="grid gap-1">
                                  <Label htmlFor="rule-icmp-type">ICMP Type</Label>
                                  <Input id="rule-icmp-type" type="number" min={0} max={255} value={ruleForm.icmpType} placeholder="3" onChange={event => setRuleForm(prev => ({ ...prev, icmpType: event.target.value }))} />
                                </div>
                                <div className="grid gap-1">
                                  <Label htmlFor="rule-icmp-code">ICMP Code</Label>
                                  <Input id="rule-icmp-code" type="number" min={0} max={255} value={ruleForm.icmpCode} placeholder="4" onChange={event => setRuleForm(prev => ({ ...prev, icmpCode: event.target.value }))} />
                                </div>
                              </div>
                            ) : null}
                            <div className="flex items-center justify-between rounded-md border border-divider p-3">
                              <div className="space-y-0.5">
                                <Label htmlFor="rule-stateless" className="text-sm font-medium cursor-pointer">Stateless 規則</Label>
                                <p className="text-xs text-muted">無狀態規則需另行設定返回流量</p>
                              </div>
                              <Switch
                                id="rule-stateless"
                                checked={ruleForm.stateless}
                                onCheckedChange={value => setRuleForm(prev => ({ ...prev, stateless: value }))}
                              />
                            </div>
                            <div className="flex justify-end gap-2">
                              <Button size="sm" variant="secondary" onPress={() => { setRuleFormListId(null); setEditingRuleKey(null); }}>
                                取消
                              </Button>
                              <Button size="sm" variant="primary" isDisabled={savingRule} onPress={() => void submitAddRule()}>
                                {savingRule ? "儲存中…" : editingRuleKey === null ? "新增規則" : "儲存變更"}
                              </Button>
                            </div>
                            </div>
                          </div>
                        ) : null}

                        <NoSsr>
                          <Table.Root>
                            <Table.Content aria-label="安全規則">
                              <Table.Header>
                                <Table.Column isRowHeader>協議</Table.Column>
                                <Table.Column>{ruleTab === "ingress" ? "來源" : "目標"}</Table.Column>
                                <Table.Column>埠</Table.Column>
                                <Table.Column>ICMP</Table.Column>
                                <Table.Column>描述</Table.Column>
                                <Table.Column>Stateless</Table.Column>
                                <Table.Column>操作</Table.Column>
                              </Table.Header>
                              <Table.Body>
                                {rules.map(rule => (
                                  <Table.Row key={`${list.id}-${ruleTab}-${rule.ruleKey}`}>
                                    <Table.Cell>{protocolLabel(rule.protocol)}</Table.Cell>
                                    <Table.Cell>
                                      <span className="font-mono text-xs">{ruleTarget(rule)}</span>
                                      {rule.targetType === "SERVICE_CIDR_BLOCK" ? <span className="ml-1 text-muted">（OCI Service CIDR）</span> : null}
                                    </Table.Cell>
                                    <Table.Cell className="text-xs">{rulePortText(rule)}</Table.Cell>
                                    <Table.Cell className="text-xs">
                                      {rule.icmpType === null ? "—" : `${rule.icmpType}/${rule.icmpCode ?? "-"}`}
                                    </Table.Cell>
                                    <Table.Cell className="max-w-[200px] text-xs">
                                      <span className="block truncate" title={rule.description || undefined}>{rule.description || "—"}</span>
                                    </Table.Cell>
                                    <Table.Cell className="text-xs">{rule.stateless ? "是" : "否"}</Table.Cell>
                                    <Table.Cell>
                                      <Button size="sm" variant="ghost" aria-label="編輯規則" onPress={() => beginEditRule(list, ruleTab, rule)}>
                                        <Pencil aria-hidden size={14} />
                                      </Button>
                                      <Button
                                        size="sm"
                                        variant="ghost"
                                        aria-label="刪除規則"
                                        onPress={() => setRuleToDelete({ list, direction: ruleTab, ruleKey: rule.ruleKey })}
                                      >
                                        <Trash2 aria-hidden size={14} className="text-danger" />
                                      </Button>
                                    </Table.Cell>
                                  </Table.Row>
                                ))}
                              </Table.Body>
                            </Table.Content>
                          </Table.Root>
                        </NoSsr>
                        {rules.length === 0 ? (
                          <p className="py-3 text-center text-xs text-muted">沒有{ruleTab === "ingress" ? "入站" : "出站"}規則</p>
                        ) : null}
                      </div>
                    ) : null}
                  </div>
                );
              })}
            </div>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>子網（{subnets.length}）</Card.Title>
        </Card.Header>
        <Card.Content>
          <NoSsr>
            <Table.Root>
              <Table.Content aria-label="子網清單">
                <Table.Header>
                  <Table.Column isRowHeader>名稱</Table.Column>
                  <Table.Column>VCN</Table.Column>
                  <Table.Column>CIDR</Table.Column>
                  <Table.Column>可用域</Table.Column>
                  <Table.Column>安全清單</Table.Column>
                  <Table.Column>操作</Table.Column>
                </Table.Header>
                <Table.Body>
                  {subnets.map(subnet => {
                    const securityListNames = subnet.securityListNames ?? [];
                    return (
                      <Table.Row key={subnet.id}>
                        <Table.Cell>
                          <span className="block max-w-[220px] truncate text-sm" title={subnet.name}>{subnet.name}</span>
                        </Table.Cell>
                        <Table.Cell className="text-xs">{subnet.vcnName || "—"}</Table.Cell>
                        <Table.Cell><span className="font-mono text-xs">{subnet.cidrBlock || "—"}</span></Table.Cell>
                        <Table.Cell className="max-w-[160px] text-xs">
                          <span className="block truncate" title={subnet.availabilityDomain}>{subnet.availabilityDomain || "—"}</span>
                        </Table.Cell>
                        <Table.Cell className="max-w-[260px] text-xs">
                          <span className="block truncate" title={securityListNames.join("、")}>
                            {securityListNames.length > 0
                              ? securityListNames.map((name, index) => `${name}${index === 0 ? "（主要）" : ""}`).join("、")
                              : "—"}
                          </span>
                        </Table.Cell>
                        <Table.Cell>
                          <Button size="sm" variant="secondary" onPress={() => openSubnetLists(subnet)}>
                            更改安全清單
                          </Button>
                        </Table.Cell>
                      </Table.Row>
                    );
                  })}
                </Table.Body>
              </Table.Content>
            </Table.Root>
          </NoSsr>
          {subnets.length === 0 ? (
            <p className="py-3 text-center text-xs text-muted">{loading ? "載入中…" : "此區域沒有子網"}</p>
          ) : null}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>VCN</Card.Title>
        </Card.Header>
        <Card.Content>
          <NoSsr>
            <Table.Root>
              <Table.Content aria-label="VCN 清單">
                <Table.Header>
                  <Table.Column isRowHeader>名稱</Table.Column>
                  <Table.Column>CIDR</Table.Column>
                  <Table.Column>狀態</Table.Column>
                  <Table.Column>子網數</Table.Column>
                  <Table.Column>安全清單數</Table.Column>
                  <Table.Column>操作</Table.Column>
                </Table.Header>
                <Table.Body>
                  {vcns.map(vcn => (
                    <Table.Row key={vcn.id}>
                      <Table.Cell>
                        <span className="block max-w-[220px] truncate text-sm" title={vcn.name}>{vcn.name}</span>
                      </Table.Cell>
                      <Table.Cell><span className="font-mono text-xs">{vcn.cidrBlock || "—"}</span></Table.Cell>
                      <Table.Cell><Chip variant={vcn.state === "AVAILABLE" ? "primary" : "secondary"}>{vcn.state || "—"}</Chip></Table.Cell>
                      <Table.Cell className="text-xs">{vcn.subnetCount}</Table.Cell>
                      <Table.Cell className="text-xs">{vcn.securityListCount}</Table.Cell>
                      <Table.Cell>
                        <Button
                          size="sm"
                          variant="danger"
                          isDisabled={loading}
                          onPress={() => setVcnToDelete(vcn)}
                        >
                          刪除
                        </Button>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table.Content>
            </Table.Root>
          </NoSsr>
          {vcns.length === 0 ? (
            <p className="py-3 text-center text-xs text-muted">{loading ? "載入中…" : "此區域沒有 VCN"}</p>
          ) : null}
        </Card.Content>
      </Card>

      {/* 更改子網安全清單 */}
      <ConfirmDialog
        open={subnetTarget !== null}
        onOpenChange={open => { if (!open) setSubnetTarget(null); }}
        title={`更改子網安全清單${subnetTarget ? `：${subnetTarget.name}` : ""}`}
        confirmLabel={savingSubnet ? "儲存中…" : "儲存"}
        pending={savingSubnet}
        onConfirm={() => void submitSubnetSecurityLists()}
      >
        {subnetTarget ? (
          <div className="grid gap-3 text-sm">
            <p className="text-xs text-muted">
              只能選擇與此子網同一 VCN 的安全清單；勾選順序中第一份為主要清單，套用到子網內所有機器。
            </p>
            <div className="grid gap-2">
              {lists
                .filter(list => list.vcnId === subnetTarget.vcnId)
                .map(list => {
                  const checked = selectedSecurityListIds.includes(list.id);
                  const primary = selectedSecurityListIds[0] === list.id;
                  return (
                    <label key={list.id} className="flex items-center gap-2 rounded-md border border-divider p-2 text-sm">
                      <Checkbox checked={checked} onCheckedChange={() => toggleSubnetSecurityList(list.id)} />
                      <span className="min-w-0 flex-1 truncate" title={list.name}>{list.name}</span>
                      {primary ? <Chip size="sm" variant="primary">主要</Chip> : null}
                    </label>
                  );
                })}
            </div>
            {lists.filter(list => list.vcnId === subnetTarget.vcnId).length === 0 ? (
              <p className="text-xs text-warning">此 VCN 沒有可用的安全清單，請先建立。</p>
            ) : null}
            <p className="text-[11px] text-muted">至少勾選一份。變更會立即套用，可能短暫影響既有連線。</p>
          </div>
        ) : null}
      </ConfirmDialog>

      {/* 新增安全清單 */}
      <ConfirmDialog
        open={createListOpen}
        onOpenChange={setCreateListOpen}
        title="建立安全清單"
        confirmLabel={creatingList ? "建立中…" : "建立"}
        pending={creatingList}
        onConfirm={() => void submitCreateList()}
      >
        <div className="grid gap-3 text-sm">
          <div className="grid gap-1">
            <Label htmlFor="create-list-vcn">綁定的 VCN</Label>
            <CustomSelect
              id="create-list-vcn"
              value={createListVcnId}
              placeholder="請選擇 VCN"
              options={withDuplicateSuffix(
                vcns.map(vcn => ({ value: vcn.id, label: vcn.name, cidr: vcn.cidrBlock })),
                option => option.cidr || idTail(option.value),
              )}
              onChange={setCreateListVcnId}
            />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="create-list-name">名稱</Label>
            <Input
              id="create-list-name"
              value={createListName}
              placeholder="例：web-sl"
              onChange={event => setCreateListName(event.target.value)}
            />
          </div>
          <p className="text-[11px] text-muted">
            建立後為空規則清單；要讓子網使用它，需在 OCI 主控台把子網的安全清單換成這一份。
          </p>
        </div>
      </ConfirmDialog>

      {/* 刪除安全清單 */}
      <ConfirmDialog
        open={listToDelete !== null}
        onOpenChange={open => { if (!open) setListToDelete(null); }}
        title="刪除安全清單"
        confirmLabel={deletingList ? "刪除中…" : "刪除"}
        pending={deletingList}
        danger
        onConfirm={() => void submitDeleteList()}
      >
        {listToDelete ? (
          <div className="grid gap-2 text-sm">
            <p>確定刪除安全清單「{listToDelete.name}」？</p>
            <p className="rounded-md border border-danger/40 bg-danger/10 p-3 text-xs text-danger">
              VCN 的 Default Security List 無法刪除；仍被子網引用的清單也會被 OCI 拒絕。
            </p>
          </div>
        ) : null}
      </ConfirmDialog>

      {/* 刪除規則 */}
      <ConfirmDialog
        open={ruleToDelete !== null}
        onOpenChange={open => { if (!open) setRuleToDelete(null); }}
        title="刪除安全規則"
        confirmLabel={deletingRule ? "刪除中…" : "刪除"}
        pending={deletingRule}
        danger
        onConfirm={() => void submitDeleteRule()}
      >
        {ruleToDelete ? (() => {
          const pendingRules = ruleToDelete.direction === "ingress" ? ruleToDelete.list.ingress : ruleToDelete.list.egress;
          const rule = pendingRules.find(item => item.ruleKey === ruleToDelete.ruleKey);
          return (
            <p className="text-sm">
              確定刪除「{ruleToDelete.list.name}」的
              {ruleToDelete.direction === "ingress" ? "入站" : "出站"}規則
              （{protocolLabel(rule?.protocol || "")} / {ruleTarget(rule || {} as RuleView)}）？
            </p>
          );
        })() : null}
      </ConfirmDialog>

      {/* 刪除 VCN */}
      <ConfirmDialog
        open={vcnToDelete !== null}
        onOpenChange={open => { if (!open) setVcnToDelete(null); }}
        title="刪除 VCN"
        confirmLabel={deletingVcn ? "刪除中…" : "刪除"}
        pending={deletingVcn}
        danger
        onConfirm={() => void submitDeleteVcn()}
      >
        {vcnToDelete ? (
          <div className="grid gap-2 text-sm">
            <p>確定刪除 VCN「{vcnToDelete.name}」？</p>
            {vcnToDelete.subnetCount > 0 ? (
              <p className="rounded-md border border-danger/40 bg-danger/10 p-3 text-xs text-danger">
                此 VCN 仍有 {vcnToDelete.subnetCount} 個子網，OCI 會拒絕刪除。
                請先刪除所有子網（及其中資源）再操作。
              </p>
            ) : null}
          </div>
        ) : null}
      </ConfirmDialog>

      <FormModal
        open={renameListId !== null}
        onOpenChange={open => { if (!open) setRenameListId(null); }}
        title="重新命名安全清單"
        footer={(
          <>
            <Button size="sm" variant="secondary" onPress={() => setRenameListId(null)}>取消</Button>
            <Button
              size="sm"
              variant="primary"
              isDisabled={savingListName || !renameName.trim()}
              onPress={() => {
                const list = lists.find(item => item.id === renameListId);
                if (list) void submitRenameList(list);
              }}
            >
              {savingListName ? "儲存中…" : "儲存名稱"}
            </Button>
          </>
        )}
      >
        <div className="grid gap-2">
          <Label htmlFor="security-list-name">名稱</Label>
          <Input id="security-list-name" value={renameName} maxLength={255} onChange={event => setRenameName(event.target.value)} />
        </div>
      </FormModal>
    </div>
  );
}
