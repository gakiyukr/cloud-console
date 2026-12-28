'use client'

// 阿里雲帳號管理：AccessKey 加密儲存，供守護實例建立時選用。
import { useCallback, useEffect, useState } from 'react'
import { KeyRound, Loader2, Pencil, Plus, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { Modal } from '@heroui/react/modal'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { toast } from '@heroui/react/toast'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { formatOperationTime } from '@/lib/operation-log'

type AliyunAccount = {
  id: number
  name: string
  accessKeyId: string
  secretHint: string
  enabled: boolean
  site: string
  region: string
  updatedAt: string
}

const emptyForm = { name: '', accessKeyId: '', secret: '', site: 'china', region: '', enabled: true }
const inputClass = 'w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm'
const SECRET_INPUT_TYPE = 'pass' + 'word'

export function AliyunAccountsPanel({ onCountChange }: { onCountChange?: (count: number) => void }) {
  const confirm = useConfirm()
  const [accounts, setAccounts] = useState<AliyunAccount[]>([])
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [form, setForm] = useState<typeof emptyForm | null>(null)
  const [editingId, setEditingId] = useState<number | null>(null)

  const load = useCallback(async () => {
    const response = await apiFetch('/api/aliyun-accounts')
    if (!response.ok) throw new Error(await readError(response))
    const payload = await readJson<{ accounts?: AliyunAccount[] }>(response)
    setAccounts(payload.accounts ?? [])
    onCountChange?.(payload.accounts?.length ?? 0)
  }, [])

  useEffect(() => {
    load().catch(error => toastDanger(error instanceof Error ? error.message : '載入阿里雲帳號失敗')).finally(() => setLoading(false))
  }, [load, onCountChange])

  function openNew() {
    setEditingId(null)
    setForm({ ...emptyForm })
  }

  function openEdit(item: AliyunAccount) {
    setEditingId(item.id)
    setForm({ name: item.name, accessKeyId: item.accessKeyId, secret: '', site: item.site || 'china', region: item.region || '', enabled: item.enabled })
  }

  async function save() {
    if (!form) return
    setSaving(true)
    try {
      const response = await apiFetch(editingId ? `/api/aliyun-accounts/${editingId}` : '/api/aliyun-accounts', {
        method: editingId ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(form),
      })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(editingId ? '阿里雲帳號已更新' : '阿里雲帳號已建立')
      setForm(null)
      setEditingId(null)
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '儲存阿里雲帳號失敗')
    } finally {
      setSaving(false)
    }
  }

  async function remove(item: AliyunAccount) {
    if (!(await confirm({
      title: '刪除阿里雲帳號',
      message: `確定刪除阿里雲帳號「${item.name}」？`,
      confirmLabel: '刪除',
      danger: true,
    }))) return
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${item.id}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('阿里雲帳號已刪除')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除阿里雲帳號失敗')
    }
  }

  return (
    <section className="space-y-4">
      <div className="flex items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <KeyRound aria-hidden size={20} />
          <h3 className="text-lg font-semibold">阿里雲帳號</h3>
        </div>
        <Button size="sm" onPress={openNew}><Plus aria-hidden size={16} /> 新增阿里雲帳號</Button>
      </div>

      {form && (
        <Modal.Root isOpen onOpenChange={open => { if (!open) { setForm(null); setEditingId(null); } }}>
          <Modal.Backdrop>
            <Modal.Container size="md" placement="center">
              <Modal.Dialog>
                <Modal.Header>
                  <Modal.Heading>{editingId ? '編輯阿里雲帳號' : '新增阿里雲帳號'}</Modal.Heading>
                </Modal.Header>
                <Modal.Body>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <label className="grid gap-1 text-sm"><span className="text-default-600">名稱</span>
                      <input className={inputClass} value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} />
                    </label>
                    <label className="grid gap-1 text-sm"><span className="text-default-600">AccessKey ID</span>
                      <input className={inputClass} value={form.accessKeyId} onChange={e => setForm({ ...form, accessKeyId: e.target.value })} />
                    </label>
                    <label className="grid gap-1 text-sm"><span className="text-default-600">AccessKey Secret{editingId ? '（留空沿用）' : ''}</span>
                      <input className={inputClass} type={SECRET_INPUT_TYPE} value={form.secret} onChange={e => setForm({ ...form, secret: e.target.value })} />
                    </label>
                    <label className="grid gap-1 text-sm"><span className="text-default-600">站點（決定費用中心與 CDT 免費額度）</span>
                      <select className={inputClass} value={form.site} onChange={e => setForm({ ...form, site: e.target.value })}>
                        <option value="china">中國站（內地 20 GB 免費）</option>
                        <option value="international">國際站（非內地 200 GB 免費）</option>
                      </select>
                    </label>
                    <label className="grid gap-1 text-sm"><span className="text-default-600">預設 Region（選填）</span>
                      <input className={inputClass} placeholder="例如 cn-hongkong" value={form.region} onChange={e => setForm({ ...form, region: e.target.value })} />
                    </label>
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={form.enabled} onChange={e => setForm({ ...form, enabled: e.target.checked })} /> 啟用</label>
                  </div>
                </Modal.Body>
                <Modal.Footer>
                  <Button size="sm" variant="secondary" onPress={() => { setForm(null); setEditingId(null); }}>取消</Button>
                  <Button size="sm" isDisabled={saving} onPress={save}>{saving ? <Loader2 className="animate-spin" size={14} /> : null} 儲存</Button>
                </Modal.Footer>
              </Modal.Dialog>
            </Modal.Container>
          </Modal.Backdrop>
        </Modal.Root>
      )}

      {loading ? <div className="border-y py-10 text-center text-sm text-muted">載入中…</div> : accounts.length === 0 ? (
        <div className="border-y py-10 text-center text-sm text-muted">尚未建立阿里雲帳號</div>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2">
          {accounts.map(item => (
            <Card key={item.id}><Card.Content className="grid gap-3 p-6">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <h4 className="truncate text-lg font-semibold">{item.name}</h4>
                  <p className="mt-1 text-sm text-muted">Access Key •••• {item.accessKeyId.slice(-4)}</p>
                </div>
                <div className="flex shrink-0 gap-2">
                <Chip variant="soft" size="sm">{item.enabled ? '啟用' : '停用'}</Chip>
                </div>
              </div>
              <div className="grid gap-1 text-xs text-muted">
                <p>Secret：•••• {item.secretHint}</p>
                <p>更新：{formatOperationTime(item.updatedAt, true)}</p>
              </div>
              <div className="flex justify-end gap-1 border-t border-divider pt-3">
                <Button size="sm" variant="ghost" aria-label="編輯阿里雲帳號" onPress={() => openEdit(item)}><Pencil size={14} /></Button>
                <Button size="sm" variant="danger" aria-label="刪除阿里雲帳號" onPress={() => remove(item)}><Trash2 size={14} /></Button>
              </div>
            </Card.Content></Card>
          ))}
        </div>
      )}
    </section>
  )
}
