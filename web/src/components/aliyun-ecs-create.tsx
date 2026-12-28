'use client'

// 阿里雲 ECS 建機：分段選項（地域→可用區→規格／庫存→映像→VPC/VSwitch/安全群組→計費與憑證），
// POST /api/aliyun-accounts/{id}/ecs/instances 以 SSE 串流回報進度與 InstanceId。
import { useCallback, useEffect, useState } from 'react'
import { Check, Copy, Loader2, RefreshCw } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { Chip } from '@/components/chip'
import { Field, ModalShell, inputClass } from '@/components/aliyun-shared'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { readDeploymentStream } from '@/lib/deployment-stream'
import { ALIYUN_REGION_OPTIONS, aliyunRegionLabel } from '@/lib/aliyun-regions'
import { withDuplicateSuffix, idTail } from '@/lib/label-dedupe'

type Zone = { zoneId: string; localName?: string; status?: string }
type InstanceType = { instanceTypeId: string; cpu: number; memoryGb: number; cpuArchitecture?: string }
type ECSImage = { imageId: string; imageName?: string; osName?: string; architecture?: string; status?: string }
type KeyPair = { keyPairName: string; keyPairFingerPrint?: string }
type Options = {
  zones: Zone[]
  instanceTypes: InstanceType[]
  systemImages: ECSImage[]
  selfImages: ECSImage[]
  keyPairs: KeyPair[]
}

type DeployResult = {
  instanceId?: string
  publicIp?: string
  orderId?: string
  guardAdded?: boolean
}

const STAGE_LABELS: Record<string, string> = {
  submit: '提交 ECS 建機請求',
  wait: '等待實例進入 Running',
}

