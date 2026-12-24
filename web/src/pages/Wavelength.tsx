import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Loader2, Radio } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { readDeploymentStream } from '@/lib/deployment-stream'

type Account = { id: number; name: string }
type Option = { value: string; label: string }
type Zone = { zone: string; region: string; group?: string; state?: string }
type Vpc = { vpcId: string; name?: string; cidrBlock?: string }
type Subnet = { id: string; cidrBlock?: string; zone?: string }

const STAGES: Record<string, string> = {
  validating: '驗證 Zone 與映像', resources_ready: '準備 Carrier IP 與網路',
  instance_launched: '建立執行個體', waiting_for_running: '等待 running', completed: '完成',
}

export default function WavelengthPage() {
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState('')
  const [regions, setRegions] = useState<string[]>([])
  const [region, setRegion] = useState('')
  const [zones, setZones] = useState<Zone[]>([])
  const [zone, setZone] = useState('')
  const [vpcs, setVpcs] = useState<Vpc[]>([])
  const [vpcId, setVpcId] = useState('')
  const [subnets, setSubnets] = useState<Subnet[]>([])
  const [subnetId, setSubnetId] = useState('')
  const [instanceTypes, setInstanceTypes] = useState<string[]>([])
  const [instanceType, setInstanceType] = useState('')
  const [osOptions, setOsOptions] = useState<Option[]>([])
  const [os, setOs] = useState('')
  const [sshKeys, setSshKeys] = useState<Array<{ id: number; label: string }>>([])
  const [sshKeyId, setSshKeyId] = useState('')
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [result, setResult] = useState<Record<string, unknown> | null>(null)

  useEffect(() => {
    ;(async () => {
      const [accountResp, osResp, keyResp] = await Promise.all([
        apiFetch('/api/accounts'), apiFetch('/api/ec2/os-options'), apiFetch('/api/ssh-keys'),
      ])
      if (accountResp.ok) {
        const payload = await readJson<{ accounts: Account[] }>(accountResp)
        setAccounts(payload.accounts ?? [])
        if ((payload.accounts ?? []).length > 0) setAccountId(String(payload.accounts[0].id))
      }
      if (osResp.ok) {
        const list = (await readJson<{ os: Option[] }>(osResp)).os ?? []
        setOsOptions(list)
        if (list.length > 0) setOs(list[0].value)
      }
      if (keyResp.ok) {
        const list = (await readJson<{ keys: Array<{ id: number; label: string }> }>(keyResp)).keys ?? []
        setSshKeys(list)
        if (list.length > 0) setSshKeyId(String(list[0].id))
      }
    })().catch(error => toastDanger(error instanceof Error ? error.message : '載入選項失敗'))
  }, [])

  useEffect(() => {
    if (!accountId) return
    ;(async () => {
      const response = await apiFetch(`/api/accounts/${accountId}/regions/cache?platform=ec2`)
      if (!response.ok) return
      const list = (await readJson<{ regions?: string[] }>(response)).regions ?? []
      setRegions(list)
      if (list.length > 0) setRegion(list[0])
    })().catch(() => undefined)
  }, [accountId])

  useEffect(() => {
    if (!accountId || !region) return
    ;(async () => {
      const [zoneResp, vpcResp] = await Promise.all([
        apiFetch(`/api/wavelength/zones?account_id=${accountId}&region=${encodeURIComponent(region)}`),
        apiFetch(`/api/ec2/vpcs?account_id=${accountId}&region=${encodeURIComponent(region)}`),
      ])
      if (zoneResp.ok) {
        const list = (await readJson<{ zones?: Zone[] }>(zoneResp)).zones ?? []
        setZones(list)
        if (list.length > 0) setZone(list[0].zone)
      }
      if (vpcResp.ok) {
        const list = (await readJson<{ vpcs?: Vpc[] }>(vpcResp)).vpcs ?? []
        setVpcs(list)
        if (list.length > 0) setVpcId(list[0].vpcId)
      }
    })().catch(() => undefined)
  }, [accountId, region])

  useEffect(() => {
    if (!accountId || !region || !zone) return
    ;(async () => {
      const response = await apiFetch(`/api/wavelength/instance-types?account_id=${accountId}&region=${encodeURIComponent(region)}&zone=${encodeURIComponent(zone)}`)
      if (!response.ok) return
      const list = (await readJson<{ instanceTypes?: string[] }>(response)).instanceTypes ?? []
      setInstanceTypes(list)
      if (list.length > 0) setInstanceType(list[0])
    })().catch(() => undefined)
  }, [accountId, region, zone])

  async function refreshSubnets() {
    if (!accountId || !region || !vpcId || !zone) return
    const response = await apiFetch(`/api/wavelength/subnets?account_id=${accountId}&region=${encodeURIComponent(region)}&vpc_id=${encodeURIComponent(vpcId)}&zone=${encodeURIComponent(zone)}`)
    if (!response.ok) return
    const list = (await readJson<{ subnets?: Subnet[] }>(response)).subnets ?? []
    setSubnets(list)
    if (list.length > 0) setSubnetId(list[0].id)
    else setSubnetId('')
  }

  useEffect(() => { void refreshSubnets() }, [accountId, region, vpcId, zone])

  async function initZone() {
    setBusy(true)
    try {
      const response = await apiFetch('/api/wavelength/init', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ account_id: Number(accountId), region, zone, vpc_id: vpcId }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ result?: { subnet_id?: string } }>(response)
      toast.success('Zone 已初始化')
      await refreshSubnets()
      if (payload.result?.subnet_id) setSubnetId(payload.result.subnet_id)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '初始化失敗')
    } finally {
      setBusy(false)
    }
  }

  async function deploy() {
    setBusy(true)
    setLog([])
    setResult(null)
    try {
      const response = await apiFetch('/api/wavelength/deploy', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          account_id: Number(accountId), region, zone, vpc_id: vpcId, subnet_id: subnetId,
          os, instance_type: instanceType, credential_type: 'ssh_key', ssh_key_id: Number(sshKeyId),
        }),
      })
      const payload = await readDeploymentStream(response, {
        stageLabels: STAGES,
        onProgress: message => setLog(entries => [...entries, message]),
      })
      setResult(payload)
      toast.success(payload.ready ? 'Wavelength 執行個體已就緒' : 'Wavelength 執行個體建立中')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '部署失敗')
    } finally {
      setBusy(false)
    }
  }

  const canDeploy = Boolean(accountId && region && zone && vpcId && subnetId && os && instanceType && sshKeyId)

  return (
    <div className="grid gap-5">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Radio size={20} /> Wavelength</h1>
          <p className="mt-1 text-sm text-default-500">Wavelength Zone 初始化（Carrier Gateway／路由）與建立帶 Carrier IP 的 EC2。</p>
        </div>
        <Link to="/ec2" className="text-sm underline">返回 EC2</Link>
      </div>

      <Card><Card.Content className="grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-3">
        <label className="grid gap-1 text-sm"><span className="text-default-600">AWS 帳號</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={accountId} onChange={e => setAccountId(e.target.value)}>
            {accounts.map(account => <option key={account.id} value={account.id}>{account.name}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Region</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={region} onChange={e => setRegion(e.target.value)}>
            {regions.map(item => <option key={item} value={item}>{item}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Wavelength Zone</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={zone} onChange={e => setZone(e.target.value)}>
            {zones.length === 0 && <option value="">（此 Region 無可用 Zone）</option>}
            {zones.map(item => <option key={item.zone} value={item.zone}>{item.zone}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">VPC</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={vpcId} onChange={e => setVpcId(e.target.value)}>
            {vpcs.map(vpc => <option key={vpc.vpcId} value={vpc.vpcId}>{vpc.name || vpc.vpcId}</option>)}
          </select>
        </label>
        <div className="flex items-end gap-2">
          <Button size="sm" variant="secondary" isDisabled={busy || !vpcId} onPress={initZone}>初始化 Zone</Button>
          <Button size="sm" variant="secondary" isDisabled={busy} onPress={refreshSubnets}>重新載入子網</Button>
        </div>
        <label className="grid gap-1 text-sm"><span className="text-default-600">子網</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={subnetId} onChange={e => setSubnetId(e.target.value)}>
            {subnets.length === 0 && <option value="">請先初始化 Zone</option>}
            {subnets.map(item => <option key={item.id} value={item.id}>{item.id}（{item.cidrBlock}）</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">執行個體類型</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={instanceType} onChange={e => setInstanceType(e.target.value)}>
            {instanceTypes.map(item => <option key={item} value={item}>{item}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">作業系統</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={os} onChange={e => setOs(e.target.value)}>
            {osOptions.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">SSH 公鑰</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={sshKeyId} onChange={e => setSshKeyId(e.target.value)}>
            {sshKeys.map(key => <option key={key.id} value={key.id}>{key.label}</option>)}
          </select>
        </label>
      </Card.Content></Card>

      <Button isDisabled={!canDeploy || busy} onPress={deploy}>{busy ? <Loader2 className="animate-spin" size={16} /> : null} 建立 Wavelength 執行個體</Button>

      {log.length > 0 && <Card><Card.Content className="p-4 text-sm">{log.map((entry, index) => <p key={index}>• {entry}</p>)}</Card.Content></Card>}
      {result && (
        <Card><Card.Content className="grid gap-2 p-4 text-sm">
          <h2 className="text-base font-semibold">部署結果</h2>
          <p>Instance：<span className="break-all font-mono text-xs">{String(result.instance_id || '')}</span></p>
          <p>Carrier IP：{String(result.carrier_ip || '—')}</p>
          <p>私網 IP：{String(result.private_ip_address || '—')}</p>
          <p>狀態：{String(result.state || '')}／{Boolean(result.ready) ? '就緒' : '初始化中'}</p>
          {Array.isArray(result.warnings) && result.warnings.length > 0 && <p className="text-warning-600">{result.warnings.join('；')}</p>}
        </Card.Content></Card>
      )}
    </div>
  )
}
