'use client'

// 阿里雲 SWAS 輕量應用伺服器：實例卡片、流量包用量、電源操作與防火牆規則 CRUD。
import { useCallback, useEffect, useState } from 'react'
import { Loader2, Play, Plus, RefreshCw, Square, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { Field, ModalShell, inputClass } from '@/components/aliyun-shared'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { aliyunRegionLabel } from '@/lib/aliyun-regions'

type SWASInstance = {
  region: string
  instanceId: string
  instanceName: string
  status: string
  publicIp?: string
  innerIp?: string
  planId?: string
  chargeType?: string
  businessStatus?: string
  expiredTime?: string
  cpu: number
  memoryGb: number
  diskSizeGb: number
  bandwidthMbps: number
  flowGb: number
}

type SWASPackage = {
  instanceId: string
  trafficUsedGb: number
  trafficPackageTotalGb: number
  trafficPackageRemainingGb: number
  trafficOverflow: boolean
  usedPercent: number
}

type Snapshot = { region: string; instances: SWASInstance[]; packages: SWASPackage[]; error?: string }
type FirewallRule = { ruleId?: string; ruleProtocol: string; port?: string; sourceCidrIp?: string; policy?: string; remark?: string }

export function AliyunSwasPanel({ accountId }: { accountId: number }) {
  const confirm = useConfirm()
  const [snapshots, setSnapshots] = useState<Snapshot[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string | null>(null)
  const [firewallFor, setFirewallFor] = useState<{ region: string; instanceId: string; name: string } | null>(null)
  const [rules, setRules] = useState<FirewallRule[]>([])
  const [ruleForm, setRuleForm] = useState<Record<string, string>>({})

  const load = useCallback(async (refresh = false) => {
    setLoading(true)
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/swas${refresh ? '?refresh=1' : ''}`)
      if (!response.ok) throw new Error(await readError(response))
      const data = await readJson<{ snapshots: Snapshot[] }>(response)
      setSnapshots(data.snapshots || [])
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入 SWAS 實例失敗')
    } finally {
      setLoading(false)
    }
  }, [accountId])

  useEffect(() => { void load() }, [load])

  const loadRules = useCallback(async (target: { region: string; instanceId: string }) => {
    const response = await apiFetch(`/api/aliyun-accounts/${accountId}/swas/${encodeURIComponent(target.region)}/${encodeURIComponent(target.instanceId)}/firewall`)
    if (!response.ok) throw new Error(await readError(response))
    const data = await readJson<{ rules: FirewallRule[] }>(response)
    setRules(data.rules || [])
  }, [accountId])

  async function openFirewall(target: { region: string; instanceId: string; name: string }) {
    setFirewallFor(target)
    setRules([])
    try { await loadRules(target) } catch (error) { toastDanger(error instanceof Error ? error.message : '載入防火牆失敗') }
  }

  async function power(target: { region: string; instanceId: string }, action: 'start' | 'stop' | 'reboot') {
    const key = `${target.instanceId}:${action}`
    setBusy(key)
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/swas/${encodeURIComponent(target.region)}/${encodeURIComponent(target.instanceId)}/power`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action }),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(`已送出 ${action} 請求`)
      await load(true)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '電源操作失敗')
    } finally {
      setBusy(null)
    }
  }

  async function addRule() {
    if (!firewallFor) return
    setBusy('add-rule')
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/swas/${encodeURIComponent(firewallFor.region)}/${encodeURIComponent(firewallFor.instanceId)}/firewall`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ rule: {
          ruleProtocol: ruleForm.ruleProtocol || 'TCP',
          port: ruleForm.port || '',
          sourceCidrIp: ruleForm.sourceCidrIp || '',
          remark: ruleForm.remark || '',
        } }),
      })
      if (!response.ok) throw new Error(await readError(response))
      setRuleForm({})
      await loadRules(firewallFor)
      toast.success('已新增防火牆規則')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '新增規則失敗')
    } finally {
      setBusy(null)
    }
  }

  async function deleteRule(ruleId: string) {
    if (!firewallFor) return
    if (!(await confirm({ title: '刪除 SWAS 防火牆規則', message: `刪除規則 ${ruleId}？`, confirmLabel: '確認刪除' }))) return
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/swas/${encodeURIComponent(firewallFor.region)}/${encodeURIComponent(firewallFor.instanceId)}/firewall?ruleId=${encodeURIComponent(ruleId)}`, {
        method: 'DELETE',
      })
      if (!response.ok) throw new Error(await readError(response))
      await loadRules(firewallFor)
      toast.success('已刪除規則')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除規則失敗')
    }
  }

  const totalInstances = snapshots.reduce((sum, snap) => sum + snap.instances.length, 0)

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-base font-semibold">SWAS 輕量應用伺服器 <Chip size="sm">{totalInstances}</Chip></h2>
          <p className="mt-0.5 text-xs text-default-500">流量包用量、sku 規格、電源與防火牆規則（10 分鐘快取）。</p>
        </div>
        <Button size="sm" variant="secondary" isDisabled={loading} onPress={() => void load(true)}><RefreshCw size={14} /> 強制刷新</Button>
      </div>

      {snapshots.map(snap => (
        <Card key={snap.region} className="p-4">
          <div className="mb-3 flex items-center justify-between">
            <h3 className="text-sm font-semibold">{aliyunRegionLabel(snap.region)} <span className="text-xs font-normal text-default-500">{snap.region}</span></h3>
            {snap.error ? <Chip variant="secondary" size="sm">部分失敗：{snap.error}</Chip> : null}
          </div>
          <div className="grid gap-3 md:grid-cols-2">
            {snap.instances.map(inst => {
              const pkg = snap.packages.find(p => p.instanceId === inst.instanceId)
              const pct = pkg?.usedPercent ?? 0
              return (
                <div key={inst.instanceId} className="rounded-lg border border-default-200 p-3 text-sm">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <span className="font-semibold">{inst.instanceName || inst.instanceId}</span>
                      <Chip size="sm" variant={inst.status === 'Running' ? 'primary' : 'secondary'}>{inst.status}</Chip>
                    </div>
                    <code className="text-xs text-default-500">{inst.instanceId}</code>
                  </div>
                  <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-default-600">
                    <span>公網：{inst.publicIp || '-'}</span>
                    <span>CPU：{inst.cpu} 核</span>
                    <span>記憶體：{inst.memoryGb} MB</span>
                    <span>磁碟：{inst.diskSizeGb} GB</span>
                    <span>頻寬：{inst.bandwidthMbps} Mbps</span>
                    {inst.planId ? <span>套餐：{inst.planId}</span> : null}
                    {inst.expiredTime ? <span>到期：{inst.expiredTime}</span> : null}
                  </div>
                  {pkg ? (
                    <div className="mt-2">
                      <div className="mb-1 flex justify-between text-xs text-default-500">
                        <span>流量包 {pkg.trafficUsedGb} / {pkg.trafficPackageTotalGb} GB（剩 {pkg.trafficPackageRemainingGb} GB）</span>
                        <span className={pkg.trafficOverflow || pct >= 90 ? 'text-danger' : ''}>{pct}%</span>
                      </div>
                      <div className="h-2 overflow-hidden rounded-full bg-default-200">
                        <div className={`h-full rounded-full ${pkg.trafficOverflow || pct >= 90 ? 'bg-danger' : 'bg-[var(--accent)]'}`} style={{ width: `${Math.min(100, pct)}%` }} />
                      </div>
                    </div>
                  ) : null}
                  <div className="mt-3 flex flex-wrap gap-1">
                    <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void power(inst, 'start')}><Play size={13} /> 開機</Button>
                    <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void power(inst, 'stop')}><Square size={13} /> 關機</Button>
                    <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => void power(inst, 'reboot')}><RefreshCw size={13} /> 重啟</Button>
                    <Button size="sm" variant="secondary" onPress={() => void openFirewall({ region: snap.region, instanceId: inst.instanceId, name: inst.instanceName || inst.instanceId })}>防火牆</Button>
                  </div>
                </div>
              )
            })}
            {snap.instances.length === 0 ? <p className="text-xs text-default-500">此地域無 SWAS 實例。</p> : null}
          </div>
        </Card>
      ))}

      {loading ? <div className="grid place-items-center py-10"><Loader2 className="animate-spin text-default-500" /></div> : null}

      {firewallFor ? (
        <ModalShell title={`SWAS 防火牆 · ${firewallFor.name}`} onClose={() => setFirewallFor(null)}>
          <div className="space-y-3">
            <div className="space-y-2">
              {rules.map(rule => (
                <div key={rule.ruleId || `${rule.ruleProtocol}-${rule.port}-${rule.sourceCidrIp}`} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <Chip size="sm" variant="primary">{rule.ruleProtocol}</Chip>
                    <code>{rule.port || '-1/-1'}</code>
                    <code className="text-default-500">{rule.sourceCidrIp || '全部來源'}</code>
                    {rule.remark ? <span className="text-default-500">{rule.remark}</span> : null}
                    {rule.policy ? <Chip size="sm">{rule.policy}</Chip> : null}
                  </div>
                  {rule.ruleId ? <Button size="sm" variant="ghost" onPress={() => void deleteRule(rule.ruleId!)}><Trash2 size={13} /></Button> : null}
                </div>
              ))}
              {rules.length === 0 ? <p className="text-sm text-default-500">尚無防火牆規則。</p> : null}
            </div>
            <div className="rounded-lg bg-default-soft p-3">
              <p className="mb-2 text-sm font-semibold">新增規則</p>
              <div className="grid gap-2 sm:grid-cols-2">
                <Field label="協定">
                  <select className={inputClass} value={ruleForm.ruleProtocol || 'TCP'} onChange={e => setRuleForm({ ...ruleForm, ruleProtocol: e.target.value })}>
                    <option value="TCP">TCP</option><option value="UDP">UDP</option>
                    <option value="TCP+UDP">TCP+UDP</option><option value="ICMP">ICMP</option>
                  </select>
                </Field>
                <Field label="連接埠（如 80、8000/9000；ICMP 忽略）">
                  <input className={inputClass} value={ruleForm.port || ''} onChange={e => setRuleForm({ ...ruleForm, port: e.target.value })} placeholder="80" />
                </Field>
                <Field label="來源 CIDR（留空為全部來源）">
                  <input className={inputClass} value={ruleForm.sourceCidrIp || ''} onChange={e => setRuleForm({ ...ruleForm, sourceCidrIp: e.target.value })} placeholder="0.0.0.0/0" />
                </Field>
                <Field label="備註（選填）">
                  <input className={inputClass} value={ruleForm.remark || ''} onChange={e => setRuleForm({ ...ruleForm, remark: e.target.value })} />
                </Field>
              </div>
              <div className="mt-3 flex justify-end">
                <Button size="sm" variant="primary" isDisabled={busy === 'add-rule'} onPress={() => void addRule()}>
                  {busy === 'add-rule' ? <Loader2 className="animate-spin" size={14} /> : <Plus size={14} />} 新增規則
                </Button>
              </div>
            </div>
          </div>
        </ModalShell>
      ) : null}
    </div>
  )
}
