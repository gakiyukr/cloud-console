'use client'

// 阿里雲 ECS 機器管理：跨帳號列出實例，提供開機／關機（省錢停機）／重開與調整公網頻寬。
// 資料來源為各帳號的 /audit 快取（全地域掃描，10 分鐘 TTL），與 EC2 機器管理頁一致。
import { useCallback, useEffect, useState } from 'react'
import { Loader2, RefreshCw, Server } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { Field, ModalShell, inputClass } from '@/components/aliyun-shared'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { aliyunRegionLabel } from '@/lib/aliyun-regions'

type Account = { id: number; name: string; enabled: boolean }

type MachineInstance = {
  region: string
  instanceId: string
  name: string
  status: string
  stoppedMode: string
  internetChargeType: string
  bandwidthMbps: number
  publicIp: string
  outMbps: number
  guarded: boolean
}

type AccountAudit = {
  account: { id: number; name: string; site: string }
  instances?: MachineInstance[]
}

type MachineRow = MachineInstance & { accountId: number; accountName: string }

const STATUS_LABELS: Record<string, string> = {
  Running: '運行中', Stopped: '已停止', Starting: '啟動中', Stopping: '停止中',
  Pending: '建立中', Reboot: '重啟中',
}

function statusLabel(status: string): string {
  return STATUS_LABELS[status] || status || '未知'
}

