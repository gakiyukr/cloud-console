import { useCallback, useEffect, useState } from 'react'
import { Loader2, RefreshCw, ShieldCheck, UserPlus } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Account = { id: number; name: string; region: string; planType?: string | null }
type Region = { region: string; status?: string; isHomeRegion?: boolean }
type Tenancy = { id: string; name: string; description: string; homeRegionKey: string }
type IAMUser = {
  id: string; name: string; email: string; description: string; state: string
  isMfaActivated: boolean; timeCreated: string; lastLogin: string
}
type TenantPayload = { tenancy: Tenancy; users: IAMUser[]; regions: Region[]; region: string }
type PlanType = { planType: string; accountType: string }
type IAMSettings = { passwordExpiresAfter: number | null; recipients: string[]; domainUrl: string }

export default function TenantPage() {
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState('')
  const [regions, setRegions] = useState<Region[]>([])
  const [region, setRegion] = useState('')
  const [tenant, setTenant] = useState<TenantPayload | null>(null)
  const [plan, setPlan] = useState<PlanType | null>(null)
  const [loading, setLoading] = useState(false)
  const [planLoading, setPlanLoading] = useState(false)
  const [form, setForm] = useState({ name: '', email: '', description: '', admin: true })
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<IAMUser | null>(null)
  const [editForm, setEditForm] = useState({ email: '', description: '' })
  const [oneTimePassword, setOneTimePassword] = useState('')
  const [settings, setSettings] = useState<IAMSettings | null>(null)
  const [settingsError, setSettingsError] = useState('')
  const [passwordDays, setPasswordDays] = useState('90')
  const [recipientsText, setRecipientsText] = useState('')
  const [savingSettings, setSavingSettings] = useState(false)

  useEffect(() => {
    let cancelled = false
    ;(async () => {
      const response = await apiFetch('/api/oci-accounts')
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ accounts: Account[] }>(response)
      if (cancelled) return
      setAccounts(payload.accounts ?? [])
      if ((payload.accounts ?? []).length > 0) setAccountId(String(payload.accounts[0].id))
    })().catch(error => { if (!cancelled) toastDanger(error instanceof Error ? error.message : '載入 OCI 帳號失敗') })
    return () => { cancelled = true }
  }, [])

  useEffect(() => {
    if (!accountId) { setRegions([]); setRegion(''); return }
    let cancelled = false
    ;(async () => {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/regions`)
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ regions?: Region[] }>(response)
      if (cancelled) return
      const list = (payload.regions ?? []).filter(item => !item.status || item.status === 'READY')
      setRegions(list)
      const home = list.find(item => item.isHomeRegion)
      setRegion(home?.region || list[0]?.region || '')
    })().catch(error => { if (!cancelled) toastDanger(error instanceof Error ? error.message : '載入區域失敗') })
    return () => { cancelled = true }
  }, [accountId])

  const loadTenant = useCallback(async (targetAccountId: string, targetRegion: string) => {
    if (!targetAccountId || !targetRegion) { setTenant(null); return }
    setLoading(true)
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(targetAccountId)}/tenant?region=${encodeURIComponent(targetRegion)}`)
      if (!response.ok) throw new Error(await readError(response))
      setTenant(await readJson<TenantPayload>(response))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入租戶總覽失敗')
      setTenant(null)
    } finally {
      setLoading(false)
    }
  }, [])

  const loadSettings = useCallback(async (targetAccountId: string, targetRegion: string) => {
    if (!targetAccountId || !targetRegion) { setSettings(null); return }
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(targetAccountId)}/iam/settings?region=${encodeURIComponent(targetRegion)}`)
      if (!response.ok) {
        setSettings(null)
        setSettingsError(await readError(response))
        return
      }
      const payload = await readJson<IAMSettings>(response)
      setSettings(payload)
      setSettingsError('')
      setPasswordDays(payload.passwordExpiresAfter === null ? '0' : String(payload.passwordExpiresAfter))
      setRecipientsText((payload.recipients ?? []).join(', '))
    } catch (error) {
      setSettings(null)
      setSettingsError(error instanceof Error ? error.message : '讀取 Identity Domain 設定失敗')
    }
  }, [])

  useEffect(() => { void loadTenant(accountId, region) }, [accountId, region, loadTenant])
  useEffect(() => { void loadSettings(accountId, region) }, [accountId, region, loadSettings])

  async function runUserAction(user: IAMUser, action: string) {
    if (!accountId) return
    if ((action === 'delete' || action === 'clearApiKeys') && !window.confirm(action === 'delete' ? `確定刪除使用者 ${user.name}？` : `確定清除 ${user.name} 的全部 API Key？`)) return
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/iam/users/${encodeURIComponent(user.id)}/action`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ password?: string; count?: number }>(response)
      if (action === 'resetPassword') {
        setOneTimePassword(payload.password ?? '')
        toast.success('已重設控制台密碼（僅顯示一次）')
      } else if (action === 'clearApiKeys') {
        toast.success(`已清除 ${payload.count ?? 0} 個 API Key`)
      } else {
        toast.success('已刪除使用者')
      }
      await loadTenant(accountId, region)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '操作失敗')
    }
  }

  async function createUser() {
    if (!accountId) return
    setCreating(true)
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/iam/users?region=${encodeURIComponent(region)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...form, description: form.description.trim() }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已建立 IAM 使用者')
      setForm({ name: '', email: '', description: '', admin: true })
      await loadTenant(accountId, region)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '建立使用者失敗')
    } finally {
      setCreating(false)
    }
  }

  async function saveEdit() {
    if (!accountId || !editing) return
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/iam/users/${encodeURIComponent(editing.id)}/action`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'update', email: editForm.email.trim(), description: editForm.description.trim() }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已更新使用者')
      setEditing(null)
      await loadTenant(accountId, region)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '更新使用者失敗')
    }
  }

  async function detectPlan() {
    if (!accountId) return
    setPlanLoading(true)
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/plan-type?region=${encodeURIComponent(region)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}',
      })
      if (!response.ok) throw new Error(await readError(response))
      setPlan(await readJson<PlanType>(response))
      toast.success('已取得套餐類型')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '套餐查詢失敗')
    } finally {
      setPlanLoading(false)
    }
  }

  async function savePasswordExpiry() {
    if (!accountId) return
    const days = Number(passwordDays)
    if (!Number.isInteger(days) || days < 0 || days > 99999) { toastDanger('天數須為 0-99999'); return }
    setSavingSettings(true)
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/iam/settings/password-expiry?region=${encodeURIComponent(region)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ days }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(days === 0 ? '已設為永不過期' : `已設為 ${days} 天過期`)
      await loadSettings(accountId, region)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '設定失敗')
    } finally {
      setSavingSettings(false)
    }
  }

  async function saveRecipients() {
    if (!accountId) return
    const recipients = recipientsText.split(/[,;\s]+/).map(value => value.trim()).filter(Boolean)
    if (recipients.length > 10) { toastDanger('收件人最多 10 個'); return }
    setSavingSettings(true)
    try {
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/iam/settings/notification-recipients?region=${encodeURIComponent(region)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ recipients }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已更新通知收件人')
      await loadSettings(accountId, region)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '設定失敗')
    } finally {
      setSavingSettings(false)
    }
  }

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><ShieldCheck size={20} /> OCI 租戶與 IAM</h1>
          <p className="mt-1 text-sm text-default-500">Tenancy 資訊、套餐、IAM 使用者、密碼策略與通知收件人。</p>
        </div>
        <Button size="sm" isDisabled={loading} onPress={() => loadTenant(accountId, region)}>
          {loading ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />} 重新整理
        </Button>
      </div>

      <Card><Card.Content className="grid gap-3 p-4 sm:grid-cols-2">
        <label className="grid gap-1 text-sm"><span className="text-default-600">OCI 帳號</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={accountId} onChange={e => { setAccountId(e.target.value); setPlan(null) }}>
            {accounts.map(account => <option key={account.id} value={account.id}>{account.name}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Region</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={region} onChange={e => setRegion(e.target.value)}>
            {regions.map(item => <option key={item.region} value={item.region}>{item.region}{item.isHomeRegion ? '（Home）' : ''}</option>)}
          </select>
        </label>
      </Card.Content></Card>

      {tenant && (
        <Card><Card.Content className="grid gap-3 p-4">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <div><p className="text-xs text-default-500">Tenancy</p><p className="mt-1 font-medium">{tenant.tenancy.name || '—'}</p></div>
            <div><p className="text-xs text-default-500">Home Region</p><p className="mt-1 font-medium">{tenant.tenancy.homeRegionKey || '—'}</p></div>
            <div className="lg:col-span-2"><p className="text-xs text-default-500">OCID</p><p className="mt-1 break-all font-mono text-xs">{tenant.tenancy.id}</p></div>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <Button size="sm" variant="secondary" isDisabled={planLoading} onPress={detectPlan}>
              {planLoading ? <Loader2 className="animate-spin" size={15} /> : null} 偵測套餐
            </Button>
            {plan && <span className="text-sm text-default-600">套餐：{plan.planType}（{plan.accountType}）</span>}
            {!plan && accounts.find(account => String(account.id) === accountId)?.planType && (
              <span className="text-sm text-default-600">快取套餐：{accounts.find(account => String(account.id) === accountId)?.planType}</span>
            )}
          </div>
        </Card.Content></Card>
      )}

      {oneTimePassword && (
        <Card><Card.Content className="p-4">
          <p className="text-xs text-default-500">一次性控制台密碼（僅本次顯示，請立即保存）</p>
          <p className="mt-2 break-all rounded-lg bg-default-100 px-3 py-2 font-mono text-sm">{oneTimePassword}</p>
          <Button className="mt-3" size="sm" variant="secondary" onPress={() => setOneTimePassword('')}>關閉</Button>
        </Card.Content></Card>
      )}

      <Card><Card.Content className="grid gap-3 p-4">
        <h2 className="text-base font-semibold">建立 IAM 使用者</h2>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <label className="grid gap-1 text-sm"><span className="text-default-600">名稱</span>
            <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} />
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">Email</span>
            <input type="email" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={form.email} onChange={e => setForm({ ...form, email: e.target.value })} />
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">描述</span>
            <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={form.description} onChange={e => setForm({ ...form, description: e.target.value })} />
          </label>
          <label className="flex items-center gap-2 pt-6 text-sm">
            <input type="checkbox" checked={form.admin} onChange={e => setForm({ ...form, admin: e.target.checked })} /> 加入 Administrators
          </label>
        </div>
        <div>
          <Button size="sm" isDisabled={creating || !form.name || !form.email} onPress={createUser}>
            {creating ? <Loader2 className="animate-spin" size={15} /> : <UserPlus size={15} />} 建立使用者
          </Button>
        </div>
      </Card.Content></Card>

      <Card><Card.Content className="p-4">
        <h2 className="mb-3 text-base font-semibold">IAM 使用者（{tenant?.users.length ?? 0}）</h2>
        {tenant && tenant.users.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[820px] text-left text-sm">
              <thead className="text-xs text-default-500">
                <tr><th className="py-2">名稱</th><th>Email</th><th>狀態</th><th>MFA</th><th>最後登入</th><th>操作</th></tr>
              </thead>
              <tbody>
                {tenant.users.map(user => (
                  <tr key={user.id} className="border-t border-default-100">
                    <td className="py-2 text-xs">{user.name}{user.description && <span className="ml-1 text-default-400">（{user.description}）</span>}</td>
                    <td className="text-xs">{user.email || '—'}</td>
                    <td className="text-xs">{user.state}</td>
                    <td className="text-xs">{user.isMfaActivated ? '已啟用' : '未啟用'}</td>
                    <td className="text-xs">{user.lastLogin ? user.lastLogin.replace('T', ' ').slice(0, 19) : '—'}</td>
                    <td className="py-2">
                      <div className="flex flex-wrap gap-1">
                        <Button size="sm" variant="secondary" onPress={() => { setEditing(user); setEditForm({ email: user.email, description: user.description }) }}>編輯</Button>
                        <Button size="sm" variant="secondary" onPress={() => runUserAction(user, 'resetPassword')}>重設密碼</Button>
                        <Button size="sm" variant="secondary" onPress={() => runUserAction(user, 'clearApiKeys')}>清 API Key</Button>
                        <Button size="sm" variant="danger" onPress={() => runUserAction(user, 'delete')}>刪除</Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : <p className="text-sm text-default-500">{loading ? '載入中…' : '沒有使用者。'}</p>}
        {editing && (
          <div className="mt-4 grid gap-3 rounded-xl border border-default-200 p-3 sm:grid-cols-3">
            <label className="grid gap-1 text-sm"><span className="text-default-600">編輯 {editing.name}：Email</span>
              <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={editForm.email} onChange={e => setEditForm({ ...editForm, email: e.target.value })} />
            </label>
            <label className="grid gap-1 text-sm"><span className="text-default-600">描述</span>
              <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={editForm.description} onChange={e => setEditForm({ ...editForm, description: e.target.value })} />
            </label>
            <div className="flex items-end gap-2">
              <Button size="sm" onPress={saveEdit}>儲存</Button>
              <Button size="sm" variant="secondary" onPress={() => setEditing(null)}>取消</Button>
            </div>
          </div>
        )}
      </Card.Content></Card>

      <Card><Card.Content className="grid gap-4 p-4">
        <div>
          <h2 className="text-base font-semibold">Identity Domain 設定</h2>
          <p className="mt-1 text-xs text-default-500">需要 Identity Domain 管理權限；無權限時僅顯示錯誤訊息，不影響其他 IAM 功能。</p>
        </div>
        {settingsError ? <p className="rounded-lg bg-warning-50 px-3 py-2 text-sm text-warning-700">{settingsError}</p> : settings ? (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-sm"><span className="text-default-600">密碼過期天數（0 = 永不過期）</span>
                <input type="number" min={0} max={99999} className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={passwordDays} onChange={e => setPasswordDays(e.target.value)} />
              </label>
              <div className="flex items-end">
                <Button size="sm" isDisabled={savingSettings} onPress={savePasswordExpiry}>儲存密碼策略</Button>
              </div>
            </div>
            <label className="grid gap-1 text-sm"><span className="text-default-600">通知收件人（逗號分隔，最多 10 個）</span>
              <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={recipientsText} onChange={e => setRecipientsText(e.target.value)} />
            </label>
            <div className="flex items-center gap-3">
              <Button size="sm" isDisabled={savingSettings} onPress={saveRecipients}>儲存通知收件人</Button>
              <span className="break-all text-xs text-default-400">{settings.domainUrl}</span>
            </div>
          </>
        ) : <p className="text-sm text-default-500">載入 Identity Domain 設定中…</p>}
      </Card.Content></Card>
    </div>
  )
}
