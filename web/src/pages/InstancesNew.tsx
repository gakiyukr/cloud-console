import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Cpu, Loader2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Account = { id: number; name: string; region: string }
type Shape = { shape: string; ocpus: number; memoryInGBs: number; isFlex: boolean }
type Subnet = { id: string; displayName: string; cidrBlock?: string; prohibitPublicIpOnLaunch?: boolean }
type Network = { vcnId: string; vcnName: string; cidrBlock?: string; subnets: Subnet[] }
type Options = { availabilityDomains: string[]; shapes: Shape[]; networks: Network[]; compartmentOcid: string; region: string }
type Image = { id: string; displayName: string; os?: string; osVersion?: string }

export default function InstancesNewPage() {
  const [searchParams] = useSearchParams()
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState(searchParams.get('account_id') || '')
  const [regions, setRegions] = useState<string[]>([])
  const [region, setRegion] = useState(searchParams.get('region') || '')
  const [options, setOptions] = useState<Options | null>(null)
  const [ad, setAd] = useState('')
  const [shape, setShape] = useState('')
  const [ocpus, setOcpus] = useState('1')
  const [memory, setMemory] = useState('6')
  const [images, setImages] = useState<Image[]>([])
  const [imageId, setImageId] = useState('')
  const [subnetId, setSubnetId] = useState('')
  const [sshKeys, setSshKeys] = useState<Array<{ id: number; label: string; publicKey: string }>>([])
  const [sshKeyId, setSshKeyId] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [bootVolume, setBootVolume] = useState('50')
  const [assignPublicIp, setAssignPublicIp] = useState(true)
  const [ipv6, setIpv6] = useState(false)
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [result, setResult] = useState<Record<string, unknown> | null>(null)

  useEffect(() => {
    ;(async () => {
      const [accountResp, keyResp] = await Promise.all([apiFetch('/api/oci-accounts'), apiFetch('/api/ssh-keys')])
      if (accountResp.ok) {
        const payload = await readJson<{ accounts: Account[] }>(accountResp)
        setAccounts(payload.accounts ?? [])
        if (!accountId && (payload.accounts ?? []).length > 0) setAccountId(String(payload.accounts[0].id))
      }
      if (keyResp.ok) {
        const keys = (await readJson<{ keys: Array<{ id: number; label: string; publicKey: string }> }>(keyResp)).keys ?? []
        setSshKeys(keys)
        if (keys.length > 0) setSshKeyId(String(keys[0].id))
      }
    })().catch(error => toastDanger(error instanceof Error ? error.message : '載入選項失敗'))
  }, [accountId])

  useEffect(() => {
    if (!accountId) return
    ;(async () => {
      const response = await apiFetch(`/api/oci-accounts/${accountId}/regions`)
      if (!response.ok) return
      const payload = await readJson<{ regions?: Array<{ region: string }> }>(response)
      const list = (payload.regions ?? []).map(item => item.region)
      setRegions(list)
      if (!region && list.length > 0) setRegion(list[0])
    })().catch(() => undefined)
  }, [accountId, region])

  useEffect(() => {
    if (!accountId || !region) return
    ;(async () => {
      const response = await apiFetch(`/api/instances/create-options?account_id=${accountId}&region=${encodeURIComponent(region)}`)
      if (!response.ok) { toastDanger(await readError(response)); return }
      const payload = await readJson<Options>(response)
      setOptions(payload)
      if (payload.availabilityDomains.length > 0) setAd(payload.availabilityDomains[0])
      if (payload.shapes.length > 0) setShape(payload.shapes[0].shape)
      const firstSubnet = payload.networks.flatMap(network => network.subnets)[0]
      if (firstSubnet) setSubnetId(firstSubnet.id)
    })().catch(error => toastDanger(error instanceof Error ? error.message : '載入建機選項失敗'))
  }, [accountId, region])

  useEffect(() => {
    if (!accountId || !region || !shape) return
    ;(async () => {
      const response = await apiFetch(`/api/instances/create-options/images?account_id=${accountId}&region=${encodeURIComponent(region)}&shape=${encodeURIComponent(shape)}`)
      if (!response.ok) return
      const payload = await readJson<{ images?: Image[] }>(response)
      const list = payload.images ?? []
      setImages(list)
      if (list.length > 0) setImageId(list[0].id)
    })().catch(() => undefined)
  }, [accountId, region, shape])

  async function create() {
    setBusy(true)
    setLog([])
    setResult(null)
    try {
      const selectedKey = sshKeys.find(key => String(key.id) === sshKeyId)
      const response = await apiFetch('/api/instances/create', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          accountId: Number(accountId), region, displayName, availabilityDomain: ad,
          shape, imageOcid: imageId, subnetOcid: subnetId,
          sshPublicKey: selectedKey?.publicKey, bootVolumeSizeInGBs: Number(bootVolume),
          assignPublicIp, ipv6, ocpus: Number(ocpus), memoryInGBs: Number(memory),
        }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ instance?: Record<string, unknown>; ipv6Warning?: string }>(response)
      setResult(payload.instance ?? null)
      if (payload.ipv6Warning) toastDanger(payload.ipv6Warning)
      toast.success('已送出建機請求（PROVISIONING）')
      setLog(['建立請求已送出，執行個體正在佈建中。'])
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '建立失敗')
    } finally {
      setBusy(false)
    }
  }

  const selectedShape = options?.shapes.find(item => item.shape === shape)
  const canCreate = Boolean(accountId && region && ad && shape && imageId && subnetId && sshKeyId && displayName)

  return (
    <div className="grid gap-5">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Cpu size={20} /> 新增 OCI 執行個體</h1>
          <p className="mt-1 text-sm text-default-500">LaunchInstance；建立後為 PROVISIONING，請稍後重新整理清單。</p>
        </div>
        <Link to="/instances" className="text-sm underline">返回執行個體</Link>
      </div>

      <Card><Card.Content className="grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-3">
        <label className="grid gap-1 text-sm"><span className="text-default-600">OCI 帳號</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={accountId} onChange={e => setAccountId(e.target.value)}>
            {accounts.map(account => <option key={account.id} value={account.id}>{account.name}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Region</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={region} onChange={e => setRegion(e.target.value)}>
            {regions.map(item => <option key={item} value={item}>{item}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">名稱</span>
          <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={displayName} onChange={e => setDisplayName(e.target.value)} />
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Availability Domain</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={ad} onChange={e => setAd(e.target.value)}>
            {(options?.availabilityDomains ?? []).map(item => <option key={item} value={item}>{item}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">Shape</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={shape} onChange={e => setShape(e.target.value)}>
            {(options?.shapes ?? []).map(item => <option key={item.shape} value={item.shape}>{item.shape}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">映像</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={imageId} onChange={e => setImageId(e.target.value)}>
            {images.map(item => <option key={item.id} value={item.id}>{item.displayName}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">子網</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={subnetId} onChange={e => setSubnetId(e.target.value)}>
            {(options?.networks ?? []).flatMap(network => network.subnets.map(subnet => (
              <option key={subnet.id} value={subnet.id}>{network.vcnName}／{subnet.displayName}（{subnet.cidrBlock}）</option>
            )))}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">SSH 公鑰</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={sshKeyId} onChange={e => setSshKeyId(e.target.value)}>
            {sshKeys.map(key => <option key={key.id} value={key.id}>{key.label}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">開機磁碟（GB）</span>
          <input type="number" min={50} max={200} className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={bootVolume} onChange={e => setBootVolume(e.target.value)} />
        </label>
        {selectedShape?.isFlex && (
          <>
            <label className="grid gap-1 text-sm"><span className="text-default-600">OCPU</span>
              <input type="number" min={1} className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={ocpus} onChange={e => setOcpus(e.target.value)} />
            </label>
            <label className="grid gap-1 text-sm"><span className="text-default-600">記憶體（GB）</span>
              <input type="number" min={1} className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={memory} onChange={e => setMemory(e.target.value)} />
            </label>
          </>
        )}
        <label className="flex items-center gap-2 pt-6 text-sm"><input type="checkbox" checked={assignPublicIp} onChange={e => setAssignPublicIp(e.target.checked)} /> 指派公網 IP</label>
        <label className="flex items-center gap-2 pt-6 text-sm"><input type="checkbox" checked={ipv6} onChange={e => setIpv6(e.target.checked)} /> 建立後開通 IPv6</label>
      </Card.Content></Card>

      <div className="flex items-center gap-3">
        <Button isDisabled={!canCreate || busy} onPress={create}>{busy ? <Loader2 className="animate-spin" size={16} /> : null} 建立執行個體</Button>
        <Link to="/settings" className="text-sm underline">管理 SSH 公鑰</Link>
      </div>

      {log.length > 0 && <Card><Card.Content className="p-4 text-sm">{log.map((entry, index) => <p key={index}>• {entry}</p>)}</Card.Content></Card>}
      {result && (
        <Card><Card.Content className="grid gap-2 p-4 text-sm">
          <h2 className="text-base font-semibold">建立結果</h2>
          <p>OCID：<span className="break-all font-mono text-xs">{String(result.ID || result.id || '')}</span></p>
          <p>狀態：{String(result.LifecycleState || result.lifecycleState || 'PROVISIONING')}</p>
        </Card.Content></Card>
      )}
    </div>
  )
}
