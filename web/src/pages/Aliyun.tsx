import { useCallback, useEffect, useState } from 'react'
import { Cloud, Loader2, Pencil, Play, Plus, RefreshCw, Settings, Trash2 } from 'lucide-react'
import { Chip } from '@/components/chip'
import { CustomSelect } from '@/components/ui/select'
import { AliyunAccountHealth } from '@/components/aliyun-account-health'
import { AliyunAuditPanel } from '@/components/aliyun-audit-panel'
import { AliyunEcsCreate } from '@/components/aliyun-ecs-create'
import { AliyunEcsResources } from '@/components/aliyun-ecs-resources'
import { AliyunSwasPanel } from '@/components/aliyun-swas-panel'
import { AliyunNetworkPanel } from '@/components/aliyun-network-panel'
import { AliyunOrchestrationPanel } from '@/components/aliyun-orchestration-panel'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { useConfirm } from '@/components/confirm-provider'
import { ALIYUN_REGION_OPTIONS, aliyunRegionLabel } from '@/lib/aliyun-regions'

type GuardInstance = {
  index: number
  name: string
  account_id?: number
  instance_id: string
  region: string
  paused: boolean
  actions_enabled: boolean
  limit_gb: number
  traffic_gb?: number | null
  status?: string | null
  level?: string | null
  message?: string | null
  bill_amount?: number | null
  bill_currency?: string | null
  bill_error?: string | null
  checked_at?: string | null
  cdt_enabled?: boolean | null
  cdt_known?: boolean | null
  cdt_error?: string | null
  pool?: string | null
  free_quota_gb?: number | null
  traffic_out_mbps?: number | null
  schedule_enabled: boolean
  schedule_start_time: string
  schedule_stop_time: string
  schedule_timezone: string
  schedule_target?: string | null
  next_schedule?: { at: string; action: string } | null
}

type GuardStatus = {
  instances: GuardInstance[]
  last_cycle_finished_at?: string | null
  last_cycle_ok?: boolean | null
  last_summary?: string | null
  cycle_count?: number | null
  interval_seconds: number
  notification_mode: string
  cdt_month_checked?: string | null
  telegram_configured: boolean
  guard_home: string
}

type FormState = {
  index?: number
  account_id: string
  name: string
  ak: string
  sk: string
  region: string
  instance_id: string
  traffic_limit_gb: string
  paused: boolean
  actions_enabled: boolean
  schedule_enabled: boolean
  schedule_start_time: string
  schedule_stop_time: string
  schedule_timezone: string
}

type ScheduleState = {
  index: number
  name: string
  enabled: boolean
  start_time: string
  stop_time: string
  timezone: string
}

const emptyForm = (): FormState => ({
  account_id: '', name: '', ak: '', sk: '', region: 'cn-hongkong', instance_id: '', traffic_limit_gb: '100',
  paused: false, actions_enabled: true, schedule_enabled: false,
  schedule_start_time: '08:00', schedule_stop_time: '23:00', schedule_timezone: 'Asia/Taipei',
})

function formFromInstance(item: GuardInstance): FormState {
  return {
    index: item.index, account_id: item.account_id ? String(item.account_id) : '', name: item.name, ak: '', sk: '', region: item.region,
    instance_id: item.instance_id, traffic_limit_gb: String(item.limit_gb),
    paused: item.paused, actions_enabled: item.actions_enabled,
    schedule_enabled: item.schedule_enabled,
    schedule_start_time: item.schedule_start_time, schedule_stop_time: item.schedule_stop_time,
    schedule_timezone: item.schedule_timezone,
  }
}

function levelClass(level?: string | null): string {
  switch (level) {
    case 'error': return 'text-danger'
    case 'warning': return 'text-warning'
    case 'action': return 'text-primary'
    case 'paused': return 'text-default-500'
    default: return 'text-success'
  }
}

const ALIYUN_STATUS_LABELS: Record<string, string> = {
  Running: '執行中',
  Stopped: '已停止',
  Starting: '啟動中',
  Stopping: '停止中',
  Pending: '建立中',
  Reboot: '重啟中',
  Unknown: '未知',
}

function aliyunStatusLabel(status?: string | null): string {
  return status ? (ALIYUN_STATUS_LABELS[status] || status) : ''
}

