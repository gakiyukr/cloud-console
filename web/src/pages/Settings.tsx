'use client'

// 設定：SSH 公鑰庫（部署登入用）、DDNS（Cloudflare）與人機驗證（Cap）。
import { useCallback, useEffect, useState } from "react";
import { Activity, Cloud, KeyRound, Loader2, Plus, Puzzle, RefreshCw, ShieldCheck, Trash2 } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Chip } from "@/components/chip";
import { useConfirm } from "@/components/confirm-provider";
import { FormModal } from "@/components/form-modal";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { readDeploymentStream } from "@/lib/deployment-stream";
import { AccountSecurityPanel } from "@/components/account-security-panel";
import { sshKeyTypeLabel, type SshPublicKeyOption } from "@/lib/ssh-keys";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { CustomSelect } from "@/components/ui/select";

type SettingsTab = "security" | "ssh" | "ddns" | "captcha" | "proxy" | "plugins"

const SETTINGS_TABS: Array<{ id: SettingsTab; label: string }> = [
  { id: "security", label: "帳戶安全" },
  { id: "ssh", label: "機器登入" },
  { id: "ddns", label: "DDNS" },
  { id: "captcha", label: "人機驗證" },
  { id: "proxy", label: "出口代理" },
  { id: "plugins", label: "插件" },
]

// 尾段自由文字（email、主機名等）作為備註顯示
function keyComment(publicKey: string) {
  const parts = publicKey.trim().split(/\s+/);
  return parts.length > 2 ? parts.slice(2).join(" ") : "";
}

// D1 datetime('now') 為 UTC 且無時區標記，補成 ISO 格式再轉本地時間
function formatCreatedAt(value: string) {
  if (!value) return "—";
  const date = new Date(`${value.replace(" ", "T")}Z`);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString("zh-TW");
}



