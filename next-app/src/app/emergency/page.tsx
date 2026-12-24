// CLI 應急登入確認頁（公開、不需登入）。
// token 由 CLI 放在 URL fragment（#）而非 query，fragment 不會隨 HTTP 請求
// 送到伺服器、不進 Cloudflare 存取日誌；頁面載入後立刻清除網址列的 hash。
// 使用者必須手動點「確認應急登入」才會 POST 消耗 token，避免通訊軟體預覽
// 或安全閘道的 GET 預抓誤觸。
import type { Metadata } from "next";
import { EmergencyConfirm } from "./emergency-confirm";

export const dynamic = "force-dynamic";

export const metadata: Metadata = {
  title: "CLI 應急登入 | Cloud Console",
  referrer: "no-referrer",
  robots: { index: false, follow: false },
};

export default function EmergencyPage() {
  return <EmergencyConfirm />;
}
