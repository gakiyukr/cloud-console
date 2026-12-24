// next/navigation 的 Vite shim：以 react-router-dom 對應 usePathname/useRouter/useSearchParams。
import { useLocation, useNavigate, useSearchParams as useRouterSearchParams } from 'react-router-dom'

export function usePathname(): string {
  return useLocation().pathname
}

export function useRouter() {
  const navigate = useNavigate()
  return {
    push: (url: string) => navigate(url),
    replace: (url: string) => navigate(url, { replace: true }),
    back: () => navigate(-1),
    forward: () => navigate(1),
    refresh: () => window.location.reload(),
    prefetch: () => undefined,
  }
}

export function useSearchParams(): URLSearchParams {
  const [params] = useRouterSearchParams()
  return params
}

export function redirect(url: string): never {
  window.location.href = url
  throw new Error('redirect')
}
