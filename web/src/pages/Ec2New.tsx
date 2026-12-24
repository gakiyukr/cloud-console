import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Loader2, Server } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { readDeploymentStream } from '@/lib/deployment-stream'

type Account = { id: number; name: string }
type Option = { value: string; label: string }
type Vpc = { vpcId: string; name?: string; cidrBlock?: string }

const STAGES: Record<string, string> = {
  validating: '驗證參數',
  resources_ready: '準備子網與安全群組',
  credentials_ready: '產生 cloud-init',
  instance_launched: '建立執行個體',
  waiting_for_running: '等待 running',
  instance_running: '等待狀態檢查',
  completed: '完成',
}

export default function Ec2NewPage() {
  const [accounts, setAccounts] = useState<Account[]>([])
  const [accountId, setAccountId] = useState('')
  const [regions, setRegions] = useState<string[]>([])
  const [region, setRegion] = useState('')
  const [vpcs, setVpcs] = useState<Vpc[]>([])
  const [vpcId, setVpcId] = useState('')
  const [osOptions, setOsOptions] = useState<Option[]>([])
  const [os, setOs] = useState('')
  const [sshKeys, setSshKeys] = useState<Array<{ id: number; label: string }>>([])
  const [credentialType, setCredentialType] = useState('ssh_key')
  const [sshKeyId, setSshKeyId] = useState('')
  const [rootPassword, setRootPassword] = useState('')
  const [ipv6, setIpv6] = useState(false)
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
        const payload = await readJson<{ os: Option[] }>(osResp)
        setOsOptions(payload.os ?? [])
        if ((payload.os ?? []).length > 0) setOs(payload.os[0].value)
      }
      if (keyResp.ok) setSshKeys((await readJson<{ keys: Array<{ id: number; label: string }> }>(keyResp)).keys ?? [])
    })().catch(error => toastDanger(error instanceof Error ? error.message : '載入選項失敗'))
  }, [])

  useEffect(() => {
    if (!accountId) return
    ;(async () => {
      const response = await apiFetch(`/api/accounts/${accountId}/regions/cache?platform=ec2`)
      if (!response.ok) return
      const payload = await readJson<{ regions?: string[] }>(response)
      const list = payload.regions ?? []
      setRegions(list)
      if (list.length > 0) setRegion(list[0])
    })().catch(() => undefined)
  }, [accountId])

  useEffect(() => {
    if (!accountId || !region) { setVpcs([]); return }
    ;(async () => {
      const response = await apiFetch(`/api/ec2/vpcs?account_id=${accountId}&region=${encodeURIComponent(region)}`)
      if (!response.ok) return
      const payload = await readJson<{ vpcs?: Vpc[] }>(response)
      const list = payload.vpcs ?? []
      setVpcs(list)
      if (list.length > 0) setVpcId(list[0].vpcId)
    })().catch(() => undefined)
  }, [accountId, region])

  async function deploy() {
    setBusy(true)
    setLog([])
    setResult(null)
    try {
      const response = await apiFetch('/api/ec2/deploy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          account_id: Number(accountId), region, vpc_id: vpcId, os, ipv6,
          credential_type: credentialType,
          ...(credentialType === 'ssh_key' ? { ssh_key_id: Number(sshKeyId) } : { root_password: rootPassword }),
        }),
      })
      const payload = await readDeploymentStream(response, {
        stageLabels: STAGES,
        onProgress: message => setLog(entries => [...entries, message]),
      })
      setResult(payload)
      if (payload.ready) toast.success('EC2 已部署完成')
      else toast.success('EC2 已建立，仍在初始化')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '部署失敗')
    } finally {
      setBusy(false)
    }
  }

  const canDeploy = Boolean(accountId && region && vpcId && os && (credentialType === 'ssh_key' ? sshKeyId : rootPassword.length >= 8))

  return (
    <div className="grid gap-5">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Server size={20} /> 新增 EC2</h1>
          <p className="mt-1 text-sm text-default-500">建立 t3.nano／t4g.nano 執行個體；自動準備子網與全開安全群組。</p>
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
        <label className="grid gap-1 text-sm"><span className="text-default-600">VPC</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={vpcId} onChange={e => setVpcId(e.target.value)}>
            {vpcs.map(vpc => <option key={vpc.vpcId} value={vpc.vpcId}>{vpc.name || vpc.vpcId}（{vpc.cidrBlock || ''}）</option>)}
          </select>
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">作業系統</span>
          <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={os} onChange={e => setOs(e.target.value)}>
            {osOptions.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}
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
              <option value="">請選擇（可先到設定新增）</option>
              {sshKeys.map(key => <option key={key.id} value={key.id}>{key.label}</option>)}
            </select>
          </label>
        ) : (
          <label className="grid gap-1 text-sm"><span className="text-default-600">root 密碼</span>
            <input type="password" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={rootPassword} onChange={e => setRootPassword(e.target.value)} />
          </label>
        )}
        <label className="flex items-center gap-2 pt-6 text-sm"><input type="checkbox" checked={ipv6} onChange={e => setIpv6(e.target.checked)} /> 同時開通 IPv6</label>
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
          <p>Instance：<span className="font-mono text-xs">{String(result.instance_id || '')}</span></p>
          <p>公網 IP：{String(result.public_ip_address || '—')}</p>
          <p>私網 IP：{String(result.private_ip_address || '—')}</p>
          <p>IPv6：{String(result.ipv6_address || '—')}</p>
          <p>狀態：{String(result.state || '')}／{Boolean(result.ready) ? '就緒' : '初始化中'}</p>
          {Array.isArray(result.warnings) && result.warnings.length > 0 && <p className="text-warning-600">{result.warnings.join('；')}</p>}
        </Card.Content></Card>
      )}
    </div>
  )
}
