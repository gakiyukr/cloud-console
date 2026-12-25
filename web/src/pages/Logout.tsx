import { LogIn, ShieldCheck } from 'lucide-react'
import { Button } from '@heroui/react/button'
import { Link } from 'react-router-dom'

export default function LogoutPage() {
  return (
    <div className="grid min-h-dvh place-items-center bg-default-50 px-6 py-12">
      <div className="grid w-full max-w-sm gap-6 text-center">
        <span className="mx-auto grid size-12 place-items-center rounded-xl bg-default-100 text-default-600">
          <ShieldCheck size={24} />
        </span>
        <div className="grid gap-2">
          <h1 className="text-2xl font-semibold tracking-tight">已登出</h1>
          <p className="text-sm text-default-500">工作階段已結束。需要繼續操作時請重新登入。</p>
        </div>
        <Button className="w-full" size="lg" onPress={() => { window.location.href = '/api/auth/oidc/start' }}>
          <LogIn size={16} /> 使用 SSO 重新登入
        </Button>
        <Link to="/auth-error" className="text-xs text-default-500 underline">登入發生問題？</Link>
      </div>
    </div>
  )
}
