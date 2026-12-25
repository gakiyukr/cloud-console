// 受保護路由的客戶端守衛：先向 /api/session 確認登入，再渲染 console。
import { useEffect, useState, type ReactNode } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'

export function ConsoleGuard({ children }: { children: ReactNode }) {
  const navigate = useNavigate()
  const location = useLocation()
  const [ready, setReady] = useState(false)

  useEffect(() => {
    let cancelled = false
    ;(async () => {
      try {
        const response = await fetch('/api/session', { credentials: 'same-origin', cache: 'no-store' })
        const payload = await response.json() as { authenticated?: boolean }
        if (cancelled) return
        if (!payload.authenticated) {
          const next = encodeURIComponent(location.pathname + location.search)
          navigate(`/auth-error?next=${next}`, { replace: true })
          return
        }
        setReady(true)
      } catch {
        if (!cancelled) navigate('/auth-error', { replace: true })
      }
    })()
    return () => { cancelled = true }
  }, [location.pathname, location.search, navigate])

  if (!ready) {
    return (
      <div className="grid min-h-dvh place-items-center text-sm text-default-500">
        正在確認登入狀態…
      </div>
    )
  }
  return <>{children}</>
}
