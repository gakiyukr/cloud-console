"use client";

import { Button } from "@heroui/react/button";
import {
  Activity,
  ChevronDown,
  Cloud,
  CloudCog,
  Cpu,
  Download,
  Globe2,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Menu,
  MonitorCog,
  Network,
  Plus,
  ScrollText,
  Server,
  Shield,
  Settings,
  TerminalSquare,
  Share2,
  Users,
  X,
  Zap,
} from "lucide-react";
import Link from "next/link";
import { apiFetch, clearCsrfToken, primeCsrfToken, readJson } from "@/lib/api-client";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useState, type ReactNode } from "react";

interface NavItem {
  href: string
  label: string
  icon: typeof Cloud
}

interface NavGroup {
  id: string
  label: string
  items: NavItem[]
}

/** 二級導覽：依雲平台分組；總覽跨雲，維持獨立入口。 */
const NAV_GROUPS: NavGroup[] = [
  {
    id: "aws",
    label: "AWS",
    items: [
      { href: "/aws/ec2", label: "EC2", icon: Server },
      { href: "/aws/lightsail", label: "Lightsail", icon: Zap },
      { href: "/aws/security-groups", label: "防火牆", icon: Shield },
      { href: "/aws/cli", label: "AWS CLI", icon: TerminalSquare },
    ],
  },
  {
    id: "oracle",
    label: "Oracle Cloud",
    items: [
      { href: "/oci/instances", label: "執行個體", icon: Cpu },
      { href: "/oci/network", label: "虛擬網路", icon: Network },
      { href: "/oci/tenant", label: "租戶與 IAM", icon: Users },
      { href: "/oci/observability", label: "監控與成本", icon: Activity },
      { href: "/oci/reserved-ips", label: "保留 IP", icon: Globe2 },
    ],
  },
  {
    id: "aliyun",
    label: "阿里雲",
    items: [
      { href: "/aliyun/ecs", label: "ECS", icon: Server },
      { href: "/aliyun/ecs/create", label: "ECS 建機", icon: Plus },
      { href: "/aliyun/ecs/resources", label: "ECS 資源", icon: Server },
      { href: "/aliyun/swas", label: "SWAS 輕量", icon: CloudCog },
      { href: "/aliyun/network", label: "網路資源", icon: Network },
      { href: "/aliyun/orchestration", label: "編排與整合", icon: Zap },
      { href: "/aliyun/audit", label: "隱形扣費體檢", icon: Shield },
      { href: "/aliyun/health", label: "帳號與費用", icon: Activity },
    ],
  },
  {
    id: "admin",
    label: "管理",
    items: [
      { href: "/logs", label: "操作日誌", icon: ScrollText },
      { href: "/accounts", label: "帳號管理", icon: KeyRound },
      { href: "/export", label: "匯出 JSON", icon: Download },
      { href: "/share", label: "分享連結", icon: Share2 },
      { href: "/settings", label: "設定", icon: Settings },
      { href: "/system", label: "系統", icon: MonitorCog },
    ],
  },
];

function isCurrentPath(pathname: string, href: string): boolean {
  return href === "/" ? pathname === href : pathname === href || pathname.startsWith(`${href}/`);
}

/** 以最長前綴挑出目前應高亮的側欄項目，避免 /aliyun/ecs 與 /aliyun/ecs/create 同時亮起。 */
function activeNavHref(pathname: string): string | null {
  let best: string | null = null;
  for (const group of NAV_GROUPS) {
    for (const item of group.items) {
      if (isCurrentPath(pathname, item.href) && (!best || item.href.length > best.length)) {
        best = item.href;
      }
    }
  }
  return best;
}

