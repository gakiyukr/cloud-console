'use client'

// OCI 租戶管理：tenancy 概覽、套餐偵測、IAM 使用者 CRUD（重置控制台密碼、
// 清除 API Key）、域級設定（密碼過期策略、通知收件人）。
import { useCallback, useEffect, useState } from "react";
import { Copy, Loader2, Plus, RefreshCw, Trash2 } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { NoSsr } from "@/components/no-ssr";
import { Table } from "@/components/table-lazy";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { truncateOcid } from "@/lib/ocid";
import { ociRegionLabel } from "@/lib/oci-regions";
import { formatOperationDate } from "@/lib/operation-log";
import { CustomSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";

interface OciAccountOption {
  id: number
  name: string
  region: string
}

interface IamUserRow {
  id: string
  name: string
  email: string
  description: string
  state: string
  isMfaActivated: boolean
  timeCreated: string | null
  lastLogin: string | null
}

interface RegionRow {
  region: string
  regionKey: string
  isHomeRegion: boolean
  status: string
}

interface TenancyPayload {
  tenancy: { id: string, name: string, description: string, homeRegionKey: string }
  users: IamUserRow[]
  regions: RegionRow[]
  region: string
}

const PLAN_LABELS: Record<string, string> = {
  FREE_TIER: "免費帳號",
  PAYG: "隨用隨付",
};

const EMPTY_USER_FORM = {
  name: "",
  email: "",
  description: "",
  admin: true,
};

export default function TenantPage() {
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [loading, setLoading] = useState(true);
  const [tenancy, setTenancy] = useState<TenancyPayload["tenancy"] | null>(null);
  const [users, setUsers] = useState<IamUserRow[]>([]);
  const [regions, setRegions] = useState<RegionRow[]>([]);
  const [region, setRegion] = useState("");
  const [planType, setPlanType] = useState<string>("");
  const [detectingPlan, setDetectingPlan] = useState(false);

  // 域設定
  const [settingsLoading, setSettingsLoading] = useState(false);
  const [settingsError, setSettingsError] = useState("");
  const [passwordDays, setPasswordDays] = useState("");
  const [currentDays, setCurrentDays] = useState<number | null>(null);
  const [recipients, setRecipients] = useState<string[]>([]);
  const [savingDays, setSavingDays] = useState(false);
  const [savingRecipients, setSavingRecipients] = useState(false);

  // 新增使用者
  const [createOpen, setCreateOpen] = useState(false);
  const [userForm, setUserForm] = useState(EMPTY_USER_FORM);
  const [creating, setCreating] = useState(false);

  // 編輯使用者
  const [editTarget, setEditTarget] = useState<IamUserRow | null>(null);
  const [editEmail, setEditEmail] = useState("");
  const [editDescription, setEditDescription] = useState("");
  const [savingEdit, setSavingEdit] = useState(false);

  // 一次性密碼
  const [oneTimePassword, setOneTimePassword] = useState<{ user: string, password: string } | null>(null);
  const [passwordTarget, setPasswordTarget] = useState<IamUserRow | null>(null);
  const [resetting, setResetting] = useState(false);

  // 清除 API Key
  const [clearKeyTarget, setClearKeyTarget] = useState<IamUserRow | null>(null);
  const [clearingKeys, setClearingKeys] = useState(false);

  // 刪除使用者
  const [deleteTarget, setDeleteTarget] = useState<IamUserRow | null>(null);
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

  const loadTenant = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) return;
    setLoading(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/tenant`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<TenancyPayload>(response);
      setTenancy(payload.tenancy);
      setUsers(payload.users);
      setRegions(payload.regions);
      setRegion(payload.region || "");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入租戶資訊失敗");
    } finally {
      setLoading(false);
    }
  }, []);

  const loadSettings = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) return;
    setSettingsLoading(true);
    setSettingsError("");
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/iam/settings`);
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const payload = await readJson<{ passwordExpiresAfter: number | null, recipients: string[] }>(response);
      setCurrentDays(payload.passwordExpiresAfter);
      setPasswordDays(payload.passwordExpiresAfter === null ? "" : String(payload.passwordExpiresAfter));
      setRecipients(payload.recipients);
    } catch (error) {
      setSettingsError(error instanceof Error ? error.message : "讀取域設定失敗");
    } finally {
      setSettingsLoading(false);
    }
  }, []);

  useEffect(() => {
    void (async () => {
      const loaded = await loadAccounts();
      if (loaded.length > 0) {
        const first = String(loaded[0].id);
        setAccountId(first);
        await Promise.all([loadTenant(first), loadSettings(first)]);
      } else {
        setLoading(false);
      }
    })();
  }, [loadAccounts, loadTenant, loadSettings]);

  async function handleAccountChange(value: string) {
    setAccountId(value);
    setPlanType("");
    await Promise.all([loadTenant(value), loadSettings(value)]);
  }

  async function detectPlan() {
    if (!accountId) return;
    setDetectingPlan(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/plan-type`, { method: "POST" });
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ planType: string, accountType: string }>(response);
      setPlanType(payload.planType);
      toast(`套餐：${PLAN_LABELS[payload.planType] || payload.planType || "未知"}${payload.accountType ? `（${payload.accountType}）` : ""}`);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "套餐偵測失敗");
    } finally {
      setDetectingPlan(false);
    }
  }

  async function submitCreateUser() {
    setCreating(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/iam/users`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: userForm.name.trim(),
          email: userForm.email.trim(),
          description: userForm.description.trim() || undefined,
          admin: userForm.admin,
        }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("使用者已建立");
      setCreateOpen(false);
      setUserForm(EMPTY_USER_FORM);
      await loadTenant(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "建立使用者失敗");
    } finally {
      setCreating(false);
    }
  }

  async function submitEditUser() {
    if (!editTarget) return;
    setSavingEdit(true);
    try {
      const response = await apiFetch(
        `/api/oci-accounts/${accountId}/iam/users/${encodeURIComponent(editTarget.id)}/action`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            action: "update",
            email: editEmail.trim(),
            description: editDescription.trim(),
          }),
        },
      );
      if (!response.ok) throw new Error(await readError(response));
      toast("使用者資料已更新");
      setEditTarget(null);
      await loadTenant(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新使用者失敗");
    } finally {
      setSavingEdit(false);
    }
  }

  async function submitResetPassword() {
    if (!passwordTarget) return;
    setResetting(true);
    try {
      const response = await apiFetch(
        `/api/oci-accounts/${accountId}/iam/users/${encodeURIComponent(passwordTarget.id)}/action`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "resetPassword" }),
        },
      );
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ password: string }>(response);
      setOneTimePassword({ user: passwordTarget.name || passwordTarget.id, password: payload.password });
      setPasswordTarget(null);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "重置密碼失敗");
    } finally {
      setResetting(false);
    }
  }

  async function submitClearKeys() {
    if (!clearKeyTarget) return;
    setClearingKeys(true);
    try {
      const response = await apiFetch(
        `/api/oci-accounts/${accountId}/iam/users/${encodeURIComponent(clearKeyTarget.id)}/action`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "clearApiKeys" }),
        },
      );
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ count: number }>(response);
      toast(`已清除 ${payload.count} 個 API Key`);
      setClearKeyTarget(null);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "清除 API Key 失敗");
    } finally {
      setClearingKeys(false);
    }
  }

  async function submitDeleteUser() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      const response = await apiFetch(
        `/api/oci-accounts/${accountId}/iam/users/${encodeURIComponent(deleteTarget.id)}/action`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "delete" }),
        },
      );
      if (!response.ok) throw new Error(await readError(response));
      toast("使用者已刪除");
      setDeleteTarget(null);
      await loadTenant(accountId);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "刪除使用者失敗");
    } finally {
      setDeleting(false);
    }
  }

  async function submitPasswordDays() {
    setSavingDays(true);
    try {
      const days = passwordDays.trim() === "" ? 0 : Number(passwordDays);
      const response = await apiFetch(`/api/oci-accounts/${accountId}/iam/settings/password-expiry`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ days }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast(days === 0 ? "已設為永不過期" : `密碼過期天數已設為 ${days}`);
      setCurrentDays(days);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "設定密碼策略失敗");
    } finally {
      setSavingDays(false);
    }
  }

  async function submitRecipients() {
    setSavingRecipients(true);
    try {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/iam/settings/notification-recipients`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ recipients: recipients.map(value => value.trim()).filter(Boolean) }),
      });
      if (!response.ok) throw new Error(await readError(response));
      toast("通知收件人已更新");
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "更新通知收件人失敗");
    } finally {
      setSavingRecipients(false);
    }
  }

  async function copyText(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      toast("已複製");
    } catch {
      toastDanger("複製失敗");
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold">OCI 租戶</h1>
          <p className="text-sm text-muted">
            IAM 使用者與域級設定（密碼策略、通知收件人）
            {region ? `｜${ociRegionLabel(region)}` : ""}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="w-56">
            <CustomSelect
              id="oci-tenant-account"
              value={accountId}
              options={accounts.map(account => ({
                value: String(account.id),
                label: `${account.name} (${ociRegionLabel(account.region)})`,
              }))}
              onChange={value => void handleAccountChange(value)}
            />
          </div>
          <Button
            size="sm"
            variant="secondary"
            isDisabled={loading || !accountId}
            onPress={() => void Promise.all([loadTenant(accountId), loadSettings(accountId)])}
          >
            <RefreshCw aria-hidden size={14} className={loading ? "animate-spin" : ""} />
            重新整理
          </Button>
        </div>
      </div>

      <Card>
        <Card.Header>
          <Card.Title>租戶概覽</Card.Title>
        </Card.Header>
        <Card.Content>
          {loading && !tenancy ? (
            <p className="py-4 text-center text-sm text-muted">載入中…</p>
          ) : tenancy ? (
            <div className="grid gap-4">
              <div className="grid gap-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium">{tenancy.name || "（未命名租戶）"}</span>
                  {planType ? (
                    <Chip variant="primary">{PLAN_LABELS[planType] || planType}</Chip>
                  ) : null}
                  <Button size="sm" variant="secondary" isDisabled={detectingPlan} onPress={() => void detectPlan()}>
                    {detectingPlan ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                    偵測套餐
                  </Button>
                </div>
                <button
                  type="button"
                  className="flex items-center gap-1 text-left font-mono text-xs text-muted hover:text-foreground"
                  onClick={() => void copyText(tenancy.id)}
                >
                  {truncateOcid(tenancy.id)}
                  <Copy aria-hidden size={12} />
                </button>
                {tenancy.description ? (
                  <p className="text-xs text-muted">租戶描述：{tenancy.description}</p>
                ) : null}
                {regions.length === 0 && tenancy.homeRegionKey ? (
                  <p className="text-xs text-muted">主區域：{tenancy.homeRegionKey}</p>
                ) : null}
              </div>
              <div className="flex flex-wrap gap-1.5">
                {regions.map(item => (
                  <Chip key={`${item.region}-${item.regionKey}`} variant={item.isHomeRegion ? "primary" : "soft"}>
                    {ociRegionLabel(item.region)}{item.isHomeRegion ? "（主）" : ""}
                  </Chip>
                ))}
              </div>
            </div>
          ) : (
            <p className="py-4 text-center text-sm text-muted">尚未載入租戶資訊</p>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <Card.Title>IAM 使用者（{users.length}）</Card.Title>
            <Button size="sm" variant="secondary" onPress={() => { setUserForm(EMPTY_USER_FORM); setCreateOpen(true); }}>
              <Plus aria-hidden size={14} />
              新增使用者
            </Button>
          </div>
        </Card.Header>
        <Card.Content>
          <NoSsr>
            <Table.Root>
              <Table.Content aria-label="IAM 使用者">
                <Table.Header>
                  <Table.Column isRowHeader>名稱</Table.Column>
                  <Table.Column>Email</Table.Column>
                  <Table.Column>狀態</Table.Column>
                  <Table.Column>MFA</Table.Column>
                  <Table.Column>建立時間</Table.Column>
                  <Table.Column>最後登入</Table.Column>
                  <Table.Column>操作</Table.Column>
                </Table.Header>
                <Table.Body>
                  {users.map(user => (
                    <Table.Row key={user.id}>
                      <Table.Cell>
                        <span className="block max-w-[160px] truncate text-sm" title={user.name}>{user.name || "—"}</span>
                      </Table.Cell>
                      <Table.Cell>
                        <span className="block max-w-[200px] truncate text-xs" title={user.email}>{user.email || "—"}</span>
                      </Table.Cell>
                      <Table.Cell>
                        <Chip variant={user.state === "ACTIVE" ? "primary" : "secondary"}>{user.state || "—"}</Chip>
                      </Table.Cell>
                      <Table.Cell className="text-xs">{user.isMfaActivated ? "已啟用" : "未啟用"}</Table.Cell>
                      <Table.Cell className="text-xs">{user.timeCreated ? formatOperationDate(user.timeCreated) : "—"}</Table.Cell>
                      <Table.Cell className="text-xs">{user.lastLogin ? formatOperationDate(user.lastLogin) : "—"}</Table.Cell>
                      <Table.Cell>
                        <div className="flex flex-nowrap items-center gap-1">
                          <Button
                            size="sm"
                            variant="secondary"
                            onPress={() => {
                              setEditTarget(user);
                              setEditEmail(user.email);
                              setEditDescription(user.description);
                            }}
                          >
                            編輯
                          </Button>
                          <Button size="sm" variant="secondary" onPress={() => setPasswordTarget(user)}>
                            重置密碼
                          </Button>
                          <Button size="sm" variant="secondary" onPress={() => setClearKeyTarget(user)}>
                            清 API Key
                          </Button>
                          <Button size="sm" variant="danger" aria-label="刪除使用者" onPress={() => setDeleteTarget(user)}>
                            <Trash2 aria-hidden size={14} />
                          </Button>
                        </div>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table.Content>
            </Table.Root>
          </NoSsr>
          {users.length === 0 ? (
            <p className="py-3 text-center text-xs text-muted">{loading ? "載入中…" : "沒有 IAM 使用者"}</p>
          ) : null}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <Card.Title>域設定</Card.Title>
        </Card.Header>
        <Card.Content>
          <p className="mb-4 text-xs text-muted">
            以下屬 Identity Domain 域級設定，需要目前 API Key 具備域管理權限；讀取失敗不影響上方使用者列表。
          </p>
          {settingsError ? (
            <p className="rounded-md border border-warning/40 bg-warning/10 p-3 text-xs text-warning">
              {settingsError}
            </p>
          ) : settingsLoading ? (
            <p className="py-3 text-center text-xs text-muted">載入中…</p>
          ) : (
            <div className="grid gap-6 lg:grid-cols-2">
              <div className="space-y-3">
                <div>
                  <p className="text-sm font-medium">密碼過期策略</p>
                  <p className="text-xs text-muted">
                    目前：{currentDays === null ? "未知" : currentDays === 0 ? "永不過期" : `${currentDays} 天`}
                  </p>
                </div>
                <div className="flex items-end gap-2">
                  <div className="grid flex-1 gap-1">
                    <Label htmlFor="password-days">天數（0 = 永不過期）</Label>
                    <Input
                      id="password-days"
                      type="number"
                      min={0}
                      max={99999}
                      value={passwordDays}
                      placeholder="0"
                      onChange={event => setPasswordDays(event.target.value)}
                    />
                  </div>
                  <Button size="sm" variant="secondary" isDisabled={savingDays} onPress={() => void submitPasswordDays()}>
                    {savingDays ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                    儲存
                  </Button>
                </div>
              </div>

              <div className="space-y-3">
                <div>
                  <p className="text-sm font-medium">域通知收件人</p>
                  <p className="text-xs text-muted">OCI 服務公告的收件 Email（最多 10 個）</p>
                </div>
                <div className="space-y-2">
                  {recipients.length === 0 ? (
                    <p className="text-xs text-muted">尚未設定收件人</p>
                  ) : null}
                  {recipients.map((email, index) => (
                    <div key={`recipient-${index}`} className="flex items-center gap-2">
                      <Input
                        value={email}
                        placeholder="admin@example.com"
                        onChange={event => setRecipients(prev => prev.map((item, i) => (i === index ? event.target.value : item)))}
                      />
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label="移除收件人"
                        onPress={() => setRecipients(prev => prev.filter((_, i) => i !== index))}
                      >
                        <Trash2 aria-hidden size={14} />
                      </Button>
                    </div>
                  ))}
                  <div className="flex gap-2">
                    <Button
                      size="sm"
                      variant="secondary"
                      isDisabled={recipients.length >= 10}
                      onPress={() => setRecipients(prev => [...prev, ""])}
                    >
                      <Plus aria-hidden size={14} />
                      新增收件人
                    </Button>
                    <Button size="sm" variant="secondary" isDisabled={savingRecipients} onPress={() => void submitRecipients()}>
                      {savingRecipients ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
                      儲存
                    </Button>
                  </div>
                </div>
              </div>
            </div>
          )}
        </Card.Content>
      </Card>

      {/* 新增使用者 */}
      <ConfirmDialog
        open={createOpen}
        onOpenChange={open => { if (!open) setCreateOpen(false); }}
        title="新增 IAM 使用者"
        confirmLabel={creating ? "建立中…" : "建立"}
        pending={creating}
        onConfirm={() => void submitCreateUser()}
      >
        <div className="grid gap-3 text-sm">
          <div className="grid gap-1">
            <Label htmlFor="iam-user-name">使用者名稱</Label>
            <Input
              id="iam-user-name"
              value={userForm.name}
              placeholder="tenant 內唯一"
              onChange={event => setUserForm(prev => ({ ...prev, name: event.target.value }))}
            />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="iam-user-email">Email</Label>
            <Input
              id="iam-user-email"
              type="email"
              value={userForm.email}
              placeholder="user@example.com"
              onChange={event => setUserForm(prev => ({ ...prev, email: event.target.value }))}
            />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="iam-user-description">描述（可選）</Label>
            <Input
              id="iam-user-description"
              value={userForm.description}
              onChange={event => setUserForm(prev => ({ ...prev, description: event.target.value }))}
            />
          </div>
          <div className="flex items-center justify-between rounded-md border border-divider p-3">
            <div className="space-y-0.5">
              <Label htmlFor="iam-user-admin" className="text-sm font-medium cursor-pointer">加入 Administrators 群組</Label>
              <p className="text-xs text-muted">擁有租戶全部權限；不勾選則只建立普通使用者</p>
            </div>
            <Switch
              id="iam-user-admin"
              checked={userForm.admin}
              onCheckedChange={value => setUserForm(prev => ({ ...prev, admin: value }))}
            />
          </div>
          <p className="text-xs text-muted">新使用者首次登入需依 OCI 提示設定密碼；此處不產生 API Key。</p>
        </div>
      </ConfirmDialog>

      {/* 編輯使用者 */}
      <ConfirmDialog
        open={editTarget !== null}
        onOpenChange={open => { if (!open) setEditTarget(null); }}
        title={`編輯使用者 · ${editTarget?.name || ""}`}
        confirmLabel={savingEdit ? "儲存中…" : "儲存"}
        pending={savingEdit}
        onConfirm={() => void submitEditUser()}
      >
        <div className="grid gap-3 text-sm">
          <div className="grid gap-1">
            <Label htmlFor="iam-edit-email">Email</Label>
            <Input id="iam-edit-email" type="email" value={editEmail} onChange={event => setEditEmail(event.target.value)} />
          </div>
          <div className="grid gap-1">
            <Label htmlFor="iam-edit-description">描述</Label>
            <Input id="iam-edit-description" value={editDescription} onChange={event => setEditDescription(event.target.value)} />
          </div>
        </div>
      </ConfirmDialog>

      {/* 重置控制台密碼 */}
      <ConfirmDialog
        open={passwordTarget !== null}
        onOpenChange={open => { if (!open) setPasswordTarget(null); }}
        title="重置控制台登入密碼"
        confirmLabel={resetting ? "重置中…" : "重置"}
        pending={resetting}
        onConfirm={() => void submitResetPassword()}
      >
        {passwordTarget ? (
          <p className="text-sm">
            將為「{passwordTarget.name}」產生新的 OCI 控制台登入密碼，僅顯示一次。確定執行？
          </p>
        ) : null}
      </ConfirmDialog>

      {/* 一次性密碼顯示 */}
      <ConfirmDialog
        open={oneTimePassword !== null}
        onOpenChange={open => { if (!open) setOneTimePassword(null); }}
        title="新的控制台密碼（僅顯示一次）"
        confirmLabel="我已保存"
        onConfirm={() => setOneTimePassword(null)}
      >
        {oneTimePassword ? (
          <div className="grid gap-2 text-sm">
            <p className="text-xs text-muted">使用者：{oneTimePassword.user}</p>
            <div className="flex items-center gap-2 rounded-md border border-divider bg-default p-3">
              <code className="min-w-0 flex-1 break-all font-mono text-xs">{oneTimePassword.password}</code>
              <Button size="sm" variant="ghost" aria-label="複製密碼" onPress={() => void copyText(oneTimePassword.password)}>
                <Copy aria-hidden size={14} />
              </Button>
            </div>
            <p className="text-xs text-danger">關閉後無法再次查看；請立即透過安全管道交付使用者。</p>
          </div>
        ) : null}
      </ConfirmDialog>

      {/* 清除 API Key */}
      <ConfirmDialog
        open={clearKeyTarget !== null}
        onOpenChange={open => { if (!open) setClearKeyTarget(null); }}
        title="清除 API Key"
        confirmLabel={clearingKeys ? "清除中…" : "清除"}
        pending={clearingKeys}
        danger
        onConfirm={() => void submitClearKeys()}
      >
        {clearKeyTarget ? (
          <p className="text-sm">
            將刪除「{clearKeyTarget.name}」的所有 API Key。使用這些 Key 的整合會立即失效，且不可恢復。確定執行？
          </p>
        ) : null}
      </ConfirmDialog>

      {/* 刪除使用者 */}
      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={open => { if (!open) setDeleteTarget(null); }}
        title="刪除 IAM 使用者"
        confirmLabel={deleting ? "刪除中…" : "刪除"}
        pending={deleting}
        danger
        onConfirm={() => void submitDeleteUser()}
      >
        {deleteTarget ? (
          <p className="text-sm">
            將刪除「{deleteTarget.name}」的 OCI IAM 帳號，該使用者將無法登入 OCI 控制台。確定執行？
          </p>
        ) : null}
      </ConfirmDialog>
    </div>
  );
}
