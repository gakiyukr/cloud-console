// 操作日誌的共用顯示邏輯：動作名稱與 UTC 時間格式，避免各頁顯示不一致。
export const ACTION_LABELS: Record<string, string> = {
  start: "啟動執行個體",
  stop: "停止執行個體",
  reboot: "重啟執行個體",
  terminate: "終止執行個體",
  schedule_start: "排程開機",
  schedule_stop: "排程關機",
  "reboot-ip": "更換公網 IP",
  "open-firewall": "開防火牆",
  "update-firewall": "更新防火牆規則",
  "enable-ipv6": "開通 IPv6",
  machine_remove: "自清單移除機器",
  init_zone: "初始化 WL Zone",
  deploy_wavelength: "部署 Wavelength EC2",
  deploy_regional: "部署一般 EC2",
  deploy_forwarder: "部署 SSH forwarder",
  deploy_lightsail: "部署 Lightsail 執行個體",
  share_link_create: "建立分享連結",
  share_link_delete: "刪除分享連結",
  share_setting_update: "更新分享設定",
  "share-reboot-ip": "訪客更換公網 IP",
  enable_region: "開通 Region",
}

export function actionLabel(action: string): string {
  return ACTION_LABELS[action] || action
}

// 後端 datetime('now') 是 UTC 但不帶時區；補上 Z 再轉本地時間，
// 避免 Safari 解析失敗或把 UTC 當成本地時間而少 8 小時。
export function formatOperationTime(value: string, includeDate = false): string {
  if (!value) return "—"
  const hasZone = /[zZ]$|[+-]\d\d:\d\d$/.test(value)
  const normalized = hasZone ? value : `${value.replace(" ", "T")}Z`
  const date = new Date(normalized)
  if (Number.isNaN(date.getTime())) return value
  return includeDate
    ? date.toLocaleString("zh-TW")
    : date.toLocaleTimeString("zh-TW", { hour: "2-digit", minute: "2-digit" })
}

export function formatOperationDate(value: string): string {
  if (!value) return "—"
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleDateString("zh-TW")
}
