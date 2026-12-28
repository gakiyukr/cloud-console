// 阿里雲第二輪元件共用的表單與彈窗原件（沿用 Aliyun.tsx 的樣式約定）。
import { useEffect, type ReactNode } from 'react'

export function ModalShell({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  useEffect(() => {
    function handleKey(event: KeyboardEvent) {
      if (event.key === 'Escape') onClose()
    }
    document.addEventListener('keydown', handleKey)
    return () => document.removeEventListener('keydown', handleKey)
  }, [onClose])

  return (
    <div
      className="fixed inset-0 z-50 grid place-items-center bg-black/40 p-4"
      role="dialog"
      aria-modal="true"
      aria-label={title}
      onMouseDown={event => { if (event.target === event.currentTarget) onClose() }}
    >
      <div className="max-h-[90vh] w-full max-w-2xl overflow-auto rounded-xl border bg-white p-5 shadow-xl dark:bg-zinc-900">
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-lg font-semibold">{title}</h2>
          <button type="button" className="text-sm text-default-500 hover:underline" onClick={onClose}>關閉</button>
        </div>
        {children}
      </div>
    </div>
  )
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="grid gap-1 text-sm">
      <span className="text-default-600">{label}</span>
      {children}
    </label>
  )
}

export const inputClass = 'w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm outline-none focus:border-default-400'

export function PanelHeading({ title, description }: { title: string; description?: string }) {
  return (
    <div className="mb-3">
      <h2 className="text-base font-semibold">{title}</h2>
      {description ? <p className="mt-0.5 text-xs text-default-500">{description}</p> : null}
    </div>
  )
}
