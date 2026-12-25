'use client'

// 系統頁：執行期資訊、資料庫位置、版本檢查與自架 binary 更新。
import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Download, ExternalLink, Loader2, Power, RefreshCw, ShieldAlert } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Card } from '@heroui/react/card'
import { Chip } from '@/components/chip'
import { useConfirm } from '@/components/confirm-provider'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'
import { toast } from '@heroui/react/toast'

interface SystemInfo {
  version: string
  commit: string
  goVersion: string
  os: string
  arch: string
  dataDir: string
  dbPath: string
  dbSize: number
  baseUrl: string
  executable: string
  startedAt: string
  uptimeSeconds: number
  pid: number
  numCpu: number
  goroutines: number
  memoryAlloc: number
}

interface UpdateInfo {
  currentVersion: string
  currentCommit: string
  latestVersion: string
  updateAvailable: boolean
  canUpdate: boolean
  assetAvailable: boolean
  assetName: string
  assetSize: number
  assetDigest: string
  releaseUrl: string
  publishedAt: string
  notes: string
}

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '—'
  const units = ['B', 'KiB', 'MiB', 'GiB']
  let size = value
  let index = 0
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024
    index++
  }
  return `${size.toFixed(index === 0 ? 0 : 1)} ${units[index]}`
}

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '—'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小時 ${minutes} 分`
  if (hours > 0) return `${hours} 小時 ${minutes} 分`
  return `${minutes} 分`
}

function sleep(milliseconds: number) {
  return new Promise(resolve => window.setTimeout(resolve, milliseconds))
}

export default function SystemPage() {
  const confirm = useConfirm()
  const [info, setInfo] = useState<SystemInfo | null>(null)
  const [update, setUpdate] = useState<UpdateInfo | null>(null)
  const [loading, setLoading] = useState(true)
  const [checking, setChecking] = useState(false)
  const [updating, setUpdating] = useState(false)
  const [restarting, setRestarting] = useState(false)

  const loadInfo = useCallback(async () => {
    setLoading(true)
    try {
      const response = await apiFetch('/api/system')
      if (!response.ok) throw new Error(await readError(response))
      setInfo(await readJson<SystemInfo>(response))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '載入系統資訊失敗')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void loadInfo()
  }, [loadInfo])

  async function checkUpdate() {
    setChecking(true)
    try {
      const response = await apiFetch('/api/system/update')
      if (!response.ok) throw new Error(await readError(response))
      setUpdate(await readJson<UpdateInfo>(response))
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '檢查更新失敗')
    } finally {
      setChecking(false)
    }
  }

  async function applyUpdate() {
    if (!update?.canUpdate) return
    if (!(await confirm({
      title: '更新系統',
      message: `將從 GitHub Releases 下載 ${update.latestVersion}，驗證 SHA-256 後替換目前執行檔並重新啟動服務。更新期間控制台會短暫中斷。`,
      confirmLabel: '更新並重啟',
      danger: true,
    }))) return
    setUpdating(true)
    try {
      const response = await apiFetch('/api/system/update', { method: 'POST' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success(`已下載 ${update.latestVersion}，服務重新啟動中…`)
      await sleep(3000)
      for (let i = 0; i < 20; i++) {
        try {
          const current = await apiFetch('/api/system')
          if (current.ok) {
            const payload = await readJson<SystemInfo>(current)
            if (payload.version === update.latestVersion) {
              window.location.reload()
              return
            }
          }
        } catch {
          // 重啟期間連線失敗屬正常
        }
        await sleep(1500)
      }
      toastDanger('服務重啟逾時，請重新整理頁面確認版本')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '更新失敗')
    } finally {
      setUpdating(false)
    }
  }

  async function restartProcess() {
    if (!(await confirm({
      title: '重啟進程',
      message: '控制台與阿里雲守護會短暫中斷，systemd 會自動重新啟動。確定要繼續？',
      confirmLabel: '重啟',
      danger: true,
    }))) return
    setRestarting(true)
    try {
      const response = await apiFetch('/api/system/restart', { method: 'POST' })
      if (!response.ok) throw new Error(await readError(response))
      toast.success('服務重新啟動中…')
      await sleep(3000)
      for (let i = 0; i < 20; i++) {
        try {
          const health = await fetch('/healthz', { cache: 'no-store' })
          if (health.ok) {
            window.location.reload()
            return
          }
        } catch {
          // 重啟期間連線失敗屬正常
        }
        await sleep(1000)
      }
      toastDanger('服務重啟逾時，請手動檢查')
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : '重啟失敗')
    } finally {
      setRestarting(false)
    }
  }

  const runtimeRows = info ? [
    ['版本', info.version || '—'],
    ['提交版本', info.commit || '—'],
    ['執行環境', `${info.goVersion} (${info.os}/${info.arch})`],
    ['資料目錄', info.dataDir],
    ['資料庫', info.dbPath],
    ['執行檔', info.executable],
    ['管理介面位址', info.baseUrl],
    ['啟動時間', info.startedAt ? new Date(info.startedAt).toLocaleString('zh-TW') : '—'],
    ['PID / CPU', `${info.pid} / ${info.numCpu} 核心`],
  ] : []

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">系統</h1>
          <p className="mt-1 text-sm text-muted">執行期資訊、資料庫位置與版本更新</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" isDisabled={loading} onPress={() => void loadInfo()}>
            {loading ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <RefreshCw aria-hidden size={16} />}
            重新整理
          </Button>
          <Button variant="danger" isDisabled={restarting} onPress={() => void restartProcess()}>
            {restarting ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <Power aria-hidden size={16} />}
            重啟進程
          </Button>
        </div>
      </div>

      {loading && !info ? (
        <Card><Card.Content className="flex items-center justify-center gap-2 p-12 text-muted">
          <Loader2 aria-hidden size={18} className="animate-spin" /> 載入系統資訊…
        </Card.Content></Card>
      ) : info ? (
        <>
          <Card>
            <Card.Content className="grid gap-6 p-6 lg:grid-cols-[1.6fr_1fr_1fr_1fr] lg:items-center">
              <div>
                <div className="flex items-center gap-2 text-sm font-medium text-success">
                  <span className="inline-block size-2 rounded-full bg-success" />
                  進程運行中
                </div>
                <p className="mt-3 text-3xl font-bold tracking-tight">{info.version || '—'}</p>
                <p className="mt-1 font-mono text-xs text-muted">{info.commit || '—'} · {info.os}/{info.arch}</p>
              </div>
              <div>
                <p className="text-xs text-muted">運行時長</p>
                <p className="mt-1 text-lg font-semibold">{formatUptime(info.uptimeSeconds)}</p>
              </div>
              <div>
                <p className="text-xs text-muted">資料庫大小</p>
                <p className="mt-1 text-lg font-semibold">{formatBytes(info.dbSize)}</p>
              </div>
              <div>
                <p className="text-xs text-muted">記憶體 / Goroutines</p>
                <p className="mt-1 text-lg font-semibold">{formatBytes(info.memoryAlloc)} · {info.goroutines}</p>
              </div>
            </Card.Content>
          </Card>

          <Card>
            <Card.Header className="flex flex-row flex-wrap items-center justify-between gap-2">
              <Card.Title>運行資訊</Card.Title>
              <Chip variant="soft" size="sm">{info.os}/{info.arch}</Chip>
            </Card.Header>
            <Card.Content className="grid gap-2 p-6">
              {runtimeRows.map(([label, value]) => (
                <div key={label} className="grid gap-1 border-b border-divider py-2 last:border-0 sm:grid-cols-[150px_1fr] sm:gap-4">
                  <span className="text-sm text-muted">{label}</span>
                  <span className="break-all font-mono text-xs sm:text-sm">{value || '—'}</span>
                </div>
              ))}
            </Card.Content>
          </Card>

          <Card>
            <Card.Header className="flex flex-row flex-wrap items-center justify-between gap-2">
              <Card.Title>版本更新</Card.Title>
              <Button variant="secondary" size="sm" isDisabled={checking || updating} onPress={() => void checkUpdate()}>
                {checking ? <Loader2 aria-hidden size={14} className="animate-spin" /> : <RefreshCw aria-hidden size={14} />}
                檢查更新
              </Button>
            </Card.Header>
            <Card.Content className="grid gap-4 p-6">
              {!update ? (
                <p className="text-sm text-muted">尚未檢查（點擊右上角「檢查更新」比對 GitHub Releases 最新版本）。</p>
              ) : (
                <>
                  <div className="flex flex-wrap items-center gap-3">
                    <span className="text-sm">目前版本 <span className="font-mono font-medium">{update.currentVersion}</span></span>
                    <span className="text-muted">→</span>
                    <span className="text-sm">最新版本 <span className="font-mono font-medium">{update.latestVersion}</span></span>
                    {update.updateAvailable ? (
                      <Chip variant="primary" size="sm">有新版本</Chip>
                    ) : (
                      <Chip variant="soft" size="sm">已是最新版本</Chip>
                    )}
                  </div>

                  {update.updateAvailable ? (
                    <>
                      {update.publishedAt ? (
                        <p className="text-xs text-muted">發佈時間：{new Date(update.publishedAt).toLocaleString('zh-TW')}</p>
                      ) : null}
                      {update.notes ? (
                        <pre className="max-h-56 overflow-auto whitespace-pre-wrap rounded-lg border border-divider bg-surface-subtle p-3 text-xs">{update.notes}</pre>
                      ) : null}
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          variant="primary"
                          isDisabled={!update.canUpdate || updating || checking}
                          onPress={() => void applyUpdate()}
                        >
                          {updating ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <Download aria-hidden size={16} />}
                          {updating ? '更新中…' : `更新到 ${update.latestVersion}`}
                        </Button>
                        <a
                          href={update.releaseUrl}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex h-9 items-center gap-1 rounded-md border border-divider px-3 text-sm text-muted transition-colors hover:text-foreground"
                        >
                          查看 Release <ExternalLink aria-hidden size={14} />
                        </a>
                      </div>
                      {!update.assetAvailable ? (
                        <p className="flex items-center gap-2 text-xs text-warning">
                          <ShieldAlert aria-hidden size={14} /> 此平台的更新資產不存在。
                        </p>
                      ) : null}
                      {!update.canUpdate && update.assetAvailable ? (
                        <p className="flex items-center gap-2 text-xs text-warning">
                          <ShieldAlert aria-hidden size={14} /> 目前版本（{update.currentVersion}）不支援自動更新，請手動部署。
                        </p>
                      ) : null}
                    </>
                  ) : (
                    <p className="flex items-center gap-2 text-sm text-muted">
                      <CheckCircle2 aria-hidden size={16} className="text-success" />
                      目前執行的是 GitHub Releases 上的最新版本。
                    </p>
                  )}
                </>
              )}
            </Card.Content>
          </Card>
        </>
      ) : null}
    </div>
  )
}
