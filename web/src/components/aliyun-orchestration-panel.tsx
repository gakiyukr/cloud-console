'use client'

// 阿里雲第四輪編排與整合：Shift/Balance/Composite 決策、預算接力、限速緩衝、
// SSRF 防護探活、DNS 聯動（DoH 核验）、通知通道與 RAM AK 帳齡審計。
import { useCallback, useEffect, useState } from 'react'
import { Loader2, Play, RefreshCw, ShieldAlert } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { Field, PanelHeading, inputClass } from '@/components/aliyun-shared'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Action = { instanceId: string; region: string; type: string; value?: number; reason: string }
type Plan = { mode: string; actions: Action[]; cursor?: number; notes?: string[] }
type BudgetReport = {
  totalUsd: number
  roundDownTotalUsd: number
  budgetUsd: number
  usedPercent: number
  exceeded: boolean
  perMemberUsd: number
  activeInstanceId?: string
  nextInstanceId?: string
  notes?: string[]
}
type ProbeResult = { checked: boolean; ok: boolean; status?: number; error?: string }
type DNSResult = { provider: string; recordName: string; recordType: string; value: string; dohVerified: boolean; dohDetail?: string }
type NotifyResult = { channel: string; sent: boolean; error?: string; skipped?: boolean }
type RAMKey = { accessKeyId: string; status: string; createDate: string; ageDays: number; stale: boolean }

