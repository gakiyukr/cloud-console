import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Loader2, Zap } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { readDeploymentStream } from '@/lib/deployment-stream'

type Account = { id: number; name: string }
type Blueprint = { blueprintId: string; name: string; platform?: string }
type Bundle = { bundleId: string; name: string; price?: number; ramSizeInGb?: number; cpuCount?: number }

const STAGES: Record<string, string> = {
  validating: '驗證參數', launching_instance: '建立執行個體', waiting_for_running: '等待 running',
  instance_running: '配置靜態 IP', firewall_configured: '設定防火牆', completed: '完成',
}

export default function LightsailNewPage() {
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState('')
  const [regions, setRegions] = useState<string[]>([])
  const [region, setRegion] = useState('')
  const [blueprints, setBlueprints] = useState<Blueprint[]>([])
  const [blueprintId, setBlueprintId] = useState('')
  const [bundles, setBundles] = useState<Bundle[]>([])
  const [bundleId, setBundleId] = useState('')
  const [instanceName, setInstanceName] = useState('')
  const [credentialType, setCredentialType] = useState('ssh_key')
  const [sshKeys, setSshKeys] = useState<Array<{ id: number; label: string }>>([])
  const [sshKeyId, setSshKeyId] = useState('')
  const [rootPassword, setRootPassword] = useState('')
  const [ipv6, setIpv6] = useState(false)
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [result, setResult] = useState<Record<string, unknown> | null>(null)

  useEffect(() => {
    ;(async () => {
      const [accountResp, keyResp] = await Promise.all([apiFetch('/api/accounts'), apiFetch('/api/ssh-keys')])
      if (accountResp.ok) {
        const payload = await readJson<{ accounts: Account[] }>(accountResp)
        setAccounts(payload.accounts ?? [])
        if ((payload.accounts ?? []).length > 0) setAccountId(String(payload.accounts[0].id))
      }
      if (keyResp.ok) setSshKeys((await readJson<{ keys: Array<{ id: number; label: string }> }>(keyResp)).keys ?? [])
    })().catch(error => toastDanger(error instanceof Error ? error.message : '載入選項失敗'))
  }, [])

  useEffect(() => {
    if (!accountId) return
    ;(async () => {
      const response = await apiFetch(`/api/lightsail/regions?account_id=${accountId}`)
      if (!response.ok) return
      const payload = await readJson<{ regions?: string[] }>(response)
      const list = payload.regions ?? []
      setRegions(list)
      if (list.length > 0) setRegion(list[0])
    })().catch(() => undefined)
  }, [accountId])

  useEffect(() => {
    if (!accountId || !region) return
    ;(async () => {
      const [bpResp, bundleResp] = await Promise.all([
        apiFetch(`/api/lightsail/blueprints?account_id=${accountId}&region=${encodeURIComponent(region)}`),
        apiFetch(`/api/lightsail/bundles?account_id=${accountId}&region=${encodeURIComponent(region)}`),
      ])
      if (bpResp.ok) {
        const list = (await readJson<{ blueprints?: Blueprint[] }>(bpResp)).blueprints ?? []
        setBlueprints(list)
        if (list.length > 0) setBlueprintId(list[0].blueprintId)
      }
      if (bundleResp.ok) {
        const list = (await readJson<{ bundles?: Bundle[] }>(bundleResp)).bundles ?? []
        setBundles(list)
        if (list.length > 0) setBundleId(list[0].bundleId)
      }
    })().catch(() => undefined)
  }, [accountId, region])

  async function deploy() {
    setBusy(true)
    setLog([])
    setResult(null)
    try {
      const response = await apiFetch('/api/lightsail/deploy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          account_id: Number(accountId), region, blueprint_id: blueprintId, bundle_id: bundleId,
          instance_name: instanceName, ipv6, credential_type: credentialType,
          ...(credentialType === 'ssh_key' ? { ssh_key_id: Number(sshKeyId) } : { root_password: rootPassword }),
        }),
      })
      const payload = await readDeploymentStream(response, {
        stageLabels: STAGES,
        onProgress: message => setLog(entries => [...entries, message]),
      })
      setResult(payload)
      toast.success('Lightsail 已建立')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '部署失敗')
    } finally {
      setBusy(false)
    }
  }

  const canDeploy = Boolean(accountId && region && blueprintId && bundleId && instanceName && (credentialType === 'ssh_key' ? sshKeyId : rootPassword.length >= 8))

  return (
    <div className="grid gap-5">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Zap size={20} /> 新增 Lightsail</h1>
          <p className="mt-1 text-sm text-default-500">建立 Lightsail 執行個體、配置靜態 IP 並開啟 SSH。</p>
        </div>
        <Link to="/lightsail" className="text-sm underline">返回 Lightsail</Link>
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
        <label className="grid gap-1 text-sm"><span className="text-default-600">執行個體名稱</span>
          <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={instanceName} onChange={e => setInstanceName(e.target.value)} />
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">作業系統映像</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={blueprintId} onChange={e => setBlueprintId(e.target.value)}>
            {blueprints.map(item => <option key={item.blueprintId} value={item.blueprintId}>{item.name}</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">規格方案</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={bundleId} onChange={e => setBundleId(e.target.value)}>
            {bundles.map(item => <option key={item.bundleId} value={item.bundleId}>{item.name}（{item.ramSizeInGb ?? '?'} GB RAM）</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">登入方式</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={credentialType} onChange={e => setCredentialType(e.target.value)}>
            <option value="ssh_key">SSH 公鑰</option><option value="password">root 密碼</option>
          </select>
        </label>
        {credentialType === 'ssh_key' ? (
          <label className="grid gap-1 text-sm"><span className="text-default-600">SSH 公鑰</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={sshKeyId} onChange={e => setSshKeyId(e.target.value)}>
              <option value="">請選擇</option>
              {sshKeys.map(key => <option key={key.id} value={key.id}>{key.label}</option>)}
            </select>
          </label>
        ) : (
          <label className="grid gap-1 text-sm"><span className="text-default-600">root 密碼</span>
            <input type="password" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={rootPassword} onChange={e => setRootPassword(e.target.value)} />
          </label>
        )}
        <label className="flex items-center gap-2 pt-6 text-sm"><input type="checkbox" checked={ipv6} onChange={e => setIpv6(e.target.checked)} /> 啟用 IPv6（dualstack）</label>
      </Card.Content></Card>

      <div className="flex items-center gap-3">
        <Button isDisabled={!canDeploy || busy} onPress={deploy}>{busy ? <Loader2 className="animate-spin" size={16} /> : null} 開始部署</Button>
        <Link to="/settings" className="text-sm underline">管理 SSH 公鑰</Link>
      </div>

      {log.length > 0 && (
        <Card><Card.Content className="p-4">
          <h2 className="mb-2 text-sm font-semibold">部署進度</h2>
          <ul className="grid gap-1 text-xs text-default-600">{log.map((entry, index) => <li key={index}>• {entry}</li>)}</ul>
        </Card.Content></Card>
      )}

      {result && (
        <Card><Card.Content className="grid gap-2 p-4 text-sm">
          <h2 className="text-base font-semibold">部署結果</h2>
          <p>名稱：{String(result.instance_name || '')}</p>
          <p>公網 IP：{String(result.public_ip_address || '—')}</p>
          <p>IPv6：{String(result.ipv6_address || '—')}</p>
          <p>靜態 IP：{String(result.static_ip_name || '—')}</p>
          {Array.isArray(result.warnings) && result.warnings.length > 0 && <p className="text-warning-600">{result.warnings.join('；')}</p>}
        </Card.Content></Card>
      )}
    </div>
  )
}
