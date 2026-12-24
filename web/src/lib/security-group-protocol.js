// EC2 Security Group 規則協定的前端正規化：API 以數字回傳（6/17/1/58），
// 而表單欄位、埠位顯示與送出白名單都以具名協定判斷，未正規化會讓數字協定
// 的規則編輯時遺失埠位。獨立成純模組以便頁面與測試共用同一份對應表。
export const KNOWN_PROTOCOLS = ["-1", "tcp", "udp", "icmp", "icmpv6"];

export function normalizeProtocol(protocol) {
  switch (String(protocol ?? "").trim().toLowerCase()) {
    case "6": return "tcp";
    case "17": return "udp";
    case "1": return "icmp";
    case "58": return "icmpv6";
    case "-1":
    case "all": return "-1";
    default: return String(protocol ?? "").trim().toLowerCase();
  }
}
