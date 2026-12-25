'use client'

// 「設定 → 帳戶安全」：登入方式摘要、owner_sub 鎖定狀態與單一登入
// （OIDC SSO）設定卡。client_secret 為寫入專用：已保存時留空代表沿用，
// API 只回 clientSecretSet 布林，永不回傳明文。
import { useCallback, useEffect, useState } from "react";
import { KeyRound, Loader2, Lock, RefreshCw, ShieldCheck, Unlock } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Chip } from "@/components/chip";
import { useConfirm } from "@/components/confirm-provider";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { apiFetch, primeCsrfToken, readError, readJson, toastDanger } from "@/lib/api-client";

interface OidcSettings {
  configured: boolean
  source: "d1" | "environment" | "none"
  enabled: boolean
  ownerEmail: string
  ownerSubLocked: boolean
  ownerSubPreview: string
  issuer: string
  clientId: string
  clientSecretSet: boolean
  redirectUrl: string
  scopes: string
  usernameClaim: string
  authMethod: "sso" | "emergency"
  email: string
}

const EMPTY_SETTINGS: OidcSettings = {
  configured: false,
  source: "none",
  enabled: false,
  ownerEmail: "",
  ownerSubLocked: false,
  ownerSubPreview: "",
  issuer: "",
  clientId: "",
  clientSecretSet: false,
  redirectUrl: "",
  scopes: "openid profile email",
  usernameClaim: "preferred_username",
  authMethod: "sso",
  email: "",
};

