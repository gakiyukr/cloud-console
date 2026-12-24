// next/script 的 Vite shim：以動態 script 插入取代 Next 的 Script。
import { useEffect } from 'react'

type ScriptProps = {
  src?: string
  strategy?: string
  children?: string
  [key: string]: unknown
}

export default function Script({ src, children, strategy, ...rest }: ScriptProps) {
  void strategy
  useEffect(() => {
    if (!src) return
    const script = document.createElement('script')
    script.src = src
    script.async = true
    for (const [key, value] of Object.entries(rest)) {
      if (typeof value === 'string') script.setAttribute(key, value)
    }
    document.head.appendChild(script)
    return () => script.remove()
  }, [src])
  if (src || !children) return null
  return null
}
