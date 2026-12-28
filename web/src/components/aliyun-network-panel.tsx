'use client'

// 阿里雲第三輪網路資源：EIP 四步無損更換／共享頻寬包、安全群組與 JIT 規則、VPC／vSwitch。
import { useCallback, useEffect, useState } from 'react'
import { Loader2, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { Field, ModalShell, inputClass } from '@/components/aliyun-shared'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { readDeploymentStream } from '@/lib/deployment-stream'
import { ALIYUN_REGION_OPTIONS, aliyunRegionLabel } from '@/lib/aliyun-regions'

const EIP_STAGE_LABELS: Record<string, string> = {
  describe: '讀取舊 EIP 雲端屬性',
  allocate: '配置新 EIP（含共享頻寬包）',
  associate: '綁定新 EIP 至實例',
  unassociate: '卸載舊 EIP',
  release: '釋放舊 EIP',
  keep: '保留舊 EIP 供回退',
}

type EIPAttrs = {
  allocationId: string
  ipAddress: string
  status: string
  instanceId?: string
  instanceType?: string
  internetChargeType: string
  chargeType: string
  bandwidthMbps: number
  bandwidthPackageId?: string
  name?: string
  deletionProtection: boolean
}
type BandwidthPackage = { packageId: string; name?: string; bandwidth: number; ipCount?: number; status?: string }
type SecurityGroup = { securityGroupId: string; securityGroupName: string; vpcId?: string; description?: string }
type SecurityGroupRule = {
  ruleId?: string
  direction: 'ingress' | 'egress'
  ipProtocol: string
  portRange?: string
  sourceCidrIp?: string
  destCidrIp?: string
  policy?: string
  priority?: number
  description?: string
}
type VPC = { vpcId: string; name?: string; cidrBlock: string; status?: string }
type VSwitch = { vSwitchId: string; vpcId?: string; zoneId: string; name?: string; cidrBlock: string }

export function AliyunNetworkPanel({ accountId }: { accountId: number }) {
  const confirm = useConfirm()
  const [region, setRegion] = useState('cn-hangzhou')
  const [allocationID, setAllocationID] = useState('')
  const [eip, setEip] = useState<EIPAttrs | null>(null)
  const [packages, setPackages] = useState<BandwidthPackage[]>([])
  const [groups, setGroups] = useState<SecurityGroup[]>([])
  const [vpcs, setVPCs] = useState<VPC[]>([])
  const [vswitches, setVSwitches] = useState<VSwitch[]>([])
  const [loading, setLoading] = useState(false)
  const [modal, setModal] = useState<string | null>(null)
  const [form, setForm] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [swapProgress, setSwapProgress] = useState<string[]>([])
  const [swapResult, setSwapResult] = useState<Record<string, unknown> | null>(null)
  const [rulesFor, setRulesFor] = useState<SecurityGroup | null>(null)
  const [rules, setRules] = useState<SecurityGroupRule[]>([])
  const [ruleForm, setRuleForm] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const query = new URLSearchParams({ region })
      const [pkgRes, sgRes, vpcRes] = await Promise.all([
        apiFetch(`/api/aliyun-accounts/${accountId}/bandwidth-packages?${query}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/security-groups?${query}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/vpcs?${query}`),
      ])
      if (pkgRes.ok) setPackages((await readJson<{ packages: BandwidthPackage[] }>(pkgRes)).packages || [])
      if (sgRes.ok) setGroups((await readJson<{ securityGroups: SecurityGroup[] }>(sgRes)).securityGroups || [])
      if (vpcRes.ok) {
        const data = await readJson<{ vpcs: VPC[]; vSwitches: VSwitch[] }>(vpcRes)
        setVPCs(data.vpcs || [])
        setVSwitches(data.vSwitches || [])
      }
      if (allocationID.trim()) {
        const eipRes = await apiFetch(`/api/aliyun-accounts/${accountId}/eip?region=${encodeURIComponent(region)}&allocationId=${encodeURIComponent(allocationID.trim())}`)
        if (eipRes.ok) setEip((await readJson<{ eip: EIPAttrs }>(eipRes)).eip)
        else setEip(null)
      } else {
        setEip(null)
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入網路資源失敗')
    } finally {
      setLoading(false)
    }
  }, [accountId, region, allocationID])

  useEffect(() => { void load() }, [load])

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

  async function swapEIP() {
    if (!eip) return
    if (!(await confirm({
      title: 'EIP 四步無損更換',
      message: `將 ${eip.ipAddress}（${eip.allocationId}）更換為新 EIP。流程會先配置並綁定新 IP，再卸載舊 IP；是否繼續？`,
      confirmLabel: '確認更換',
      danger: true,
    }))) return
    setBusy(true)
    setSwapProgress([])
    setSwapResult(null)
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/eip/swap`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          region, allocationId: eip.allocationId, confirmLossless: true,
          keepOldIp: form.keepOldIp === 'true',
          releaseOldOnSuccess: form.releaseOld === 'true',
          clientToken: form.clientToken || undefined,
        }),
      })
      const final = await readDeploymentStream(response, {
        stageLabels: EIP_STAGE_LABELS,
        onProgress: message => setSwapProgress(prev => [...prev, message]),
      })
      setSwapResult(final as Record<string, unknown>)
      toast.success('EIP 更換完成')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : 'EIP 更換失敗')
    } finally {
      setBusy(false)
    }
  }

  async function loadRules(group: SecurityGroup) {
    setRulesFor(group)
    setRules([])
    try {
      const data = await request('GET', `/security-groups/${encodeURIComponent(group.securityGroupId)}/rules?region=${encodeURIComponent(region)}`)
      setRules((data.rules as SecurityGroupRule[]) || [])
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入安全群組規則失敗')
    }
  }

  async function submitModal() {
    setBusy(true)
    try {
      if (modal === 'eip-bandwidth') {
        await request('POST', `/eip/${encodeURIComponent(form.allocationId || '')}/bandwidth`, { region, bandwidth: Number(form.bandwidth) })
        toast.success('已調整 EIP 頻寬')
      } else if (modal === 'sg-create') {
        const data = await request('POST', '/security-groups', { region, name: form.name, description: form.description, vpcId: form.vpcId })
        toast.success(`已建立安全群組 ${data.securityGroupId || ''}`)
      } else if (modal === 'sg-rule') {
        const data = await request('POST', `/security-groups/${encodeURIComponent(form.groupId || '')}/rules`, {
          region,
          rule: {
            direction: form.direction || 'ingress',
            ipProtocol: form.ipProtocol || 'tcp',
            portRange: form.portRange || '',
            sourceCidrIp: form.sourceCidrIp || '',
            destCidrIp: form.destCidrIp || '',
            description: form.description || '',
          },
          jitDurationHours: Number(form.jitHours || 0) || 0,
        })
        toast.success(`已新增規則 ${data.ruleId || ''}${Number(form.jitHours || 0) > 0 ? `（JIT ${form.jitHours}h）` : ''}`)
        if (rulesFor && rulesFor.securityGroupId === form.groupId) await loadRules(rulesFor)
      } else if (modal === 'vpc-create') {
        const data = await request('POST', '/vpcs', {
          region, name: form.name, cidrBlock: form.cidrBlock, description: form.description,
          vSwitch: form.vSwitchZoneId && form.vSwitchCidr ? {
            zoneId: form.vSwitchZoneId, name: form.vSwitchName, cidrBlock: form.vSwitchCidr,
          } : undefined,
        })
        toast.success(`已建立 VPC ${data.vpcId || ''}`)
      } else if (modal === 'vswitch-create') {
        const data = await request('POST', '/vswitches', {
          region, vpcId: form.vpcId, zoneId: form.zoneId, name: form.name, cidrBlock: form.cidrBlock,
        })
        toast.success(`已建立 vSwitch ${data.vSwitchId || ''}`)
      }
      setModal(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '操作失敗')
    } finally {
      setBusy(false)
    }
  }

  async function remove(method: string, path: string, title: string, message: string) {
    if (!(await confirm({ title, message, confirmLabel: '確認刪除', danger: true }))) return
    try {
      await request(method, path)
      toast.success('已送出刪除請求')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除失敗')
    }
  }

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div className="w-64">
          <Field label="地域">
            <select className={inputClass} value={region} onChange={e => setRegion(e.target.value)}>
              {ALIYUN_REGION_OPTIONS.map(item => <option key={item.value} value={item.value}>{item.name}</option>)}
            </select>
          </Field>
        </div>
        <Button size="sm" variant="secondary" isDisabled={loading} onPress={() => void load()}><RefreshCw size={14} /> 刷新</Button>
      </div>

      <Card className="p-4">
        <h3 className="mb-3 text-base font-semibold">EIP 四步無損更換與共享頻寬包</h3>
        <div className="grid gap-3 md:grid-cols-2">
          <Field label="舊 EIP Allocation ID">
            <input className={inputClass} value={allocationID} onChange={e => setAllocationID(e.target.value)} placeholder="eip-..." />
          </Field>
          {eip ? (
            <div className="rounded-lg border border-default-200 p-3 text-xs">
              <div className="flex flex-wrap items-center gap-2">
                <code className="font-semibold">{eip.ipAddress}</code>
                <Chip size="sm" variant="primary">{eip.status}</Chip>
                <span>{eip.bandwidthMbps} Mbps · {eip.internetChargeType}</span>
                {eip.bandwidthPackageId ? <Chip size="sm" variant="soft">頻寬包 {eip.bandwidthPackageId}</Chip> : null}
              </div>
              <p className="mt-1 text-default-500">實例：{eip.instanceId || '未綁定'} · 刪除保護：{eip.deletionProtection ? '開' : '關'}</p>
              <div className="mt-2 flex flex-wrap gap-1">
                <Button size="sm" variant="secondary" onPress={() => { setForm({ allocationId: eip.allocationId, bandwidth: String(eip.bandwidthMbps) }); setModal('eip-bandwidth') }}>限速／改名</Button>
              </div>
            </div>
          ) : <div />}
        </div>
        {eip && eip.status === 'InUse' ? (
          <div className="mt-3 rounded-lg bg-default-soft p-3">
            <div className="grid gap-2 sm:grid-cols-3">
              <label className="flex items-center gap-2 text-sm">
                <input type="checkbox" checked={form.keepOldIp === 'true'} onChange={e => setForm({ ...form, keepOldIp: e.target.checked ? 'true' : 'false' })} />
                保留舊 IP 供回退
              </label>
              <label className="flex items-center gap-2 text-sm">
                <input type="checkbox" disabled={form.keepOldIp === 'true'} checked={form.releaseOld === 'true'} onChange={e => setForm({ ...form, releaseOld: e.target.checked ? 'true' : 'false' })} />
                成功後釋放舊 IP
              </label>
              <Field label="冪等 ClientToken（選填）">
                <input className={inputClass} value={form.clientToken || ''} onChange={e => setForm({ ...form, clientToken: e.target.value })} placeholder="eip-swap-1" />
              </Field>
            </div>
            <p className="mt-2 text-xs text-default-500">流程：讀取雲端 12 項屬性 → 配置新 EIP → 綁定新 EIP → 移出共享頻寬包／卸載舊 IP → 依選項釋放。失敗時保留舊 IP 並提供回滾指引。</p>
            <div className="mt-2 flex justify-end">
              <Button size="sm" variant="primary" isDisabled={busy} onPress={() => void swapEIP()}>
                {busy ? <Loader2 className="animate-spin" size={14} /> : null} 執行無損更換
              </Button>
            </div>
          </div>
        ) : null}
        {swapProgress.length > 0 ? (
          <ul className="mt-3 space-y-1 rounded-lg bg-default-soft p-3 text-xs">{swapProgress.map((m, i) => <li key={i}>• {m}</li>)}</ul>
        ) : null}
        {swapResult ? (
          <pre className="mt-2 overflow-auto rounded-lg border border-default-200 p-3 text-xs">{JSON.stringify(swapResult.swap || swapResult, null, 2)}</pre>
        ) : null}
        <div className="mt-4">
          <p className="mb-2 text-xs font-semibold text-default-600">共享頻寬包（{packages.length}）</p>
          <div className="flex flex-wrap gap-2">
            {packages.map(p => (
              <div key={p.packageId} className="rounded-lg border border-default-200 px-3 py-2 text-xs">
                <span className="font-medium">{p.name || p.packageId}</span>
                <span className="ml-2 text-default-500">{p.bandwidth} Mbps · {p.ipCount ?? 0} 個 IP · {p.status || ''}</span>
              </div>
            ))}
            {packages.length === 0 ? <p className="text-xs text-default-500">無共享頻寬包。</p> : null}
          </div>
        </div>
      </Card>

      <Card className="p-4">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">安全群組 <Chip size="sm">{groups.length}</Chip></h3>
          <Button size="sm" variant="primary" onPress={() => { setForm({ vpcId: vpcs[0]?.vpcId || '' }); setModal('sg-create') }}><Plus size={14} /> 建立</Button>
        </div>
        <div className="space-y-2">
          {groups.map(g => (
            <div key={g.securityGroupId} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-sm">
              <div className="min-w-0">
                <span className="font-medium">{g.securityGroupName}</span>
                <span className="ml-2 font-mono text-xs text-default-500">{g.securityGroupId}{g.vpcId ? ` · ${g.vpcId}` : ''}</span>
              </div>
              <div className="flex gap-1">
                <Button size="sm" variant="secondary" onPress={() => void loadRules(g)}>規則</Button>
                <Button size="sm" variant="ghost" onPress={() => void remove('DELETE', `/security-groups/${encodeURIComponent(g.securityGroupId)}?region=${encodeURIComponent(region)}`, `刪除 ${g.securityGroupName}`, '此操作無法復原。')}><Trash2 size={14} /></Button>
              </div>
            </div>
          ))}
          {groups.length === 0 ? <p className="text-sm text-default-500">此地域尚無安全群組。</p> : null}
        </div>
      </Card>

      <Card className="p-4">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">VPC／vSwitch</h3>
          <div className="flex gap-2">
            <Button size="sm" variant="secondary" onPress={() => { setForm({ vpcId: vpcs[0]?.vpcId || '' }); setModal('vswitch-create') }}><Plus size={14} /> vSwitch</Button>
            <Button size="sm" variant="primary" onPress={() => { setForm({ cidrBlock: '10.0.0.0/16' }); setModal('vpc-create') }}><Plus size={14} /> VPC</Button>
          </div>
        </div>
        <div className="grid gap-3 md:grid-cols-2">
          <div>
            <p className="mb-2 text-xs font-semibold text-default-600">VPC（{vpcs.length}）</p>
            {vpcs.map(v => (
              <div key={v.vpcId} className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                <div><span className="font-medium">{v.name || v.vpcId}</span><span className="ml-2 text-default-500">{v.cidrBlock} · {v.vpcId}</span></div>
                <Button size="sm" variant="ghost" onPress={() => void remove('DELETE', `/vpcs/${encodeURIComponent(v.vpcId)}?region=${encodeURIComponent(region)}`, `刪除 VPC ${v.vpcId}`, '請先刪除所有 vSwitch 與實例。')}><Trash2 size={13} /></Button>
              </div>
            ))}
          </div>
          <div>
            <p className="mb-2 text-xs font-semibold text-default-600">vSwitch（{vswitches.length}）</p>
            {vswitches.map(v => (
              <div key={v.vSwitchId} className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                <div><span className="font-medium">{v.name || v.vSwitchId}</span><span className="ml-2 text-default-500">{v.cidrBlock} · {v.zoneId}</span></div>
                <Button size="sm" variant="ghost" onPress={() => void remove('DELETE', `/vswitches/${encodeURIComponent(v.vSwitchId)}?region=${encodeURIComponent(region)}`, `刪除 vSwitch ${v.vSwitchId}`, '請先釋放所有實例與 EIP。')}><Trash2 size={13} /></Button>
              </div>
            ))}
          </div>
        </div>
      </Card>

      {rulesFor ? (
        <ModalShell title={`安全群組規則 · ${rulesFor.securityGroupName}`} onClose={() => setRulesFor(null)}>
          <div className="space-y-3">
            {rules.map(rule => (
              <div key={rule.ruleId || `${rule.direction}-${rule.ipProtocol}-${rule.portRange}`} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                <div className="flex flex-wrap items-center gap-2">
                  <Chip size="sm" variant="primary">{rule.direction}</Chip>
                  <Chip size="sm">{rule.ipProtocol}</Chip>
                  <code>{rule.portRange || '-1/-1'}</code>
                  <code className="text-default-500">{rule.sourceCidrIp || rule.destCidrIp || ''}</code>
                  {rule.description ? <span className="text-default-500">{rule.description}</span> : null}
                </div>
                {rule.ruleId ? (
                  <Button size="sm" variant="ghost" onPress={() => void remove('DELETE', `/security-groups/${encodeURIComponent(rulesFor.securityGroupId)}/rules?region=${encodeURIComponent(region)}&ruleId=${encodeURIComponent(rule.ruleId!)}`, '刪除規則', '確定移除此安全群組規則？')}><Trash2 size={13} /></Button>
                ) : null}
              </div>
            ))}
            {rules.length === 0 ? <p className="text-sm text-default-500">尚無規則。</p> : null}
            <div className="rounded-lg bg-default-soft p-3">
              <p className="mb-2 text-sm font-semibold">新增規則（可選 JIT 1h／3h／24h）</p>
              <div className="grid gap-2 sm:grid-cols-2">
                <Field label="方向">
                  <select className={inputClass} value={ruleForm.direction || 'ingress'} onChange={e => setRuleForm({ ...ruleForm, direction: e.target.value })}><option value="ingress">ingress</option><option value="egress">egress</option></select>
                </Field>
                <Field label="協定">
                  <select className={inputClass} value={ruleForm.ipProtocol || 'tcp'} onChange={e => setRuleForm({ ...ruleForm, ipProtocol: e.target.value })}>
                    <option value="tcp">tcp</option><option value="udp">udp</option><option value="icmp">icmp</option><option value="gre">gre</option><option value="all">all</option>
                  </select>
                </Field>
                <Field label="連接埠（如 22、8000/9000）"><input className={inputClass} value={ruleForm.portRange || ''} onChange={e => setRuleForm({ ...ruleForm, portRange: e.target.value })} placeholder="22" /></Field>
                <Field label="來源／目的 CIDR"><input className={inputClass} value={ruleForm.sourceCidrIp || ''} onChange={e => setRuleForm({ ...ruleForm, sourceCidrIp: e.target.value })} placeholder="0.0.0.0/0" /></Field>
                <Field label="JIT 時效">
                  <select className={inputClass} value={ruleForm.jitHours || '0'} onChange={e => setRuleForm({ ...ruleForm, jitHours: e.target.value })}>
                    <option value="0">永久</option><option value="1">1 小時</option><option value="3">3 小時</option><option value="24">24 小時</option>
                  </select>
                </Field>
                <Field label="備註"><input className={inputClass} value={ruleForm.description || ''} onChange={e => setRuleForm({ ...ruleForm, description: e.target.value })} /></Field>
              </div>
              <div className="mt-3 flex justify-end">
                <Button size="sm" variant="primary" isDisabled={busy} onPress={() => { setModal('sg-rule'); setForm({ groupId: rulesFor.securityGroupId }); void submitModal() }}>
                  <Plus size={14} /> 新增規則
                </Button>
              </div>
            </div>
          </div>
        </ModalShell>
      ) : null}

      {modal ? (
        <ModalShell title={modalTitles[modal] || modal} onClose={() => setModal(null)}>
          <div className="grid gap-3">
            {modal === 'eip-bandwidth' ? (
              <>
                <Field label="EIP Allocation ID"><input className={inputClass} value={form.allocationId || ''} onChange={e => setForm({ ...form, allocationId: e.target.value })} /></Field>
                <Field label="頻寬（Mbps，1–200）"><input className={inputClass} type="number" min="1" max="200" value={form.bandwidth || ''} onChange={e => setForm({ ...form, bandwidth: e.target.value })} /></Field>
                <Field label="名稱（選填）"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
              </>
            ) : null}
            {modal === 'sg-create' ? (
              <>
                <Field label="名稱"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
                <Field label="VPC ID">
                  <select className={inputClass} value={form.vpcId || ''} onChange={e => setForm({ ...form, vpcId: e.target.value })}>
                    <option value="">請選擇</option>
                    {vpcs.map(v => <option key={v.vpcId} value={v.vpcId}>{v.name ? `${v.name} (${v.vpcId})` : v.vpcId}</option>)}
                  </select>
                </Field>
                <Field label="說明（選填）"><input className={inputClass} value={form.description || ''} onChange={e => setForm({ ...form, description: e.target.value })} /></Field>
              </>
            ) : null}
            {modal === 'vpc-create' ? (
              <>
                <Field label="名稱"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
                <Field label="VPC CIDR"><input className={inputClass} value={form.cidrBlock || ''} onChange={e => setForm({ ...form, cidrBlock: e.target.value })} placeholder="10.0.0.0/16" /></Field>
                <Field label="同時建立 vSwitch · Zone"><input className={inputClass} value={form.vSwitchZoneId || ''} onChange={e => setForm({ ...form, vSwitchZoneId: e.target.value })} placeholder={`${region}-a`} /></Field>
                <Field label="vSwitch CIDR"><input className={inputClass} value={form.vSwitchCidr || ''} onChange={e => setForm({ ...form, vSwitchCidr: e.target.value })} placeholder="10.0.1.0/24" /></Field>
              </>
            ) : null}
            {modal === 'vswitch-create' ? (
              <>
                <Field label="VPC">
                  <select className={inputClass} value={form.vpcId || ''} onChange={e => setForm({ ...form, vpcId: e.target.value })}>
                    <option value="">請選擇</option>
                    {vpcs.map(v => <option key={v.vpcId} value={v.vpcId}>{v.name ? `${v.name} (${v.vpcId})` : v.vpcId}</option>)}
                  </select>
                </Field>
                <Field label="可用區"><input className={inputClass} value={form.zoneId || ''} onChange={e => setForm({ ...form, zoneId: e.target.value })} placeholder={`${region}-a`} /></Field>
                <Field label="CIDR"><input className={inputClass} value={form.cidrBlock || ''} onChange={e => setForm({ ...form, cidrBlock: e.target.value })} placeholder="10.0.2.0/24" /></Field>
                <Field label="名稱"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
              </>
            ) : null}
            <div className="flex justify-end gap-2 pt-2">
              <Button size="sm" variant="secondary" onPress={() => setModal(null)}>取消</Button>
              <Button size="sm" variant="primary" isDisabled={busy} onPress={() => void submitModal()}>
                {busy ? <Loader2 className="animate-spin" size={14} /> : null} 送出
              </Button>
            </div>
          </div>
        </ModalShell>
      ) : null}
    </div>
  )
}

const modalTitles: Record<string, string> = {
  'eip-bandwidth': '調整 EIP 頻寬',
  'sg-create': '建立安全群組',
  'vpc-create': '建立 VPC',
  'vswitch-create': '建立 vSwitch',
}
