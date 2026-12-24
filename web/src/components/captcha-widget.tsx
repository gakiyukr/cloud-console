import { useEffect, useRef } from 'react'

type Provider = { provider: string; name: string; endpoint?: string; siteKey: string }

type WindowWithCaptcha = Window & {
  turnstile?: { render: (el: HTMLElement, options: Record<string, unknown>) => string; reset: (id?: string) => void }
  hcaptcha?: { render: (el: HTMLElement, options: Record<string, unknown>) => string; reset: (id?: string) => void }
}

let turnstileLoading: Promise<void> | null = null
let hcaptchaLoading: Promise<void> | null = null
let capLoading: Promise<void> | null = null

function loadScript(src: string, existing: () => Promise<void> | null, set: (p: Promise<void>) => void) {
  const current = existing()
  if (current) return current
  const promise = new Promise<void>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = src
    script.async = true
    script.onload = () => resolve()
    script.onerror = () => reject(new Error('無法載入人機驗證腳本'))
    document.head.appendChild(script)
  })
  set(promise)
  return promise
}

export function CaptchaWidget({ provider, onSolve, onReset }: { provider: Provider; onSolve: (token: string) => void; onReset: () => void }) {
  const hostRef = useRef<HTMLDivElement | null>(null)
  const solveRef = useRef(onSolve)
  const resetRef = useRef(onReset)
  solveRef.current = onSolve
  resetRef.current = onReset

  useEffect(() => {
    const host = hostRef.current
    if (!host) return
    host.innerHTML = ''
    let cancelled = false
    let widgetId: string | null = null

    if (provider.provider === 'cap') {
      const endpoint = (provider.endpoint || '').replace(/\/+$/, '')
      loadScript('https://cdn.jsdelivr.net/npm/cap-widget@latest', () => capLoading, p => { capLoading = p })
        .then(() => {
          if (cancelled || !host) return
          const widget = document.createElement('cap-widget')
          widget.setAttribute('endpoint', endpoint)
          widget.setAttribute('site-key', provider.siteKey)
          widget.setAttribute('sitekey', provider.siteKey)
          widget.setAttribute('data-cap-api-endpoint', `${endpoint}/${provider.siteKey}/`)
          widget.setAttribute('data-cap-i18n-initial-state', '確認你是真人')
          widget.setAttribute('data-cap-i18n-verifying-label', '正在驗證…')
          widget.setAttribute('data-cap-i18n-solved-label', '你是真人')
          widget.setAttribute('data-cap-i18n-error-label', '驗證失敗，請重試')
          const handleSolve = (event: Event) => {
            const token = (event as CustomEvent<{ token?: string }>).detail?.token
            if (token) solveRef.current(token)
          }
          widget.addEventListener('solve', handleSolve)
          widget.addEventListener('reset', () => resetRef.current())
          widget.addEventListener('error', () => resetRef.current())
          host.appendChild(widget)
        })
        .catch(() => resetRef.current())
    } else if (provider.provider === 'turnstile') {
      loadScript('https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit', () => turnstileLoading, p => { turnstileLoading = p })
        .then(() => {
          const turnstile = (window as WindowWithCaptcha).turnstile
          if (cancelled || !host || !turnstile) return
          widgetId = turnstile.render(host, {
            sitekey: provider.siteKey,
            callback: (token: string) => solveRef.current(token),
            'expired-callback': () => resetRef.current(),
            'error-callback': () => resetRef.current(),
          })
        })
        .catch(() => resetRef.current())
    } else if (provider.provider === 'hcaptcha') {
      loadScript('https://js.hcaptcha.com/1/api.js?render=explicit', () => hcaptchaLoading, p => { hcaptchaLoading = p })
        .then(() => {
          const hcaptcha = (window as WindowWithCaptcha).hcaptcha
          if (cancelled || !host || !hcaptcha) return
          widgetId = hcaptcha.render(host, {
            sitekey: provider.siteKey,
            callback: (token: string) => solveRef.current(token),
            'expired-callback': () => resetRef.current(),
            'error-callback': () => resetRef.current(),
          })
        })
        .catch(() => resetRef.current())
    }

    return () => {
      cancelled = true
      if (widgetId) {
        const api = provider.provider === 'turnstile' ? (window as WindowWithCaptcha).turnstile : (window as WindowWithCaptcha).hcaptcha
        try { api?.reset(widgetId) } catch { /* 忽略重置失敗 */ }
      }
      host.innerHTML = ''
    }
  }, [provider.provider, provider.siteKey, provider.endpoint])

  return <div ref={hostRef} className="flex min-h-[72px] items-center justify-center" />
}
