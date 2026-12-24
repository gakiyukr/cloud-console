// CLI 應急登入消耗頁：token 放在 URL fragment，不會送到伺服器日誌。
import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'

export default function EmergencyPage() {
  const navigate = useNavigate()
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)

  useEffect(() => {
    const raw = window.location.hash.replace(/^#/, '')
    if (raw) {
      setToken(raw)
      // 讀取後立即清除網址列，避免截圖／歷史紀錄留下 token。
      history.replaceState(null, '', window.location.pathname)
    }
  }, [])

  async function confirm() {
    if (!token || pending) return
    setPending(true)
    setError('')
    try {
      const response = await fetch('/api/auth/emergency', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ token }),
      })
      const payload = await response.json().catch(() => ({})) as { error?: string }
      if (!response.ok) {
        setError(payload.error || '應急登入失敗')
        return
      }
      navigate('/ec2', { replace: true })
    } catch {
      setError('應急登入失敗，請稍後再試')
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="grid min-h-dvh place-items-center p-6">
      <div className="w-full max-w-md rounded-xl border p-6">
        <h1 className="text-lg font-semibold">CLI 應急登入</h1>
        <p className="mt-2 text-sm text-default-500">
          {token ? '連結已讀取。確認後將建立 2 小時的應急 session。' : '此頁需要由 CLI 產生的應急連結開啟。'}
        </p>
        {error && <p className="mt-3 text-sm text-danger">{error}</p>}
        <button
          className="mt-5 w-full rounded-lg bg-black px-4 py-2 text-sm font-medium text-white disabled:opacity-50"
          disabled={!token || pending}
          onClick={confirm}
        >
          {pending ? '登入中…' : '確認登入'}
        </button>
      </div>
    </div>
  )
}