export function AliyunEcsMachines() {
  const confirm = useConfirm()
  const [rows, setRows] = useState<MachineRow[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  const [bandwidthTarget, setBandwidthTarget] = useState<MachineRow | null>(null)
  const [bandwidthInput, setBandwidthInput] = useState('10')

  const load = useCallback(async (refresh = false) => {
    if (refresh) setRefreshing(true)
    else setLoading(true)
    try {
      const accountsResp = await apiFetch('/api/aliyun-accounts')
      if (!accountsResp.ok) throw new Error(await readError(accountsResp))
      const accountsPayload = await readJson<{ accounts?: Account[] }>(accountsResp)
      const enabled = (accountsPayload.accounts || []).filter(account => account.enabled)
      const audits = await Promise.all(enabled.map(async account => {
        const response = await apiFetch(`/api/aliyun-accounts/${account.id}/audit${refresh ? '?refresh=1' : ''}`)
        if (!response.ok) return { account, instances: [] as MachineInstance[] }
        const data = await readJson<AccountAudit>(response)
        return { account, instances: data.instances || [] }
      }))
      const merged: MachineRow[] = []
      for (const { account, instances } of audits) {
        for (const inst of instances) {
          merged.push({ ...inst, accountId: account.id, accountName: account.name })
        }
      }
      setRows(merged)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入 ECS 實例失敗')
    } finally {
      setLoading(false)
      setRefreshing(false)
    }
  }, [])

  useEffect(() => { void load() }, [load])

  async function act(row: MachineRow, path: string, method: 'POST' | 'PUT', body: Record<string, unknown>, label: string, danger = false) {
    if (!(await confirm({
      title: label,
      message: `確定對 ${row.name || row.instanceId}（${aliyunRegionLabel(row.region)}）執行「${label}」？${path === 'stop-mode' ? '若此實例受守護管理，將自動暫停其監控以免被保活開回。' : ''}`,
      confirmLabel: '確定',
      danger,
    }))) return
    setBusy(`${row.instanceId}:${path}`)
    try {
      const response = await apiFetch(
        `/api/aliyun-accounts/${row.accountId}/instances/${encodeURIComponent(row.region)}/${encodeURIComponent(row.instanceId)}/${path}`,
        { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) },
      )
      const payload = await readJson<{ message?: string }>(response).catch(() => ({ message: undefined as string | undefined }))
      if (!response.ok) throw new Error(payload.message || await readError(response))
      toast.success(payload.message || `${label}已送出`)
      await load(false)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : `${label}失敗`)
    } finally {
      setBusy(null)
    }
  }

  async function applyBandwidth() {
    if (!bandwidthTarget) return
    const mbps = Number(bandwidthInput)
    if (!Number.isInteger(mbps) || mbps < 1 || mbps > 100) {
      toastDanger('頻寬須為 1–100 的整數')
      return
    }
    const target = bandwidthTarget
    setBandwidthTarget(null)
    await act(target, 'bandwidth', 'PUT', { mbps }, `調整公網頻寬為 ${mbps} Mbps`)
  }

  if (loading) {
    return <div className="flex items-center py-10 text-sm text-muted"><Loader2 aria-hidden size={16} className="mr-2 animate-spin" />正在載入 ECS 實例…</div>
  }

  const stats = {
    running: rows.filter(row => row.status === 'Running').length,
    stopped: rows.filter(row => row.status === 'Stopped').length,
    guarded: rows.filter(row => row.guarded).length,
    regions: new Set(rows.map(row => row.region)).size,
  }
  const multiAccount = new Set(rows.map(row => row.accountId)).size > 1

  return (
    <div className="flex w-full flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-sm text-muted">管理 ECS 執行個體的電源狀態與公網頻寬；守護監控請切換至「守護」分頁。</p>
        <Button variant="secondary" size="sm" isDisabled={refreshing} onPress={() => void load(true)}>
          {refreshing ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
          重新整理
        </Button>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {[
          { label: '運行中', value: stats.running },
          { label: '已停止', value: stats.stopped },
          { label: '守護中', value: stats.guarded },
          { label: '涵蓋地區', value: stats.regions },
        ].map(stat => (
          <Card key={stat.label}>
            <Card.Content className="grid gap-1 p-6">
              <p className="text-sm text-muted">{stat.label}</p>
              <p className="text-3xl font-semibold tabular-nums">{stat.value}</p>
            </Card.Content>
          </Card>
        ))}
      </div>

      <Card>
        <Card.Content className="overflow-x-auto p-0">
          <table className="w-full min-w-[1000px] text-left text-sm">
            <thead className="border-b text-xs text-muted">
              <tr>
                <th className="p-3">名稱 / ID</th>
                {multiAccount ? <th className="p-3">帳號</th> : null}
                <th className="p-3">地域</th><th className="p-3">狀態</th><th className="p-3">公網 IP</th>
                <th className="p-3">計費 / 頻寬</th><th className="p-3">即時出向</th><th className="p-3">守護</th><th className="p-3 text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 ? (
                <tr><td colSpan={multiAccount ? 9 : 8} className="p-6 text-center text-muted">尚無 ECS 實例。</td></tr>
              ) : rows.map(row => (
                <tr key={`${row.accountId}-${row.region}-${row.instanceId}`} className="border-b last:border-0">
                  <td className="p-3">
                    <div className="font-medium">{row.name || row.instanceId}</div>
                    <div className="font-mono text-xs text-muted">{row.instanceId}</div>
                  </td>
                  {multiAccount ? <td className="p-3 text-xs">{row.accountName}</td> : null}
                  <td className="p-3 text-xs">{aliyunRegionLabel(row.region)}</td>
                  <td className="p-3 text-xs">
                    {statusLabel(row.status)}{row.stoppedMode ? ` (${row.stoppedMode})` : ''}
                  </td>
                  <td className="p-3 font-mono text-xs">{row.publicIp || '—'}</td>
                  <td className="p-3 text-xs">{row.internetChargeType || '—'} / {row.bandwidthMbps} Mbps</td>
                  <td className="p-3 font-mono text-xs">{row.outMbps.toFixed(1)} Mbps</td>
                  <td className="p-3 text-xs">{row.guarded ? <Chip size="sm" variant="soft">守護中</Chip> : <span className="text-muted">—</span>}</td>
                  <td className="p-3">
                    <div className="flex flex-wrap justify-end gap-1">
                      {row.status === 'Stopped' ? (
                        <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void act(row, 'start', 'POST', {}, '開機')}>開機</Button>
                      ) : null}
                      {row.status === 'Running' ? (
                        <>
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void act(row, 'stop-mode', 'POST', { mode: 'StopCharging' }, '省錢停機', true)}>關機</Button>
                          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void act(row, 'reboot', 'POST', { forceStop: false }, '重開實例', true)}>重開</Button>
                        </>
                      ) : null}
                      <Button size="sm" variant="ghost" isDisabled={busy !== null} onPress={() => { setBandwidthTarget(row); setBandwidthInput(String(row.bandwidthMbps || 10)) }}>調頻寬</Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card.Content>
      </Card>

      {bandwidthTarget ? (
        <ModalShell title="調整公網頻寬" onClose={() => setBandwidthTarget(null)}>
          <p className="text-xs text-muted">{bandwidthTarget.name || bandwidthTarget.instanceId}（{aliyunRegionLabel(bandwidthTarget.region)}）・1–100 Mbps</p>
          <div className="mt-3">
            <Field label="頻寬 (Mbps)">
              <input className={inputClass} type="number" min={1} max={100} value={bandwidthInput} onChange={e => setBandwidthInput(e.target.value)} />
            </Field>
          </div>
          <div className="mt-4 flex justify-end gap-2">
            <Button size="sm" variant="secondary" onPress={() => setBandwidthTarget(null)}>取消</Button>
            <Button size="sm" variant="primary" onPress={() => void applyBandwidth()}>套用</Button>
          </div>
        </ModalShell>
      ) : null}
    </div>
  )
}