function ModalShell({ title, children, onClose }: { title: string; children: React.ReactNode; onClose: () => void }) {
  useEffect(() => {
    function handleKey(event: KeyboardEvent) {
      if (event.key === 'Escape') onClose()
    }
    document.addEventListener('keydown', handleKey)
    return () => document.removeEventListener('keydown', handleKey)
  }, [onClose])

  return (
    <div
      className="fixed inset-0 z-50 grid place-items-center bg-black/40 p-4"
      role="dialog"
      aria-modal="true"
      aria-label={title}
      onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
    >
      <div className="max-h-[90vh] w-full max-w-2xl overflow-auto rounded-xl border bg-white p-5 shadow-xl dark:bg-zinc-900">
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-lg font-semibold">{title}</h2>
          <button className="text-sm text-default-500 hover:underline" onClick={onClose}>關閉</button>
        </div>
        {children}
      </div>
    </div>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="grid gap-1 text-sm">
      <span className="text-default-600">{label}</span>
      {children}
    </label>
  )
}

const inputClass = 'w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm outline-none focus:border-default-400'

export default function AliyunPage() {
  const confirm = useConfirm()
  const [status, setStatus] = useState<GuardStatus | null>(null)
  const [accounts, setAccounts] = useState<Array<{ id: number; name: string; enabled: boolean }>>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string | null>(null)
  const [form, setForm] = useState<FormState | null>(null)
  const [schedule, setSchedule] = useState<ScheduleState | null>(null)
  const [settings, setSettings] = useState<{ interval: string; billing: string; mode: string } | null>(null)
  const [logs, setLogs] = useState<string[] | null>(null)
  const [activeTab, setActiveTab] = useState<'instances' | 'health' | 'audit' | 'ecs-create' | 'ecs-resources' | 'swas' | 'network' | 'orchestration'>('instances')
  const [selectedAccountId, setSelectedAccountId] = useState<string>('')

  const load = useCallback(async () => {
    const response = await apiFetch('/api/guard/status')
    if (!response.ok) throw new Error(await readError(response))
    setStatus(await readJson<GuardStatus>(response))
  }, [])

  useEffect(() => {
    let cancelled = false
    apiFetch('/api/aliyun-accounts')
      .then(response => response.ok ? readJson<{ accounts?: Array<{ id: number; name: string; enabled: boolean }> }>(response) : null)
      .then(payload => {
        if (cancelled || !payload) return
        const enabled = (payload.accounts ?? []).filter(account => account.enabled)
        setAccounts(enabled)
        setSelectedAccountId(previous => previous || (enabled[0] ? String(enabled[0].id) : ''))
      })
      .catch(() => undefined)
    load()
      .catch(error => { if (!cancelled) toastDanger(error instanceof Error ? error.message : '載入守護狀態失敗') })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [load])

  async function runCycle() {
    setBusy('run')
    try {
      const response = await apiFetch('/api/guard/run', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dry_run: false }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ results: unknown[] }>(response)
      toast.success(`檢測完成：${payload.results.length} 個實例`)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '檢測失敗')
    } finally {
      setBusy(null)
    }
  }

  async function power(item: GuardInstance, action: 'start' | 'stop') {
    if (action === 'stop' && !(await confirm(`確定要關閉「${item.name}」？`))) return
    setBusy(`power-${item.index}`)
    try {
      const response = await apiFetch(`/api/guard/instances/${item.index}/power`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ message?: string }>(response)
      toast.success(payload.message || '操作完成')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '操作失敗')
    } finally {
      setBusy(null)
    }
  }

  async function togglePause(item: GuardInstance) {
    setBusy(`pause-${item.index}`)
    try {
      const response = await apiFetch(`/api/guard/instances/${item.index}/pause`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ paused: !item.paused }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(item.paused ? '已恢復監控' : '已暫停監控')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '操作失敗')
    } finally {
      setBusy(null)
    }
  }

  async function remove(item: GuardInstance) {
    if (!(await confirm({
      title: '移除守護實例',
      message: `確定要從守護清單移除「${item.name}」？（不會刪除阿里雲執行個體）`,
      confirmLabel: '移除',
      danger: true,
    }))) return
    setBusy(`delete-${item.index}`)
    try {
      const response = await apiFetch(`/api/guard/instances/${item.index}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已移除')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '移除失敗')
    } finally {
      setBusy(null)
    }
  }

  async function saveForm() {
    if (!form) return
    setBusy('save')
    try {
      const body: Record<string, unknown> = {
        aliyun_account_id: form.account_id ? Number(form.account_id) : undefined,
        name: form.name, region: form.region, instance_id: form.instance_id,
        traffic_limit_gb: Number(form.traffic_limit_gb), paused: form.paused,
        actions_enabled: form.actions_enabled,
        schedule_enabled: form.schedule_enabled,
        schedule_start_time: form.schedule_start_time,
        schedule_stop_time: form.schedule_stop_time,
        schedule_timezone: form.schedule_timezone,
      }
      const path = form.index === undefined ? '/api/guard/instances' : `/api/guard/instances/${form.index}`
      const response = await apiFetch(path, {
        method: form.index === undefined ? 'POST' : 'PUT',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(form.index === undefined ? '已新增實例' : '已更新實例')
      setForm(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '儲存失敗')
    } finally {
      setBusy(null)
    }
  }

  async function saveSchedule() {
    if (!schedule) return
    setBusy('schedule')
    try {
      const response = await apiFetch(`/api/guard/instances/${schedule.index}/schedule`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          enabled: schedule.enabled, start_time: schedule.start_time,
          stop_time: schedule.stop_time, timezone: schedule.timezone,
        }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('排程已更新')
      setSchedule(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '排程更新失敗')
    } finally {
      setBusy(null)
    }
  }

  async function saveSettings() {
    if (!settings) return
    setBusy('settings')
    try {
      const response = await apiFetch('/api/guard/settings', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          interval_seconds: Number(settings.interval),
          billing_cache_seconds: Number(settings.billing),
          notification_mode: settings.mode,
        }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('設定已更新')
      setSettings(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '設定更新失敗')
    } finally {
      setBusy(null)
    }
  }

  async function showLogs() {
    setBusy('logs')
    try {
      const response = await apiFetch('/api/guard/logs?limit=300')
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ logs: string[] }>(response)
      setLogs(payload.logs)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '讀取日誌失敗')
    } finally {
      setBusy(null)
    }
  }

  if (loading) {
    return <div className="grid min-h-[40vh] place-items-center text-sm text-default-500"><Loader2 className="animate-spin" /></div>
  }

  const instances = status?.instances ?? []
  const tabs: Array<{ id: typeof activeTab; label: string }> = [
    { id: 'instances', label: '守護實例' },
    { id: 'health', label: '帳號與費用' },
    { id: 'audit', label: '隱形扣費體檢' },
    { id: 'ecs-create', label: 'ECS 建機' },
    { id: 'ecs-resources', label: 'ECS 資源' },
    { id: 'swas', label: 'SWAS 輕量' },
    { id: 'network', label: '網路資源' },
    { id: 'orchestration', label: '編排與整合' },
  ]

  return (
    <div className="grid gap-5">
      <nav aria-label="阿里雲功能" className="flex gap-1 overflow-x-auto border-b pb-2">
        {tabs.map(tab => (
          <button key={tab.id} type="button" aria-current={activeTab === tab.id ? 'page' : undefined}
            onClick={() => setActiveTab(tab.id)}
            className={`shrink-0 rounded-lg px-4 py-2 text-sm font-medium transition-colors ${
              activeTab === tab.id ? 'bg-accent text-accent-foreground' : 'text-muted hover:bg-default hover:text-foreground'
            }`}>
            {tab.label}
          </button>
        ))}
      </nav>

      {activeTab === 'health' ? (
        accounts.length === 0 ? (
          <p className="py-10 text-center text-sm text-muted">請先至「帳號管理 → 阿里雲」新增並啟用帳號。</p>
        ) : (
          <div className="space-y-4">
            <div className="w-72">
              <CustomSelect id="aliyun-health-account" value={selectedAccountId}
                options={accounts.map(account => ({ value: String(account.id), label: account.name }))}
                onChange={setSelectedAccountId} />
            </div>
            {selectedAccountId ? <AliyunAccountHealth accountId={Number(selectedAccountId)} /> : null}
          </div>
        )
      ) : null}

      {activeTab === 'audit' ? (
        accounts.length === 0 ? (
          <p className="py-10 text-center text-sm text-muted">請先至「帳號管理 → 阿里雲」新增並啟用帳號。</p>
        ) : (
          <div className="space-y-4">
            <div className="w-72">
              <CustomSelect id="aliyun-audit-account" value={selectedAccountId}
                options={accounts.map(account => ({ value: String(account.id), label: account.name }))}
                onChange={setSelectedAccountId} />
            </div>
            {selectedAccountId ? <AliyunAuditPanel accountId={Number(selectedAccountId)} /> : null}
          </div>
        )
      ) : null}

      {activeTab === 'ecs-create' || activeTab === 'ecs-resources' || activeTab === 'swas' || activeTab === 'network' || activeTab === 'orchestration' ? (
        accounts.length === 0 ? (
          <p className="py-10 text-center text-sm text-muted">請先至「帳號管理 → 阿里雲」新增並啟用帳號。</p>
        ) : (
          <div className="space-y-4">
            <div className="w-72">
              <CustomSelect id="aliyun-lifecycle-account" value={selectedAccountId}
                options={accounts.map(account => ({ value: String(account.id), label: account.name }))}
                onChange={setSelectedAccountId} />
            </div>
            {selectedAccountId ? (
              activeTab === 'ecs-create' ? <AliyunEcsCreate accountId={Number(selectedAccountId)} /> :
              activeTab === 'ecs-resources' ? <AliyunEcsResources accountId={Number(selectedAccountId)} /> :
              activeTab === 'swas' ? <AliyunSwasPanel accountId={Number(selectedAccountId)} /> :
              activeTab === 'network' ? <AliyunNetworkPanel accountId={Number(selectedAccountId)} /> :
              <AliyunOrchestrationPanel accountId={Number(selectedAccountId)} />
            ) : null}
          </div>
        )
      ) : null}

      <div className={activeTab === 'instances' ? 'grid gap-5' : 'hidden'}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Cloud size={20} /> 阿里雲守護</h1>
          <p className="mt-1 break-all text-sm text-default-500">
            CDT 流量保活與止損；守護資料位於 <code className="break-all">{status?.guard_home}</code>
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={runCycle}>
            {busy === 'run' ? <Loader2 className="animate-spin" size={16} /> : <Play size={16} />} 立即檢測
          </Button>
          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => setForm({ ...emptyForm(), account_id: accounts.find(account => account.enabled) ? String(accounts.find(account => account.enabled)!.id) : "" })}>
            <Plus size={16} /> 新增實例
          </Button>
          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => setSettings({
            interval: String(status?.interval_seconds ?? 300),
            billing: '3600',
            mode: status?.notification_mode || 'always',
          })}>
            <Settings size={16} /> 設定
          </Button>
          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={showLogs}>日誌</Button>
        </div>
      </div>

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card><Card.Content className="p-4">
          <p className="text-xs text-default-500">最近檢測</p>
          <p className="mt-1 text-sm font-medium">{status?.last_cycle_finished_at || '尚未檢測'}</p>
        </Card.Content></Card>
        <Card><Card.Content className="p-4">
          <p className="text-xs text-default-500">檢測結果</p>
          <p className={`mt-1 text-sm font-medium ${status?.last_cycle_ok === false ? 'text-danger' : 'text-success'}`}>
            {status?.last_summary || (status?.last_cycle_ok === false ? '有錯誤' : '正常')}
          </p>
        </Card.Content></Card>
        <Card><Card.Content className="p-4">
          <p className="text-xs text-default-500">實例 / 間隔</p>
          <p className="mt-1 text-sm font-medium">{instances.length} 個 · {status?.interval_seconds ?? 300} 秒</p>
        </Card.Content></Card>
        <Card><Card.Content className="p-4">
          <p className="text-xs text-default-500">Telegram</p>
          <p className="mt-1 text-sm font-medium">{status?.telegram_configured ? '已設定' : '未設定'}</p>
        </Card.Content></Card>
      </div>

      <Card className="min-w-0">
        <Card.Header className="flex flex-row items-center justify-between p-4">
          <Card.Title className="text-base">受管實例</Card.Title>
          <Button size="sm" variant="ghost" isDisabled={busy !== null} onPress={() => load().catch(error => toastDanger(String(error)))}>
            <RefreshCw size={16} /> 重新整理
          </Button>
        </Card.Header>
        <Card.Content className="overflow-x-auto p-0">
          <table className="min-w-[1100px] w-full text-left text-sm">
            <thead className="border-b text-xs text-default-500">
              <tr>
                <th className="p-3">名稱 / ID</th><th className="p-3">地區</th><th className="p-3">狀態</th>
                <th className="p-3">流量</th><th className="p-3">帳單</th><th className="p-3">排程</th>
                <th className="p-3">CDT / 即時</th><th className="p-3">最近訊息</th><th className="p-3 text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {instances.length === 0 ? (
                <tr><td colSpan={9} className="p-6 text-center text-default-500">尚未設定阿里雲實例。</td></tr>
              ) : instances.map(item => (
                <tr key={item.instance_id} className="border-b last:border-0">
                  <td className="p-3">
                    <p className="font-medium">{item.name}</p>
                    <p className="text-xs text-default-500">{item.instance_id}</p>
                  </td>
                  <td className="p-3">{aliyunRegionLabel(item.region)}</td>
                  <td className="p-3">
                    <span className={levelClass(item.level)}>{aliyunStatusLabel(item.status) || (item.paused ? '已暫停' : '未知')}</span>
                  </td>
                  <td className="p-3">
                    {typeof item.traffic_gb === 'number' ? item.traffic_gb.toFixed(2) : '-'} / {item.limit_gb.toFixed(2)} GB
                    {item.free_quota_gb ? <span className="block text-xs text-default-500">池配額 {item.free_quota_gb} GB</span> : null}
                  </td>
                  <td className="p-3 text-xs">
                    {item.cdt_known ? (
                      item.cdt_enabled ? <Chip size="sm" variant="soft">CDT 已開</Chip> : <Chip size="sm" variant="primary">未開 CDT</Chip>
                    ) : <span className="text-default-500">CDT 待複核</span>}
                    {typeof item.traffic_out_mbps === 'number' ? (
                      <span className="mt-1 block font-mono text-default-500">{item.traffic_out_mbps.toFixed(1)} Mbps</span>
                    ) : null}
                  </td>
                  <td className="p-3">
                    {typeof item.bill_amount === 'number' ? `${item.bill_currency || ''} ${item.bill_amount.toFixed(2)}` : '-'}
                  </td>
                  <td className="p-3 text-xs">
                    {item.schedule_enabled
                      ? `${item.schedule_start_time}–${item.schedule_stop_time} (${item.schedule_timezone})`
                      : '停用'}
                  </td>
                  <td className="max-w-[260px] p-3 text-xs text-default-600">{item.message || '-'}</td>
                  <td className="p-3">
                    <div className="flex flex-wrap justify-end gap-1">
                      <Button size="sm" variant="secondary" isDisabled={busy !== null || item.paused} onPress={() => power(item, 'start')}>開機</Button>
                      <Button size="sm" variant="secondary" isDisabled={busy !== null || item.paused} onPress={() => power(item, 'stop')}>關機</Button>
                      <Button size="sm" variant="ghost" aria-label="編輯守護實例" isDisabled={busy !== null} onPress={() => setForm(formFromInstance(item))}><Pencil size={14} /></Button>
                      <Button size="sm" variant="ghost" isDisabled={busy !== null} onPress={() => setSchedule({
                        index: item.index, name: item.name, enabled: item.schedule_enabled,
                        start_time: item.schedule_start_time, stop_time: item.schedule_stop_time,
                        timezone: item.schedule_timezone,
                      })}>排程</Button>
                      <Button size="sm" variant="ghost" isDisabled={busy !== null} onPress={() => togglePause(item)}>
                        {item.paused ? '恢復' : '暫停'}
                      </Button>
                      <Button size="sm" variant="danger" aria-label="移除守護實例" isDisabled={busy !== null} onPress={() => remove(item)}><Trash2 size={14} /></Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card.Content>
      </Card>

      </div>

      {form && (
        <ModalShell title={form.index === undefined ? '新增阿里雲實例' : `編輯 ${form.name}`} onClose={() => setForm(null)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="阿里雲帳號">
              <select className={inputClass} value={form.account_id} onChange={e => setForm({ ...form, account_id: e.target.value })}>
                <option value="">請選擇帳號</option>
                {accounts.map(account => <option key={account.id} value={account.id}>{account.name}</option>)}
              </select>
            </Field>
            <Field label="地區">
              <select className={inputClass} value={form.region} onChange={e => setForm({ ...form, region: e.target.value })}>
                {!ALIYUN_REGION_OPTIONS.some(option => option.value === form.region) && form.region ? <option value={form.region}>{form.region}</option> : null}
                {ALIYUN_REGION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.value} {option.name}</option>)}
              </select>
            </Field>
            <Field label="Instance ID"><input className={inputClass} value={form.instance_id} onChange={e => setForm({ ...form, instance_id: e.target.value })} /></Field>
            <Field label="名稱（留空自動使用 Instance ID）"><input className={inputClass} value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
            <Field label="流量閾值 (GB)"><input className={inputClass} type="number" value={form.traffic_limit_gb} onChange={e => setForm({ ...form, traffic_limit_gb: e.target.value })} /></Field>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={form.actions_enabled} onChange={e => setForm({ ...form, actions_enabled: e.target.checked })} /> 允許自動開關機</label>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={form.paused} onChange={e => setForm({ ...form, paused: e.target.checked })} /> 暫停監控</label>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={form.schedule_enabled} onChange={e => setForm({ ...form, schedule_enabled: e.target.checked })} /> 啟用每日排程</label>
            <Field label="開機時間"><input className={inputClass} value={form.schedule_start_time} onChange={e => setForm({ ...form, schedule_start_time: e.target.value })} /></Field>
            <Field label="關機時間"><input className={inputClass} value={form.schedule_stop_time} onChange={e => setForm({ ...form, schedule_stop_time: e.target.value })} /></Field>
            <Field label="排程時區"><input className={inputClass} value={form.schedule_timezone} onChange={e => setForm({ ...form, schedule_timezone: e.target.value })} /></Field>
          </div>
          <div className="mt-5 flex justify-end gap-2">
            <Button size="sm" variant="secondary" onPress={() => setForm(null)}>取消</Button>
            <Button size="sm" isDisabled={busy === 'save'} onPress={saveForm}>{busy === 'save' ? '儲存中…' : '儲存'}</Button>
          </div>
        </ModalShell>
      )}

      {schedule && (
        <ModalShell title={`排程：${schedule.name}`} onClose={() => setSchedule(null)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="flex items-center gap-2 text-sm sm:col-span-2">
              <input type="checkbox" checked={schedule.enabled} onChange={e => setSchedule({ ...schedule, enabled: e.target.checked })} /> 啟用每日排程
            </label>
            <Field label="開機時間"><input className={inputClass} value={schedule.start_time} onChange={e => setSchedule({ ...schedule, start_time: e.target.value })} /></Field>
            <Field label="關機時間"><input className={inputClass} value={schedule.stop_time} onChange={e => setSchedule({ ...schedule, stop_time: e.target.value })} /></Field>
            <Field label="時區"><input className={inputClass} value={schedule.timezone} onChange={e => setSchedule({ ...schedule, timezone: e.target.value })} /></Field>
          </div>
          <div className="mt-5 flex justify-end gap-2">
            <Button size="sm" variant="secondary" onPress={() => setSchedule(null)}>取消</Button>
            <Button size="sm" isDisabled={busy === 'schedule'} onPress={saveSchedule}>{busy === 'schedule' ? '儲存中…' : '儲存'}</Button>
          </div>
        </ModalShell>
      )}

      {settings && (
        <ModalShell title="守護設定" onClose={() => setSettings(null)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="檢測間隔 (秒)"><input className={inputClass} type="number" value={settings.interval} onChange={e => setSettings({ ...settings, interval: e.target.value })} /></Field>
            <Field label="帳單快取 (秒)"><input className={inputClass} type="number" value={settings.billing} onChange={e => setSettings({ ...settings, billing: e.target.value })} /></Field>
            <Field label="通知模式">
              <select className={inputClass} value={settings.mode} onChange={e => setSettings({ ...settings, mode: e.target.value })}>
                <option value="always">always（每輪）</option>
                <option value="events">events（有事件）</option>
                <option value="errors">errors（僅錯誤）</option>
              </select>
            </Field>
          </div>
          <p className="mt-3 text-xs text-default-500">Telegram 憑證與排程時區在個別實例／設定檔中管理；本頁不顯示 secret。</p>
          <div className="mt-5 flex justify-end gap-2">
            <Button size="sm" variant="secondary" onPress={() => setSettings(null)}>取消</Button>
            <Button size="sm" isDisabled={busy === 'settings'} onPress={saveSettings}>{busy === 'settings' ? '儲存中…' : '儲存'}</Button>
          </div>
        </ModalShell>
      )}

      {logs && (
        <ModalShell title="守護日誌（最近 300 行）" onClose={() => setLogs(null)}>
          <pre className="max-h-[60vh] overflow-auto whitespace-pre-wrap rounded-lg bg-zinc-950 p-3 text-xs text-zinc-100">
            {logs.length > 0 ? logs.join('\n') : '（尚無日誌）'}
          </pre>
        </ModalShell>
      )}
    </div>
  )
}
