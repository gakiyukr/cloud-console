import { useCallback, useEffect, useMemo, useState } from 'react'
import { Activity, Loader2, RefreshCw } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Account = { id: number; name: string; region: string }
type Region = { region: string; status?: string; isHomeRegion?: boolean }
type Instance = { id: string; displayName: string; region?: string }
type Vnic = { vnicId: string; displayName: string; publicIp: string; privateIpId: string | null }
type Series = { time: string[]; inbound: number[]; outbound: number[] }
type Summary = { inbound: number; outbound: number; vnicCount?: number }

function toGB(bytes: number) {
  return `${(bytes / (1 << 30)).toFixed(2)} GB`
}

function localInput(date: Date) {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function buildPolyline(values: number[], max: number, width: number, height: number) {
  if (values.length === 0) return ''
  return values.map((value, index) => {
    const x = values.length === 1 ? width / 2 : (index / (values.length - 1)) * width
    const y = height - (max > 0 ? (value / max) * height : 0)
    return `${x.toFixed(2)},${y.toFixed(2)}`
  }).join(' ')
}

export default function ObservabilityPage() {
  const now = useMemo(() => new Date(), [])
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState('')
  const [regions, setRegions] = useState<Region[]>([])
  const [region, setRegion] = useState('')
  const [instances, setInstances] = useState<Instance[]>([])
  const [instanceId, setInstanceId] = useState('')
  const [vnics, setVnics] = useState<Vnic[]>([])
  const [vnicId, setVnicId] = useState('')
  const [start, setStart] = useState(localInput(new Date(now.getTime() - 24 * 3600 * 1000)))
  const [end, setEnd] = useState(localInput(now))
  const [interval, setIntervalValue] = useState('5m')
  const [series, setSeries] = useState<Series | null>(null)
  const [summary, setSummary] = useState<Summary | null>(null)
  const [loading, setLoading] = useState(false)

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

  const loadRegions = useCallback(async (targetAccountId: string) => {
    if (!targetAccountId) { setRegions([]); return }
    const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(targetAccountId)}/regions`)
    if (!response.ok) return
    const payload = await readJson<{ regions?: Region[] }>(response)
    const list = (payload.regions ?? []).filter(item => !item.status || item.status === 'READY')
    setRegions(list)
    if (list.length > 0) setRegion(list[0].region)
  }, [])

  const loadInstances = useCallback(async (targetAccountId: string, targetRegion: string) => {
    if (!targetAccountId || !targetRegion) { setInstances([]); return }
    const response = await apiFetch(`/api/instances?account_id=${encodeURIComponent(targetAccountId)}&region=${encodeURIComponent(targetRegion)}`)
    if (!response.ok) throw new Error(await readError(response))
    const payload = await readJson<{ instances: Instance[] }>(response)
    setInstances(payload.instances ?? [])
    if ((payload.instances ?? []).length > 0) setInstanceId(payload.instances[0].id)
  }, [])

  const loadVnics = useCallback(async (targetAccountId: string, targetRegion: string, targetInstanceId: string) => {
    if (!targetAccountId || !targetRegion || !targetInstanceId) { setVnics([]); return }
    const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(targetAccountId)}/vnics?instance_id=${encodeURIComponent(targetInstanceId)}&region=${encodeURIComponent(targetRegion)}`)
    if (!response.ok) throw new Error(await readError(response))
    const payload = await readJson<{ items: Vnic[] }>(response)
    setVnics(payload.items ?? [])
    if ((payload.items ?? []).length > 0) setVnicId(payload.items[0].vnicId)
    else setVnicId('')
  }, [])

  useEffect(() => { loadRegions(accountId).catch(error => toastDanger(String(error))) }, [accountId, loadRegions])
  useEffect(() => { loadInstances(accountId, region).catch(error => toastDanger(String(error))) }, [accountId, region, loadInstances])
  useEffect(() => { loadVnics(accountId, region, instanceId).catch(error => toastDanger(String(error))) }, [accountId, region, instanceId, loadVnics])

  async function query() {
    if (!accountId || !vnicId) { toastDanger('請先選擇 VNIC'); return }
    setLoading(true)
    try {
      const startISO = new Date(start).toISOString()
      const endISO = new Date(end).toISOString()
      const queryString = new URLSearchParams({
        region, vnic_id: vnicId, start: startISO, end: endISO, interval,
      })
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/traffic?${queryString.toString()}`)
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ points: Series }>(response)
      setSeries(payload.points)
      const target = new Date(endISO)
      const summaryResp = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/traffic/summary?region=${encodeURIComponent(region)}&vnic_id=${encodeURIComponent(vnicId)}&year=${target.getFullYear()}&month=${target.getMonth() + 1}`)
      if (!summaryResp.ok) throw new Error(await readError(summaryResp))
      setSummary(await readJson<Summary>(summaryResp))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '查詢流量失敗')
    } finally {
      setLoading(false)
    }
  }

  const max = Math.max(1, ...(series?.inbound ?? []), ...(series?.outbound ?? []))
  const inboundLine = buildPolyline(series?.inbound ?? [], max, 600, 160)
  const outboundLine = buildPolyline(series?.outbound ?? [], max, 600, 160)

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Activity size={20} /> OCI 流量監控</h1>
          <p className="mt-1 text-sm text-default-500">VNIC 入站／出站流量時間序列與當月合計（Monitoring API）。</p>
        </div>
        <Button size="sm" isDisabled={loading} onPress={query}>
          {loading ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />} 查詢流量
        </Button>
      </div>

      <Card><Card.Content className="grid gap-3 p-4 sm:grid-cols-3">
        <label className="grid gap-1 text-sm"><span className="text-default-600">OCI 帳號</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={accountId} onChange={e => setAccountId(e.target.value)}>
            {accounts.map(account => <option key={account.id} value={account.id}>{account.name}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Region</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={region} onChange={e => setRegion(e.target.value)}>
            {regions.map(item => <option key={item.region} value={item.region}>{item.region}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">執行個體</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={instanceId} onChange={e => setInstanceId(e.target.value)}>
            {instances.map(item => <option key={item.id} value={item.id}>{item.displayName || item.id}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">VNIC</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={vnicId} onChange={e => setVnicId(e.target.value)}>
            {vnics.map(item => <option key={item.vnicId} value={item.vnicId}>{item.displayName || item.vnicId}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">開始</span>
          <input type="datetime-local" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={start} onChange={e => setStart(e.target.value)} />
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">結束</span>
          <input type="datetime-local" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={end} onChange={e => setEnd(e.target.value)} />
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">間隔</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={interval} onChange={e => setIntervalValue(e.target.value)}>
            <option value="1m">1 分鐘</option><option value="5m">5 分鐘</option><option value="60m">60 分鐘</option>
          </select>
        </label>
      </Card.Content></Card>

      {summary && (
        <div className="grid gap-3 sm:grid-cols-2">
          <Card><Card.Content className="p-4"><p className="text-xs text-default-500">當月入站</p><p className="mt-1 text-lg font-semibold">{toGB(summary.inbound)}</p></Card.Content></Card>
          <Card><Card.Content className="p-4"><p className="text-xs text-default-500">當月出站</p><p className="mt-1 text-lg font-semibold">{toGB(summary.outbound)}</p></Card.Content></Card>
        </div>
      )}

      <Card><Card.Content className="p-4">
        {series && series.time.length > 0 ? (
          <div className="overflow-x-auto">
            <svg viewBox="0 0 600 160" className="h-48 w-full min-w-[600px]">
              <line x1="0" y1="160" x2="600" y2="160" stroke="currentColor" opacity="0.15" />
              <polyline points={inboundLine} fill="none" stroke="#2563eb" strokeWidth="2" />
              <polyline points={outboundLine} fill="none" stroke="#f97316" strokeWidth="2" />
            </svg>
            <div className="mt-2 flex gap-4 text-xs text-default-500">
              <span><span className="mr-1 inline-block size-2 rounded-full bg-blue-600" />入站</span>
              <span><span className="mr-1 inline-block size-2 rounded-full bg-orange-500" />出站</span>
              <span>{series.time.length} 個資料點</span>
            </div>
          </div>
        ) : (
          <p className="text-sm text-default-500">選擇 VNIC 與時間範圍後按「查詢流量」。</p>
        )}
      </Card.Content></Card>
    </div>
  )
}
