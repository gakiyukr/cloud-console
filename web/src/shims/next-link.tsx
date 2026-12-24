// next/link 的 Vite shim：轉接 react-router-dom Link。
import type { AnchorHTMLAttributes, ReactNode } from 'react'
import { Link as RouterLink } from 'react-router-dom'

type LinkProps = AnchorHTMLAttributes<HTMLAnchorElement> & {
  href: string
  children?: ReactNode
  prefetch?: boolean
  replace?: boolean
  scroll?: boolean
}

export default function Link({ href, children, prefetch, replace, scroll, ...rest }: LinkProps) {
  void prefetch
  void replace
  void scroll
  return <RouterLink to={href} {...rest}>{children}</RouterLink>
}
