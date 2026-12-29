'use client'

// 阿里雲各功能頁共用的帳號選擇外殼：載入已啟用帳號並將 accountId 傳給子功能。
import { useEffect, useState, type ReactNode } from 'react'
import { Loader2 } from 'lucide-react'
import { CustomSelect } from '@/components/ui/select'
import { apiFetch, readError, readJson, toastDanger } from '@/lib/api-client'

type Account = { id: number; name: string; enabled: boolean }

export function AliyunFeaturePage({
  title,
  description,
  children,
}: {
  title: string
  description?: string
  children: (accountId: number) => ReactNode
}) {
  const [accounts, setAccounts] = useState<Account[]>([])
  const [selected, setSelected] = useState('')
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    let cancelled = false
    apiFetch('/api/aliyun-accounts')
      .then(async response => response.ok ? readJson<{ accounts?: Account[] }>(response) : { accounts: [] })
      .then(payload => {
        if (cancelled) return
        const enabled = (payload.accounts ?? []).filter(account => account.enabled)
        setAccounts(enabled)
        setSelected(previous => previous || (enabled[0] ? String(enabled[0].id) : ''))
      })
      .catch(error => { if (!cancelled) toastDanger(error instanceof Error ? error.message : '載入阿里雲帳號失敗') })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [])

  if (loading) {
    return <div className="grid min-h-[40vh] place-items-center text-sm text-default-500"><Loader2 className="animate-spin" /></div>
  }

  return (
    <div className="grid gap-5">
      <div>
        <h1 className="text-xl font-semibold">{title}</h1>
        {description ? <p className="mt-1 text-sm text-default-500">{description}</p> : null}
      </div>
      {accounts.length === 0 ? (
        <p className="py-10 text-center text-sm text-muted">請先至「帳號管理 → 阿里雲」新增並啟用帳號。</p>
      ) : (
        <div className="space-y-4">
          <div className="w-72">
            <CustomSelect id="aliyun-feature-account" value={selected}
              options={accounts.map(account => ({ value: String(account.id), label: account.name }))}
              onChange={setSelected} />
          </div>
          {selected ? children(Number(selected)) : null}
        </div>
      )}
    </div>
  )
}
