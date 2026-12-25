'use client'

// 匯出 JSON 頁：下載包含明文 AWS/OCI 憑證的遷移檔。
// 僅 owner session 可用；下載後應立即匯入 Go 版並刪除檔案。
import { useState } from "react";
import { Download, Loader2, ShieldAlert } from "lucide-react";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { apiFetch, readError, toastDanger } from "@/lib/api-client";
import { useConfirm } from "@/components/confirm-provider";

export default function ExportPage() {
  const confirm = useConfirm();
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [reencryptKey, setReencryptKey] = useState("");

  async function download() {
    if (!confirmed || busy) return;
    const plaintext = !reencryptKey.trim();
    if (!(await confirm({
      title: "匯出 JSON",
      message: plaintext
        ? "此檔案會包含 AWS Secret Access Key、OCI 私鑰與 OIDC client secret 的明文。確定要下載？"
        : "將使用你填入的金鑰重新加密後匯出，檔案不含明文憑證。確定要下載？",
      confirmLabel: "下載",
      danger: plaintext,
    }))) return;
    setBusy(true);
    try {
      const response = await apiFetch("/api/export", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(reencryptKey.trim() ? { reencrypt_key: reencryptKey.trim() } : {}),
      });
      if (!response.ok) {
        throw new Error(await readError(response));
      }
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
      anchor.href = url;
      anchor.download = `cloud-console-export-${stamp}.json`;
      document.body.appendChild(anchor);
      anchor.click();
      anchor.remove();
      URL.revokeObjectURL(url);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "匯出失敗");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="grid gap-5">
      <div>
        <h1 className="flex items-center gap-2 text-xl font-semibold">
          <Download size={20} /> 匯出 JSON
        </h1>
        <p className="mt-1 text-sm text-default-500">
          將 D1 內的帳號、機器、日誌與憑證匯出，供 Go 版 Cloud Console 匯入。
        </p>
      </div>

      <Card>
        <Card.Content className="grid gap-4 p-5">
          <div className="flex gap-3 rounded-lg border border-warning/40 bg-warning/10 p-4 text-sm">
            <ShieldAlert className="mt-0.5 shrink-0 text-warning" size={18} />
            <div className="grid gap-1">
              <p className="font-medium">此檔案包含明文雲端憑證</p>
              <p className="text-default-600">
                未填「重新加密金鑰」時，JSON 會包含 AWS Secret Access Key、OCI 私鑰與 OIDC client secret。
                請只存放在受控位置，匯入完成後立即刪除；不要提交到 git 或傳到聊天工具。
              </p>
            </div>
          </div>

          <label className="grid gap-1 text-sm">
            <span className="text-default-600">重新加密金鑰（選填，Base64 32 bytes）</span>
            <input
              className="w-full rounded-lg border border-default-200 bg-transparent px-3 py-2 text-sm outline-none focus:border-default-400"
              placeholder="留空＝匯出明文；填入則用此金鑰重新加密，檔案不含明文"
              value={reencryptKey}
              onChange={event => setReencryptKey(event.target.value)}
            />
            <span className="text-xs text-default-500">
              填入後，Go 版部署需使用同一把金鑰；適合直接把舊金鑰汰換掉。
            </span>
          </label>

          <label className="flex items-start gap-2 text-sm">
            <input
              type="checkbox"
              className="mt-1"
              checked={confirmed}
              onChange={event => setConfirmed(event.target.checked)}
            />
            <span>我了解此檔案含敏感憑證，會妥善保管並在匯入後刪除。</span>
          </label>

          <div>
            <Button isDisabled={!confirmed || busy} onPress={download}>
              {busy ? <Loader2 className="animate-spin" size={16} /> : <Download size={16} />}
              {busy ? "匯出中…" : "下載 JSON"}
            </Button>
          </div>
        </Card.Content>
      </Card>
    </div>
  );
}
