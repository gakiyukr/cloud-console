'use client'

// 阿里雲 ECS 機器管理：實例列表與電源操作（實例分頁）＋ CDT 流量守護（守護分頁）。
import Link from 'next/link'
import { usePathname } from 'next/navigation'
import { AliyunEcsMachines } from '@/components/aliyun-ecs-machines'
import { AliyunGuardPanel } from '@/components/aliyun-guard-panel'

const TABS = [
  { id: 'instances', href: '/aliyun/ecs', label: '實例' },
  { id: 'guard', href: '/aliyun/ecs/guard', label: '守護' },
] as const

export default function AliyunEcsPage() {
  const pathname = usePathname()
  const active = pathname?.startsWith('/aliyun/ecs/guard') ? 'guard' : 'instances'

  return (
    <div className="flex w-full flex-col gap-4">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">ECS</h1>
        <p className="text-sm text-muted">管理阿里雲 ECS 執行個體的電源狀態，並以守護監控 CDT 流量與自動止損</p>
      </div>

      <div className="flex gap-1 border-b border-default-200">
        {TABS.map(tab => (
          <Link
            key={tab.id}
            href={tab.href}
            className={`-mb-px border-b-2 px-4 py-2 text-sm transition-colors ${
              active === tab.id
                ? 'border-[var(--accent)] font-medium text-foreground'
                : 'border-transparent text-muted hover:text-foreground'
            }`}
          >
            {tab.label}
          </Link>
        ))}
      </div>

      {active === 'guard' ? <AliyunGuardPanel /> : <AliyunEcsMachines />}
    </div>
  )
}
