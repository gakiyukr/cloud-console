import { useCallback, useEffect, useState } from 'react'
import { Copy, Link2, Pencil, Plus, RefreshCw, Share2, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type ShareMachine = { id: number; name: string; lastTriggeredAt?: number | null }
type ShareLink = {
  id: number
  name: string
  token: string
  cooldownMinutes: number
  dailyLimit: number
  enabled: boolean
  machines: ShareMachine[]
}
type Machine = { id: number; name: string; instanceId: string; platform?: string; region?: string }

type FormState = {
  id?: number
  name: string
  cooldown: string
  daily: string
  enabled: boolean
  machineIds: number[]
}

const emptyForm = (): FormState => ({ name: '', cooldown: '5', daily: '0', enabled: true, machineIds: [] })

function linkURL(token: string) {
  return `${window.location.origin}/share/${token}`
}

export default function SharePage() {
  const [links, setLinks] = useState<ShareLink[]>([])
  const [machines, setMachines] = useState<Machine[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string | null>(null)
  const [form, setForm] = useState<FormState | null>(null)

  const load = useCallback(async () => {
    const [linkResp, machineResp] = await Promise.all([
      apiFetch('/api/share-links'),
      apiFetch('/api/machines'),
    ])
    if (!linkResp.ok) throw new Error(await readError(linkResp))
    if (!machineResp.ok) throw new Error(await readError(machineResp))
    const linkData = await readJson<{ links: ShareLink[] }>(linkResp)
    const machineData = await readJson<Machine[]>(machineResp)
    setLinks(linkData.links ?? [])
    setMachines(machineData ?? [])
  }, [])

  useEffect(() => {
    let cancelled = false
    load()
      .catch(error => { if (!cancelled) toastDanger(error instanceof Error ? error.message : '載入分享連結失敗') })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [load])

  function editLink(link: ShareLink) {
    setForm({
      id: link.id, name: link.name, cooldown: String(link.cooldownMinutes),
      daily: String(link.dailyLimit), enabled: link.enabled,
      machineIds: link.machines.map(machine => machine.id),
    })
  }

  async function save() {
    if (!form) return
    setBusy('save')
    try {
      const body = {
        name: form.name,
        cooldownMinutes: Number(form.cooldown),
        dailyLimit: Number(form.daily),
        enabled: form.enabled,
        machineIds: form.machineIds,
      }
      const response = await apiFetch(form.id ? `/api/share-links/${form.id}` : '/api/share-links', {
        method: form.id ? 'PATCH' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(form.id ? '分享連結已更新' : '分享連結已建立')
      setForm(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '儲存失敗')
    } finally {
      setBusy(null)
    }
  }

  async function remove(link: ShareLink) {
    if (!window.confirm(`確定刪除分享連結「${link.name}」？`)) return
    setBusy(`delete-${link.id}`)
    try {
      const response = await apiFetch(`/api/share-links/${link.id}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已刪除分享連結')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除失敗')
    } finally {
      setBusy(null)
    }
  }

  async function copyLink(link: ShareLink) {
    try {
      await navigator.clipboard.writeText(linkURL(link.token))
      toast.success('已複製分享連結')
    } catch {
      toastDanger('複製失敗，請手動選取')
    }
  }

  if (loading) {
    return <div className="grid min-h-[40vh] place-items-center text-sm text-default-500">載入中…</div>
  }

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-xl font-semibold"><Share2 size={20} /> 分享連結</h1>
          <p className="mt-1 text-sm text-default-500">對外公開的「一鍵換 IP」頁面；網址 token 即憑證。</p>
        </div>
        <div className="flex gap-2">
          <Button size="sm" variant="secondary" isDisabled={busy !== null} onPress={() => load().catch(error => toastDanger(String(error)))}>
            <RefreshCw size={16} /> 重新整理
          </Button>
          <Button size="sm" isDisabled={busy !== null} onPress={() => setForm(emptyForm())}>
            <Plus size={16} /> 新增連結
          </Button>
        </div>
      </div>

      <Card>
        <Card.Content className="overflow-x-auto p-0">
          <table className="min-w-[980px] w-full text-left text-sm">
            <thead className="border-b text-xs text-default-500">
              <tr>
                <th className="p-3">名稱</th><th className="p-3">連結</th><th className="p-3">冷卻／每日</th>
                <th className="p-3">綁定機器</th><th className="p-3">狀態</th><th className="p-3 text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {links.length === 0 ? (
                <tr><td colSpan={6} className="p-6 text-center text-default-500">尚未建立分享連結。</td></tr>
              ) : links.map(link => (
                <tr key={link.id} className="border-b last:border-0">
                  <td className="p-3 font-medium">{link.name}</td>
                  <td className="max-w-[300px] p-3">
                    <code className="break-all text-xs">/share/{link.token}</code>
                  </td>
                  <td className="p-3 text-xs">{link.cooldownMinutes} 分 / {link.dailyLimit === 0 ? '不限' : `${link.dailyLimit} 次`}</td>
                  <td className="p-3 text-xs">
                    {link.machines.length === 0 ? '-' : link.machines.map(machine => machine.name || `#${machine.id}`).join('、')}
                  </td>
                  <td className="p-3 text-xs">{link.enabled ? '啟用' : '停用'}</td>
                  <td className="p-3">
                    <div className="flex justify-end gap-1">
                      <Button size="sm" variant="ghost" onPress={() => copyLink(link)}><Copy size={14} /></Button>
                      <Button size="sm" variant="ghost" onPress={() => editLink(link)}><Pencil size={14} /></Button>
                      <Button size="sm" variant="danger" isDisabled={busy !== null} onPress={() => remove(link)}><Trash2 size={14} /></Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card.Content>
      </Card>

      {form && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/40 p-4">
          <div className="max-h-[90vh] w-full max-w-xl overflow-auto rounded-xl border bg-white p-5 shadow-xl dark:bg-zinc-900">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold">{form.id ? '編輯分享連結' : '新增分享連結'}</h2>
              <button className="text-sm text-default-500 hover:underline" onClick={() => setForm(null)}>關閉</button>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-sm sm:col-span-2">
                <span className="text-default-600">名稱</span>
                <input className="w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm" value={form.name}
                  onChange={event => setForm({ ...form, name: event.target.value })} />
              </label>
              <label className="grid gap-1 text-sm">
                <span className="text-default-600">冷卻分鐘（0 = 不限）</span>
                <input type="number" className="w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm"
                  value={form.cooldown} onChange={event => setForm({ ...form, cooldown: event.target.value })} />
              </label>
              <label className="grid gap-1 text-sm">
                <span className="text-default-600">每日上限（0 = 不限）</span>
                <input type="number" className="w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm"
                  value={form.daily} onChange={event => setForm({ ...form, daily: event.target.value })} />
              </label>
              <label className="flex items-center gap-2 text-sm sm:col-span-2">
                <input type="checkbox" checked={form.enabled} onChange={event => setForm({ ...form, enabled: event.target.checked })} />
                啟用此分享連結
              </label>
            </div>
            <div className="mt-4">
              <p className="mb-2 text-sm text-default-600">綁定機器</p>
              <div className="grid max-h-56 gap-2 overflow-auto rounded-lg border p-3 sm:grid-cols-2">
                {machines.map(machine => (
                  <label key={machine.id} className="flex items-center gap-2 text-sm">
                    <input type="checkbox" checked={form.machineIds.includes(machine.id)}
                      onChange={event => setForm({
                        ...form,
                        machineIds: event.target.checked
                          ? [...form.machineIds, machine.id]
                          : form.machineIds.filter(id => id !== machine.id),
                      })} />
                    {machine.name || machine.instanceId} <span className="text-default-500">({machine.platform || 'ec2'})</span>
                  </label>
                ))}
              </div>
            </div>
            <div className="mt-5 flex justify-end gap-2">
              <Button size="sm" variant="secondary" onPress={() => setForm(null)}>取消</Button>
              <Button size="sm" isDisabled={busy === 'save'} onPress={save}>{busy === 'save' ? '儲存中…' : '儲存'}</Button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
