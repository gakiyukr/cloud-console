import { useCallback, useEffect, useState } from 'react'
import { Link2, Loader2, RefreshCw, ShieldCheck } from 'lucide-react'
import { useParams } from 'react-router-dom'
import { toast } from '@heroui/react/toast'
import { readError, readJson, toastDanger } from '@/lib/api-client'
import { CaptchaWidget } from '@/components/captcha-widget'

type PublicMachine = {
  key: string
  id: number
  name: string
  state?: string | null
  publicIpAddress?: string | null
  cooldownUntil?: number | null
  ociTargetId?: number
}

type CaptchaProvider = { provider: string; name: string; endpoint?: string; siteKey: string }

type PublicShare = {
  link: { name: string; cooldownMinutes: number }
  dailyUsage?: { limit: number; used: number } | null
  captchaEnabled?: boolean
  captchaProviders?: CaptchaProvider[]
  machines: PublicMachine[]
}

type ShareJob = {
  id: string
  status: 'running' | 'success' | 'failure'
  message?: string
  publicIp?: string
  error?: string
}

export default function ShareViewPage() {
  const { token = '' } = useParams<{ token: string }>()
  const [data, setData] = useState<PublicShare | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [captchaProvider, setCaptchaProvider] = useState('')
  const [solvedCaptcha, setSolvedCaptcha] = useState<{ provider: string; token: string } | null>(null)

  const load = useCallback(async () => {
    const response = await fetch(`/api/share/${encodeURIComponent(token)}/machines`, { cache: 'no-store' })
    if (response.status === 404) {
      setError('找不到此分享連結，或連結已被停用。')
      setData(null)
      return
    }
    if (!response.ok) throw new Error(await readError(response))
    setError('')
    setData(await readJson<PublicShare>(response))
  }, [token])

  useEffect(() => {
    let cancelled = false
    load()
      .catch(err => { if (!cancelled) setError(err instanceof Error ? err.message : '載入失敗') })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [load])

  async function rotate(machine: PublicMachine) {
    if (busyKey) return
    if (data?.captchaEnabled && !solvedCaptcha) {
      toastDanger('請先完成人機驗證')
      return
    }
    setBusyKey(machine.key)
    try {
      const response = await fetch(`/api/share/${encodeURIComponent(token)}/rotate`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
        machineKey: machine.key,
        ...(machine.ociTargetId ? { ociTargetId: machine.ociTargetId } : {}),
        ...(data?.captchaEnabled && solvedCaptcha ? {
          captchaToken: solvedCaptcha.token, captchaProvider: solvedCaptcha.provider,
        } : {}),
      }),
      })
      if (!response.ok) throw new Error(await readError(response))
      const { jobId } = await readJson<{ jobId: string }>(response)
      const deadline = Date.now() + 180_000
      while (Date.now() < deadline) {
        await new Promise(resolve => setTimeout(resolve, 2000))
        const jobResp = await fetch(`/api/share/${encodeURIComponent(token)}/job/${encodeURIComponent(jobId)}`, { cache: 'no-store' })
        if (!jobResp.ok) throw new Error(await readError(jobResp))
        const job = await readJson<ShareJob>(jobResp)
        if (job.status === 'success') {
          toast.success(job.publicIp ? `已更換 IP：${job.publicIp}` : '已更換公網 IP')
          setSolvedCaptcha(null)
          await load()
          return
        }
        if (job.status === 'failure') {
          throw new Error(job.error || '更換 IP 失敗')
        }
      }
      throw new Error('更換 IP 逾時，請重新整理確認')
    } catch (err) {
      toastDanger(err instanceof Error ? err.message : '更換 IP 失敗')
      setSolvedCaptcha(null)
      await load().catch(() => undefined)
    } finally {
      setBusyKey(null)
    }
  }

  if (loading) {
    return <div className="grid min-h-dvh place-items-center"><Loader2 className="animate-spin" /></div>
  }
  if (error || !data) {
    return (
      <div className="grid min-h-dvh place-items-center p-6">
        <div className="max-w-md rounded-xl border p-6 text-center">
          <Link2 className="mx-auto text-default-400" />
          <h1 className="mt-3 text-lg font-semibold">分享連結無法使用</h1>
          <p className="mt-2 text-sm text-default-500">{error || '連結不存在。'}</p>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-dvh bg-default-50 px-4 py-10">
      <div className="mx-auto grid max-w-3xl gap-5">
        <div className="text-center">
          <div className="mx-auto grid size-12 place-items-center rounded-xl bg-black text-white">
            <ShieldCheck size={22} />
          </div>
          <h1 className="mt-3 text-xl font-semibold">{data.link.name}</h1>
          <p className="mt-1 text-sm text-default-500">選擇機器即可更換公網 IP；冷卻 {data.link.cooldownMinutes} 分鐘。</p>
          {data.dailyUsage && (
            <p className="mt-1 text-xs text-default-500">
              今日已使用 {data.dailyUsage.used} / {data.dailyUsage.limit} 次
            </p>
          )}
          {data.captchaEnabled && (data.captchaProviders?.length ?? 0) > 0 && (
            <div className="mt-4 rounded-xl border bg-white p-4">
              {data.captchaProviders!.length > 1 && (
                <div className="mb-2 flex flex-wrap justify-center gap-2 text-xs">
                  {data.captchaProviders!.map(item => (
                    <button key={item.provider} type="button"
                      className={item.provider === (captchaProvider || data.captchaProviders![0].provider) ? 'font-semibold underline' : 'text-default-500'}
                      onClick={() => { setCaptchaProvider(item.provider); setSolvedCaptcha(null) }}>
                      {item.name}
                    </button>
                  ))}
                </div>
              )}
              <CaptchaWidget
                provider={data.captchaProviders!.find(item => item.provider === (captchaProvider || data.captchaProviders![0].provider))!}
                onSolve={token => setSolvedCaptcha({ provider: captchaProvider || data.captchaProviders![0].provider, token })}
                onReset={() => setSolvedCaptcha(null)}
              />
              {solvedCaptcha && <p className="mt-1 text-center text-xs text-success-600">驗證完成</p>}
            </div>
          )}
        </div>

        <div className="grid gap-3">
          {data.machines.length === 0 ? (
            <div className="rounded-xl border bg-white p-6 text-center text-sm text-default-500 dark:bg-zinc-900">
              此連結尚未綁定機器。
            </div>
          ) : data.machines.map(machine => {
            const cooldown = machine.cooldownUntil && machine.cooldownUntil > Date.now()
            const running = busyKey === machine.key
            return (
              <div key={machine.key} className="flex flex-wrap items-center justify-between gap-4 rounded-xl border bg-white p-4 dark:bg-zinc-900">
                <div>
                  <p className="font-medium">{machine.name}</p>
                  <p className="text-xs text-default-500">
                    {machine.state || '未知'} · {machine.publicIpAddress || '無公網 IP'}
                  </p>
                  {cooldown && (
                    <p className="mt-1 text-xs text-warning">
                      冷卻中，至 {new Date(machine.cooldownUntil!).toLocaleTimeString()}
                    </p>
                  )}
                </div>
                <button
                  className="inline-flex items-center gap-2 rounded-lg bg-black px-4 py-2 text-sm font-medium text-white disabled:cursor-not-allowed disabled:opacity-50"
                  disabled={running || Boolean(cooldown)}
                  onClick={() => rotate(machine)}
                >
                  {running ? <Loader2 className="animate-spin" size={16} /> : <RefreshCw size={16} />}
                  {running ? '更換中…' : '一鍵換 IP'}
                </button>
              </div>
            )
          })}
        </div>
        <p className="text-center text-xs text-default-400">Cloud Console · 公開分享頁</p>
      </div>
    </div>
  )
}
