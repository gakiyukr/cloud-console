'use client'

// 阿里雲 ECS 資源管理：SSH 金鑰對、自訂映像、雲碟／快照、實例變配／改名／刪除保護。
import { useCallback, useEffect, useState } from 'react'
import { Download, Loader2, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { toast } from '@heroui/react/toast'
import { Field, ModalShell, inputClass } from '@/components/aliyun-shared'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { ALIYUN_REGION_OPTIONS } from '@/lib/aliyun-regions'

type KeyPair = { keyPairName: string; keyPairFingerPrint?: string; creationTime?: string }
type ECSImage = { imageId: string; imageName?: string; osName?: string; status?: string; sizeGb?: number }
type Snapshot = { snapshotId: string; snapshotName?: string; sourceDiskId?: string; sizeGb?: number; status?: string }
type Disk = { diskId: string; diskName?: string; category?: string; sizeGb?: number; status?: string; instanceId?: string; type?: string }

export function AliyunEcsResources({ accountId }: { accountId: number }) {
  const confirm = useConfirm()
  const [region, setRegion] = useState('cn-hangzhou')
  const [keyPairs, setKeyPairs] = useState<KeyPair[]>([])
  const [images, setImages] = useState<ECSImage[]>([])
  const [snapshots, setSnapshots] = useState<Snapshot[]>([])
  const [disks, setDisks] = useState<Disk[]>([])
  const [loading, setLoading] = useState(false)
  const [modal, setModal] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [pemOnce, setPemOnce] = useState<string | null>(null)
  const [form, setForm] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const query = new URLSearchParams({ region })
      const [kpResp, imgResp, snapResp, diskResp] = await Promise.all([
        apiFetch(`/api/aliyun-accounts/${accountId}/keypairs?${query}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/images?${query}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/snapshots?${query}`),
        apiFetch(`/api/aliyun-accounts/${accountId}/health`),
      ])
      if (kpResp.ok) setKeyPairs((await readJson<{ keyPairs: KeyPair[] }>(kpResp)).keyPairs || [])
      if (imgResp.ok) setImages((await readJson<{ images: ECSImage[] }>(imgResp)).images || [])
      if (snapResp.ok) setSnapshots((await readJson<{ snapshots: Snapshot[] }>(snapResp)).snapshots || [])
      // 雲碟清單由 audit 與 health 的快取提供；此處以 audits 的 disks 欄位為準。
      const auditResp = await apiFetch(`/api/aliyun-accounts/${accountId}/audit`)
      if (diskResp.ok && auditResp.ok) {
        const audit = await readJson<{ regions?: Array<{ region: string; disks?: Disk[] }> }>(auditResp)
        setDisks(audit.regions?.find(r => r.region === region)?.disks || [])
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入 ECS 資源失敗')
    } finally {
      setLoading(false)
    }
  }, [accountId, region])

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

  async function submitModal() {
    setBusy(true)
    try {
      if (modal === 'keypair-create') {
        const data = await request('POST', '/keypairs', { region, name: form.name })
        const kp = data.keyPair as { privateKeyBody?: string; keyPairName?: string } | undefined
        if (kp?.privateKeyBody) setPemOnce(kp.privateKeyBody)
        toast.success(`已建立金鑰對 ${kp?.keyPairName || form.name}；私鑰僅顯示這一次`)
        setModal(null)
      } else if (modal === 'keypair-import') {
        await request('POST', '/keypairs/import', { region, name: form.name, publicKey: form.publicKey })
        toast.success('已匯入金鑰對')
        setModal(null)
      } else if (modal === 'keypair-bind') {
        const ids = (form.instanceIds || '').split(/[\s,]+/).filter(Boolean)
        await request('POST', `/keypairs/${encodeURIComponent(form.name || '')}/${form.action || 'attach'}`, { region, instanceIds: ids })
        toast.success('已更新金鑰對綁定')
        setModal(null)
      } else if (modal === 'image-create') {
        const data = await request('POST', '/images', { region, instanceId: form.instanceId || undefined, snapshotId: form.snapshotId || undefined, name: form.name })
        toast.success(`已建立映像 ${data.imageId || ''}`)
        setModal(null)
      } else if (modal === 'image-copy') {
        const data = await request('POST', '/images/copy', { region, imageId: form.imageId, destinationRegion: form.destinationRegion, name: form.name })
        toast.success(`已送出跨區複製，目標映像 ${data.imageId || ''}`)
        setModal(null)
      } else if (modal === 'snapshot-create') {
        const data = await request('POST', '/snapshots', { region, diskId: form.diskId, name: form.name, retentionDays: Number(form.retentionDays || 0) })
        toast.success(`已建立快照 ${data.snapshotId || ''}`)
        setModal(null)
      } else if (modal === 'disk-resize') {
        await request('POST', `/disks/${encodeURIComponent(form.diskId || '')}/resize`, {
          region, newSize: Number(form.newSize), type: form.type || 'online', confirmLarge: form.newSize && Number(form.newSize) > 2048,
        })
        toast.success('已送出雲碟擴容請求')
        setModal(null)
      } else if (modal === 'disk-reset') {
        await request('POST', `/disks/${encodeURIComponent(form.diskId || '')}/reset`, { region, snapshotId: form.snapshotId })
        toast.success('已送出雲碟回滾請求')
        setModal(null)
      }
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '操作失敗')
    } finally {
      setBusy(false)
    }
  }

  async function remove(path: string, title: string, message: string) {
    if (!(await confirm({ title, message, confirmLabel: '確認刪除' }))) return
    try {
      await request('DELETE', path)
      toast.success('已送出刪除請求')
      await load()
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '刪除失敗')
    }
  }

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="w-64">
          <Field label="地域">
            <select className={inputClass} value={region} onChange={e => setRegion(e.target.value)}>
              {ALIYUN_REGION_OPTIONS.map(item => <option key={item.value} value={item.value}>{item.name}</option>)}
            </select>
          </Field>
        </div>
        <Button size="sm" variant="secondary" isDisabled={loading} onPress={() => void load()}><RefreshCw size={14} /> 刷新</Button>
      </div>

      {pemOnce ? (
        <Card className="p-4">
          <div className="flex items-center justify-between gap-2">
            <h3 className="text-sm font-semibold">金鑰對私鑰（僅顯示一次，請立即下載保存）</h3>
            <Button size="sm" variant="secondary" onPress={() => {
              const blob = new Blob([pemOnce], { type: 'text/plain;charset=utf-8' })
              const url = URL.createObjectURL(blob)
              const a = document.createElement('a')
              a.href = url
              a.download = `${form.name || 'aliyun-key'}.pem`
              a.click()
              URL.revokeObjectURL(url)
            }}><Download size={14} /> 下載 PEM</Button>
          </div>
          <pre className="mt-2 max-h-48 overflow-auto rounded-lg bg-default-soft p-3 text-xs">{pemOnce}</pre>
          <p className="mt-2 text-xs text-default-500">關閉或刷新頁面後無法再次取得此私鑰；伺服器不會保存明文私鑰。</p>
        </Card>
      ) : null}

      <Card className="p-4">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">SSH 金鑰對 <Chip size="sm">{keyPairs.length}</Chip></h3>
          <div className="flex gap-2">
            <Button size="sm" variant="secondary" onPress={() => { setForm({}); setModal('keypair-import') }}><Plus size={14} /> 匯入</Button>
            <Button size="sm" variant="primary" onPress={() => { setForm({}); setModal('keypair-create') }}><Plus size={14} /> 建立</Button>
          </div>
        </div>
        <div className="space-y-2">
          {keyPairs.map(kp => (
            <div key={kp.keyPairName} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-sm">
              <div className="min-w-0">
                <span className="font-medium">{kp.keyPairName}</span>
                {kp.keyPairFingerPrint ? <span className="ml-2 text-xs text-default-500">{kp.keyPairFingerPrint}</span> : null}
              </div>
              <div className="flex flex-wrap gap-1">
                <Button size="sm" variant="secondary" onPress={() => { setForm({ name: kp.keyPairName, action: 'attach' }); setModal('keypair-bind') }}>綁定實例</Button>
                <Button size="sm" variant="secondary" onPress={() => { setForm({ name: kp.keyPairName, action: 'detach' }); setModal('keypair-bind') }}>解綁</Button>
                <Button size="sm" variant="ghost" onPress={() => void remove(`/keypairs/${encodeURIComponent(kp.keyPairName)}?region=${encodeURIComponent(region)}`, `刪除金鑰對 ${kp.keyPairName}`, '此操作無法復原。')}>
                  <Trash2 size={14} />
                </Button>
              </div>
            </div>
          ))}
          {keyPairs.length === 0 ? <p className="text-sm text-default-500">此地域尚無金鑰對。</p> : null}
        </div>
      </Card>

      <Card className="p-4">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">自訂映像 <Chip size="sm">{images.length}</Chip></h3>
          <div className="flex gap-2">
            <Button size="sm" variant="secondary" onPress={() => { setForm({}); setModal('image-copy') }}>跨區複製</Button>
            <Button size="sm" variant="primary" onPress={() => { setForm({}); setModal('image-create') }}><Plus size={14} /> 建立</Button>
          </div>
        </div>
        <div className="space-y-2">
          {images.map(img => (
            <div key={img.imageId} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-sm">
              <div className="min-w-0">
                <span className="font-medium">{img.imageName || img.osName || img.imageId}</span>
                <span className="ml-2 text-xs text-default-500">{img.imageId}{img.sizeGb ? ` · ${img.sizeGb} GiB` : ''}</span>
                {img.status ? <Chip size="sm" variant="soft">{img.status}</Chip> : null}
              </div>
              <Button size="sm" variant="ghost" onPress={() => void remove(`/images/${encodeURIComponent(img.imageId)}?region=${encodeURIComponent(region)}&force=1`, `刪除映像 ${img.imageId}`, '刪除後無法復原，請確認沒有實例仍使用此映像。')}>
                <Trash2 size={14} />
              </Button>
            </div>
          ))}
          {images.length === 0 ? <p className="text-sm text-default-500">此地域尚無自訂映像。</p> : null}
        </div>
      </Card>

      <Card className="p-4">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-semibold">雲碟與快照</h3>
          <Button size="sm" variant="primary" onPress={() => { setForm({}); setModal('snapshot-create') }}><Plus size={14} /> 建立快照</Button>
        </div>
        <div className="grid gap-4 md:grid-cols-2">
          <div>
            <p className="mb-2 text-xs font-semibold text-default-600">雲碟（{disks.length}）</p>
            <div className="space-y-2">
              {disks.map(d => (
                <div key={d.diskId} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                  <div className="min-w-0">
                    <span className="font-medium">{d.diskName || d.diskId}</span>
                    <span className="ml-2 text-default-500">{d.sizeGb || '?'} GiB · {d.category || d.type || ''} · {d.status || ''}</span>
                  </div>
                  <div className="flex gap-1">
                    <Button size="sm" variant="secondary" onPress={() => { setForm({ diskId: d.diskId, newSize: String((d.sizeGb || 20) * 2), type: 'online' }); setModal('disk-resize') }}>擴容</Button>
                    <Button size="sm" variant="secondary" onPress={() => { setForm({ diskId: d.diskId }); setModal('disk-reset') }}>回滾</Button>
                    {!d.instanceId ? <Button size="sm" variant="ghost" onPress={() => void remove(`/disks/${encodeURIComponent(d.diskId)}?region=${encodeURIComponent(region)}`, `釋放雲碟 ${d.diskId}`, '僅可釋放未掛載的雲碟，此操作無法復原。')}><Trash2 size={14} /></Button> : null}
                  </div>
                </div>
              ))}
              {disks.length === 0 ? <p className="text-default-500">無雲碟資料（可至「隱形扣費體檢」刷新地域掃描）。</p> : null}
            </div>
          </div>
          <div>
            <p className="mb-2 text-xs font-semibold text-default-600">快照（{snapshots.length}）</p>
            <div className="space-y-2">
              {snapshots.map(s => (
                <div key={s.snapshotId} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default-200 px-3 py-2 text-xs">
                  <div className="min-w-0">
                    <span className="font-medium">{s.snapshotName || s.snapshotId}</span>
                    <span className="ml-2 text-default-500">{s.sizeGb || '?'} GiB · {s.sourceDiskId || ''} · {s.status || ''}</span>
                  </div>
                  <Button size="sm" variant="ghost" onPress={() => void remove(`/snapshots/${encodeURIComponent(s.snapshotId)}?region=${encodeURIComponent(region)}`, `刪除快照 ${s.snapshotId}`, '此操作無法復原。')}><Trash2 size={14} /></Button>
                </div>
              ))}
              {snapshots.length === 0 ? <p className="text-default-500">此地域尚無快照。</p> : null}
            </div>
          </div>
        </div>
      </Card>

      {modal ? (
        <ModalShell title={modalTitles[modal] || modal} onClose={() => setModal(null)}>
          <div className="grid gap-3">
            {(modal === 'keypair-create' || modal === 'keypair-import' || modal === 'image-create' || modal === 'snapshot-create') ? (
              <Field label="名稱"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
            ) : null}
            {modal === 'keypair-import' ? (
              <Field label="SSH 公鑰內容"><textarea className={inputClass} rows={4} value={form.publicKey || ''} onChange={e => setForm({ ...form, publicKey: e.target.value })} placeholder="ssh-rsa AAAA..." /></Field>
            ) : null}
            {modal === 'keypair-bind' ? (
              <Field label="實例 ID 清單（逗號或空白分隔，最多 100 台）">
                <textarea className={inputClass} rows={3} value={form.instanceIds || ''} onChange={e => setForm({ ...form, instanceIds: e.target.value })} placeholder="i-abc123, i-def456" />
              </Field>
            ) : null}
            {modal === 'image-create' ? (
              <>
                <Field label="來源實例 ID（與快照 ID 二選一）"><input className={inputClass} value={form.instanceId || ''} onChange={e => setForm({ ...form, instanceId: e.target.value, snapshotId: '' })} /></Field>
                <Field label="或來源快照 ID"><input className={inputClass} value={form.snapshotId || ''} onChange={e => setForm({ ...form, snapshotId: e.target.value, instanceId: '' })} /></Field>
              </>
            ) : null}
            {modal === 'image-copy' ? (
              <>
                <Field label="來源映像 ID"><input className={inputClass} value={form.imageId || ''} onChange={e => setForm({ ...form, imageId: e.target.value })} /></Field>
                <Field label="目標地域">
                  <select className={inputClass} value={form.destinationRegion || ''} onChange={e => setForm({ ...form, destinationRegion: e.target.value })}>
                    <option value="">請選擇</option>
                    {ALIYUN_REGION_OPTIONS.map(item => <option key={item.value} value={item.value}>{item.name}</option>)}
                  </select>
                </Field>
                <Field label="目標映像名稱（選填）"><input className={inputClass} value={form.name || ''} onChange={e => setForm({ ...form, name: e.target.value })} /></Field>
              </>
            ) : null}
            {modal === 'snapshot-create' ? (
              <>
                <Field label="來源雲碟 ID"><input className={inputClass} value={form.diskId || ''} onChange={e => setForm({ ...form, diskId: e.target.value })} /></Field>
                <Field label="保留天數（0 為永久）"><input className={inputClass} type="number" min="0" value={form.retentionDays || '0'} onChange={e => setForm({ ...form, retentionDays: e.target.value })} /></Field>
              </>
            ) : null}
            {modal === 'disk-resize' ? (
              <>
                <Field label="雲碟 ID"><input className={inputClass} value={form.diskId || ''} onChange={e => setForm({ ...form, diskId: e.target.value })} /></Field>
                <Field label="新大小（GiB）"><input className={inputClass} type="number" min="1" max="65536" value={form.newSize || ''} onChange={e => setForm({ ...form, newSize: e.target.value })} /></Field>
                <Field label="擴容方式">
                  <select className={inputClass} value={form.type || 'online'} onChange={e => setForm({ ...form, type: e.target.value })}>
                    <option value="online">在線擴容（online）</option>
                    <option value="offline">離線擴容（offline，需重啟）</option>
                  </select>
                </Field>
                <p className="text-xs text-default-500">超過 2048 GiB 需先確認分區表與檔案系統支援；離線擴容與分區擴展分開進行。</p>
              </>
            ) : null}
            {modal === 'disk-reset' ? (
              <>
                <Field label="雲碟 ID"><input className={inputClass} value={form.diskId || ''} onChange={e => setForm({ ...form, diskId: e.target.value })} /></Field>
                <Field label="快照 ID"><input className={inputClass} value={form.snapshotId || ''} onChange={e => setForm({ ...form, snapshotId: e.target.value })} /></Field>
                <p className="text-xs text-default-500">實例須為 Stopped，且快照來源雲碟須與目標一致。</p>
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
  'keypair-create': '建立 SSH 金鑰對',
  'keypair-import': '匯入 SSH 公鑰',
  'keypair-bind': '綁定／解綁金鑰對',
  'image-create': '建立自訂映像',
  'image-copy': '跨區複製映像',
  'snapshot-create': '建立雲碟快照',
  'disk-resize': '擴容雲碟',
  'disk-reset': '以快照回滾雲碟',
}
