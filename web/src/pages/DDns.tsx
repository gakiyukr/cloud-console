import { useCallback, useEffect, useState } from 'react'
import { Cloud, Loader2, RefreshCw, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Domain = { id: number; zoneName: string; zoneId: string; tokenHint: string }
type Binding = {
  id: number; domainId: number; zoneName: string; prefix: string
  machineId: number; machineName: string; machineInstanceId: string; fqdn: string
}
type Machine = { id: number; name: string; instanceId: string; platform: string; isWavelength: boolean }

export default function DDnsPage() {
  const [domains, setDomains] = useState<Domain[]>([])
  const [bindings, setBindings] = useState<Binding[]>([])
  const [machines, setMachines] = useState<Machine[]>([])
  const [loading, setLoading] = useState(false)
  const [domainForm, setDomainForm] = useState({ zoneName: '', token: '' })
  const [bindingForm, setBindingForm] = useState({ domainId: '', machineId: '', prefix: '' })
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [domainResp, bindingResp, machineResp] = await Promise.all([
        apiFetch('/api/ddns/domains'), apiFetch('/api/ddns/bindings'), apiFetch('/api/machines'),
      ])
      if (!domainResp.ok) throw new Error(await readError(domainResp))
      if (!bindingResp.ok) throw new Error(await readError(bindingResp))
      if (!machineResp.ok) throw new Error(await readError(machineResp))
      const domainPayload = await readJson<{ domains: Domain[] }>(domainResp)
      const bindingPayload = await readJson<{ bindings: Binding[] }>(bindingResp)
      const machinePayload = await readJson<{ machines: Machine[] }>(machineResp)
      setDomains(domainPayload.domains ?? [])
      setBindings(bindingPayload.bindings ?? [])
      setMachines((machinePayload.machines ?? []).filter(machine => machine.platform === 'ec2' && !machine.isWavelength))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入 DDNS 設定失敗')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { void load() }, [load])

  async function addDomain() {
    setSaving(true)
    try {
      const response = await apiFetch('/api/ddns/domains', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(domainForm),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('DDNS 域名已新增')
      setDomainForm({ zoneName: '', token: '' })
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '新增域名失敗')
    } finally {
      setSaving(false)
    }
  }

  async function testDomain(domain: Domain) {
    try {
      const response = await apiFetch(`/api/ddns/domains/${domain.id}/test`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(`Token 可存取 ${domain.zoneName}`)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '測試失敗')
    }
  }

  async function removeDomain(domain: Domain) {
    if (!window.confirm(`確定移除域名 ${domain.zoneName}？其前綴綁定會一併移除（Cloudflare 記錄保留）。`)) return
    try {
      const response = await apiFetch(`/api/ddns/domains/${domain.id}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('域名已移除')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '移除域名失敗')
    }
  }

  async function addBinding() {
    setSaving(true)
    try {
      const response = await apiFetch('/api/ddns/bindings', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ domainId: Number(bindingForm.domainId), machineId: Number(bindingForm.machineId), prefix: bindingForm.prefix }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const payload = await readJson<{ message?: string; ddnsWarning?: string }>(response)
      toast.success(payload.message || '綁定已建立')
      if (payload.ddnsWarning) toastDanger(payload.ddnsWarning)
      setBindingForm({ domainId: '', machineId: '', prefix: '' })
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '建立綁定失敗')
    } finally {
      setSaving(false)
    }
  }

  async function syncBinding(binding: Binding) {
    try {
      const response = await apiFetch(`/api/ddns/bindings/${binding.id}/sync`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(`${binding.fqdn} 已同步`)
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '同步失敗')
    }
  }

  async function removeBinding(binding: Binding) {
    if (!window.confirm(`確定移除 ${binding.fqdn} 的綁定？（Cloudflare 記錄保留）`)) return
    try {
      const response = await apiFetch(`/api/ddns/bindings/${binding.id}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('綁定已移除')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '移除綁定失敗')
    }
  }

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Cloud size={20} /> DDNS</h1>
          <p className="mt-1 text-sm text-default-500">Cloudflare 多域名與「前綴 → EC2 機器」綁定；換 IP 後自動同步 A 記錄。</p>
        </div>
        <Button size="sm" isDisabled={loading} onPress={load}>
          {loading ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />} 重新整理
        </Button>
      </div>

      <Card><Card.Content className="grid gap-3 p-4">
        <h2 className="text-base font-semibold">新增域名</h2>
        <div className="grid gap-3 sm:grid-cols-3">
          <label className="grid gap-1 text-sm"><span className="text-default-600">Zone 名稱</span>
            <input placeholder="example.com" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={domainForm.zoneName} onChange={e => setDomainForm({ ...domainForm, zoneName: e.target.value })} />
          </label>
          <label className="grid gap-1 text-sm sm:col-span-2"><span className="text-default-600">Cloudflare API Token（Zone.DNS Edit）</span>
            <input type="password" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={domainForm.token} onChange={e => setDomainForm({ ...domainForm, token: e.target.value })} />
          </label>
        </div>
        <div><Button size="sm" isDisabled={saving || !domainForm.zoneName || !domainForm.token} onPress={addDomain}>新增域名</Button></div>
      </Card.Content></Card>

      <Card><Card.Content className="p-4">
        <h2 className="mb-3 text-base font-semibold">域名（{domains.length}）</h2>
        {domains.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[620px] text-left text-sm">
              <thead className="text-xs text-default-500"><tr><th className="py-2">Zone</th><th>Token</th><th>Zone ID</th><th>操作</th></tr></thead>
              <tbody>
                {domains.map(domain => (
                  <tr key={domain.id} className="border-t border-default-100">
                    <td className="py-2 text-xs">{domain.zoneName}</td>
                    <td className="text-xs">{domain.tokenHint}</td>
                    <td className="max-w-[240px] truncate font-mono text-xs" title={domain.zoneId}>{domain.zoneId}</td>
                    <td className="py-2"><div className="flex gap-1">
                      <Button size="sm" variant="secondary" onPress={() => testDomain(domain)}>測試</Button>
                      <Button size="sm" variant="danger" onPress={() => removeDomain(domain)}>移除</Button>
                    </div></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : <p className="text-sm text-default-500">尚未新增域名。</p>}
      </Card.Content></Card>

      <Card><Card.Content className="grid gap-3 p-4">
        <h2 className="text-base font-semibold">新增前綴綁定</h2>
        <div className="grid gap-3 sm:grid-cols-3">
          <label className="grid gap-1 text-sm"><span className="text-default-600">域名</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={bindingForm.domainId} onChange={e => setBindingForm({ ...bindingForm, domainId: e.target.value })}>
              <option value="">請選擇</option>
              {domains.map(domain => <option key={domain.id} value={domain.id}>{domain.zoneName}</option>)}
            </select>
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">EC2 機器</span>
            <select className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={bindingForm.machineId} onChange={e => setBindingForm({ ...bindingForm, machineId: e.target.value })}>
              <option value="">請選擇</option>
              {machines.map(machine => <option key={machine.id} value={machine.id}>{machine.name}（{machine.instanceId}）</option>)}
            </select>
          </label>
          <label className="grid gap-1 text-sm"><span className="text-default-600">前綴</span>
            <input placeholder="web" className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={bindingForm.prefix} onChange={e => setBindingForm({ ...bindingForm, prefix: e.target.value })} />
          </label>
        </div>
        <div><Button size="sm" isDisabled={saving || !bindingForm.domainId || !bindingForm.machineId || !bindingForm.prefix} onPress={addBinding}>建立並同步</Button></div>
      </Card.Content></Card>

      <Card><Card.Content className="p-4">
        <h2 className="mb-3 text-base font-semibold">綁定（{bindings.length}）</h2>
        {bindings.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[720px] text-left text-sm">
              <thead className="text-xs text-default-500"><tr><th className="py-2">FQDN</th><th>機器</th><th>Instance</th><th>操作</th></tr></thead>
              <tbody>
                {bindings.map(binding => (
                  <tr key={binding.id} className="border-t border-default-100">
                    <td className="py-2 font-mono text-xs">{binding.fqdn}</td>
                    <td className="text-xs">{binding.machineName}</td>
                    <td className="max-w-[220px] truncate text-xs" title={binding.machineInstanceId}>{binding.machineInstanceId}</td>
                    <td className="py-2"><div className="flex gap-1">
                      <Button size="sm" variant="secondary" onPress={() => syncBinding(binding)}>同步</Button>
                      <Button size="sm" variant="danger" onPress={() => removeBinding(binding)}><Trash2 size={14} /></Button>
                    </div></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : <p className="text-sm text-default-500">尚未建立綁定。</p>}
      </Card.Content></Card>
    </div>
  )
}
