'use client'

// 帳號管理：維護 D1 中的多雲 API 憑證（AWS 與 Oracle Cloud OCI）
// 支援新增／編輯／測試／刪除，以及逐帳號的狀態管理。
import { useCallback, useEffect, useMemo, useState } from "react";
import { CheckCircle2, Globe, KeyRound, Loader2, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { ociRegionLabel } from "@/lib/oci-regions";
import { toast } from "@heroui/react/toast";
import { Chip } from "@/components/chip";
import { useConfirm } from "@/components/confirm-provider";
import { AliyunAccountsPanel } from "@/components/aliyun-accounts-panel";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Modal } from "@heroui/react/modal";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { formatOperationTime } from "@/lib/operation-log";
import { regionLabel } from "@/lib/regions";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { OCI_REGIONS } from "@/lib/oci-regions";
import { parseOciConfig } from "@/lib/oci-config-parser";
import { validateInput } from "@/server/utils/validate.js";
import { CustomSelect } from "@/components/ui/select";

// ─── AWS 帳號定義 ───────────────────────────────────────────

interface AwsAccount {
  id: number
  name: string
  accessKeyHint: string
  enabled: boolean
  isDefault: boolean
  proxyId: number | null
  lastVerifiedAt: string | null
}

interface AccountRegion {
  region: string
  optInStatus: string
}

const REGION_STATUS_LABELS: Record<string, string> = {
  "opt-in-not-required": "預設啟用",
  "opted-in": "已開通",
  "not-opted-in": "未開通",
};

function regionStatusLabel(status: string) {
  return REGION_STATUS_LABELS[status] || "已啟用";
}

function isRegionActive(status: string) {
  return status !== "not-opted-in";
}

async function fetchRegionCache(accountId: number, platform: "ec2" | "lightsail"): Promise<string[]> {
  try {
    const response = await apiFetch(`/api/accounts/${accountId}/regions/cache?platform=${platform}&backfill=0`);
    if (!response.ok) return [];
    const payload = await readJson<{ regions?: string[] }>(response);
    return payload.regions || [];
  } catch {
    return [];
  }
}

const EMPTY_AWS_FORM = {
  name: "",
  accessKeyId: "",
  secretAccessKey: "",
  sessionToken: "",
  enabled: true,
  isDefault: false,
  proxyId: null as number | null,
};

// ─── OCI 帳號定義 ───────────────────────────────────────────

interface OciAccount {
  id: number
  name: string
  tenancyOcid: string
  userOcid: string
  fingerprint: string
  region: string
  compartmentOcid: string
  keyHint: string
  enabled: boolean
  isDefault: boolean
  proxyId: number | null
  lastVerifiedAt: string | null
}

const EMPTY_OCI_FORM = {
  name: "",
  tenancyOcid: "",
  userOcid: "",
  fingerprint: "",
  region: "",
  compartmentOcid: "",
  privateKeyPem: "",
  enabled: true,
  isDefault: false,
  proxyId: null as number | null,
};