export default function SettingsPage() {
  const confirm = useConfirm();
  const [activeTab, setActiveTab] = useState<SettingsTab>("security");
  const [keys, setKeys] = useState<SshPublicKeyOption[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [keyForm, setKeyForm] = useState({ label: "", publicKey: "" });
  const [keyOpen, setKeyOpen] = useState(false);

  // ── DDNS（Cloudflare）：多域名＋前綴綁定 ─────────────────
  interface DdnsDomain {
    id: number
    zoneName: string
    zoneId: string
    tokenHint: string
    createdAt: string
  }
  interface DdnsBinding {
    id: number
    domainId: number
    zoneName: string
    prefix: string
    fqdn: string
    machineId: number
    machineName: string
    machineInstanceId: string
    recordId: string | null
  }
  interface DdnsMachineOption {
    id: number
    name: string
    instanceId: string
    isWavelength: boolean
    platform: string
  }
  const [ddnsDomains, setDdnsDomains] = useState<DdnsDomain[]>([]);
  const [ddnsBindings, setDdnsBindings] = useState<DdnsBinding[]>([]);
  const [ddnsMachines, setDdnsMachines] = useState<DdnsMachineOption[]>([]);
  const [ddnsLoading, setDdnsLoading] = useState(true);
  const [ddnsDomainForm, setDdnsDomainForm] = useState({ token: "", zoneName: "" });
  const [ddnsDomainSaving, setDdnsDomainSaving] = useState(false);
  const [ddnsDomainOpen, setDdnsDomainOpen] = useState(false);
  const [ddnsBindingForm, setDdnsBindingForm] = useState({ domainId: "", prefix: "", machineId: "" });
  const [ddnsBindingSaving, setDdnsBindingSaving] = useState(false);
  const [ddnsBindingOpen, setDdnsBindingOpen] = useState(false);
  const [ddnsRemovingId, setDdnsRemovingId] = useState<string | null>(null);

  // ── 人機驗證（多渠道備援：Cap、Turnstile、hCaptcha） ────
  interface CaptchaProviderState {
    provider: "cap" | "turnstile" | "hcaptcha"
    name: string
    enabled: boolean
    configured: boolean
    endpoint: string
    siteKey: string
    secretHint: string | null
    source: string | null
  }

  const [captchaGlobalEnabled, setCaptchaGlobalEnabled] = useState(false);
  const [captchaProviders, setCaptchaProviders] = useState<CaptchaProviderState[]>([]);
  const [activeCaptchaTab, setActiveCaptchaTab] = useState<"cap" | "turnstile" | "hcaptcha">("cap");
  const [providerForms, setProviderForms] = useState<Record<string, { endpoint: string; siteKey: string; secret: string; enabled: boolean }>>({
    cap: { endpoint: "", siteKey: "", secret: "", enabled: true },
    turnstile: { endpoint: "", siteKey: "", secret: "", enabled: true },
    hcaptcha: { endpoint: "", siteKey: "", secret: "", enabled: true },
  });
  const [savingProvider, setSavingProvider] = useState<string | null>(null);
  const [captchaToggling, setCaptchaToggling] = useState(false);
  const [captchaLoading, setCaptchaLoading] = useState(true);

  // ── API 出口代理池（HTTP / HTTPS / SOCKS5）────────────────
  interface ProxyItem {
    id: number
    name: string
    protocol: "http" | "https" | "socks5"
    host: string
    port: number
    username: string
    passwordHint: string | null
  }

  interface ProxyTestResult {
    ok: boolean
    latencyMs?: number
    exitIp?: string
    error?: string
  }

  const [proxies, setProxies] = useState<ProxyItem[]>([]);
  const [proxyLoading, setProxyLoading] = useState(true);
  const [proxySaving, setProxySaving] = useState(false);
  const [proxyTesting, setProxyTesting] = useState(false);
  const [proxyDeleting, setProxyDeleting] = useState<number | null>(null);
  const [proxyTestResult, setProxyTestResult] = useState<ProxyTestResult | null>(null);
  const [proxyFormOpen, setProxyFormOpen] = useState(false);
  const [editingProxyId, setEditingProxyId] = useState<number | null>(null);
  const [proxyForm, setProxyForm] = useState({
    name: "",
    protocol: "http" as "http" | "https" | "socks5",
    host: "",
    port: 7890 as number | string,
    username: "",
    password: "",
  });

  // ── 插件（伺服器端工具）：AWS CLI 狀態與一鍵安裝 ─────────────────
  interface PluginItem {
    id: string
    name: string
    installed: boolean
    version: string
    installable: boolean
  }

  const [plugins, setPlugins] = useState<PluginItem[]>([]);
  const [pluginsLoading, setPluginsLoading] = useState(true);
  const [pluginInstalling, setPluginInstalling] = useState<string | null>(null);
  const [pluginLines, setPluginLines] = useState<string[]>([]);

  const loadPlugins = useCallback(async () => {
    setPluginsLoading(true);
    try {
      const response = await apiFetch("/api/plugins");
      if (!response.ok) return;
      const payload = await readJson<{ plugins?: PluginItem[] }>(response);
      setPlugins(payload.plugins ?? []);
    } catch {
      // 讀取失敗不影響其他設定
    } finally {
      setPluginsLoading(false);
    }
  }, []);

  const installPlugin = useCallback(async (plugin: PluginItem) => {
    if (pluginInstalling) return;
    const okToInstall = await confirm({
      title: plugin.installed ? `更新 ${plugin.name}` : `安裝 ${plugin.name}`,
      message: plugin.installed
        ? "將從 AWS 官方網站下載最新版，並以官方安裝器 --update 升級 /usr/local 下的安裝。"
        : "將從 AWS 官方網站下載 AWS CLI v2（linux）並以官方安裝器裝到 /usr/local（需以 root 運行服務）。完成後即可在「AWS CLI」頁使用。",
      confirmLabel: plugin.installed ? "更新" : "安裝",
    });
    if (!okToInstall) return;
    setPluginInstalling(plugin.id);
    setPluginLines([`開始${plugin.installed ? "更新" : "安裝"} ${plugin.name}…`]);
    try {
      const response = await apiFetch(`/api/plugins/${plugin.id}/install`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      });
      const payload = await readDeploymentStream(
        response,
        {
          onProgress: (_label, details) => {
            if (typeof details?.message === "string" && details.message) {
              setPluginLines(previous => [...previous, details.message as string]);
            }
          },
          stageLabels: {},
        },
        { idleTimeoutMs: 300_000 },
      );
      const version = String(payload.version ?? "");
      toast.success(version ? `${plugin.name} 已就緒：${version}` : `${plugin.name} 已就緒`);
      setPluginLines(previous => [...previous, `完成：${version || "已安裝"}`]);
      await loadPlugins();
    } catch (error) {
      const message = error instanceof Error ? error.message : "安裝失敗";
      setPluginLines(previous => [...previous, `✗ ${message}`]);
      toastDanger(message);
    } finally {
      setPluginInstalling(null);
    }
  }, [confirm, pluginInstalling, loadPlugins]);

  const loadCaptcha = useCallback(async () => {
    try {
      const response = await apiFetch("/api/captcha-settings");
      if (!response.ok) return;
      const payload = await readJson<{
        enabled?: boolean
        providers?: CaptchaProviderState[]
      }>(response);
      setCaptchaGlobalEnabled(Boolean(payload.enabled));
      if (payload.providers) {
        setCaptchaProviders(payload.providers);
        setProviderForms(previous => {
          const next = { ...previous };
          for (const item of payload.providers || []) {
            next[item.provider] = {
              endpoint: item.endpoint || previous[item.provider]?.endpoint || "",
              siteKey: item.siteKey || previous[item.provider]?.siteKey || "",
              secret: "",
              enabled: Boolean(item.enabled),
            };
          }
          return next;
        });
      }
    } catch {
      // 讀取失敗不影響其他設定
    } finally {
      setCaptchaLoading(false);
    }
  }, []);

  async function saveProviderConfig(providerId: string) {
    const form = providerForms[providerId];
    if (!form) return;
    setSavingProvider(providerId);
    try {
      const response = await apiFetch("/api/captcha-settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          provider: providerId,
          enabled: form.enabled,
          endpoint: form.endpoint.trim(),
          siteKey: form.siteKey.trim(),
          secret: form.secret.trim(),
        }),
      });
      const payload = await readJson<{ message?: string }>(response);
      if (!response.ok) throw new Error(await readError(response));
      toast.success(payload.message || "設定已儲存");
      setProviderForms(previous => ({
        ...previous,
        [providerId]: { ...previous[providerId], secret: "" },
      }));
      await loadCaptcha();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存設定失敗");
    } finally {
      setSavingProvider(null);
    }
  }

  async function removeProviderConfig(providerId: string) {
    if (!(await confirm({
      title: "移除驗證碼設定",
      message: `確定移除 ${providerId} 設定？`,
      confirmLabel: "移除",
      danger: true,
    }))) return;
    setSavingProvider(providerId);
    try {
      const response = await apiFetch(`/api/captcha-settings?provider=${encodeURIComponent(providerId)}`, {
        method: "DELETE",
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("設定已移除");
      await loadCaptcha();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "移除設定失敗");
    } finally {
      setSavingProvider(null);
    }
  }

  async function toggleGlobalCaptcha() {
    if (captchaToggling) return;
    setCaptchaToggling(true);
    try {
      const response = await apiFetch("/api/share-settings", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ captchaEnabled: !captchaGlobalEnabled }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast.success(captchaGlobalEnabled ? "分享頁人機驗證已停用" : "分享頁人機驗證已啟用");
      await loadCaptcha();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新人機驗證開關失敗");
    } finally {
      setCaptchaToggling(false);
    }
  }

  const loadDdns = useCallback(async () => {
    setDdnsLoading(true);
    try {
      const [bindingsRes, machinesRes] = await Promise.all([
        apiFetch("/api/ddns/bindings"),
        apiFetch("/api/machines?platform=ec2"),
      ]);
      if (bindingsRes.ok) {
        const payload = await readJson<{ bindings?: DdnsBinding[]; domains?: DdnsDomain[] }>(bindingsRes);
        setDdnsDomains(payload.domains || []);
        setDdnsBindings(payload.bindings || []);
      }
      if (machinesRes.ok) {
        const rows = await readJson<DdnsMachineOption[]>(machinesRes);
        setDdnsMachines((rows || []).filter(m => !m.isWavelength && m.platform === "ec2"));
      }
    } catch {
      // 讀取失敗不影響其他設定
    } finally {
      setDdnsLoading(false);
    }
  }, []);

  async function addDdnsDomain() {
    setDdnsDomainSaving(true);
    try {
      const response = await apiFetch("/api/ddns/domains", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          token: ddnsDomainForm.token.trim(),
          zoneName: ddnsDomainForm.zoneName.trim(),
        }),
      });
      const payload = await readJson<{ message?: string }>(response);
      if (!response.ok) throw new Error(await readError(response));
      toast.success(payload.message || "域名已新增");
      setDdnsDomainForm({ token: "", zoneName: "" });
      setDdnsDomainOpen(false);
      await loadDdns();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "新增域名失敗");
    } finally {
      setDdnsDomainSaving(false);
    }
  }

  async function removeDdnsDomain(domain: DdnsDomain) {
    if (!(await confirm({
      title: "移除 DDNS 域名",
      message: `確定移除域名「${domain.zoneName}」？其前綴綁定會一併清除（Cloudflare 記錄保留）。`,
      confirmLabel: "移除",
      danger: true,
    }))) return;
    setDdnsRemovingId(`domain-${domain.id}`);
    try {
      const response = await apiFetch(`/api/ddns/domains/${domain.id}`, { method: "DELETE" });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("域名已移除");
      await loadDdns();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "移除域名失敗");
    } finally {
      setDdnsRemovingId(null);
    }
  }

  async function addDdnsBinding() {
    setDdnsBindingSaving(true);
    try {
      const response = await apiFetch("/api/ddns/bindings", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          domainId: Number(ddnsBindingForm.domainId),
          prefix: ddnsBindingForm.prefix.trim().toLowerCase(),
          machineId: Number(ddnsBindingForm.machineId),
        }),
      });
      const payload = await readJson<{ message?: string }>(response);
      if (!response.ok) throw new Error(await readError(response));
      toast.success(payload.message || "前綴已綁定");
      setDdnsBindingForm({ domainId: "", prefix: "", machineId: "" });
      setDdnsBindingOpen(false);
      await loadDdns();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "綁定前綴失敗");
    } finally {
      setDdnsBindingSaving(false);
    }
  }

  async function removeDdnsBinding(binding: DdnsBinding) {
    if (!(await confirm({
      title: "移除 DDNS 綁定",
      message: `確定移除綁定「${binding.fqdn}」？Cloudflare 記錄會保留。`,
      confirmLabel: "移除",
      danger: true,
    }))) return;
    setDdnsRemovingId(`binding-${binding.id}`);
    try {
      const response = await apiFetch(`/api/ddns/bindings/${binding.id}`, { method: "DELETE" });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("綁定已移除");
      await loadDdns();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "移除綁定失敗");
    } finally {
      setDdnsRemovingId(null);
    }
  }

  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      const response = await apiFetch("/api/ssh-keys");
      if (!response.ok) throw new Error("載入公鑰清單失敗");
      const payload = await readJson<{ keys?: SshPublicKeyOption[] }>(response);
      setKeys(payload.keys || []);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入公鑰清單失敗");
    } finally {
      setLoading(false);
    }
  }, []);

  const loadProxies = useCallback(async () => {
    setProxyLoading(true);
    try {
      const response = await apiFetch("/api/proxies");
      if (!response.ok) return;
      const payload = await readJson<{ proxies?: ProxyItem[] }>(response);
      setProxies(payload.proxies || []);
    } catch {
      // 讀取失敗不阻礙主流程
    } finally {
      setProxyLoading(false);
    }
  }, []);

  function openNewProxy() {
    setEditingProxyId(null);
    setProxyForm({ name: "", protocol: "http", host: "", port: 7890, username: "", password: "" });
    setProxyTestResult(null);
    setProxyFormOpen(true);
  }

  function openEditProxy(item: ProxyItem) {
    setEditingProxyId(item.id);
    setProxyForm({
      name: item.name,
      protocol: item.protocol,
      host: item.host,
      port: item.port,
      username: item.username ?? "",
      password: "",
    });
    setProxyTestResult(null);
    setProxyFormOpen(true);
  }

  async function saveProxy() {
    setProxySaving(true);
    try {
      const portNum = Number(proxyForm.port);
      if (!proxyForm.name.trim()) {
        throw new Error("請輸入代理名稱");
      }
      if (!proxyForm.host.trim()) {
        throw new Error("請輸入代理伺服器地址（Host）");
      }
      if (Number.isNaN(portNum) || portNum < 1 || portNum > 65535) {
        throw new Error("代理端口必須介於 1 到 65535 之間");
      }
      const response = await apiFetch(editingProxyId ? `/api/proxies/${editingProxyId}` : "/api/proxies", {
        method: editingProxyId ? "PUT" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: proxyForm.name.trim(),
          protocol: proxyForm.protocol,
          host: proxyForm.host.trim(),
          port: portNum,
          username: proxyForm.username.trim(),
          password: proxyForm.password,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ message?: string }>(response);
      toast.success(payload.message || (editingProxyId ? "代理已更新" : "代理已新增"));
      setProxyFormOpen(false);
      await loadProxies();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "儲存代理失敗");
    } finally {
      setProxySaving(false);
    }
  }

  async function testProxy() {
    setProxyTesting(true);
    setProxyTestResult(null);
    try {
      const portNum = Number(proxyForm.port);
      if (!proxyForm.host.trim()) {
        throw new Error("請輸入代理伺服器地址（Host）");
      }
      if (Number.isNaN(portNum) || portNum < 1 || portNum > 65535) {
        throw new Error("代理端口必須介於 1 到 65535 之間");
      }
      // 編輯已存代理且密碼留空時，由伺服端取原密碼並帶入當前表單欄位測試；其餘直接用表單值
      const useStored = editingProxyId !== null && !proxyForm.password;
      const response = await apiFetch(useStored ? `/api/proxies/${editingProxyId}/test` : "/api/proxies/test", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          protocol: proxyForm.protocol,
          host: proxyForm.host.trim(),
          port: portNum,
          username: (proxyForm.username ?? "").trim(),
          ...(useStored ? {} : { password: proxyForm.password }),
        }),
      });
      const data = await readJson<ProxyTestResult>(response);
      setProxyTestResult(data);
      if (data.ok) {
        toast.success(`連線成功！出口 IP: ${data.exitIp}${data.latencyMs != null ? ` (${data.latencyMs}ms)` : ""}`);
      } else {
        toastDanger(data.error || "連線測試失敗");
      }
    } catch (error) {
      const msg = error instanceof Error ? error.message : "代理測試出錯";
      setProxyTestResult({ ok: false, error: msg });
      toastDanger(msg);
    } finally {
      setProxyTesting(false);
    }
  }

  async function deleteProxy(item: ProxyItem) {
    if (!(await confirm({
      title: "刪除代理",
      message: `確定刪除代理「${item.name}」？綁定此代理的帳號會改回直連。`,
      confirmLabel: "刪除",
      danger: true,
    }))) return;
    setProxyDeleting(item.id);
    try {
      const response = await apiFetch(`/api/proxies/${item.id}`, { method: "DELETE" });
      if (!response.ok) throw new Error(await readError(response));
      toast.success("代理已刪除");
      if (editingProxyId === item.id) setProxyFormOpen(false);
      await loadProxies();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除代理失敗");
    } finally {
      setProxyDeleting(null);
    }
  }

  useEffect(() => {
    let cancelled = false;
    async function init() {
      await loadData();
      if (cancelled) return;
      await loadDdns();
      await loadCaptcha();
      await loadProxies();
      await loadPlugins();
    }
    void init();
    return () => {
      cancelled = true;
    };
  }, [loadData, loadDdns, loadCaptcha, loadProxies, loadPlugins]);

  async function addKey() {
    setSaving(true);
    try {
      const response = await apiFetch("/api/ssh-keys", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ label: keyForm.label, publicKey: keyForm.publicKey.trim() }),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("SSH 公鑰已新增");
      setKeyForm({ label: "", publicKey: "" });
      setKeyOpen(false);
      await loadData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "新增 SSH 公鑰失敗");
    } finally {
      setSaving(false);
    }
  }

  async function removeKey(key: SshPublicKeyOption) {
    // 刪除是不可逆操作，需先取得使用者明確確認。
    if (!(await confirm({
      title: "刪除 SSH 公鑰",
      message: `確定刪除公鑰「${key.label}」？已部署的執行個體不受影響。`,
      confirmLabel: "刪除",
      danger: true,
    }))) {
      return;
    }
    try {
      const response = await apiFetch(`/api/ssh-keys/${key.id}`, { method: "DELETE" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("SSH 公鑰已刪除");
      await loadData();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除 SSH 公鑰失敗");
    }
  }

  return (
    <div className="flex w-full flex-col gap-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold tracking-tight">設定</h2>
          <p className="text-sm text-muted">帳戶安全、機器登入、DDNS、人機驗證與出口代理</p>
        </div>
        <Button variant="secondary" size="sm" onPress={() => window.location.reload()}>
          <RefreshCw aria-hidden size={16} />
          重新載入
        </Button>
      </div>

      <div className="grid gap-6 lg:grid-cols-[220px_1fr] lg:items-start">
        <nav aria-label="設定分類" className="flex gap-1 overflow-x-auto lg:sticky lg:top-24 lg:flex-col lg:overflow-visible">
          {SETTINGS_TABS.map(tab => (
            <button
              key={tab.id}
              type="button"
              aria-current={activeTab === tab.id ? "page" : undefined}
              onClick={() => setActiveTab(tab.id)}
              className={`shrink-0 rounded-lg px-4 py-2.5 text-left text-sm font-medium transition-colors ${
                activeTab === tab.id
                  ? "bg-accent text-accent-foreground"
                  : "text-muted hover:bg-default hover:text-foreground"
              }`}
            >
              {tab.label}
            </button>
          ))}
        </nav>

        <div className="min-w-0 space-y-6">
          <div className={activeTab === "security" ? "" : "hidden"}>
            <AccountSecurityPanel />
          </div>

          <div className={activeTab === "ssh" ? "" : "hidden"}>
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <KeyRound aria-hidden size={20} />
            <h3 className="text-lg font-semibold">機器登入公鑰</h3>
          </div>
          <Button size="sm" onPress={() => { setKeyForm({ label: "", publicKey: "" }); setKeyOpen(true); }}>
            <Plus aria-hidden size={16} />
            新增公鑰
          </Button>
        </div>

        {loading ? (
          <div className="flex py-8 text-sm text-muted">
            <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
          </div>
        ) : keys.length === 0 ? (
          <div className="border-y py-10 text-center text-sm text-muted">尚未新增任何公鑰</div>
        ) : (
          <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
            {keys.map(key => (
              <Card key={key.id} className="min-w-0">
                <Card.Content className="grid gap-3 p-6">
                  <div className="flex min-w-0 items-start justify-between gap-2">
                    <div className="min-w-0">
                      <h4 className="text-base font-semibold">{key.label}</h4>
                      <p className="truncate font-mono text-xs text-muted">{key.publicKey}</p>
                    </div>
                    <Chip variant="secondary">{sshKeyTypeLabel(key.publicKey)}</Chip>
                  </div>
                  <div className="flex min-w-0 flex-col gap-1 text-xs text-muted">
                    {keyComment(key.publicKey) ? <span>備註：{keyComment(key.publicKey)}</span> : null}
                    <span>加入時間：{formatCreatedAt(key.createdAt)}</span>
                  </div>
                  <div className="flex justify-end border-t pt-3">
                    <Button variant="ghost" aria-label="刪除公鑰" onPress={() => removeKey(key)}>
                      <Trash2 aria-hidden size={16} />
                    </Button>
                  </div>
                </Card.Content>
              </Card>
            ))}
          </div>
        )}
      </section>
          </div>

      {/* DDNS（Cloudflare）：多域名＋前綴綁定 */}
          <div className={activeTab === "ddns" ? "" : "hidden"}>
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Cloud aria-hidden size={20} />
            <h3 className="text-lg font-semibold">DDNS（Cloudflare）</h3>
            <Chip variant={ddnsDomains.length > 0 ? "primary" : "soft"} size="sm">
              {ddnsDomains.length} 個域名
            </Chip>
          </div>
          <Button size="sm" onPress={() => { setDdnsDomainForm({ token: "", zoneName: "" }); setDdnsDomainOpen(true); }}>
            <Plus aria-hidden size={16} />
            新增域名
          </Button>
        </div>

        <Card className="min-w-0">
          <Card.Content className="grid gap-4 p-6">
            <p className="text-sm text-muted">
              先新增域名（各自 Cloudflare API Token），再以「前綴 → 機器」綁定主機名。
              每次換 IP／開關機會自動更新對應的 DNS A 記錄（DNS-only、TTL 60）。
              一台機器可綁多個前綴；同一域名下相同前綴只能指向一台機器。
            </p>

            {/* 域名清單 */}
            {ddnsLoading ? (
              <div className="flex py-6 text-sm text-muted">
                <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
              </div>
            ) : ddnsDomains.length === 0 ? (
              <div className="border-y py-8 text-center text-sm text-muted">尚未新增任何域名</div>
            ) : (
              <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
                {ddnsDomains.map(domain => (
                  <Card key={domain.id} className="min-w-0">
                    <Card.Content className="grid gap-2 p-5">
                      <div className="flex min-w-0 items-start justify-between gap-2">
                        <div className="min-w-0">
                          <h4 className="truncate text-base font-semibold">{domain.zoneName}</h4>
                          <p className="text-xs text-muted">Token ····{domain.tokenHint}</p>
                        </div>
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label="移除域名"
                          isDisabled={ddnsRemovingId === `domain-${domain.id}`}
                          onPress={() => removeDdnsDomain(domain)}
                        >
                          {ddnsRemovingId === `domain-${domain.id}`
                            ? <Loader2 aria-hidden size={16} className="animate-spin" />
                            : <Trash2 aria-hidden size={16} />}
                        </Button>
                      </div>
                      <p className="text-xs text-muted">
                        綁定數：{ddnsBindings.filter(b => b.domainId === domain.id).length}
                      </p>
                    </Card.Content>
                  </Card>
                ))}
              </div>
            )}
          </Card.Content>
        </Card>

        <Card className="min-w-0">
          <Card.Content className="grid gap-4 p-6">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h4 className="text-base font-semibold">前綴綁定</h4>
              <Button
                size="sm"
                isDisabled={ddnsDomains.length === 0 || ddnsMachines.length === 0}
                onPress={() => { setDdnsBindingForm({ domainId: "", prefix: "", machineId: "" }); setDdnsBindingOpen(true); }}
              >
                <Plus aria-hidden size={16} />
                新增綁定
              </Button>
            </div>
            <p className="text-sm text-muted">
              完整主機名 = 前綴 + 所選域名。綁定後會立即同步一次 DNS。
            </p>

            {ddnsBindings.length === 0 ? (
              <div className="border-y py-8 text-center text-sm text-muted">尚未建立任何前綴綁定</div>
            ) : (
              <div className="overflow-x-auto rounded-md border">
                <table className="w-full text-sm">
                  <thead className="bg-surface-subtle text-left text-xs text-muted">
                    <tr>
                      <th className="px-3 py-2 font-medium">主機名</th>
                      <th className="px-3 py-2 font-medium">機器</th>
                      <th className="px-3 py-2 font-medium text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y">
                    {ddnsBindings.map(binding => (
                      <tr key={binding.id}>
                        <td className="px-3 py-2 font-mono text-xs">{binding.fqdn}</td>
                        <td className="px-3 py-2 text-xs">
                          {binding.machineName || binding.machineInstanceId}
                        </td>
                        <td className="px-3 py-2 text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            aria-label="移除綁定"
                            isDisabled={ddnsRemovingId === `binding-${binding.id}`}
                            onPress={() => removeDdnsBinding(binding)}
                          >
                            {ddnsRemovingId === `binding-${binding.id}`
                              ? <Loader2 aria-hidden size={16} className="animate-spin" />
                              : <Trash2 aria-hidden size={16} />}
                          </Button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card.Content>
        </Card>
      </section>
          </div>

      {/* 人機驗證（多渠道備援：Cap、Cloudflare Turnstile、hCaptcha） */}
          <div className={activeTab === "captcha" ? "" : "hidden"}>
      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <ShieldCheck aria-hidden size={20} />
          <h3 className="text-lg font-semibold">人機驗證（多渠道備援）</h3>
          <Chip variant={captchaGlobalEnabled ? "primary" : "soft"}>
            {captchaGlobalEnabled ? "已啟用" : "未啟用"}
          </Chip>
        </div>
        <Card className="min-w-0">
          <Card.Content className="grid gap-4 p-6">
            <p className="text-sm text-muted">
              啟用後分享頁訪客須通過人機驗證才能換 IP。支援同時配置 Cap、Cloudflare Turnstile 與 hCaptcha 作為備援；若訪客端某服務異常，可於彈窗一鍵切換渠道。
            </p>

            {/* 全域開關操作列 */}
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-divider bg-surface-subtle p-3">
              <div className="space-y-0.5">
                <Label htmlFor="captcha-global-switch" className="text-sm font-medium cursor-pointer">
                  分享頁人機驗證總閘門
                </Label>
                <p className="text-xs text-muted">
                  {captchaProviders.filter(p => p.configured && p.enabled).length > 0
                    ? `已啟用備援渠道（${captchaProviders.filter(p => p.configured && p.enabled).map(p => p.name).join("、")}）`
                    : "目前無已啟用且配置完成的渠道"}
                </p>
              </div>
              <div className="flex items-center gap-2">
                {captchaToggling ? <Loader2 aria-hidden size={16} className="animate-spin text-muted" /> : null}
                <Switch
                  id="captcha-global-switch"
                  checked={captchaGlobalEnabled}
                  disabled={captchaToggling || (!captchaGlobalEnabled && captchaProviders.filter(p => p.configured && p.enabled).length === 0)}
                  onCheckedChange={() => void toggleGlobalCaptcha()}
                />
              </div>
            </div>

            {/* 渠道切換分頁 */}
            <div className="flex flex-wrap items-center gap-2 border-b pb-3">
              {[
                { id: "cap", label: "Cap (trycap.dev)" },
                { id: "turnstile", label: "Cloudflare Turnstile" },
                { id: "hcaptcha", label: "hCaptcha" },
              ].map(tab => {
                const current = captchaProviders.find(p => p.provider === tab.id);
                const isSelected = activeCaptchaTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => setActiveCaptchaTab(tab.id as "cap" | "turnstile" | "hcaptcha")}
                    className={`flex items-center gap-2 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors ${
                      isSelected
                        ? "bg-primary text-primary-foreground shadow-sm"
                        : "bg-surface-subtle hover:bg-surface text-muted hover:text-foreground"
                    }`}
                  >
                    <span>{tab.label}</span>
                    {current ? (
                      <span className={`inline-block h-2 w-2 rounded-full ${
                        current.configured && current.enabled
                          ? (isSelected ? "bg-white" : "bg-success")
                          : current.configured
                          ? (isSelected ? "bg-white/60" : "bg-warning")
                          : (isSelected ? "bg-white/40" : "bg-danger")
                      }`} />
                    ) : null}
                  </button>
                );
              })}
            </div>

            {/* 當前選定渠道設定表單 */}
            {captchaLoading ? (
              <p className="text-sm text-muted">載入中…</p>
            ) : (() => {
              const current = captchaProviders.find(p => p.provider === activeCaptchaTab);
              const form = providerForms[activeCaptchaTab] || { endpoint: "", siteKey: "", secret: "", enabled: true };
              const isSaving = savingProvider === activeCaptchaTab;
              return (
                <div className="grid gap-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-3">
                      <Switch
                        id={`captcha-enable-${activeCaptchaTab}`}
                        checked={form.enabled}
                        onCheckedChange={checked => setProviderForms(prev => ({
                          ...prev,
                          [activeCaptchaTab]: { ...prev[activeCaptchaTab], enabled: checked }
                        }))}
                      />
                      <Label htmlFor={`captcha-enable-${activeCaptchaTab}`} className="text-sm font-medium cursor-pointer">
                        啟用 {current?.name || activeCaptchaTab} 渠道
                      </Label>
                    </div>

                    <div className="flex items-center gap-2 text-xs">
                      <span>狀態：</span>
                      <Chip variant={current?.configured ? "primary" : "soft"}>
                        {current?.configured ? (current.enabled ? "已配置且啟用" : "已配置但未啟用") : "未配置"}
                      </Chip>
                    </div>
                  </div>

                  {current?.configured ? (
                    <div className="grid gap-2 rounded-lg border bg-surface-subtle p-3 text-xs text-muted">
                      {activeCaptchaTab === "cap" && current.endpoint ? (
                        <div>實例網址：<span className="font-mono text-foreground">{current.endpoint}</span></div>
                      ) : null}
                      <div>Site Key：<span className="font-mono text-foreground">{current.siteKey}</span></div>
                      <div>Secret Key：<span className="font-mono text-foreground">{current.secretHint}</span> {current.source ? `（來源：${current.source === "db" ? "後臺設定" : "環境變量"}）` : ""}</div>
                    </div>
                  ) : null}

                  <div className="grid gap-3">
                    {activeCaptchaTab === "cap" ? (
                      <div className="grid gap-1.5">
                        <label className="text-xs font-medium">實例地址（Endpoint URL）</label>
                        <Input
                          type="url"
                          placeholder="例如：https://cap.example.com"
                          value={form.endpoint}
                          onChange={e => setProviderForms(prev => ({
                            ...prev,
                            cap: { ...prev.cap, endpoint: e.target.value }
                          }))}
                        />
                      </div>
                    ) : null}

                    <div className="grid gap-1.5">
                      <label className="text-xs font-medium">站點公鑰（Site Key）</label>
                      <Input
                        placeholder={activeCaptchaTab === "turnstile" ? "例如：0x4AAAAAA..." : activeCaptchaTab === "hcaptcha" ? "例如：10000000-ffff-ffff-ffff-000000000001" : "例如：k_site_..."}
                        value={form.siteKey}
                        onChange={e => setProviderForms(prev => ({
                          ...prev,
                          [activeCaptchaTab]: { ...prev[activeCaptchaTab], siteKey: e.target.value }
                        }))}
                      />
                    </div>

                    <div className="grid gap-1.5">
                      <label className="text-xs font-medium">
                        驗證私鑰（Secret Key）{current?.secretHint ? "（選填，留空即保留目前密鑰）" : ""}
                      </label>
                      <Input
                        type="password"
                        placeholder={current?.secretHint ? "留空即保留現有密鑰" : "Secret Key"}
                        value={form.secret}
                        onChange={e => setProviderForms(prev => ({
                          ...prev,
                          [activeCaptchaTab]: { ...prev[activeCaptchaTab], secret: e.target.value }
                        }))}
                      />
                    </div>
                  </div>

                  <div className="flex justify-between border-t pt-3">
                    {current?.source === "db" ? (
                      <Button
                        variant="danger"
                        isDisabled={isSaving}
                        onPress={() => removeProviderConfig(activeCaptchaTab)}
                      >
                        {isSaving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <Trash2 aria-hidden size={16} className="mr-2" />}
                        移除設定
                      </Button>
                    ) : <span />}

                    <Button
                      isDisabled={
                        isSaving ||
                        (activeCaptchaTab === "cap" && !form.endpoint) ||
                        !form.siteKey ||
                        (!form.secret && !current?.secretHint)
                      }
                      onPress={() => saveProviderConfig(activeCaptchaTab)}
                    >
                      {isSaving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : null}
                      儲存 {current?.name || activeCaptchaTab} 設定
                    </Button>
                  </div>
                </div>
              );
            })()}
          </Card.Content>
        </Card>
      </section>
          </div>

      {/* 出口代理池（HTTP / HTTPS / SOCKS5） */}
          <div className={activeTab === "proxy" ? "" : "hidden"}>
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Activity aria-hidden size={20} />
            <h3 className="text-lg font-semibold">出口代理池（HTTP / HTTPS / SOCKS5）</h3>
            <Chip variant={proxies.length > 0 ? "primary" : "soft"} size="sm">
              {proxies.length} 個節點
            </Chip>
          </div>
          <Button size="sm" onPress={openNewProxy}>
            <Plus aria-hidden size={16} />
            新增代理
          </Button>
        </div>

        <Card className="min-w-0">
          <Card.Content className="grid gap-4 p-6">
            <p className="text-sm text-muted">
              建立代理節點後，可到「帳號管理」為個別 AWS／OCI 帳號綁定出口代理——該帳號的所有 API
              呼叫（EC2／Lightsail／OCI／DDNS）將改由代理出口連線。未綁定的帳號維持直連。
            </p>

            <FormModal
              open={proxyFormOpen}
              onOpenChange={setProxyFormOpen}
              title={editingProxyId ? "編輯代理" : "新增代理"}
              size="lg"
              footer={(
                <>
                  <Button variant="secondary" onPress={() => setProxyFormOpen(false)}>取消</Button>
                  <Button variant="secondary" isDisabled={proxyTesting || !proxyForm.host} onPress={testProxy}>
                    {proxyTesting ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <Activity aria-hidden size={16} className="mr-2" />}
                    測試連線
                  </Button>
                  <Button isDisabled={proxySaving || !proxyForm.host || !proxyForm.name} onPress={saveProxy}>
                    {proxySaving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : null}
                    {editingProxyId ? "儲存變更" : "新增代理"}
                  </Button>
                </>
              )}
            >
              <div className="grid gap-4">
                <div className="grid gap-2">
                  <Label htmlFor="proxy-name" className="text-sm font-medium">代理名稱</Label>
                  <Input
                    id="proxy-name"
                    placeholder="例如： 家寬出口 / 機房 SOCKS5"
                    value={proxyForm.name}
                    onChange={event => setProxyForm(previous => ({ ...previous, name: event.target.value }))}
                  />
                </div>
                <div className="grid gap-4 md:grid-cols-4">
                  <div className="grid gap-2">
                    <Label htmlFor="proxy-protocol" className="text-sm font-medium">協定</Label>
                    <CustomSelect
                      value={proxyForm.protocol}
                      onChange={value => setProxyForm(previous => ({ ...previous, protocol: value as "http" | "https" | "socks5" }))}
                      options={[
                        { value: "http", label: "HTTP" },
                        { value: "https", label: "HTTPS" },
                        { value: "socks5", label: "SOCKS5" },
                      ]}
                    />
                  </div>
                  <div className="grid gap-2 md:col-span-2">
                    <Label htmlFor="proxy-host" className="text-sm font-medium">伺服器地址（Host）</Label>
                    <Input
                      id="proxy-host"
                      placeholder="例如：127.0.0.1 或 proxy.example.com"
                      value={proxyForm.host}
                      onChange={event => setProxyForm(previous => ({ ...previous, host: event.target.value }))}
                    />
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="proxy-port" className="text-sm font-medium">端口</Label>
                    <Input
                      id="proxy-port"
                      inputMode="numeric"
                      value={String(proxyForm.port)}
                      onChange={event => setProxyForm(previous => ({ ...previous, port: event.target.value }))}
                    />
                  </div>
                </div>
                <div className="grid gap-4 md:grid-cols-2">
                  <div className="grid gap-2">
                    <Label htmlFor="proxy-username" className="text-sm font-medium">帳號（選填）</Label>
                    <Input
                      id="proxy-username"
                      autoComplete="off"
                      value={proxyForm.username}
                      onChange={event => setProxyForm(previous => ({ ...previous, username: event.target.value }))}
                    />
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="proxy-password" className="text-sm font-medium">
                      密碼（選填）{editingProxyId ? "（留空即保留原密碼）" : ""}
                    </Label>
                    <Input
                      id="proxy-password"
                      type="password"
                      autoComplete="new-password"
                      placeholder={editingProxyId ? "留空即保留目前密碼" : "無驗證可留空"}
                      value={proxyForm.password}
                      onChange={event => setProxyForm(previous => ({ ...previous, password: event.target.value }))}
                    />
                  </div>
                </div>

                {proxyTestResult ? (
                  <div
                    className={`rounded-lg border p-3 text-sm ${
                      proxyTestResult.ok
                        ? "border-success/40 bg-success/10 text-foreground"
                        : "border-danger/40 bg-danger/10 text-foreground"
                    }`}
                  >
                    {proxyTestResult.ok ? (
                      <>
                        連線測試成功 — 出口 IP:{" "}
                        <span className="font-mono font-bold">{proxyTestResult.exitIp}</span>
                        {proxyTestResult.latencyMs != null ? ` · 延遲: ${proxyTestResult.latencyMs} ms` : ""}
                      </>
                    ) : (
                      <>連線測試失敗：{proxyTestResult.error || "連線逾時或代理拒絕連線"}</>
                    )}
                  </div>
                ) : null}

              </div>
            </FormModal>

            {proxyLoading ? (
              <div className="flex py-8 text-sm text-muted">
                <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入中...
              </div>
            ) : proxies.length === 0 ? (
              <div className="border-y py-10 text-center text-sm text-muted">
                代理池是空的。新增代理節點後即可在帳號管理綁定。
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
                {proxies.map(item => (
                  <Card key={item.id} className="min-w-0">
                    <Card.Content className="grid gap-3 p-6">
                      <div className="flex min-w-0 items-start justify-between gap-2">
                        <div className="min-w-0">
                          <h4 className="truncate text-base font-semibold">{item.name}</h4>
                          <p className="truncate font-mono text-xs text-muted">
                            {item.protocol}://{item.host}:{item.port}
                          </p>
                        </div>
                        <Chip variant="secondary" size="sm">{item.protocol.toUpperCase()}</Chip>
                      </div>
                      <div className="flex min-w-0 flex-col gap-1 text-xs text-muted">
                        <span>帳號：{item.username || "（無驗證）"}</span>
                        <span>密碼：{item.passwordHint ? `····${item.passwordHint}` : "（未設）"}</span>
                      </div>
                      <div className="flex justify-end gap-1 border-t pt-3">
                        <Button
                          variant="ghost"
                          size="sm"
                          isDisabled={proxyTesting}
                          onPress={() => openEditProxy(item)}
                        >
                          編輯
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          isDisabled={proxyTesting || proxyDeleting === item.id}
                          onPress={() => {
                            // 列表直接測試：由伺服端取原密碼
                            setProxyTesting(true);
                            void (async () => {
                              try {
                                const response = await apiFetch(`/api/proxies/${item.id}/test`, { method: "POST" });
                                const data = await readJson<ProxyTestResult>(response);
                                setProxyTestResult(data);
                                if (data.ok) {
                                  toast.success(`連線成功！出口 IP: ${data.exitIp}${data.latencyMs != null ? ` (${data.latencyMs}ms)` : ""}`);
                                } else {
                                  toastDanger(data.error || "連線測試失敗");
                                }
                              } catch (error) {
                                toastDanger(error instanceof Error ? error.message : "代理測試出錯");
                              } finally {
                                setProxyTesting(false);
                              }
                            })();
                          }}
                        >
                          {proxyTesting ? <Loader2 aria-hidden size={16} className="animate-spin" /> : "測試"}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label="刪除代理"
                          isDisabled={proxyDeleting === item.id}
                          onPress={() => deleteProxy(item)}
                        >
                          {proxyDeleting === item.id ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <Trash2 aria-hidden size={16} />}
                        </Button>
                      </div>
                    </Card.Content>
                  </Card>
                ))}
              </div>
            )}
          </Card.Content>
        </Card>
      </section>
          </div>

      {/* 插件：伺服器端工具的狀態與一鍵安裝 */}
          <div className={activeTab === "plugins" ? "" : "hidden"}>
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Puzzle aria-hidden size={20} />
            <h3 className="text-lg font-semibold">插件</h3>
          </div>
          <Button size="sm" variant="secondary" onPress={() => void loadPlugins()} isDisabled={pluginsLoading || pluginInstalling !== null}>
            <RefreshCw aria-hidden size={16} />
            重新檢查
          </Button>
        </div>

        <p className="text-sm text-muted">
          這裡管理伺服器上由控制台代為安裝的工具。安裝來源為官方發布管道，全程記錄在操作日誌。
        </p>

        {pluginsLoading ? (
          <div className="flex py-8 text-sm text-muted">
            <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />檢查中...
          </div>
        ) : (
          <Card className="min-w-0">
            <Card.Content className="grid gap-4 p-6">
              {plugins.map(plugin => (
                <div key={plugin.id} className="grid gap-3 border-b pb-4 last:border-b-0 last:pb-0">
                  <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <h4 className="text-base font-semibold">{plugin.name}</h4>
                        {plugin.installed ? (
                          <Chip variant="primary" size="sm">已安裝</Chip>
                        ) : (
                          <Chip variant="soft" size="sm">未安裝</Chip>
                        )}
                      </div>
                      <p className="mt-1 font-mono text-xs text-muted">{plugin.version || "—"}</p>
                    </div>
                    <Button
                      size="sm"
                      variant={plugin.installed ? "secondary" : "primary"}
                      isDisabled={!plugin.installable || pluginInstalling !== null}
                      onPress={() => void installPlugin(plugin)}
                    >
                      {pluginInstalling === plugin.id ? (
                        <>
                          <Loader2 aria-hidden size={16} className="animate-spin" />
                          {plugin.installed ? "更新中…" : "安裝中…"}
                        </>
                      ) : plugin.installed ? (
                        "更新"
                      ) : (
                        "安裝"
                      )}
                    </Button>
                  </div>
                  <p className="text-xs text-muted">
                    {plugin.id === "aws-cli"
                      ? "AWS 官方 CLI v2，供「AWS CLI」頁面執行指令使用；未安裝時該頁無法執行。"
                      : ""}
                    {!plugin.installable && " 此伺服器平台不支援自動安裝，請手動安裝。"}
                  </p>
                  {pluginInstalling === plugin.id && pluginLines.length > 0 && (
                    <div className="max-h-40 overflow-auto rounded-lg bg-zinc-950 p-3">
                      <pre className="whitespace-pre-wrap break-all font-mono text-xs leading-relaxed text-zinc-200">
                        {pluginLines.join("\n")}
                      </pre>
                    </div>
                  )}
                </div>
              ))}
            </Card.Content>
          </Card>
        )}
      </section>
          </div>
        </div>
      </div>

      <FormModal
        open={keyOpen}
        onOpenChange={setKeyOpen}
        title="新增 SSH 公鑰"
        footer={(
          <>
            <Button variant="secondary" onPress={() => setKeyOpen(false)}>取消</Button>
            <Button isDisabled={saving || !keyForm.label || !keyForm.publicKey} onPress={addKey}>
              {saving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <Plus aria-hidden size={16} className="mr-2" />}
              新增公鑰
            </Button>
          </>
        )}
      >
        <div className="grid gap-4">
          <p className="text-sm text-muted">
            金鑰儲存於本機資料庫並可在部署時重複選用；部署後以 root 登入且停用密碼認證。
          </p>
          <div className="grid gap-2">
            <label htmlFor="ssh-key-label" className="text-sm font-medium">名稱</label>
            <Input
              id="ssh-key-label"
              placeholder="例如： MacBook Pro"
              value={keyForm.label}
              onChange={event => setKeyForm(previous => ({ ...previous, label: event.target.value }))}
            />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="ssh-key-value" className="text-sm font-medium">公鑰內容</Label>
            <Textarea
              id="ssh-key-value"
              className="min-h-28 font-mono text-xs"
              placeholder="ssh-ed25519 AAAA... user@host"
              value={keyForm.publicKey}
              onChange={event => setKeyForm(previous => ({ ...previous, publicKey: event.target.value }))}
            />
            <p className="text-xs text-muted">支援 ssh-ed25519、ssh-rsa、ECDSA 與 FIDO2 金鑰，最多 10 行。</p>
          </div>
        </div>
      </FormModal>

      <FormModal
        open={ddnsDomainOpen}
        onOpenChange={setDdnsDomainOpen}
        title="新增 DDNS 域名"
        footer={(
          <>
            <Button variant="secondary" onPress={() => setDdnsDomainOpen(false)}>取消</Button>
            <Button
              isDisabled={ddnsDomainSaving || !ddnsDomainForm.token || !ddnsDomainForm.zoneName}
              onPress={addDdnsDomain}
            >
              {ddnsDomainSaving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <Plus aria-hidden size={16} className="mr-2" />}
              驗證並新增
            </Button>
          </>
        )}
      >
        <div className="grid gap-4">
          <div className="grid gap-2">
            <Label htmlFor="ddns-zone" className="text-sm font-medium">Zone 名稱</Label>
            <Input
              id="ddns-zone"
              placeholder="例如： example.com"
              value={ddnsDomainForm.zoneName}
              onChange={event => setDdnsDomainForm(previous => ({ ...previous, zoneName: event.target.value }))}
            />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="ddns-token" className="text-sm font-medium">API Token</Label>
            <Input
              id="ddns-token"
              type="password"
              placeholder="Cloudflare API Token（Zone.DNS Edit）"
              value={ddnsDomainForm.token}
              onChange={event => setDdnsDomainForm(previous => ({ ...previous, token: event.target.value }))}
            />
          </div>
        </div>
      </FormModal>

      <FormModal
        open={ddnsBindingOpen}
        onOpenChange={setDdnsBindingOpen}
        title="新增前綴綁定"
        footer={(
          <>
            <Button variant="secondary" onPress={() => setDdnsBindingOpen(false)}>取消</Button>
            <Button
              isDisabled={
                ddnsBindingSaving ||
                !ddnsBindingForm.domainId ||
                !ddnsBindingForm.prefix.trim() ||
                !ddnsBindingForm.machineId
              }
              onPress={addDdnsBinding}
            >
              {ddnsBindingSaving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <Plus aria-hidden size={16} className="mr-2" />}
              綁定並同步
            </Button>
          </>
        )}
      >
        <div className="grid gap-4">
          <div className="grid gap-2">
            <Label className="text-sm font-medium">域名</Label>
            <CustomSelect
              value={ddnsBindingForm.domainId}
              onChange={value => setDdnsBindingForm(previous => ({ ...previous, domainId: value }))}
              placeholder="選擇域名"
              options={ddnsDomains.map(domain => ({
                value: String(domain.id),
                label: domain.zoneName,
              }))}
            />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="ddns-prefix" className="text-sm font-medium">前綴</Label>
            <Input
              id="ddns-prefix"
              placeholder="例如： mybox 或 api.prod"
              value={ddnsBindingForm.prefix}
              onChange={event => setDdnsBindingForm(previous => ({ ...previous, prefix: event.target.value }))}
            />
          </div>
          <div className="grid gap-2">
            <Label className="text-sm font-medium">機器（EC2）</Label>
            <CustomSelect
              value={ddnsBindingForm.machineId}
              onChange={value => setDdnsBindingForm(previous => ({ ...previous, machineId: value }))}
              placeholder="選擇機器"
              options={ddnsMachines.map(machine => ({
                value: String(machine.id),
                label: `${machine.name || machine.instanceId}（${machine.instanceId}）`,
              }))}
            />
          </div>
          {ddnsBindingForm.domainId && ddnsBindingForm.prefix.trim() ? (
            <p className="text-xs text-muted">
              將建立：
              <span className="font-mono">
                {ddnsBindingForm.prefix.trim().toLowerCase()}.
                {ddnsDomains.find(d => String(d.id) === ddnsBindingForm.domainId)?.zoneName || "…"}
              </span>
            </p>
          ) : null}
        </div>
      </FormModal>
    </div>
  );
}