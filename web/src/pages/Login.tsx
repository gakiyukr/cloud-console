'use client'

// 純 SSO 登入頁：只有「使用 SSO 登入」按鈕，不提供帳密表單、註冊或應急登入
// 入口。callback 失敗一律回到這裡（/login?login_error=<固定錯誤碼>），
// 顯示友善訊息後使用者可再點一次 SSO；頁面本身不自動跳轉（避免把錯誤頁
// 變成無限導向啟動端點的迴圈）。
import { Suspense, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { CloudCog, Loader2, LogIn, ShieldCheck } from "lucide-react";
import { Button } from "@heroui/react/button";
import { sanitizeNext } from "@/lib/sanitize-next.js";

const ERROR_MESSAGES: Record<string, string> = {
  configuration: "伺服器尚未完成 SSO 設定。",
  sso_disabled: "SSO 目前已停用，請使用伺服器 CLI 應急登入修復設定。",
  idp_error: "登入流程被 IdP 中止，請再試一次。",
  access_denied: "IdP 拒絕了本次登入（可能取消授權或帳號不符）。",
  login_required: "IdP 要求重新登入，請再試一次。",
  state_mismatch: "登入流程已逾時或狀態不符，請重新登入。",
  oidc_failed: "登入驗證失敗，請再試一次；若持續失敗請以 CLI 應急登入檢查設定。",
  verification_failed: "登入驗證失敗，請再試一次。",
  owner_mismatch: "此帳號與主控台綁定的擁有者身分不符。",
  email_unverified: "此帳號的 Email 尚未通過 IdP 驗證，無法登入。",
  email_not_allowed: "此帳號未獲授權使用本主控台。",
};

function SignInContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const [isRedirecting, setIsRedirecting] = useState(false);

  const rawCode = searchParams.get("login_error") || searchParams.get("error") || "";
  const errorMessage = rawCode ? (ERROR_MESSAGES[rawCode] || "登入失敗，請再試一次。") : "";
  const nextPath = sanitizeNext(searchParams.get("next"));
  const startUrl = nextPath === "/"
    ? "/api/auth/oidc/start"
    : `/api/auth/oidc/start?next=${encodeURIComponent(nextPath)}`;

  function startLogin() {
    if (isRedirecting) return;
    setIsRedirecting(true);
    // 必須整頁導向：啟動端點會 302 至外部 IdP，router.push 不適用
    window.location.href = startUrl;
  }

  function clearError() {
    router.replace("/login");
  }

  return (
    <div className="grid min-h-dvh lg:grid-cols-2">
      {/* 左側品牌面板：與主控台側邊欄同一套外觀語彙 */}
      <div className="relative hidden flex-col justify-between overflow-hidden bg-zinc-950 p-10 text-white lg:flex">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-40"
          style={{
            background:
              "radial-gradient(48rem 24rem at 20% -10%, rgba(255,255,255,0.16), transparent 60%), radial-gradient(40rem 20rem at 110% 110%, rgba(255,255,255,0.08), transparent 60%)",
          }}
        />
        <div className="relative z-10 flex items-center gap-3">
          <span className="grid size-10 place-items-center rounded-lg bg-white/10 backdrop-blur">
            <CloudCog aria-hidden="true" size={22} />
          </span>
          <div>
            <p className="text-lg font-semibold">Cloud Console</p>
            <p className="text-xs text-white/60">雲端基礎設施管理</p>
          </div>
        </div>
        <div className="relative z-10 grid gap-6">
          {[
            { title: "EC2 電源管理", detail: "機器總覽即時狀態，一鍵啟動／關閉受管執行個體" },
            { title: "Wavelength 部署", detail: "初始化 Zone 資源，部署 WL EC2 與 SSH forwarder" },
            { title: "憑證集中保管", detail: "AWS 帳號金鑰加密存放於伺服器資料庫，部署時自動套用" },
          ].map(item => (
            <div key={item.title} className="flex gap-3">
              <span aria-hidden="true" className="mt-2 size-1.5 shrink-0 rounded-full bg-white/50" />
              <div>
                <p className="text-sm font-medium">{item.title}</p>
                <p className="text-sm text-white/60">{item.detail}</p>
              </div>
            </div>
          ))}
        </div>
        <p className="relative z-10 text-xs text-white/40">部署、電源與憑證，集中在一個主控台。</p>
      </div>

      {/* 右側登入卡：僅 SSO，一個按鈕 */}
      <main className="grid place-items-center px-6 py-12">
        <div className="grid w-full max-w-sm gap-6">
          <div className="grid gap-2 text-center">
            <span className="mx-auto grid size-12 place-items-center rounded-xl bg-accent text-accent-foreground lg:hidden">
              <CloudCog aria-hidden="true" size={24} />
            </span>
            <h1 className="text-2xl font-semibold tracking-tight">登入 Cloud Console</h1>
            <p className="text-balance text-sm text-muted">透過 SSO 驗證身分以繼續</p>
          </div>
          {errorMessage ? (
            <button
              type="button"
              onClick={clearError}
              className="rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-left text-sm text-danger"
            >
              {errorMessage}
            </button>
          ) : null}
          <Button className="w-full" size="lg" isDisabled={isRedirecting} onPress={startLogin}>
            {isRedirecting ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <LogIn aria-hidden size={16} />}
            使用 SSO 登入
          </Button>
          <p className="flex items-center justify-center gap-1.5 text-center text-xs text-muted">
            <ShieldCheck aria-hidden="true" size={14} />
            僅允許擁有者帳號登入；應急入口僅限伺服器 CLI
          </p>
        </div>
      </main>
    </div>
  );
}

export default function LoginPage() {
  return (
    <Suspense>
      <SignInContent />
    </Suspense>
  );
}