export default function AccountsPage() {
  const confirm = useConfirm();
  const [activeTab, setActiveTab] = useState<"aws" | "oci" | "aliyun">("aws");
  const [aliyunAccountCount, setAliyunAccountCount] = useState(0);

  // ─── AWS 狀態 ─────────────────────────────────────────────
  const [accounts, setAccounts] = useState<AwsAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testingId, setTestingId] = useState<number | null>(null);
  const [regionCaches, setRegionCaches] = useState<Record<number, { ec2: string[]; lightsail: string[] }>>({});
  const [refreshingCacheId, setRefreshingCacheId] = useState<number | null>(null);

  const [accountOpen, setAccountOpen] = useState(false);
  const [editingAccountId, setEditingAccountId] = useState<number | null>(null);
  const [accountForm, setAccountForm] = useState(EMPTY_AWS_FORM);

  const [regionOpen, setRegionOpen] = useState(false);
  const [regionAccount, setRegionAccount] = useState<AwsAccount | null>(null);
  const [accountRegions, setAccountRegions] = useState<AccountRegion[]>([]);
  const [loadingRegions, setLoadingRegions] = useState(false);
  const [enablingRegion, setEnablingRegion] = useState<string | null>(null);
  const activeRegions = accountRegions.filter(r => isRegionActive(r.optInStatus));
  const inactiveRegions = accountRegions.filter(r => !isRegionActive(r.optInStatus));

  // ─── OCI 狀態 ─────────────────────────────────────────────
  const [ociAccounts, setOciAccounts] = useState<OciAccount[]>([]);
  const [loadingOci, setLoadingOci] = useState(true);
  const [savingOci, setSavingOci] = useState(false);
  const [testingOciId, setTestingOciId] = useState<number | null>(null);

  const [ociAccountOpen, setOciAccountOpen] = useState(false);
  const [editingOciAccountId, setEditingOciAccountId] = useState<number | null>(null);
  const [ociAccountForm, setOciAccountForm] = useState(EMPTY_OCI_FORM);
  // ~/.oci/config 貼上快速填入（摺疊區塊）
  const [ociPasteOpen, setOciPasteOpen] = useState(false);
  const [ociPasteText, setOciPasteText] = useState("");
  // OCI 帳號已訂閱區域（唯讀快取＋手動刷新）
  const [ociRegionsOpen, setOciRegionsOpen] = useState(false);
  const [ociRegionsAccountId, setOciRegionsAccountId] = useState<number | null>(null);
  const [ociRegionsAccountName, setOciRegionsAccountName] = useState("");
  const [ociRegionsLoading, setOciRegionsLoading] = useState(false);
  const [ociRegionsRefreshing, setOciRegionsRefreshing] = useState(false);
  const [ociRegions, setOciRegions] = useState<Array<{ region: string, regionKey: string, isHomeRegion: boolean, status: string }>>([]);

  // ─── 代理池（帳號綁定用） ──────────────────────────────────
  const [proxyOptions, setProxyOptions] = useState<Array<{ id: number; name: string; protocol: string; host: string; port: number }>>([]);

  const loadProxies = useCallback(async () => {
    try {
      const response = await apiFetch("/api/proxies");
      if (!response.ok) return;
      const payload = await readJson<{ proxies?: Array<{ id: number; name: string; protocol: string; host: string; port: number }> }>(response);
      setProxyOptions(payload.proxies || []);
    } catch {
      // 讀取失敗不影響帳號管理
    }
  }, []);

  // ─── 資料載入 ─────────────────────────────────────────────
  const loadRegionCaches = useCallback(async (accountList: AwsAccount[]) => {
    const next: Record<number, { ec2: string[]; lightsail: string[] }> = {};
    await Promise.all(accountList.map(async account => {
      const platforms = await Promise.all((["ec2", "lightsail"] as const).map(
        platform => fetchRegionCache(account.id, platform),
      ));
      next[account.id] = { ec2: platforms[0], lightsail: platforms[1] };
    }));
    setRegionCaches(next);
  }, []);

  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      const response = await apiFetch("/api/accounts");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ accounts: AwsAccount[] }>(response);
      setAccounts(payload.accounts);
      await loadRegionCaches(payload.accounts);
      await loadProxies();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入 AWS 帳號資料失敗");
    } finally {
      setLoading(false);
    }
  }, [loadRegionCaches, loadProxies]);

  const loadOciData = useCallback(async () => {
    setLoadingOci(true);
    try {
      const response = await apiFetch("/api/oci-accounts");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ accounts: OciAccount[] }>(response);
      setOciAccounts(payload.accounts || []);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入 OCI 帳號資料失敗");
    } finally {
      setLoadingOci(false);
    }
  }, []);

  const loadAliyunCount = useCallback(async () => {
    try {
      const response = await apiFetch("/api/aliyun-accounts");
      if (!response.ok) return;
      const payload = await readJson<{ accounts?: unknown[] }>(response);
      setAliyunAccountCount(payload.accounts?.length ?? 0);
    } catch {
      // 計數失敗不影響其他分頁
    }
  }, []);

  useEffect(() => {
    let cancelled = false;
    async function init() {
      await loadData();
      if (cancelled) return;
      await loadOciData();
      if (cancelled) return;
      await loadAliyunCount();
    }
    void init();
    return () => {
      cancelled = true;
    };
  }, [loadData, loadOciData, loadAliyunCount]);

  // ─── AWS 操作 ─────────────────────────────────────────────
  async function refreshRegionCache(account: AwsAccount) {
    setRefreshingCacheId(account.id);
    try {
      const response = await apiFetch(`/api/accounts/${account.id}/regions/cache`, { method: "POST" });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ message?: string }>(response);
      toast.success(payload.message || "區域快取已更新");
      await loadRegionCaches([account]);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新區域快取失敗");
    } finally {
      setRefreshingCacheId(null);
    }
  }

  function openNewAccount() {
    setEditingAccountId(null);
    setAccountForm({ ...EMPTY_AWS_FORM, isDefault: accounts.length === 0 });
    setAccountOpen(true);
    void loadProxies();
  }

  function openEditAccount(account: AwsAccount) {
    setEditingAccountId(account.id);
    setAccountForm({
      name: account.name,
      accessKeyId: "",
      secretAccessKey: "",
      sessionToken: "",
      enabled: account.enabled,
      isDefault: account.isDefault,
      proxyId: account.proxyId ?? null,
    });
    setAccountOpen(true);
  }

  async function saveAccount() {
    setSaving(true);
    try {
      const body: Record<string, unknown> = {
        name: accountForm.name,
        enabled: accountForm.enabled,
        isDefault: accountForm.isDefault,
        proxyId: accountForm.proxyId,
      };
      if (!editingAccountId || accountForm.accessKeyId.trim()) {
        body.accessKeyId = accountForm.accessKeyId;
        body.secretAccessKey = accountForm.secretAccessKey;
        body.sessionToken = accountForm.sessionToken;
      }
      const response = await apiFetch(editingAccountId ? `/api/accounts/${editingAccountId}` : "/api/accounts", {
        method: editingAccountId ? "PUT" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success(editingAccountId ? "AWS 帳號已更新" : "AWS 帳號已建立");
      setAccountOpen(false);
      await loadData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存 AWS 帳號失敗");
    } finally {
      setSaving(false);
    }
  }

  async function testAccount(account: AwsAccount) {
    setTestingId(account.id);
    try {
      const response = await apiFetch(`/api/accounts/${account.id}/test`, { method: "POST" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("AWS 憑證驗證成功");
      await loadData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "AWS 憑證驗證失敗");
    } finally {
      setTestingId(null);
    }
  }

  async function removeAccount(account: AwsAccount) {
    if (!(await confirm({
      title: "刪除 AWS 帳號",
      message: `確定刪除 AWS 帳號「${account.name}」？`,
      confirmLabel: "刪除",
      danger: true,
    }))) {
      return;
    }
    try {
      const response = await apiFetch(`/api/accounts/${account.id}`, { method: "DELETE" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("AWS 帳號已刪除");
      await loadData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除 AWS 帳號失敗");
    }
  }

  async function openRegionDialog(account: AwsAccount) {
    setRegionAccount(account);
    setRegionOpen(true);
    await loadAccountRegions(account.id);
  }

  async function loadAccountRegions(accountId: number) {
    setLoadingRegions(true);
    try {
      const response = await apiFetch(`/api/accounts/${accountId}/regions`);
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ regions?: AccountRegion[] }>(response);
      setAccountRegions(payload.regions || []);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入區域清單失敗");
    } finally {
      setLoadingRegions(false);
    }
  }

  async function enableRegion(region: string) {
    if (!regionAccount) return;
    setEnablingRegion(region);
    try {
      const response = await apiFetch(`/api/accounts/${regionAccount.id}/regions/enable`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ region }),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ message?: string }>(response);
      toast.success(payload?.message || `已送出開通 ${regionLabel(region)} 的請求`);
      await loadAccountRegions(regionAccount.id);
      await loadRegionCaches(accounts);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : `開通 ${regionLabel(region)} 失敗`);
    } finally {
      setEnablingRegion(null);
    }
  }

  // ─── OCI 操作 ─────────────────────────────────────────────
  function updateOciField(key: keyof typeof EMPTY_OCI_FORM, value: string | boolean | number | null) {
    setOciAccountForm(previous => ({ ...previous, [key]: value }));
  }

  // 解析貼上的 ~/.oci/config 內容，自動填入可對應的表單欄位。
  // key_file 僅為本機路徑（瀏覽器讀不到檔案），PEM 仍需使用者自行貼上。
  function applyOciConfigPaste() {
    const text = ociPasteText.trim();
    if (!text) {
      return;
    }
    try {
      const fields = parseOciConfig(text);
      for (const [field, type, label] of [
        ["tenancy", "tenancyOcid", "Tenancy OCID"],
        ["user", "userOcid", "User OCID"],
        ["fingerprint", "fingerprint", "Fingerprint"],
        ["region", "region", "Region"],
      ] as const) {
        if (!fields[field]) throw new Error(`設定檔缺少 ${label}，請貼上同一個 profile 的完整設定。`);
        const validation = validateInput(fields[field], type, label);
        if (!validation.valid) throw new Error(validation.error);
      }
      setOciAccountForm(previous => ({
        ...previous,
        tenancyOcid: fields.tenancy!,
        userOcid: fields.user!,
        fingerprint: fields.fingerprint!,
        region: fields.region!,
        // 切換認證時清除原帳號的資源範圍與私鑰，避免與新 profile 混用。
        compartmentOcid: "",
        privateKeyPem: "",
      }));
      toast.success("已填入 Tenancy、User、Fingerprint 與 Region，請貼上對應的 PEM 私鑰。");
      setOciPasteText("");
      setOciPasteOpen(false);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "無法解析 OCI CLI 設定檔。");
    }
  }

  // ─── OCI 已訂閱區域 ───────────────────────────────────────
  // 開 modal 只讀快取（backfill=0，不打 OCI API）；刷新走 POST 即時查詢。
  function openOciRegions(account: OciAccount) {
    setOciRegionsAccountId(account.id);
    setOciRegionsAccountName(account.name);
    setOciRegions([]);
    setOciRegionsOpen(true);
    void loadOciRegions(account.id);
  }

  async function loadOciRegions(accountId: number) {
    setOciRegionsLoading(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/regions?backfill=0`);
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ regions?: Array<{ region: string, regionKey: string, isHomeRegion: boolean, status: string }> }>(response);
      setOciRegions(payload.regions || []);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入訂閱區域失敗");
    } finally {
      setOciRegionsLoading(false);
    }
  }

  async function refreshOciRegions(accountId: number) {
    setOciRegionsRefreshing(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/regions`, { method: "POST" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ message?: string, regions?: Array<{ region: string, regionKey: string, isHomeRegion: boolean, status: string }> }>(response);
      if (payload.regions) {
        setOciRegions(payload.regions);
      }
      toast.success(payload?.message || "訂閱區域已更新");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "查詢訂閱區域失敗");
    } finally {
      setOciRegionsRefreshing(false);
    }
  }

  // 保留設定檔或既有帳號的區域值，避免靜態清單更新前無法顯示。
  const ociRegionOptions = useMemo(() => {
    if (!ociAccountForm.region || OCI_REGIONS.some(option => option.value === ociAccountForm.region)) {
      return OCI_REGIONS;
    }
    return [{ value: ociAccountForm.region, label: ociAccountForm.region }, ...OCI_REGIONS];
  }, [ociAccountForm.region]);

  function openNewOciAccount() {
    setEditingOciAccountId(null);
    setOciAccountForm({ ...EMPTY_OCI_FORM, isDefault: ociAccounts.length === 0 });
    setOciPasteOpen(false);
    setOciPasteText("");
    setOciAccountOpen(true);
    void loadProxies();
  }

  function openEditOciAccount(account: OciAccount) {
    setEditingOciAccountId(account.id);
    setOciAccountForm({
      name: account.name,
      tenancyOcid: account.tenancyOcid,
      userOcid: account.userOcid,
      fingerprint: account.fingerprint,
      region: account.region,
      compartmentOcid: account.compartmentOcid,
      privateKeyPem: "",
      enabled: account.enabled,
      isDefault: account.isDefault,
      proxyId: account.proxyId ?? null,
    });
    setOciPasteOpen(false);
    setOciPasteText("");
    setOciAccountOpen(true);
  }

  async function saveOciAccount() {
    setSavingOci(true);
    try {
      for (const [value, type, label] of [
        [ociAccountForm.tenancyOcid.trim(), "tenancyOcid", "Tenancy OCID"],
        [ociAccountForm.userOcid.trim(), "userOcid", "User OCID"],
        [ociAccountForm.fingerprint.trim().toLowerCase(), "fingerprint", "Fingerprint"],
        [ociAccountForm.region.trim(), "region", "Region"],
      ] as const) {
        const validation = validateInput(value, type, label);
        if (!validation.valid) throw new Error(validation.error);
      }
      const body: Record<string, unknown> = {
        name: ociAccountForm.name.trim(),
        tenancyOcid: ociAccountForm.tenancyOcid.trim(),
        userOcid: ociAccountForm.userOcid.trim(),
        fingerprint: ociAccountForm.fingerprint.trim().toLowerCase(),
        region: ociAccountForm.region.trim(),
        compartmentOcid: ociAccountForm.compartmentOcid.trim(),
        enabled: ociAccountForm.enabled,
        isDefault: ociAccountForm.isDefault,
        proxyId: ociAccountForm.proxyId,
      };
      if (!editingOciAccountId || ociAccountForm.privateKeyPem.trim()) {
        body.privateKeyPem = ociAccountForm.privateKeyPem;
      }
      const response = await apiFetch(editingOciAccountId ? `/api/oci-accounts/${editingOciAccountId}` : "/api/oci-accounts", {
        method: editingOciAccountId ? "PUT" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ regionCacheWarning?: string | null }>(response);
      toast.success(editingOciAccountId ? "OCI 帳號已更新" : "OCI 帳號已建立");
      if (payload?.regionCacheWarning) {
        toast.warning(payload.regionCacheWarning);
      }
      setOciAccountOpen(false);
      await loadOciData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存 OCI 帳號失敗");
    } finally {
      setSavingOci(false);
    }
  }

  async function testOciAccount(account: OciAccount) {
    setTestingOciId(account.id);
    try {
      const response = await apiFetch(`/api/oci-accounts/${account.id}/test`, { method: "POST" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("OCI 憑證驗證成功");
      await loadOciData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "OCI 憑證驗證失敗");
    } finally {
      setTestingOciId(null);
    }
  }

  async function removeOciAccount(account: OciAccount) {
    if (!(await confirm({
      title: "刪除 OCI 帳號",
      message: `確定刪除 OCI 帳號「${account.name}」？`,
      confirmLabel: "刪除",
      danger: true,
    }))) {
      return;
    }
    try {
      const response = await apiFetch(`/api/oci-accounts/${account.id}`, { method: "DELETE" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("OCI 帳號已刪除");
      await loadOciData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除 OCI 帳號失敗");
    }
  }



  return (
    <div className="flex w-full flex-col gap-6">
      <div>
        <h2 className="text-2xl font-bold tracking-tight">帳號管理</h2>
        <p className="text-sm text-muted">管理本機資料庫中的多雲 API 憑證（金鑰密文加密儲存，安全隔離）</p>
      </div>

      {/* 平台切換分頁 */}
      <div className="flex border-b border-divider gap-2">
        <button
          type="button"
          onClick={() => setActiveTab("aws")}
          className={`flex items-center gap-2 border-b-2 px-4 py-2.5 text-sm transition-colors ${
            activeTab === "aws"
              ? "border-primary text-foreground font-semibold"
              : "border-transparent text-muted hover:text-foreground"
          }`}
        >
          <span>AWS 帳號</span>
          <Chip variant="soft" size="sm">{accounts.length}</Chip>
        </button>
        <button
          type="button"
          onClick={() => setActiveTab("oci")}
          className={`flex items-center gap-2 border-b-2 px-4 py-2.5 text-sm transition-colors ${
            activeTab === "oci"
              ? "border-primary text-foreground font-semibold"
              : "border-transparent text-muted hover:text-foreground"
          }`}
        >
          <span>Oracle Cloud (OCI) 帳號</span>
          <Chip variant="soft" size="sm">{ociAccounts.length}</Chip>
        </button>
        <button
          type="button"
          onClick={() => setActiveTab("aliyun")}
          className={`flex items-center gap-2 border-b-2 px-4 py-2.5 text-sm transition-colors ${
            activeTab === "aliyun"
              ? "border-primary text-foreground font-semibold"
              : "border-transparent text-muted hover:text-foreground"
          }`}
        >
          <span>阿里雲帳號</span>
          <Chip variant="soft" size="sm">{aliyunAccountCount}</Chip>
        </button>
      </div>

      {activeTab === "aliyun" && <AliyunAccountsPanel onCountChange={setAliyunAccountCount} />}

      {/* ─── AWS 帳號區塊 ────────────────────────────────────── */}
      {activeTab === "aws" && (
        <section className="space-y-4">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <KeyRound aria-hidden size={20} />
              <h3 className="text-lg font-semibold">AWS 帳號</h3>
            </div>
            <Button size="sm" onPress={openNewAccount}>
              <Plus aria-hidden size={16} />
              新增 AWS 帳號
            </Button>
          </div>
          {loading ? (
            <div className="flex py-8 text-sm text-muted">
              <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
            </div>
          ) : accounts.length === 0 ? (
            <div className="border-y py-10 text-center text-sm text-muted">尚未建立 AWS 帳號</div>
          ) : (
            <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
              {accounts.map(account => (
                <Card key={account.id}>
                  <Card.Content className="grid gap-3 p-6">
                    <div className="flex items-start justify-between">
                      <div>
                        <h4 className="text-base font-semibold">{account.name}</h4>
                        <p className="text-sm text-muted">Access Key ····{account.accessKeyHint}</p>
                      </div>
                      <div className="flex gap-1">
                        {account.isDefault ? <Chip variant="default">預設</Chip> : null}
                        <Chip variant={account.enabled ? "secondary" : "soft"}>
                          {account.enabled ? "啟用" : "停用"}
                        </Chip>
                      </div>
                    </div>
                    <p className="text-xs text-muted">
                      最近驗證：{account.lastVerifiedAt
                        ? formatOperationTime(account.lastVerifiedAt, true)
                        : "尚未驗證"}
                    </p>
                    {(() => {
                      const cache = regionCaches[account.id];
                      const ec2Count = cache?.ec2.length ?? 0;
                      const lightsailCount = cache?.lightsail.length ?? 0;
                      const tooltip = cache
                        ? `EC2：${cache.ec2.join("、") || "（無）"}\nLightsail：${cache.lightsail.join("、") || "（無）"}`
                        : "";
                      return (
                        <p className="text-xs text-muted" title={tooltip}>
                          區域快取：EC2 {ec2Count} 區 · Lightsail {lightsailCount} 區
                          {cache && ec2Count === 0 && lightsailCount === 0 ? "（尚未建立，開機器時自動抓取）" : ""}
                        </p>
                      );
                    })()}
                    <div className="flex justify-end gap-1 border-t pt-3">
                      <Button
                        variant="ghost"
                        aria-label="重新整理區域快取"
                        isDisabled={refreshingCacheId === account.id}
                        onPress={() => refreshRegionCache(account)}
                      >
                        {refreshingCacheId === account.id
                          ? <Loader2 aria-hidden size={16} className="animate-spin" />
                          : <RefreshCw aria-hidden size={16} />}
                      </Button>
                      <Button variant="ghost" aria-label="開通區域" onPress={() => openRegionDialog(account)}>
                        <Globe aria-hidden size={16} />
                      </Button>
                      <Button
                        variant="ghost"
                        aria-label="測試憑證"
                        isDisabled={testingId === account.id}
                        onPress={() => testAccount(account)}
                      >
                        {testingId === account.id
                          ? <Loader2 aria-hidden size={16} className="animate-spin" />
                          : <CheckCircle2 aria-hidden size={16} />}
                      </Button>
                      <Button variant="ghost" aria-label="編輯帳號" onPress={() => openEditAccount(account)}>
                        <Pencil aria-hidden size={16} />
                      </Button>
                      <Button variant="ghost" aria-label="刪除帳號" onPress={() => removeAccount(account)}>
                        <Trash2 aria-hidden size={16} />
                      </Button>
                    </div>
                  </Card.Content>
                </Card>
              ))}
            </div>
          )}
        </section>
      )}

      {/* ─── OCI 帳號區塊 ────────────────────────────────────── */}
      {activeTab === "oci" && (
        <section className="space-y-4">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <KeyRound aria-hidden size={20} />
              <h3 className="text-lg font-semibold">Oracle Cloud (OCI) 帳號</h3>
            </div>
            <Button size="sm" onPress={openNewOciAccount}>
              <Plus aria-hidden size={16} />
              新增 OCI 帳號
            </Button>
          </div>
          {loadingOci ? (
            <div className="flex py-8 text-sm text-muted">
              <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
            </div>
          ) : ociAccounts.length === 0 ? (
            <div className="border-y py-10 text-center text-sm text-muted">尚未建立 OCI 帳號</div>
          ) : (
            <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
              {ociAccounts.map(account => (
                <Card key={account.id}>
                  <Card.Content className="grid gap-3 p-6">
                    <div className="flex items-start justify-between">
                      <div className="min-w-0">
                        <h4 className="text-base font-semibold">{account.name}</h4>
                        <p className="truncate text-sm text-muted">
                          {ociRegionLabel(account.region)} · 指紋 ····{account.keyHint}
                        </p>
                      </div>
                      <div className="flex gap-1">
                        {account.isDefault ? <Chip variant="default">預設</Chip> : null}
                        <Chip variant={account.enabled ? "secondary" : "soft"}>
                          {account.enabled ? "啟用" : "停用"}
                        </Chip>
                      </div>
                    </div>
                    <p className="text-xs text-muted truncate">
                      Compartment: {account.compartmentOcid || "根 Compartment（Tenancy）"}
                    </p>
                    <p className="text-xs text-muted">
                      最近驗證：{account.lastVerifiedAt
                        ? formatOperationTime(account.lastVerifiedAt, true)
                        : "尚未驗證"}
                    </p>
                    <div className="flex justify-end gap-1 border-t pt-3">
                      <Button
                        variant="ghost"
                        aria-label="測試憑證"
                        isDisabled={testingOciId === account.id}
                        onPress={() => testOciAccount(account)}
                      >
                        {testingOciId === account.id
                          ? <Loader2 aria-hidden size={16} className="animate-spin" />
                          : <CheckCircle2 aria-hidden size={16} />}
                      </Button>
                      <Button variant="ghost" aria-label="已訂閱區域" onPress={() => openOciRegions(account)}>
                        <Globe aria-hidden size={16} />
                      </Button>
                      <Button variant="ghost" aria-label="編輯帳號" onPress={() => openEditOciAccount(account)}>
                        <Pencil aria-hidden size={16} />
                      </Button>
                      <Button variant="ghost" aria-label="刪除帳號" onPress={() => removeOciAccount(account)}>
                        <Trash2 aria-hidden size={16} />
                      </Button>
                    </div>
                  </Card.Content>
                </Card>
              ))}
            </div>
          )}
        </section>
      )}

      {/* ─── AWS 新增／編輯對話框 ──────────────────────────── */}
      <Modal.Root isOpen={accountOpen} onOpenChange={setAccountOpen}>
        <Modal.Backdrop>
          <Modal.Container size="md">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>{editingAccountId ? "編輯 AWS 帳號" : "新增 AWS 帳號"}</Modal.Heading>
              </Modal.Header>
              <Modal.Body>
                <p className="text-sm text-muted">
                  Secret 僅會加密寫入本機資料庫，既有 Secret 不會讀回瀏覽器。
                </p>
                <div className="grid gap-4 py-2">
                  <div className="grid gap-2">
                    <label htmlFor="account-name" className="text-sm font-medium">名稱</label>
                    <Input
                      id="account-name"
                      value={accountForm.name}
                      onChange={event => setAccountForm(previous => ({ ...previous, name: event.target.value }))}
                    />
                  </div>
                  <div className="grid gap-2">
                    <label htmlFor="access-key" className="text-sm font-medium">Access Key ID</label>
                    <Input
                      id="access-key"
                      autoComplete="off"
                      placeholder={editingAccountId ? "留空表示不替換" : ""}
                      value={accountForm.accessKeyId}
                      onChange={event => setAccountForm(previous => ({ ...previous, accessKeyId: event.target.value }))}
                    />
                  </div>
                  <div className="grid gap-2">
                    <label htmlFor="secret-key" className="text-sm font-medium">Secret Access Key</label>
                    <Input
                      id="secret-key"
                      type="password"
                      autoComplete="new-password"
                      placeholder={editingAccountId ? "留空表示不替換" : ""}
                      value={accountForm.secretAccessKey}
                      onChange={event => setAccountForm(previous => ({ ...previous, secretAccessKey: event.target.value }))}
                    />
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="session-token" className="text-sm font-medium">Session Token（選填）</Label>
                    <Textarea
                      id="session-token"
                      className="min-h-20"
                      placeholder={editingAccountId ? "替換憑證時才需填寫" : ""}
                      value={accountForm.sessionToken}
                      onChange={event => setAccountForm(previous => ({ ...previous, sessionToken: event.target.value }))}
                    />
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-1">
                    <div className="flex items-center justify-between rounded-lg border border-divider p-3">
                      <div className="space-y-0.5">
                        <Label htmlFor="aws-account-enabled" className="text-sm font-medium cursor-pointer">啟用帳號</Label>
                        <p className="text-xs text-muted">允許此帳號執行所有操作</p>
                      </div>
                      <Switch
                        id="aws-account-enabled"
                        checked={accountForm.enabled}
                        onCheckedChange={checked => setAccountForm(previous => ({ ...previous, enabled: checked }))}
                      />
                    </div>
                    <div className="flex items-center justify-between rounded-lg border border-divider p-3">
                      <div className="space-y-0.5">
                        <Label htmlFor="aws-account-default" className="text-sm font-medium cursor-pointer">設為預設</Label>
                        <p className="text-xs text-muted">作為預設選取的 AWS 帳號</p>
                      </div>
                      <Switch
                        id="aws-account-default"
                        checked={accountForm.isDefault}
                        onCheckedChange={checked => setAccountForm(previous => ({ ...previous, isDefault: checked }))}
                      />
                    </div>
                    <div className="grid gap-2">
                      <Label htmlFor="aws-account-proxy" className="text-sm font-medium">出口代理（選填）</Label>
                      <CustomSelect
                        value={accountForm.proxyId ? String(accountForm.proxyId) : ""}
                        onChange={value => setAccountForm(previous => ({
                          ...previous,
                          proxyId: value ? Number(value) : null,
                        }))}
                        options={[
                          { value: "", label: "不使用（直連）" },
                          ...proxyOptions.map(proxy => ({
                            value: String(proxy.id),
                            label: `${proxy.name}（${proxy.protocol}://${proxy.host}:${proxy.port}）`,
                          })),
                        ]}
                      />
                      <p className="text-xs text-muted">
                        綁定後此帳號的所有 API 呼叫改由該代理出口；代理節點在「設定」頁管理。
                      </p>
                    </div>
                  </div>
                </div>
              </Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => setAccountOpen(false)}>
                  取消
                </Button>
                <Button
                  isDisabled={saving || !accountForm.name || (!editingAccountId && (!accountForm.accessKeyId || !accountForm.secretAccessKey))}
                  onPress={saveAccount}
                >
                  {saving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : null}
                  儲存
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>

      {/* ─── AWS 開通區域對話框 ──────────────────────────── */}
      <Modal.Root isOpen={regionOpen} onOpenChange={setRegionOpen}>
        <Modal.Backdrop>
          <Modal.Container size="md">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>開通新區域 — {regionAccount?.name}</Modal.Heading>
              </Modal.Header>
              <Modal.Body>
                <p className="text-sm text-muted">
                  列出此 AWS 帳號的全部 Region；開通 opt-in 區域後需數分鐘才可供部署。
                </p>
                {loadingRegions ? (
                  <div className="flex py-8 text-sm text-muted">
                    <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
                  </div>
                ) : (
                  <div className="max-h-80 space-y-5 overflow-y-auto pr-1">
                    <div className="space-y-2">
                      <p className="text-sm font-medium">可部署（{activeRegions.length}）</p>
                      {activeRegions.map(r => (
                        <div key={r.region} className="flex items-center justify-between gap-2 rounded-md border px-3 py-2">
                          <span className="text-sm">{regionLabel(r.region)}</span>
                          <Chip variant="secondary">{regionStatusLabel(r.optInStatus)}</Chip>
                        </div>
                      ))}
                      {activeRegions.length === 0 ? (
                        <p className="text-xs text-muted">沒有已啟用的區域</p>
                      ) : null}
                    </div>
                    <div className="space-y-2">
                      <p className="text-sm font-medium">未啟用（{inactiveRegions.length}）</p>
                      {inactiveRegions.map(r => (
                        <div key={r.region} className="flex items-center justify-between gap-2 rounded-md border px-3 py-2">
                          <span className="text-sm">{regionLabel(r.region)}</span>
                          <Button
                            size="sm"
                            variant="secondary"
                            isDisabled={enablingRegion !== null}
                            onPress={() => enableRegion(r.region)}
                          >
                            {enablingRegion === r.region ? <Loader2 aria-hidden size={14} className="mr-2 animate-spin" /> : null}
                            開通
                          </Button>
                        </div>
                      ))}
                      {inactiveRegions.length === 0 ? (
                        <p className="text-xs text-muted">所有區域皆已啟用</p>
                      ) : null}
                    </div>
                  </div>
                )}
              </Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => setRegionOpen(false)}>
                  關閉
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>

      {/* ─── OCI 新增／編輯對話框 ──────────────────────────── */}
      <Modal.Root isOpen={ociAccountOpen} onOpenChange={setOciAccountOpen}>
        <Modal.Backdrop>
          <Modal.Container size="lg">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>{editingOciAccountId ? "編輯 OCI 帳號" : "新增 OCI 帳號"}</Modal.Heading>
              </Modal.Header>
              <Modal.Body className="min-w-0 overflow-x-hidden">
                <p className="text-sm text-muted">
                  於 OCI 主控台「User Settings → API Keys」產生 API Key；PEM 私鑰僅會加密寫入本機資料庫，
                  不會讀回瀏覽器。
                </p>
                {/* ~/.oci/config 貼上快速填入 */}
                <div className="grid gap-2 rounded-lg border border-divider p-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="grid gap-0.5">
                      <span className="text-sm font-medium">從 OCI CLI 設定檔快速填入</span>
                      <span className="text-xs text-muted">貼上 ~/.oci/config 內容，自動填入 Tenancy、User、Fingerprint 與 Region。</span>
                    </div>
                    <Button variant="ghost" size="sm" onPress={() => setOciPasteOpen(open => !open)}>
                      {ociPasteOpen ? "收起" : "展開"}
                    </Button>
                  </div>
                  {ociPasteOpen && (
                    <div className="grid gap-2">
                      <Textarea
                        aria-label="OCI CLI 設定檔內容"
                        className="font-mono text-xs"
                        rows={6}
                        placeholder={"[DEFAULT]\nuser=ocid1.user.oc1..aaaa…\nfingerprint=aa:bb:cc:…:ff\ntenancy=ocid1.tenancy.oc1..aaaa…\nregion=eu-frankfurt-1\nkey_file=<path to your private keyfile>"}
                        value={ociPasteText}
                        onChange={event => setOciPasteText(event.target.value)}
                      />
                      <div className="flex items-center justify-between gap-2">
                        <p className="text-xs text-muted">key_file 僅為本機路徑，瀏覽器無法讀取；PEM 私鑰仍需自行貼上。</p>
                        <Button size="sm" onPress={applyOciConfigPaste} isDisabled={!ociPasteText.trim()}>
                          解析並填入
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
                <div className="grid gap-4 py-2">
                  <div className="grid gap-2">
                    <label htmlFor="oci-account-name" className="text-sm font-medium">名稱</label>
                    <Input
                      id="oci-account-name"
                      value={ociAccountForm.name}
                      onChange={event => updateOciField("name", event.target.value)}
                    />
                  </div>
                  <div className="grid gap-2">
                    <label htmlFor="oci-tenancy-ocid" className="text-sm font-medium">Tenancy OCID</label>
                    <Input
                      id="oci-tenancy-ocid"
                      className="font-mono text-xs"
                      autoComplete="off"
                      placeholder="ocid1.tenancy.oc1..aaaa…"
                      value={ociAccountForm.tenancyOcid}
                      onChange={event => updateOciField("tenancyOcid", event.target.value)}
                    />
                  </div>
                  <div className="grid gap-2">
                    <label htmlFor="oci-user-ocid" className="text-sm font-medium">User OCID</label>
                    <Input
                      id="oci-user-ocid"
                      className="font-mono text-xs"
                      autoComplete="off"
                      placeholder="ocid1.user.oc1..aaaa…"
                      value={ociAccountForm.userOcid}
                      onChange={event => updateOciField("userOcid", event.target.value)}
                    />
                  </div>
                  <div className="grid min-w-0 gap-4 sm:grid-cols-2">
                    <div className="grid min-w-0 gap-2">
                      <label htmlFor="oci-fingerprint" className="text-sm font-medium">Fingerprint</label>
                      <Input
                        id="oci-fingerprint"
                        className="font-mono text-xs"
                        autoComplete="off"
                        placeholder="aa:bb:cc:…:ff"
                        value={ociAccountForm.fingerprint}
                        onChange={event => updateOciField("fingerprint", event.target.value)}
                      />
                    </div>
                    <div className="grid min-w-0 gap-2">
                      <label htmlFor="oci-region" className="text-sm font-medium">Region（操作區域）</label>
                      <CustomSelect
                        id="oci-region"
                        value={ociAccountForm.region}
                        onChange={value => updateOciField("region", value)}
                        placeholder="選擇區域"
                        options={ociRegionOptions}
                      />
                      <p className="text-xs text-muted">選擇此帳號要管理資源的已訂閱區域；貼上設定檔時會自動帶入 region。</p>
                    </div>
                  </div>
                  <div className="grid gap-2">
                    <label htmlFor="oci-compartment-ocid" className="text-sm font-medium">Compartment OCID（選填）</label>
                    <Input
                      id="oci-compartment-ocid"
                      className="font-mono text-xs"
                      autoComplete="off"
                      placeholder="ocid1.compartment.oc1..aaaa…（留空＝根 compartment）"
                      value={ociAccountForm.compartmentOcid}
                      onChange={event => updateOciField("compartmentOcid", event.target.value)}
                    />
                    <p className="text-xs text-muted">
                      Compartment 是 OCI 的資源分層容器；~/.oci/config 不含此欄。
                      留空時使用 tenancy 根 compartment（兩者 OCID 相同）。
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="oci-private-key" className="text-sm font-medium">
                      PEM 私鑰{editingOciAccountId ? "（留空表示不替換）" : ""}
                    </Label>
                    <Textarea
                      id="oci-private-key"
                      className="min-h-32 font-mono text-xs"
                      autoComplete="off"
                      spellCheck={false}
                      placeholder={"-----BEGIN PRIVATE KEY-----\n…\n-----END PRIVATE KEY-----"}
                      value={ociAccountForm.privateKeyPem}
                      onChange={event => updateOciField("privateKeyPem", event.target.value)}
                    />
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-1">
                    <div className="flex items-center justify-between rounded-lg border border-divider p-3">
                      <div className="space-y-0.5">
                        <Label htmlFor="oci-account-enabled" className="text-sm font-medium cursor-pointer">啟用帳號</Label>
                        <p className="text-xs text-muted">允許此帳號執行所有操作</p>
                      </div>
                      <Switch
                        id="oci-account-enabled"
                        checked={ociAccountForm.enabled}
                        onCheckedChange={checked => updateOciField("enabled", checked)}
                      />
                    </div>
                    <div className="flex items-center justify-between rounded-lg border border-divider p-3">
                      <div className="space-y-0.5">
                        <Label htmlFor="oci-account-default" className="text-sm font-medium cursor-pointer">設為預設</Label>
                        <p className="text-xs text-muted">作為預設選取的 OCI 帳號</p>
                      </div>
                      <Switch
                        id="oci-account-default"
                        checked={ociAccountForm.isDefault}
                        onCheckedChange={checked => updateOciField("isDefault", checked)}
                      />
                    </div>
                    <div className="grid gap-2">
                      <Label htmlFor="oci-account-proxy" className="text-sm font-medium">出口代理（選填）</Label>
                      <CustomSelect
                        id="oci-account-proxy"
                        value={ociAccountForm.proxyId ? String(ociAccountForm.proxyId) : ""}
                        onChange={value => updateOciField("proxyId", value ? Number(value) : null as unknown as string)}
                        options={[
                          { value: "", label: "不使用（直連）" },
                          ...proxyOptions.map(proxy => ({
                            value: String(proxy.id),
                            label: `${proxy.name}（${proxy.protocol}://${proxy.host}:${proxy.port}）`,
                          })),
                        ]}
                      />
                      <p className="text-xs text-muted">
                        綁定後此帳號的所有 OCI API 呼叫改由該代理出口。
                      </p>
                    </div>
                  </div>
                </div>
              </Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => setOciAccountOpen(false)}>
                  取消
                </Button>
                <Button
                  isDisabled={
                    savingOci
                    || !ociAccountForm.name
                    || !ociAccountForm.tenancyOcid
                    || !ociAccountForm.userOcid
                    || !ociAccountForm.fingerprint
                    || !ociAccountForm.region
                    || (!editingOciAccountId && !ociAccountForm.privateKeyPem.trim())
                  }
                  onPress={saveOciAccount}
                >
                  {savingOci ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : null}
                  儲存
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>

      {/* ─── OCI 已訂閱區域對話框 ───────────────────────────── */}
      <Modal.Root isOpen={ociRegionsOpen} onOpenChange={setOciRegionsOpen}>
        <Modal.Backdrop>
          <Modal.Container size="sm">
            <Modal.Dialog>
              <Modal.Header>
                <Modal.Heading>已訂閱區域{ociRegionsAccountName ? ` · ${ociRegionsAccountName}` : ""}</Modal.Heading>
              </Modal.Header>
              <Modal.Body>
                <p className="text-sm text-muted">
                  來自 OCI「ListRegionSubscriptions」；主為帳號 home region。
                  訂閱新區域請在 OCI 主控台「Region Management」操作後重新整理。
                </p>
                <div className="grid gap-2 py-2">
                  {ociRegionsLoading ? (
                    <div className="flex py-6 text-sm text-muted">
                      <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
                    </div>
                  ) : ociRegions.length === 0 ? (
                    <div className="border-y py-8 text-center text-sm text-muted">
                      尚未載入區域快取，按下方「重新整理」即時查詢。
                    </div>
                  ) : (
                    ociRegions.map(item => (
                      <div key={item.region} className="flex items-center justify-between gap-2 rounded-md border px-3 py-2">
                        <div className="min-w-0">
                          <p className="truncate text-sm">{ociRegionLabel(item.region)}</p>
                          {item.regionKey ? <p className="text-xs text-muted">OCID 段：{item.regionKey}</p> : null}
                        </div>
                        <div className="flex shrink-0 gap-1">
                          {item.isHomeRegion ? <Chip variant="default">主</Chip> : null}
                          <Chip variant={item.status === "READY" ? "secondary" : "soft"}>{item.status}</Chip>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </Modal.Body>
              <Modal.Footer>
                <Button variant="secondary" onPress={() => setOciRegionsOpen(false)}>關閉</Button>
                <Button
                  isDisabled={ociRegionsLoading || ociRegionsRefreshing || ociRegionsAccountId === null}
                  onPress={() => ociRegionsAccountId !== null && void refreshOciRegions(ociRegionsAccountId)}
                >
                  {ociRegionsRefreshing ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <RefreshCw aria-hidden size={16} className="mr-2" />}
                  重新整理
                </Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      </Modal.Root>
    </div>
  );
}