export function AliyunOrchestrationPanel({ accountId }: { accountId: number }) {
  const confirm = useConfirm()
  const [mode, setMode] = useState<'shift' | 'balance' | 'composite'>('shift')
  const [shiftMode, setShiftMode] = useState('day')
  const [order, setOrder] = useState('')
  const [intervalMin, setIntervalMin] = useState('60')
  const [monthDay, setMonthDay] = useState('1')
  const [targetGB, setTargetGB] = useState('60')
  const [minRunning, setMinRunning] = useState('1')
  const [logic, setLogic] = useState('and')
  const [condField, setCondField] = useState('trafficPercent')
  const [condOp, setCondOp] = useState('gte')
  const [condValue, setCondValue] = useState('80')
  const [onMatch, setOnMatch] = useState('throttle')
  const [throttleTo, setThrottleTo] = useState('50')
  const [monthlyUSD, setMonthlyUSD] = useState('100')
  const [relayEnabled, setRelayEnabled] = useState(true)
  const [roundDownNote, setRoundDownNote] = useState(true)
  const [bufferEnabled, setBufferEnabled] = useState(false)
  const [bufferPercent, setBufferPercent] = useState('85')
  const [bufferMbps, setBufferMbps] = useState('50')
  const [restoreMbps, setRestoreMbps] = useState('')
  const [plan, setPlan] = useState<Plan | null>(null)
  const [budget, setBudget] = useState<BudgetReport | null>(null)
  const [bufferActions, setBufferActions] = useState<Action[]>([])
  const [busy, setBusy] = useState(false)

  const [probeMode, setProbeMode] = useState<'http' | 'tcp'>('http')
  const [probeURL, setProbeURL] = useState('')
  const [probeHost, setProbeHost] = useState('')
  const [probePort, setProbePort] = useState('443')
  const [probeResult, setProbeResult] = useState<ProbeResult | null>(null)

  const [dns, setDns] = useState<Record<string, string>>({ provider: 'cloudflare', recordType: 'A', ttl: '120', verify: 'true' })
  const [dnsResults, setDnsResults] = useState<DNSResult[]>([])

  const [notify, setNotify] = useState<Record<string, string>>({ type: 'webhook', dndStart: '22:00', dndEnd: '06:00', dndTimezone: 'Asia/Taipei' })
  const [dndEnabled, setDndEnabled] = useState(false)
  const [notifyResults, setNotifyResults] = useState<NotifyResult[]>([])

  const [ramKeys, setRamKeys] = useState<RAMKey[]>([])
  const [ramError, setRamError] = useState('')

  async function request(method: string, path: string, payload?: unknown): Promise<Record<string, unknown>> {
    const response = await apiFetch(`/api/aliyun-accounts/${accountId}${path}`, {
      method,
      headers: payload === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    })
    const data = await readJson<Record<string, unknown>>(response).catch(async () => ({ error: await readError(response) }))
    if (!response.ok) throw new Error(String(data.error || '操作失敗'))
    return data
  }

  const loadRAM = useCallback(async () => {
    try {
      const data = await request('GET', '/ram/audit')
      const audit = (data.audit || {}) as { keys?: RAMKey[]; error?: string }
      setRamKeys(audit.keys || [])
      setRamError(audit.error || '')
    } catch (error) {
      setRamError(error instanceof Error ? error.message : 'RAM 審計失敗')
    }
  }, [accountId])

  useEffect(() => { void loadRAM() }, [loadRAM])

  function buildPayload(dryRun: boolean) {
    const ids = order.split(/[\s,]+/).filter(Boolean)
    return {
      mode, dryRun,
      shift: { mode: shiftMode, order: ids, intervalMin: Number(intervalMin), monthDay: Number(monthDay) },
      balance: { enabled: true, targetGb: Number(targetGB), minRunning: Number(minRunning) },
      composite: {
        logic, onMatch, throttleTo: Number(throttleTo),
        conditions: [{ field: condField, operator: condOp, value: Number(condValue) }],
      },
      budget: { monthlyUsd: Number(monthlyUSD), relayEnabled, roundDownNote },
      buffer: {
        enabled: bufferEnabled, triggerPercent: Number(bufferPercent),
        targetMbps: Number(bufferMbps), restoreMbps: restoreMbps ? Number(restoreMbps) : 0,
      },
    }
  }

  async function runPlan(dryRun: boolean) {
    if (!dryRun && !(await confirm({
      title: '套用編排動作',
      message: '將依目前決策實際開關機或限速實例，確定繼續？',
      confirmLabel: '確認套用',
      danger: true,
    }))) return
    setBusy(true)
    try {
      const data = await request('POST', '/orchestration/plan', buildPayload(dryRun))
      setPlan((data.plan as Plan) || null)
      setBudget((data.budget as BudgetReport) || null)
      setBufferActions((data.bufferActions as Action[]) || [])
      toast.success(dryRun ? '試算完成' : '已套用編排動作')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '編排失敗')
    } finally {
      setBusy(false)
    }
  }

  async function runProbe() {
    setBusy(true)
    try {
      const data = await request('POST', '/probe', {
        mode: probeMode, url: probeURL, host: probeHost, port: probePort, timeoutSeconds: 5,
      })
      setProbeResult((data.probe as ProbeResult) || null)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '探活失敗')
    } finally {
      setBusy(false)
    }
  }

  async function runDNS() {
    setBusy(true)
    try {
      const data = await request('POST', '/dns/update', {
        verify: dns.verify === 'true',
        dohUrl: dns.dohUrl || undefined,
        target: {
          provider: dns.provider, zone: dns.zone, recordName: dns.recordName,
          recordType: dns.recordType, ip: dns.ip, ipv4: dns.ipv4, ipv6: dns.ipv6,
          ttl: Number(dns.ttl || 120), apiKey: dns.apiKey, apiSecret: dns.apiSecret,
          zoneId: dns.zoneId, recordId: dns.recordId, endpoint: dns.endpoint,
        },
      })
      setDnsResults((data.results as DNSResult[]) || [])
      toast.success('DNS 已更新')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : 'DNS 更新失敗')
    } finally {
      setBusy(false)
    }
  }

  async function runNotify() {
    setBusy(true)
    try {
      const channel = notify.type === 'webhook' || notify.type === 'bark'
        ? { type: notify.type, enabled: true, endpoint: notify.endpoint, deviceKey: notify.deviceKey }
        : { type: notify.type, enabled: true, smtpHost: notify.smtpHost, smtpPort: Number(notify.smtpPort || 587), smtpUser: notify.smtpUser, smtpPass: notify.smtpPass, from: notify.from, to: (notify.to || '').split(/[\s,]+/).filter(Boolean) }
      const data = await request('POST', '/notify/test', {
        title: notify.title || 'Cloud Console 測試通知', body: notify.body || '', urgent: notify.urgent === 'true',
        config: {
          channels: [channel],
          dnd: { enabled: dndEnabled, start: notify.dndStart, end: notify.dndEnd, timezone: notify.dndTimezone, override: notify.override === 'true' },
        },
      })
      setNotifyResults((data.results as NotifyResult[]) || [])
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '通知測試失敗')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="grid gap-4">
      <Card className="p-5">
        <PanelHeading title="多機輪換編排" description="Shift 排班、Balance 整點均衡、Composite 複合條件；先試算再套用。" />
        <div className="grid gap-3 md:grid-cols-2">
          <Field label="編排模式">
            <select className={inputClass} value={mode} onChange={e => setMode(e.target.value as typeof mode)}>
              <option value="shift">Shift 排班（日／月）</option>
              <option value="balance">Balance 整點流量均衡</option>
              <option value="composite">Composite 複合條件</option>
            </select>
          </Field>
          <Field label="實例 ID 順序（Shift／預算接力用，逗號分隔）">
            <input className={inputClass} value={order} onChange={e => setOrder(e.target.value)} placeholder="i-abc, i-def" />
          </Field>
          {mode === 'shift' ? (
            <>
              <Field label="Shift 週期">
                <select className={inputClass} value={shiftMode} onChange={e => setShiftMode(e.target.value)}>
                  <option value="day">日排班</option><option value="month">月排班</option>
                </select>
              </Field>
              {shiftMode === 'day' ? (
                <Field label="每台輪值分鐘數"><input className={inputClass} type="number" min="1" value={intervalMin} onChange={e => setIntervalMin(e.target.value)} /></Field>
              ) : (
                <Field label="每月輪替日（1–28）"><input className={inputClass} type="number" min="1" max="28" value={monthDay} onChange={e => setMonthDay(e.target.value)} /></Field>
              )}
            </>
          ) : null}
          {mode === 'balance' ? (
            <>
              <Field label="每輪流量目標（GB）"><input className={inputClass} type="number" min="0" value={targetGB} onChange={e => setTargetGB(e.target.value)} /></Field>
              <Field label="最少開機台數"><input className={inputClass} type="number" min="1" value={minRunning} onChange={e => setMinRunning(e.target.value)} /></Field>
            </>
          ) : null}
          {mode === 'composite' ? (
            <>
              <Field label="邏輯">
                <select className={inputClass} value={logic} onChange={e => setLogic(e.target.value)}><option value="and">AND</option><option value="or">OR</option></select>
              </Field>
              <Field label="條件欄位">
                <select className={inputClass} value={condField} onChange={e => setCondField(e.target.value)}>
                  <option value="trafficPercent">流量百分比</option><option value="trafficGb">流量 GB</option>
                  <option value="running">Running</option><option value="probeOk">探活正常</option><option value="costUsd">月費 USD</option>
                </select>
              </Field>
              <Field label="比較">
                <div className="flex gap-2">
                  <select className={inputClass} value={condOp} onChange={e => setCondOp(e.target.value)}>
                    {['gt', 'gte', 'lt', 'lte', 'eq', 'neq'].map(op => <option key={op} value={op}>{op}</option>)}
                  </select>
                  <input className={inputClass} type="number" step="0.1" value={condValue} onChange={e => setCondValue(e.target.value)} />
                </div>
              </Field>
              <Field label="命中動作">
                <select className={inputClass} value={onMatch} onChange={e => setOnMatch(e.target.value)}>
                  <option value="throttle">限速</option><option value="start">開機</option><option value="stop">關機</option>
                </select>
              </Field>
              {onMatch === 'throttle' ? <Field label="限速目標 Mbps"><input className={inputClass} type="number" min="1" value={throttleTo} onChange={e => setThrottleTo(e.target.value)} /></Field> : null}
            </>
          ) : null}
        </div>

        <div className="mt-4 rounded-lg border border-default-200 p-3">
          <p className="mb-2 text-sm font-semibold">月費預算接力／均攤與臨界限速緩衝</p>
          <div className="grid gap-3 md:grid-cols-2">
            <Field label="月費預算（USD）"><input className={inputClass} type="number" min="0" step="0.01" value={monthlyUSD} onChange={e => setMonthlyUSD(e.target.value)} /></Field>
            <div className="flex flex-col justify-center gap-2 text-sm">
              <label className="flex items-center gap-2"><input type="checkbox" checked={relayEnabled} onChange={e => setRelayEnabled(e.target.checked)} />超預算接力至下一台</label>
              <label className="flex items-center gap-2"><input type="checkbox" checked={roundDownNote} onChange={e => setRoundDownNote(e.target.checked)} />顯示國際站抹零（不扣減觸發值）</label>
              <label className="flex items-center gap-2"><input type="checkbox" checked={bufferEnabled} onChange={e => setBufferEnabled(e.target.checked)} />啟用臨界限速緩衝（Opt-In）</label>
            </div>
            {bufferEnabled ? (
              <>
                <Field label="觸發流量百分比（預設 85%）"><input className={inputClass} type="number" min="1" max="100" value={bufferPercent} onChange={e => setBufferPercent(e.target.value)} /></Field>
                <Field label="限速目標 Mbps（預設 50）"><input className={inputClass} type="number" min="1" value={bufferMbps} onChange={e => setBufferMbps(e.target.value)} /></Field>
                <Field label="回落恢復 Mbps（選填）"><input className={inputClass} type="number" min="0" value={restoreMbps} onChange={e => setRestoreMbps(e.target.value)} /></Field>
              </>
            ) : null}
          </div>
        </div>

        <div className="mt-4 flex justify-end gap-2">
          <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => void runPlan(true)}>試算（DryRun）</Button>
          <Button size="sm" variant="primary" isDisabled={busy} onPress={() => void runPlan(false)}><Play size={14} /> 套用決策</Button>
        </div>

        {plan ? (
          <div className="mt-3 rounded-lg bg-default-soft p-3 text-xs">
            <p className="font-semibold">決策（{plan.mode}，{plan.actions.length} 個動作）</p>
            <ul className="mt-1 space-y-1">{plan.actions.map((a, i) => <li key={i}>• {a.instanceId}（{a.region}）→ <code>{a.type}{a.value ? ` ${a.value}` : ''}</code>：{a.reason}</li>)}</ul>
            {bufferActions.length > 0 ? <p className="mt-2">限速緩衝：{bufferActions.map(a => `${a.instanceId}→${a.type} ${a.value}`).join('、')}</p> : null}
            {plan.notes?.map((n, i) => <p key={i} className="mt-1 text-default-500">{n}</p>)}
          </div>
        ) : null}
        {budget ? (
          <div className="mt-2 rounded-lg border border-default-200 p-3 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <Chip size="sm" variant={budget.exceeded ? 'primary' : 'soft'}>預算 {budget.usedPercent}%</Chip>
              <span>${budget.totalUsd.toFixed(2)} / ${budget.budgetUsd.toFixed(2)}</span>
              <span className="text-default-500">人均 ${budget.perMemberUsd.toFixed(2)}</span>
              {budget.roundDownTotalUsd > 0 ? <span className="text-default-500">抹零 ${budget.roundDownTotalUsd.toFixed(4)}（僅顯示）</span> : null}
              {budget.activeInstanceId ? <span>作用實例：<code>{budget.activeInstanceId}</code></span> : null}
            </div>
            {budget.notes?.map((n, i) => <p key={i} className="mt-1 text-default-500">{n}</p>)}
          </div>
        ) : null}
      </Card>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card className="p-5">
          <PanelHeading title="業務探活（SSRF 防護）" description="自動拒絕私網、回環與雲端中繼資料位址。" />
          <div className="grid gap-2 sm:grid-cols-2">
            <Field label="模式">
              <select className={inputClass} value={probeMode} onChange={e => setProbeMode(e.target.value as typeof probeMode)}>
                <option value="http">HTTP / HTTPS</option><option value="tcp">TCP</option>
              </select>
            </Field>
            {probeMode === 'http' ? (
              <Field label="URL"><input className={inputClass} value={probeURL} onChange={e => setProbeURL(e.target.value)} placeholder="https://example.com/health" /></Field>
            ) : (
              <>
                <Field label="Host"><input className={inputClass} value={probeHost} onChange={e => setProbeHost(e.target.value)} /></Field>
                <Field label="Port"><input className={inputClass} value={probePort} onChange={e => setProbePort(e.target.value)} /></Field>
              </>
            )}
          </div>
          <div className="mt-3 flex justify-end">
            <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => void runProbe()}>探測</Button>
          </div>
          {probeResult ? (
            <p className="mt-2 text-xs"><Chip size="sm" variant={probeResult.ok ? 'primary' : 'soft'}>{probeResult.ok ? '正常' : '異常'}</Chip>
              {probeResult.status ? ` HTTP ${probeResult.status}` : ''}{probeResult.error ? ` · ${probeResult.error}` : ''}</p>
          ) : null}
        </Card>

        <Card className="p-5">
          <PanelHeading title="RAM AK 帳齡審計" description="ram:ListAccessKeys，標記 >180 天未輪換的金鑰。" />
          <div className="mb-2 flex justify-end">
            <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => void loadRAM()}><RefreshCw size={14} /> 重新審計</Button>
          </div>
          {ramError ? <p className="flex items-center gap-1 text-xs text-danger"><ShieldAlert size={14} /> {ramError}</p> : null}
          <ul className="space-y-1 text-xs">
            {ramKeys.map(k => (
              <li key={k.accessKeyId} className="flex flex-wrap items-center gap-2 rounded-lg border border-default-200 px-2 py-1">
                <code>{k.accessKeyId}</code><Chip size="sm" variant={k.stale ? 'primary' : 'soft'}>{k.ageDays} 天</Chip>
                <span className="text-default-500">{k.status} · {k.createDate}</span>
                {k.stale ? <span className="text-danger">建議輪換</span> : null}
              </li>
            ))}
            {ramKeys.length === 0 && !ramError ? <li className="text-default-500">無 RAM 金鑰資料（需 ram:ListAccessKeys 權限）。</li> : null}
          </ul>
        </Card>
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card className="p-5">
          <PanelHeading title="DNS 聯動＋DoH 核验" description="Cloudflare／AliDNS／DNSPod／華為 DNS，A／AAAA／BOTH。" />
          <div className="grid gap-2 sm:grid-cols-2">
            <Field label="供應商">
              <select className={inputClass} value={dns.provider || 'cloudflare'} onChange={e => setDns({ ...dns, provider: e.target.value })}>
                <option value="cloudflare">Cloudflare</option><option value="alidns">AliDNS</option>
                <option value="dnspod">DNSPod</option><option value="huawei">華為 DNS</option>
              </select>
            </Field>
            <Field label="記錄類型">
              <select className={inputClass} value={dns.recordType || 'A'} onChange={e => setDns({ ...dns, recordType: e.target.value })}>
                <option value="A">A</option><option value="AAAA">AAAA</option><option value="BOTH">BOTH</option>
              </select>
            </Field>
            <Field label="Zone"><input className={inputClass} value={dns.zone || ''} onChange={e => setDns({ ...dns, zone: e.target.value })} placeholder="example.com" /></Field>
            <Field label="Record Name"><input className={inputClass} value={dns.recordName || ''} onChange={e => setDns({ ...dns, recordName: e.target.value })} placeholder="www" /></Field>
            <Field label="IPv4"><input className={inputClass} value={dns.ipv4 || ''} onChange={e => setDns({ ...dns, ipv4: e.target.value })} /></Field>
            <Field label="IPv6"><input className={inputClass} value={dns.ipv6 || ''} onChange={e => setDns({ ...dns, ipv6: e.target.value })} /></Field>
            <Field label="API Key / Token"><input className={inputClass} type="password" value={dns.apiKey || ''} onChange={e => setDns({ ...dns, apiKey: e.target.value })} /></Field>
            <Field label="Zone ID（選填）"><input className={inputClass} value={dns.zoneId || ''} onChange={e => setDns({ ...dns, zoneId: e.target.value })} /></Field>
            <Field label="Record ID（選填）"><input className={inputClass} value={dns.recordId || ''} onChange={e => setDns({ ...dns, recordId: e.target.value })} /></Field>
            <Field label="TTL"><input className={inputClass} type="number" value={dns.ttl || '120'} onChange={e => setDns({ ...dns, ttl: e.target.value })} /></Field>
          </div>
          <label className="mt-2 flex items-center gap-2 text-sm">
            <input type="checkbox" checked={dns.verify === 'true'} onChange={e => setDns({ ...dns, verify: e.target.checked ? 'true' : 'false' })} />更新後以 DoH 核验
          </label>
          <div className="mt-3 flex justify-end">
            <Button size="sm" variant="primary" isDisabled={busy} onPress={() => void runDNS()}>更新 DNS</Button>
          </div>
          {dnsResults.length > 0 ? (
            <ul className="mt-2 space-y-1 text-xs">{dnsResults.map((r, i) => (
              <li key={i}>{r.recordType} {r.recordName} → {r.value} · <Chip size="sm" variant={r.dohVerified ? 'primary' : 'soft'}>{r.dohVerified ? 'DoH 已生效' : '未驗證'}</Chip> {r.dohDetail ? <span className="text-default-500">{r.dohDetail}</span> : null}</li>
            ))}</ul>
          ) : null}
        </Card>

        <Card className="p-5">
          <PanelHeading title="通知通道與免打擾" description="Bark／Webhook／SMTP／Telegram，DND 時段可僅放行緊急告警。" />
          <div className="grid gap-2 sm:grid-cols-2">
            <Field label="通道">
              <select className={inputClass} value={notify.type || 'webhook'} onChange={e => setNotify({ ...notify, type: e.target.value })}>
                <option value="webhook">Webhook</option><option value="bark">Bark</option>
                <option value="smtp">SMTP</option><option value="telegram">Telegram</option>
              </select>
            </Field>
            {(notify.type === 'webhook' || notify.type === 'bark' || !notify.type) ? (
              <Field label="Endpoint"><input className={inputClass} value={notify.endpoint || ''} onChange={e => setNotify({ ...notify, endpoint: e.target.value })} placeholder="https://..." /></Field>
            ) : null}
            {notify.type === 'bark' ? <Field label="Device Key"><input className={inputClass} value={notify.deviceKey || ''} onChange={e => setNotify({ ...notify, deviceKey: e.target.value })} /></Field> : null}
            {notify.type === 'smtp' ? (
              <>
                <Field label="SMTP Host"><input className={inputClass} value={notify.smtpHost || ''} onChange={e => setNotify({ ...notify, smtpHost: e.target.value })} /></Field>
                <Field label="SMTP Port"><input className={inputClass} value={notify.smtpPort || '587'} onChange={e => setNotify({ ...notify, smtpPort: e.target.value })} /></Field>
                <Field label="收件者（逗號分隔）"><input className={inputClass} value={notify.to || ''} onChange={e => setNotify({ ...notify, to: e.target.value })} /></Field>
              </>
            ) : null}
            <Field label="標題"><input className={inputClass} value={notify.title || ''} onChange={e => setNotify({ ...notify, title: e.target.value })} placeholder="測試通知" /></Field>
            <Field label="內容"><input className={inputClass} value={notify.body || ''} onChange={e => setNotify({ ...notify, body: e.target.value })} /></Field>
            <Field label="DND 開始"><input className={inputClass} value={notify.dndStart || '22:00'} onChange={e => setNotify({ ...notify, dndStart: e.target.value })} /></Field>
            <Field label="DND 結束"><input className={inputClass} value={notify.dndEnd || '06:00'} onChange={e => setNotify({ ...notify, dndEnd: e.target.value })} /></Field>
          </div>
          <div className="mt-2 flex flex-wrap gap-4 text-sm">
            <label className="flex items-center gap-2"><input type="checkbox" checked={dndEnabled} onChange={e => setDndEnabled(e.target.checked)} />启用免打擾</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={notify.override === 'true'} onChange={e => setNotify({ ...notify, override: e.target.checked ? 'true' : 'false' })} />緊急告警覆蓋 DND</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={notify.urgent === 'true'} onChange={e => setNotify({ ...notify, urgent: e.target.checked ? 'true' : 'false' })} />本次為緊急告警</label>
          </div>
          <div className="mt-3 flex justify-end">
            <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => void runNotify()}>發送測試</Button>
          </div>
          {notifyResults.length > 0 ? (
            <ul className="mt-2 space-y-1 text-xs">{notifyResults.map((r, i) => (
              <li key={i}><Chip size="sm" variant={r.sent ? 'primary' : 'soft'}>{r.channel}</Chip> {r.skipped ? '已跳過' : r.sent ? '已送出' : '失敗'} {r.error ? ` · ${r.error}` : ''}</li>
            ))}</ul>
          ) : null}
        </Card>
      </div>
    </div>
  )
}
