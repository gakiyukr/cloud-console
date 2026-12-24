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
type CostItem = {
  service: string; description: string; skuName: string; compartmentName: string
  region: string; date: string; cost: number; quantity: number; currency: string; unit: string
}
type CostResult = { items: CostItem[]; totalCost: number; currency: string; total: number }
type LimitRow = {
  serviceName: string; name: string; description: string; scopeType: string
  availabilityDomain: string; value: number; used: number | null; available: number | null
}
type LimitsResult = { rows: LimitRow[]; services: string[]; warnings: string[] }

function toGB(bytes: number) {
  return `${(bytes / (1 << 30)).toFixed(2)} GB`
}

function money(value: number, currency: string) {
  return `${(Number.isFinite(value) ? value : 0).toFixed(2)} ${currency || 'USD'}`
}

function dateInput(date: Date) {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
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
  const [costStart, setCostStart] = useState(() => {
    const today = new Date()
    return dateInput(new Date(today.getFullYear(), today.getMonth(), 1))
  })
  const [costEnd, setCostEnd] = useState(() => dateInput(new Date()))
  const [costGranularity, setCostGranularity] = useState('DAILY')
  const [costReportType, setCostReportType] = useState('COST_BY_SERVICE')
  const [cost, setCost] = useState<CostResult | null>(null)
  const [costLoading, setCostLoading] = useState(false)
  const [limitService, setLimitService] = useState('compute')
  const [limits, setLimits] = useState<LimitsResult | null>(null)
  const [limitsLoading, setLimitsLoading] = useState(false)
  const [limitsFilter, setLimitsFilter] = useState('')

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

  async function queryCost() {
    if (!accountId) { toastDanger('請先選擇 OCI 帳號'); return }
    setCostLoading(true)
    try {
      const queryString = new URLSearchParams({
        region, start: costStart, end: costEnd, granularity: costGranularity,
        query_type: 'COST', report_type: costReportType,
      })
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/cost?${queryString.toString()}`)
      if (!response.ok) throw new Error(await readError(response))
      setCost(await readJson<CostResult>(response))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '查詢成本失敗')
    } finally {
      setCostLoading(false)
    }
  }

  async function queryLimits(targetService = limitService) {
    if (!accountId) { toastDanger('請先選擇 OCI 帳號'); return }
    setLimitsLoading(true)
    try {
      const queryString = new URLSearchParams({ region, service: targetService })
      const response = await apiFetch(`/api/oci-accounts/${encodeURIComponent(accountId)}/limits?${queryString.toString()}`)
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<LimitsResult>(response)
      setLimits(payload)
      if (payload.warnings?.length) toastDanger(payload.warnings.join('；'))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '查詢配額失敗')
    } finally {
      setLimitsLoading(false)
    }
  }

  const limitServices = limits?.services?.length ? limits.services : ['compute']
  const filteredLimits = useMemo(() => {
    const rows = limits?.rows ?? []
    const needle = limitsFilter.trim().toLowerCase()
    if (!needle) return rows
    return rows.filter(row => row.name.toLowerCase().includes(needle) || row.description.toLowerCase().includes(needle))
  }, [limits, limitsFilter])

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

      <Card><Card.Content className="grid gap-4 p-4">
        <div>
          <h2 className="text-base font-semibold">成本分析</h2>
          <p className="mt-1 text-xs text-default-500">Usage API，日期含結束當日；費用幣別以 OCI 回傳為準。</p>
        </div>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <label className="grid gap-1 text-sm"><span className="text-default-600">開始日期</span>
            <input type="date" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={costStart} onChange={e => setCostStart(e.target.value)} />
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">結束日期</span>
            <input type="date" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={costEnd} onChange={e => setCostEnd(e.target.value)} />
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">粒度</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={costGranularity} onChange={e => setCostGranularity(e.target.value)}>
              <option value="DAILY">按天</option><option value="MONTHLY">按月</option>
            </select>
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">報表類型</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={costReportType} onChange={e => setCostReportType(e.target.value)}>
              <option value="COST_BY_SERVICE">按服務</option>
              <option value="COST_BY_COMPARTMENT">按區間</option>
              <option value="COST_BY_SERVICE_AND_SKU">按服務 + SKU</option>
              <option value="MONTHLY_COST">月度費用</option>
            </select>
          </label>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Button size="sm" isDisabled={costLoading} onPress={queryCost}>
            {costLoading ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />} 查詢成本
          </Button>
          {cost && <span className="text-sm text-default-600">總計：{money(cost.totalCost, cost.currency)}（{cost.total} 筆）</span>}
        </div>
        {cost && cost.items.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[720px] text-left text-sm">
              <thead className="text-xs text-default-500">
                <tr><th className="py-2">日期</th><th>服務</th><th>區間</th><th>描述</th><th>用量</th><th>費用</th></tr>
              </thead>
              <tbody>
                {cost.items.slice(0, 100).map((item, index) => (
                  <tr key={`${item.date}-${item.service}-${index}`} className="border-t border-default-100">
                    <td className="py-2 text-xs">{item.date || '—'}</td>
                    <td className="max-w-[180px] truncate text-xs" title={item.service}>{item.service || '—'}</td>
                    <td className="max-w-[140px] truncate text-xs" title={item.compartmentName}>{item.compartmentName || '—'}</td>
                    <td className="max-w-[220px] truncate text-xs" title={item.description || item.skuName}>{item.description || item.skuName || '—'}</td>
                    <td className="text-xs">{item.quantity || 0} {item.unit || ''}</td>
                    <td className="text-xs">{money(item.cost, item.currency || cost.currency)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {cost.items.length > 100 && <p className="mt-2 text-xs text-default-500">僅顯示前 100 筆（共 {cost.items.length} 筆）</p>}
          </div>
        ) : (
          <p className="text-sm text-default-500">{costLoading ? '查詢中…' : '選擇日期區間後按「查詢成本」。'}</p>
        )}
      </Card.Content></Card>

      <Card><Card.Content className="grid gap-4 p-4">
        <div>
          <h2 className="text-base font-semibold">配額查詢</h2>
          <p className="mt-1 text-xs text-default-500">Limits API；使用量以租戶根 compartment 查詢，無權限的服務會列在 warnings。</p>
        </div>
        <div className="flex flex-wrap items-end gap-3">
          <label className="grid gap-1 text-sm"><span className="text-default-600">服務</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={limitService} onChange={e => setLimitService(e.target.value)}>
              {limitServices.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
          </label>
          <Button size="sm" isDisabled={limitsLoading} onPress={() => queryLimits(limitService)}>
            {limitsLoading ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />} 查詢配額
          </Button>
          <label className="grid gap-1 text-sm"><span className="text-default-600">過濾（名稱／描述）</span>
            <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={limitsFilter} onChange={e => setLimitsFilter(e.target.value)} />
          </label>
          {limits && <span className="text-sm text-default-600">{filteredLimits.length} 條</span>}
        </div>
        {limits && filteredLimits.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[820px] text-left text-sm">
              <thead className="text-xs text-default-500">
                <tr><th className="py-2">服務</th><th>名稱</th><th>描述</th><th>範圍</th><th>可用域</th><th>上限</th><th>已用</th><th>剩餘</th></tr>
              </thead>
              <tbody>
                {filteredLimits.map((row, index) => (
                  <tr key={`${row.name}-${row.availabilityDomain}-${index}`} className="border-t border-default-100">
                    <td className="py-2 text-xs">{row.serviceName}</td>
                    <td className="max-w-[190px] truncate text-xs" title={row.name}>{row.name}</td>
                    <td className="max-w-[200px] truncate text-xs" title={row.description}>{row.description || '—'}</td>
                    <td className="text-xs">{row.scopeType || '—'}</td>
                    <td className="max-w-[110px] truncate text-xs" title={row.availabilityDomain}>{row.availabilityDomain || '全域'}</td>
                    <td className="text-xs">{row.value}</td>
                    <td className="text-xs">{row.used === null ? '—' : row.used}</td>
                    <td className="text-xs">{row.available === null ? '—' : row.available}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="text-sm text-default-500">{limitsLoading ? '查詢中…' : '選擇服務後按「查詢配額」。'}</p>
        )}
      </Card.Content></Card>
    </div>
  )
}