export function AliyunEcsCreate({ accountId }: { accountId: number }) {
  const [region, setRegion] = useState('cn-hangzhou')
  const [options, setOptions] = useState<Options | null>(null)
  const [loadingOptions, setLoadingOptions] = useState(false)
  const [availableZones, setAvailableZones] = useState<string[] | null>(null)
  const [zoneId, setZoneId] = useState('')
  const [instanceType, setInstanceType] = useState('ecs.t6-c1m1.large')
  const [imageId, setImageId] = useState('')
  const [vSwitchId, setVSwitchId] = useState('')
  const [securityGroupId, setSecurityGroupId] = useState('')
  const [spotStrategy, setSpotStrategy] = useState('NoSpot')
  const [spotPriceLimit, setSpotPriceLimit] = useState('')
  const [bandwidth, setBandwidth] = useState('5')
  const [diskCategory, setDiskCategory] = useState('cloud_essd')
  const [diskSize, setDiskSize] = useState('40')
  const [credentialType, setCredentialType] = useState<'keypair' | 'password'>('keypair')
  const [keyPairName, setKeyPairName] = useState('')
  const [password, setPassword] = useState('')
  const [instanceName, setInstanceName] = useState('')
  const [addToGuard, setAddToGuard] = useState(false)
  const [trafficLimitGB, setTrafficLimitGB] = useState('100')
  const [deploying, setDeploying] = useState(false)
  const [progress, setProgress] = useState<string[]>([])
  const [result, setResult] = useState<DeployResult | null>(null)
  const [copied, setCopied] = useState(false)

  const loadOptions = useCallback(async (targetRegion: string, refresh = false) => {
    setLoadingOptions(true)
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/ecs/options?region=${encodeURIComponent(targetRegion)}${refresh ? '&refresh=1' : ''}`)
      if (!response.ok) throw new Error(await readError(response))
      const data = await readJson<Options>(response)
      setOptions(data)
      setZoneId(prev => data.zones.some(z => z.zoneId === prev) ? prev : (data.zones[0]?.zoneId || ''))
      setImageId(prev => [...data.systemImages, ...(data.selfImages || [])].some(i => i.imageId === prev) ? prev : (data.systemImages[0]?.imageId || ''))
      setKeyPairName(prev => data.keyPairs.some(k => k.keyPairName === prev) ? prev : (data.keyPairs[0]?.keyPairName || ''))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入建機選項失敗')
    } finally {
      setLoadingOptions(false)
    }
  }, [accountId])

  useEffect(() => {
    setResult(null)
    setProgress([])
    setAvailableZones(null)
    void loadOptions(region)
  }, [region, loadOptions])

  useEffect(() => {
    if (!zoneId) return
    let cancelled = false
    setAvailableZones(null)
    const query = new URLSearchParams({
      region, instanceType, spotStrategy, diskCategory,
      ...(spotStrategy === 'SpotWithPriceLimit' ? { spotPriceLimit } : {}),
    })
    apiFetch(`/api/aliyun-accounts/${accountId}/ecs/available-zones?${query}`)
      .then(async resp => resp.ok ? readJson<{ zones: Zone[] }>(resp) : null)
      .then(data => { if (!cancelled) setAvailableZones(data?.zones?.map(z => z.zoneId) ?? null) })
      .catch(() => { if (!cancelled) setAvailableZones(null) })
    return () => { cancelled = true }
  }, [accountId, region, instanceType, spotStrategy, spotPriceLimit, diskCategory])

  const imageChoices = withDuplicateSuffix([
    ...(options?.systemImages || []).map(i => ({ value: i.imageId, label: `${i.osName || i.imageName || i.imageId} (${i.imageId})` })),
    ...(options?.selfImages || []).map(i => ({ value: i.imageId, label: `自訂：${i.imageName || i.imageId} (${i.imageId})` })),
  ], item => idTail(item.value))

  async function deploy() {
    if (!vSwitchId.trim() || !securityGroupId.trim()) {
      toastDanger('請填寫 VSwitch ID 與安全群組 ID')
      return
    }
    if (credentialType === 'password' && (password.length < 8 || password.length > 30)) {
      toastDanger('密碼長度須為 8–30 字元')
      return
    }
    setDeploying(true)
    setProgress([])
    setResult(null)
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/ecs/instances`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          region, zoneId, instanceType, imageId, vSwitchId, securityGroupId,
          spotStrategy, spotPriceLimit: spotStrategy === 'SpotWithPriceLimit' ? Number(spotPriceLimit) : 0,
          internetMaxBandwidthOut: Number(bandwidth), systemDiskCategory: diskCategory,
          systemDiskSize: Number(diskSize), instanceName,
          keyPairName: credentialType === 'keypair' ? keyPairName : '',
          password: credentialType === 'password' ? password : '',
          addToGuard, trafficLimitGB: Number(trafficLimitGB),
        }),
      })
      const final = await readDeploymentStream(response, {
        stageLabels: STAGE_LABELS,
        onProgress: message => setProgress(prev => [...prev, message]),
      })
      setResult(final as DeployResult)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '建機失敗')
    } finally {
      setDeploying(false)
      setPassword('')
    }
  }

  return (
    <Card className="p-5">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-base font-semibold">ECS 建機</h2>
          <p className="mt-0.5 text-xs text-default-500">依序選擇地域、規格與網路；建機完成後可選擇加入 CDT 守護清單。</p>
        </div>
        <Button size="sm" variant="secondary" isDisabled={loadingOptions} onPress={() => void loadOptions(region, true)}>
          <RefreshCw size={14} /> 刷新選項
        </Button>
      </div>

      <div className="grid gap-3 md:grid-cols-2">
        <Field label="地域">
          <select className={inputClass} value={region} onChange={e => setRegion(e.target.value)} disabled={deploying}>
            {ALIYUN_REGION_OPTIONS.map(item => <option key={item.value} value={item.value}>{item.name}</option>)}
          </select>
        </Field>
        <Field label="可用區">
          <select className={inputClass} value={zoneId} onChange={e => setZoneId(e.target.value)} disabled={deploying}>
            {(options?.zones || []).map(z => {
              const inStock = availableZones === null || availableZones.includes(z.zoneId)
              return <option key={z.zoneId} value={z.zoneId} disabled={!inStock}>
                {z.localName ? `${z.zoneId} (${z.localName})` : z.zoneId}{inStock ? '' : '（無庫存）'}
              </option>
            })}
          </select>
        </Field>
        <Field label="實例規格">
          <select className={inputClass} value={instanceType} onChange={e => setInstanceType(e.target.value)} disabled={deploying}>
            {(options?.instanceTypes || []).map(t => <option key={t.instanceTypeId} value={t.instanceTypeId}>
              {t.instanceTypeId} · {t.cpu} vCPU / {t.memoryGb} GiB {t.cpuArchitecture || ''}
            </option>)}
          </select>
        </Field>
        <Field label="映像">
          <select className={inputClass} value={imageId} onChange={e => setImageId(e.target.value)} disabled={deploying}>
            {imageChoices.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}
          </select>
        </Field>
        <Field label="VSwitch ID（必填）">
          <input className={inputClass} value={vSwitchId} onChange={e => setVSwitchId(e.target.value)} placeholder="vsw-..." disabled={deploying} />
        </Field>
        <Field label="安全群組 ID（必填）">
          <input className={inputClass} value={securityGroupId} onChange={e => setSecurityGroupId(e.target.value)} placeholder="sg-..." disabled={deploying} />
        </Field>
        <Field label="計費／Spot 策略">
          <select className={inputClass} value={spotStrategy} onChange={e => setSpotStrategy(e.target.value)} disabled={deploying}>
            <option value="NoSpot">按量付費（NoSpot）</option>
            <option value="SpotAsPriceGo">Spot 跟隨市價（SpotAsPriceGo）</option>
            <option value="SpotWithPriceLimit">Spot 指定價格上限</option>
          </select>
        </Field>
        {spotStrategy === 'SpotWithPriceLimit' ? (
          <Field label="Spot 價格上限（每小時）">
            <input className={inputClass} type="number" step="0.001" min="0.001" value={spotPriceLimit} onChange={e => setSpotPriceLimit(e.target.value)} disabled={deploying} />
          </Field>
        ) : <div />}
        <Field label="系統碟類型">
          <select className={inputClass} value={diskCategory} onChange={e => setDiskCategory(e.target.value)} disabled={deploying}>
            <option value="cloud_essd">ESSD（cloud_essd）</option>
            <option value="cloud_essd_entry">ESSD Entry（cloud_essd_entry）</option>
            <option value="cloud_ssd">SSD（cloud_ssd）</option>
            <option value="cloud_efficiency">高效雲碟（cloud_efficiency）</option>
            <option value="cloud_auto">ESSD AutoPL（cloud_auto）</option>
          </select>
        </Field>
        <Field label="系統碟大小（GiB）">
          <input className={inputClass} type="number" min="20" max="32768" value={diskSize} onChange={e => setDiskSize(e.target.value)} disabled={deploying} />
        </Field>
        <Field label="公網頻寬（Mbps，0 為不分配公網 IP）">
          <input className={inputClass} type="number" min="0" max="100" value={bandwidth} onChange={e => setBandwidth(e.target.value)} disabled={deploying} />
        </Field>
        <Field label="實例名稱（選填）">
          <input className={inputClass} value={instanceName} onChange={e => setInstanceName(e.target.value)} placeholder="my-ecs" disabled={deploying} />
        </Field>
        <Field label="登入憑證">
          <select className={inputClass} value={credentialType} onChange={e => setCredentialType(e.target.value as 'keypair' | 'password')} disabled={deploying}>
            <option value="keypair">SSH 金鑰對</option>
            <option value="password">root 密碼</option>
          </select>
        </Field>
        {credentialType === 'keypair' ? (
          <Field label="金鑰對">
            <select className={inputClass} value={keyPairName} onChange={e => setKeyPairName(e.target.value)} disabled={deploying}>
              {(options?.keyPairs || []).map(k => <option key={k.keyPairName} value={k.keyPairName}>{k.keyPairName}</option>)}
            </select>
          </Field>
        ) : (
          <Field label="root 密碼（8–30 字元）">
            <input className={inputClass} type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} disabled={deploying} />
          </Field>
        )}
      </div>

      <div className="mt-4 flex flex-wrap items-center gap-4 rounded-lg border border-default-200 p-3 text-sm">
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={addToGuard} onChange={e => setAddToGuard(e.target.checked)} disabled={deploying} />
          建機完成後加入 CDT 守護
        </label>
        {addToGuard ? (
          <Field label="流量閾值（GB）">
            <input className="w-28 rounded-lg border border-default-200 bg-transparent px-2 py-1 text-sm" type="number" min="1" value={trafficLimitGB} onChange={e => setTrafficLimitGB(e.target.value)} disabled={deploying} />
          </Field>
        ) : null}
      </div>

      {progress.length > 0 ? (
        <ul className="mt-3 space-y-1 rounded-lg bg-default-soft p-3 text-xs text-default-700">
          {progress.map((message, i) => <li key={i}>• {message}</li>)}
        </ul>
      ) : null}

      {result ? (
        <div className="mt-3 rounded-lg border border-success-200 bg-success-50 p-3 text-sm dark:bg-success-900/20">
          <div className="flex flex-wrap items-center gap-2">
            <Chip variant="primary">InstanceId</Chip>
            <code className="break-all">{result.instanceId}</code>
            {result.publicIp ? <><Chip>公網 IP</Chip><code>{result.publicIp}</code></> : null}
            {result.guardAdded ? <Chip variant="soft">已加入守護</Chip> : null}
            <Button size="sm" variant="secondary" onPress={() => {
              void navigator.clipboard.writeText([result.instanceId, result.publicIp].filter(Boolean).join(' / '))
              setCopied(true)
              setTimeout(() => setCopied(false), 1500)
            }}>{copied ? <Check size={14} /> : <Copy size={14} />} 複製</Button>
          </div>
          <p className="mt-1 text-xs text-default-500">地域：{aliyunRegionLabel(region)}</p>
        </div>
      ) : null}

      <div className="mt-4 flex justify-end">
        <Button variant="primary" isDisabled={deploying || loadingOptions || !zoneId || !imageId} onPress={() => void deploy()}>
          {deploying ? <Loader2 className="animate-spin" size={16} /> : null}
          {deploying ? '部署中…' : '建立 ECS 實例'}
        </Button>
      </div>
    </Card>
  )
}

export { ModalShell }