export function AccountSecurityPanel() {
  const confirm = useConfirm();
  const [settings, setSettings] = useState<OidcSettings>(EMPTY_SETTINGS);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [resettingSub, setResettingSub] = useState(false);
  const [clientSecret, setClientSecret] = useState("");
  const [form, setForm] = useState({
    enabled: false,
    ownerEmail: "",
    issuer: "",
    clientId: "",
    redirectUrl: "",
    scopes: "openid profile email",
    usernameClaim: "preferred_username",
  });

  const applySettings = useCallback((data: OidcSettings) => {
    setSettings(data);
    setForm({
      enabled: data.enabled,
      ownerEmail: data.ownerEmail,
      issuer: data.issuer,
      clientId: data.clientId,
      redirectUrl: data.redirectUrl,
      scopes: data.scopes,
      usernameClaim: data.usernameClaim,
    });
    setClientSecret("");
  }, []);

  const loadSettings = useCallback(async () => {
    setLoading(true);
    setLoadError("");
    try {
      const response = await apiFetch("/api/settings/oidc", { cache: "no-store" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const data = await readJson<OidcSettings>(response);
      applySettings(data);
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "讀取 SSO 設定失敗");
    } finally {
      setLoading(false);
    }
  }, [applySettings]);

  useEffect(() => {
    // 預熱 CSRF token，讓第一次測試／保存不用多一次 /api/session 往返
    apiFetch("/api/session")
      .then(response => (response.ok ? response.json() : null))
      .then(payload => primeCsrfToken((payload as { csrf_token?: unknown } | null)?.csrf_token))
      .catch(() => {});
    // 排入 microtask 後再觸發載入，避免 effect body 同步 setState 造成連鎖 render
    queueMicrotask(() => {
      void loadSettings();
    });
  }, [loadSettings]);

  function updateField<Key extends keyof typeof form>(key: Key, value: (typeof form)[Key]) {
    setForm(previous => ({ ...previous, [key]: value }));
  }

  function buildPayload() {
    return {
      ...form,
      clientSecret,
    };
  }

  async function testConnection() {
    if (testing) return;
    setTesting(true);
    try {
      const response = await apiFetch("/api/settings/oidc/test", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(buildPayload()),
      });
      const payload = await readJson<{ ok?: boolean; error?: string; issuer?: string; jwksKeys?: number; clientAuthMethod?: string }>(response);
      if (!response.ok || !payload.ok) {
        throw new Error(payload.error || (await readError(response)));
      }
      toast.success(
        `連線成功：${payload.issuer || "IdP"}（JWKS ${payload.jwksKeys ?? "?"} 把金鑰，client 認證 ${payload.clientAuthMethod === "basic" ? "client_secret_basic" : "client_secret_post"} 通過）`,
      );
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "連線測試失敗");
    } finally {
      setTesting(false);
    }
  }

  async function saveSettings() {
    if (saving) return;
    setSaving(true);
    try {
      const response = await apiFetch("/api/settings/oidc", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(buildPayload()),
      });
      const payload = await readJson<{ ok?: boolean; error?: string; clearedOwnerSub?: boolean; subClearReason?: string }>(response);
      if (!response.ok) {
        throw new Error(payload.error || (await readError(response)));
      }
      if (payload.clearedOwnerSub) {
        toast.success("設定已保存；因 owner_email 或 Issuer 變更，已清除 owner_sub 鎖定（下次 SSO 登入會重新綁定）");
      } else {
        toast.success("SSO 設定已保存");
      }
      await loadSettings();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "保存 SSO 設定失敗");
    } finally {
      setSaving(false);
    }
  }

  async function resetOwnerSub() {
    if (resettingSub) return;
    if (!(await confirm("確定清除 owner_sub 鎖定？下次 SSO 登入會重新綁定目前登入的帳號。"))) {
      return;
    }
    setResettingSub(true);
    try {
      const response = await apiFetch("/api/settings/owner-sub/reset", { method: "POST" });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      toast.success("已清除 owner_sub 鎖定");
      await loadSettings();
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "清除鎖定失敗");
    } finally {
      setResettingSub(false);
    }
  }

  if (loading) {
    return (
      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <ShieldCheck aria-hidden size={20} />
          <h3 className="text-lg font-semibold">帳戶安全</h3>
        </div>
        <div className="flex items-center text-sm text-muted">
          <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入認證設定...
        </div>
      </section>
    );
  }

  return (
    <section className="space-y-4">
      <div className="flex items-center gap-2">
        <ShieldCheck aria-hidden size={20} />
        <h3 className="text-lg font-semibold">帳戶安全</h3>
      </div>

      <Card>
        <Card.Content className="grid gap-4 p-6">
          <div className="flex flex-wrap items-center gap-3">
            <span className="text-sm text-muted">目前登入方式</span>
            {settings.authMethod === "emergency" ? (
              <Chip variant="primary"><KeyRound aria-hidden size={12} className="mr-1" />CLI 應急登入</Chip>
            ) : (
              <Chip variant="soft"><ShieldCheck aria-hidden size={12} className="mr-1" />SSO ({settings.email || settings.ownerEmail || "—"})</Chip>
            )}
            {settings.authMethod === "emergency" ? (
              <p className="text-xs text-danger">
                此工作階段 2 小時後失效。修復 SSO 後請登出並改用 SSO 登入。
              </p>
            ) : null}
          </div>

          <div className="grid gap-1 text-sm">
            <p className="text-muted">所有者信箱（owner_email）</p>
            <p className="font-medium">{settings.ownerEmail || "尚未設定"}</p>
          </div>

          <div className="flex flex-wrap items-center gap-3 rounded-lg border border-divider bg-surface-subtle p-4">
            {settings.ownerSubLocked ? (
              <>
                <Lock aria-hidden size={16} className="text-success" />
                <div className="min-w-0 flex-1 text-sm">
                  <p className="font-medium">owner_sub 已鎖定</p>
                  <p className="text-xs text-muted">
                    <code className="rounded bg-default px-1.5 py-0.5">{settings.ownerSubPreview}…</code>
                    （只顯示前 8 碼；修改 owner_email 或 Issuer 會自動清除）
                  </p>
                </div>
                <Button variant="ghost" size="sm" isDisabled={resettingSub} onPress={resetOwnerSub}>
                  {resettingSub ? <Loader2 aria-hidden size={14} className="mr-1 animate-spin" /> : <Unlock aria-hidden size={14} className="mr-1" />}
                  清除鎖定
                </Button>
              </>
            ) : (
              <>
                <Unlock aria-hidden size={16} className="text-muted" />
                <div className="min-w-0 flex-1 text-sm">
                  <p className="font-medium">owner_sub 未鎖定</p>
                  <p className="text-xs text-muted">下次 SSO 登入成功後會自動鎖定為該帳號的 sub。</p>
                </div>
              </>
            )}
          </div>
        </Card.Content>
      </Card>

      <Card>
        <Card.Content className="grid gap-5 p-6">
          <div>
            <h4 className="text-base font-semibold">單一登入（OIDC SSO）</h4>
            <p className="text-sm text-muted">
              {loadError
                ? `讀取目前設定失敗：${loadError}（仍可填入正確值後保存修復）`
                : `設定來源：${settings.source === "d1" ? "D1（優先）" : settings.source === "environment" ? "環境變數（D1 尚無設定）" : "尚未設定"}`}
            </p>
          </div>

          <div className="flex items-center justify-between gap-4 rounded-lg border border-divider p-4">
            <div>
              <p className="text-sm font-medium">啟用 SSO</p>
              <p className="text-xs text-muted">
                啟用時保存前會先驗證 discovery、JWKS 與 client 憑證；關閉時可保存草稿（應急修復用）。
              </p>
            </div>
            <Switch
              checked={form.enabled}
              onCheckedChange={checked => updateField("enabled", checked)}
              aria-label="啟用 SSO"
            />
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <div className="grid gap-2">
              <Label htmlFor="oidc-owner-email" className="text-sm font-medium">所有者信箱（owner_email）</Label>
              <Input
                id="oidc-owner-email"
                type="email"
                value={form.ownerEmail}
                onChange={event => updateField("ownerEmail", event.target.value)}
                placeholder="owner@example.com"
                autoComplete="off"
              />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-issuer" className="text-sm font-medium">Issuer</Label>
              <Input
                id="oidc-issuer"
                value={form.issuer}
                onChange={event => updateField("issuer", event.target.value)}
                placeholder="https://auth.nekomusume.uk/application/o/cloud-console/"
                autoComplete="off"
              />
              <p className="text-xs text-muted">可貼 Issuer 或完整 discovery URL；尾斜線會自動正規化。</p>
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-client-id" className="text-sm font-medium">Client ID</Label>
              <Input
                id="oidc-client-id"
                value={form.clientId}
                onChange={event => updateField("clientId", event.target.value)}
                autoComplete="off"
              />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-client-secret" className="text-sm font-medium">Client Secret</Label>
              <Input
                id="oidc-client-secret"
                type="password"
                value={clientSecret}
                onChange={event => setClientSecret(event.target.value)}
                placeholder={settings.clientSecretSet ? "已保存；留空代表沿用" : "輸入 Client Secret"}
                autoComplete="new-password"
              />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-redirect-url" className="text-sm font-medium">Redirect URL（選填）</Label>
              <Input
                id="oidc-redirect-url"
                value={form.redirectUrl}
                onChange={event => updateField("redirectUrl", event.target.value)}
                placeholder="https://cloud-console.gakiyukr.workers.dev/api/auth/callback"
                autoComplete="off"
              />
              <p className="text-xs text-muted">留空時依請求來源自動組出 /api/auth/callback。</p>
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-scopes" className="text-sm font-medium">Scopes</Label>
              <Input
                id="oidc-scopes"
                value={form.scopes}
                onChange={event => updateField("scopes", event.target.value)}
                placeholder="openid profile email"
                autoComplete="off"
              />
              <p className="text-xs text-muted">以空白或逗號分隔；openid 會自動補上。</p>
            </div>
            <div className="grid gap-2">
              <Label htmlFor="oidc-username-claim" className="text-sm font-medium">Username claim</Label>
              <Input
                id="oidc-username-claim"
                value={form.usernameClaim}
                onChange={event => updateField("usernameClaim", event.target.value)}
                placeholder="preferred_username"
                autoComplete="off"
              />
            </div>
          </div>

          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="ghost" isDisabled={testing || saving} onPress={testConnection}>
              {testing ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <RefreshCw aria-hidden size={16} className="mr-2" />}
              測試連線
            </Button>
            <Button isDisabled={saving || testing} onPress={saveSettings}>
              {saving ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" /> : <ShieldCheck aria-hidden size={16} className="mr-2" />}
              保存 SSO 設定
            </Button>
          </div>
        </Card.Content>
      </Card>
    </section>
  );
}