export function AppShell({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const activeHref = activeNavHref(pathname);
  const router = useRouter();
  // 側欄使用者資訊：查詢 /api/session 帶出登入 email 與登入方式
  const [userEmail, setUserEmail] = useState<string | null>(null);
  const [authMethod, setAuthMethod] = useState<"sso" | "emergency" | null>(null);
  const [loggingOut, setLoggingOut] = useState(false);
  // 二級選單展開狀態：預設全開，可個別收起（純前端，不持久化）
  const [openGroups, setOpenGroups] = useState<Record<string, boolean>>({
    aws: true,
    oracle: true,
    admin: true,
  });

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const response = await apiFetch("/api/session");
        if (!response.ok) return;
        const payload = await readJson<{
          authenticated?: boolean
          user?: { email: string } | null
          auth_method?: "sso" | "emergency"
          csrf_token?: string
        }>(response);
        if (!cancelled && payload.authenticated) {
          setUserEmail(payload.user?.email || null);
          setAuthMethod(payload.auth_method || "sso");
          primeCsrfToken(payload.csrf_token);
        }
      } catch {
        // session 查詢失敗不影響導覽
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);
  const [mobileOpen, setMobileOpen] = useState(false);

  function toggleGroup(id: string) {
    setOpenGroups(previous => ({ ...previous, [id]: !(previous[id] ?? true) }));
  }

  return (
    <div className="min-h-screen bg-background">
      {mobileOpen && (
        <button
          aria-label="關閉導覽選單"
          className="fixed inset-0 z-30 bg-black/35 lg:hidden"
          onClick={() => setMobileOpen(false)}
        />
      )}

      <aside
        className={`fixed inset-y-0 left-0 z-40 flex w-64 flex-col border-r border-divider bg-surface transition-transform duration-200 lg:translate-x-0 ${
          mobileOpen ? "translate-x-0" : "-translate-x-full"
        }`}
      >
        <div className="flex h-16 items-center gap-3 border-b border-divider px-5">
          <span className="grid size-9 place-items-center rounded-lg bg-accent text-accent-foreground">
            <CloudCog aria-hidden="true" size={20} />
          </span>
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-semibold">Cloud Console</p>
            <p className="text-xs text-muted">多雲基礎設施主控台</p>
          </div>
          <Button
            aria-label="關閉導覽選單"
            className="lg:hidden"
            isIconOnly
            size="sm"
            variant="ghost"
            onPress={() => setMobileOpen(false)}
          >
            <X aria-hidden="true" size={18} />
          </Button>
        </div>

        <nav aria-label="主要導覽" className="flex-1 space-y-1 overflow-y-auto p-3">
          <Link
            href="/"
            aria-current={pathname === "/" ? "page" : undefined}
            className={`flex h-10 items-center gap-3 rounded-lg px-3 text-sm font-medium transition-colors ${
              pathname === "/"
                ? "bg-accent-soft text-accent-soft-foreground"
                : "text-muted hover:bg-default hover:text-foreground"
            }`}
            onClick={() => setMobileOpen(false)}
          >
            <LayoutDashboard aria-hidden="true" size={18} />
            總覽
          </Link>

          {NAV_GROUPS.map(group => {
            const groupActive = group.items.some(item => item.href === activeHref);
            const open = openGroups[group.id] ?? true;
            return (
              <div key={group.id} className="pt-1">
                <button
                  type="button"
                  aria-expanded={open}
                  aria-controls={`nav-group-${group.id}`}
                  className={`flex h-9 w-full items-center gap-2 rounded-lg px-3 text-xs font-semibold uppercase tracking-wider transition-colors hover:bg-default ${
                    groupActive ? "text-foreground" : "text-muted"
                  }`}
                  onClick={() => toggleGroup(group.id)}
                >
                  <span className="flex-1 text-left">{group.label}</span>
                  <ChevronDown
                    aria-hidden="true"
                    size={14}
                    className={`transition-transform ${open ? "rotate-180" : ""}`}
                  />
                </button>

                {open ? (
                  <div id={`nav-group-${group.id}`} className="mt-1 space-y-1 border-l border-divider pl-3 ml-3">
                    {group.items.map(({ href, label, icon: Icon }) => {
                      const active = href === activeHref;
                      return (
                        <Link
                          key={href}
                          href={href}
                          aria-current={active ? "page" : undefined}
                          className={`flex h-9 items-center gap-3 rounded-lg px-3 text-sm font-medium transition-colors ${
                            active
                              ? "bg-accent-soft text-accent-soft-foreground"
                              : "text-muted hover:bg-default hover:text-foreground"
                          }`}
                          onClick={() => setMobileOpen(false)}
                        >
                          <Icon aria-hidden="true" size={16} />
                          {label}
                        </Link>
                      );
                    })}
                  </div>
                ) : null}
              </div>
            );
          })}
        </nav>

        <div className="border-t border-divider p-3">
          <div className="flex items-center gap-3 rounded-lg px-2 py-2">
            <span className="grid size-9 place-items-center rounded-full bg-default text-sm font-semibold">
              {userEmail ? userEmail.slice(0, 1).toUpperCase() : "?"}
            </span>
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-medium">{userEmail || "SSO 使用者"}</p>
              <p className="truncate text-xs text-muted">
                {authMethod === "emergency" ? "CLI 應急登入" : userEmail ? "SSO 已登入" : "尚未連接 session"}
              </p>
            </div>
            <Button
              aria-label="登出"
              isIconOnly
              size="sm"
              variant="ghost"
              isDisabled={loggingOut}
              onPress={async () => {
                if (loggingOut) return;
                setLoggingOut(true);
                try {
                  await apiFetch("/api/logout", { method: "POST" });
                } catch {
                  // 登出請求失敗仍清除本地狀態並回登入頁
                } finally {
                  clearCsrfToken();
                  router.replace("/login");
                }
              }}
            >
              <LogOut aria-hidden="true" size={16} />
            </Button>
          </div>
        </div>
      </aside>

      <div className="lg:pl-64">
        <header className="sticky top-0 z-20 flex h-16 items-center border-b border-divider bg-background/90 px-4 backdrop-blur-md sm:px-6 lg:px-8">
          <Button
            aria-label="開啟導覽選單"
            className="mr-3 lg:hidden"
            isIconOnly
            size="sm"
            variant="ghost"
            onPress={() => setMobileOpen(true)}
          >
            <Menu aria-hidden="true" size={20} />
          </Button>
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm text-muted">Cloud Console</p>
          </div>
          <span className="text-xs text-muted">生產環境</span>
        </header>

        <main className="mx-auto w-full max-w-[1600px] px-4 py-6 sm:px-6 lg:px-8 lg:py-8">
          {authMethod === "emergency" ? (
            <div className="mb-5 flex flex-wrap items-center gap-2 rounded-lg border border-danger/40 bg-danger/10 px-4 py-3 text-sm text-danger">
              <KeyRound aria-hidden="true" size={16} />
              目前為 CLI 應急登入工作階段（2 小時有效）。修復 SSO 後建議登出並改用 SSO 登入。
            </div>
          ) : null}
          {children}
        </main>
      </div>
    </div>
  );
}
