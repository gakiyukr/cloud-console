'use client'

// 應急登入確認卡的互動層：只保存 token 於記憶體，不寫 localStorage、
// 不顯示於畫面、不送往第三方；成功後整頁導回 `/`。
import { useEffect, useState } from "react";
import { AlertTriangle, KeyRound, Loader2, ShieldCheck } from "lucide-react";
import { Button } from "@heroui/react/button";

export function EmergencyConfirm() {
  const [token, setToken] = useState("");
  const [manualToken, setManualToken] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);

  useEffect(() => {
    // token 置於 fragment：讀出後立即從網址列移除，避免留在瀏覽器歷史或同步紀錄
    const fromHash = window.location.hash.startsWith("#")
      ? window.location.hash.slice(1)
      : "";
    if (fromHash) {
      // 網址列屬外部系統：先同步清除 hash，再把讀到的值排入 microtask 更新 state，
      // 避免在 effect body 同步 setState 造成連鎖 render（react-hooks 規則）。
      window.history.replaceState(null, "", window.location.pathname);
      queueMicrotask(() => setToken(fromHash));
    }
  }, []);

  // 手動輸入可能是整條連結（placeholder 教學）或純 token；只取 # 之後的片段。
  function extractManualToken(value: string): string {
    const trimmed = value.trim();
    const hashIndex = trimmed.lastIndexOf("#");
    return hashIndex >= 0 ? trimmed.slice(hashIndex + 1).trim() : trimmed;
  }

  const effectiveToken = token || extractManualToken(manualToken);

  async function confirmLogin() {
    if (submitting || done || !effectiveToken) {
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      const response = await fetch("/api/auth/emergency", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin",
        body: JSON.stringify({ token: effectiveToken }),
      });
      const payload = await response.json().catch(() => ({})) as { error?: string };
      if (!response.ok) {
        setError(payload.error || "應急登入失敗");
        return;
      }
      setDone(true);
      window.location.replace("/");
    } catch {
      setError("無法連線伺服器，請稍後再試");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <main className="grid min-h-dvh place-items-center bg-zinc-950 px-6 py-12 text-white">
      <div className="w-full max-w-md">
        <div className="mb-6 flex items-center gap-3">
          <span className="grid size-11 place-items-center rounded-xl bg-white/10">
            <KeyRound aria-hidden="true" size={22} />
          </span>
          <div>
            <p className="text-lg font-semibold">CLI 應急登入</p>
            <p className="text-xs text-white/50">僅供伺服器擁有者在 SSO 故障時使用</p>
          </div>
        </div>

        <div className="rounded-xl border border-white/10 bg-white/5 p-5">
          {error ? (
            <div className="mb-4 flex gap-2 rounded-lg border border-red-400/30 bg-red-400/10 p-3 text-sm text-red-200">
              <AlertTriangle aria-hidden="true" className="mt-0.5 shrink-0" size={16} />
              {error}
            </div>
          ) : null}

          {!token ? (
            <div className="mb-4 grid gap-2">
              <label htmlFor="emergency-token" className="text-xs text-white/60">
                貼上 CLI 輸出的連結或 token
              </label>
              <input
                id="emergency-token"
                value={manualToken}
                onChange={event => setManualToken(event.target.value)}
                autoComplete="off"
                spellCheck={false}
                placeholder="https://…/emergency#… 或 token"
                className="h-10 w-full rounded-lg border border-white/15 bg-black/30 px-3 text-sm outline-none focus:border-white/40"
              />
            </div>
          ) : null}

          <p className="mb-4 text-sm leading-6 text-white/70">
            此工作階段有效期 2 小時，登入方式會標記為「應急登入」，
            不會修改已鎖定的 <code className="rounded bg-white/10 px-1">owner_sub</code>。
            修復 SSO 設定後，建議登出並改用 SSO 登入。
          </p>

          <Button
            className="w-full"
            size="lg"
            isDisabled={submitting || done || !effectiveToken}
            onPress={confirmLogin}
          >
            {submitting || done
              ? <Loader2 aria-hidden size={16} className="animate-spin" />
              : <ShieldCheck aria-hidden size={16} />}
            確認應急登入
          </Button>

          <p className="mt-3 text-center text-xs text-white/40">
            不會自動登入：需由上方的按鈕確認，防止連結預覽誤觸。
          </p>
        </div>
      </div>
    </main>
  );
}
