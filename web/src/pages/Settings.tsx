import { useCallback, useEffect, useState } from 'react'
import { KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type SSHKey = { id: number; label: string; publicKey: string; createdAt: string }

export default function SettingsPage() {
  const [keys, setKeys] = useState<SSHKey[]>([])
  const [loading, setLoading] = useState(true)
  const [form, setForm] = useState({ label: '', publicKey: '' })
  const [saving, setSaving] = useState(false)

  const load = useCallback(async () => {
    const response = await apiFetch('/api/ssh-keys')
    if (!response.ok) throw new Error(await readError(response))
    const payload = await readJson<{ keys: SSHKey[] }>(response)
    setKeys(payload.keys ?? [])
  }, [])

  useEffect(() => {
    load().catch(error => toastDanger(error instanceof Error ? error.message : '載入 SSH 公鑰失敗')).finally(() => setLoading(false))
  }, [load])

  async function addKey() {
    setSaving(true)
    try {
      const response = await apiFetch('/api/ssh-keys', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(form),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('SSH 公鑰已新增')
      setForm({ label: '', publicKey: '' })
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '新增失敗')
    } finally {
      setSaving(false)
    }
  }

  async function removeKey(key: SSHKey) {
    if (!window.confirm(`確定刪除公鑰 ${key.label}？`)) return
    try {
      const response = await apiFetch(`/api/ssh-keys/${key.id}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('已刪除')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除失敗')
    }
  }

  return (
    <div className="grid gap-5">
      <div>
        <h1 className="flex items-center gap-2 text-xl font-semibold"><KeyRound size={20} /> 設定</h1>
        <p className="mt-1 text-sm text-default-500">建機時可選用的 SSH 公鑰庫。</p>
      </div>
      <Card><Card.Content className="grid gap-3 p-4">
        <h2 className="text-base font-semibold">新增 SSH 公鑰</h2>
        <label className="grid gap-1 text-sm"><span className="text-default-600">名稱</span>
          <input className="rounded-lg border border-default-200 bg-transparent px-3 py-2" value={form.label} onChange={e => setForm({ ...form, label: e.target.value })} />
        </label>
        <label className="grid gap-1 text-sm"><span className="text-default-600">公鑰內容</span>
          <textarea rows={4} placeholder="ssh-ed25519 AAAA..." className="rounded-lg border border-default-200 bg-transparent px-3 py-2 font-mono text-xs" value={form.publicKey} onChange={e => setForm({ ...form, publicKey: e.target.value })} />
        </label>
        <div><Button size="sm" isDisabled={saving || !form.label || !form.publicKey} onPress={addKey}><Plus size={16} /> 新增</Button></div>
      </Card.Content></Card>

      <Card><Card.Content className="p-4">
        <h2 className="mb-3 text-base font-semibold">公鑰（{keys.length}／50）</h2>
        {loading ? <p className="text-sm text-default-500">載入中…</p> : keys.length === 0 ? <p className="text-sm text-default-500">尚未新增公鑰。</p> : (
          <div className="grid gap-3">
            {keys.map(key => (
              <div key={key.id} className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-default-200 p-3">
                <div className="min-w-0">
                  <p className="text-sm font-medium">{key.label}</p>
                  <p className="mt-1 break-all font-mono text-xs text-default-500">{key.publicKey}</p>
                </div>
                <Button size="sm" variant="danger" onPress={() => removeKey(key)}><Trash2 size={14} /></Button>
              </div>
            ))}
          </div>
        )}
      </Card.Content></Card>
    </div>
  )
}
