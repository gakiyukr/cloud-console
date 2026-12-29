# Cloud Console（Go 版，M2）

`go` 分支的 Cloud Console：把原本的 Next.js/Cloudflare Worker 控制台改寫為 **Go 單 binary + SQLite + 內嵌 React SPA**，並在 M2 把阿里雲 ECS/CDT 守護與 Telegram Bot 併入同一個進程。`main` 分支保留原本的 TypeScript/Worker 版，可隨時回滾；`next-app/` 為舊版原始碼參考。

## M2 功能

- **認證**：authentik OIDC（Authorization Code + PKCE S256 + nonce + state 單次消費）、伺服器端 session（DB 只存 SHA-256）、CSRF 同步器 token、Origin 檢查、CLI 一次性應急登入。
- **帳號**：AWS 與 OCI 帳號 CRUD，憑證以 AES-256-GCM 加密存 SQLite；AAD 沿用舊版 `aws-console-credentials:v1` / `oci-console-credentials:v1`，可直接解密既有 D1 密文。SSO（OIDC）設定可在 UI 編輯、測試 discovery／JWKS／client 認證並清除 `owner_sub` 鎖定；代理池支援 HTTP／HTTPS／SOCKS5 管理、連線測試（出口 IP／延遲）與帳號綁定（AWS／OCI SDK 請求皆實際套用）；AWS opt-in Region 可從帳號頁送出開通。
- **DDNS**：Cloudflare 多域名（Token 加密）＋「前綴 → EC2 機器」綁定；新增綁定與換 IP 成功後自動建立／更新 A 記錄（DNS-only）。
- **AWS**：EC2 與 Lightsail 機器清單、即時狀態、開機／關機／重啟／終止、公網 IP 更換（EC2 stop/start、Lightsail 靜態 IP 重配或 stop/start）、IPv6 開通（EC2 VPC／子網／路由／安全組完整流程＋重開機；Lightsail dualstack）。
- **AWS CLI（網頁執行器）**：以帳號管理內儲存的憑證在伺服器執行 `aws` 子進程（不經 shell、環境白名單、工作目錄隔離），輸出以 SSE 即時串流回瀏覽器；每筆指令寫入操作日誌，`configure`／`sso` 子命令停用。部署前提：伺服器需安裝 AWS CLI v2，可從「設定 → 插件」一鍵從 AWS 官方網址安裝／更新（官方安裝器 `--update`，僅 Linux 伺服器）。
- **OCI**：執行個體清單（多帳號／多區域快取）、單台查詢、五種電源操作。
- **Lightsail 防火牆**：列出規則、單條新增／編輯／刪除、一鍵全開（IPv4／IPv6）。
- **分享連結**：管理對外公開的「一鍵換 IP」頁面；token 即憑證、冷卻時間、每日配額，支援 AWS EC2／Lightsail 與 OCI 執行個體（OCI 走臨時公網 IP 更換、保留 IP 拒絕；Lightsail 靜態 IP 會重新配置；皆為非同步任務）；可開啟 Cap／Turnstile／hCaptcha 人機驗證，訪客換 IP 前必須通過。
- **EC2 網路**：VPC 選擇、安全群組建立／刪除、入站／出站規則 CRUD、ENI 安全群組關聯、區域快取。
- **OCI 進階（M3.4）**：執行個體別名／備註、顯示名稱、Flex 規格；VCN／子網／安全清單列表、安全清單建立／改名／刪除、入站／出站規則 CRUD、子網安全清單關聯、VCN／子網刪除；保留公網 IP 列表／申請／綁定／解綁／釋放、執行個體 VNIC 查詢、臨時公網 IP 更換（可指定 OCI 官方網段）；IPv6 一鍵開通／更換／關閉；雲層安全清單一鍵全開與 Cloud Agent 主機 iptables 清理、root 密碼重設；VNIC 流量時間序列與當月入站／出站合計（Monitoring `oci_vcn`）；成本分析（Usage API，按服務／區間／SKU 分組）與配額查詢（Limits，含用量與剩餘）；OCI 單機 DNS 同步（沿用 DDNS 域名）；租戶總覽（Tenancy、套餐偵測）、IAM 使用者建立／編輯／刪除／重設控制台密碼／清除 API Key，以及 Identity Domain 密碼過期與通知收件人設定。
- **建機**：EC2 新增（Region／VPC／9 種 OS／t3.nano 或 t4g.nano／SSH 公鑰或 root 密碼／可選 IPv6；SSE 進度、自動子網與全開安全群組、完成後登錄機器清單）；Lightsail 新增（Blueprint／Bundle／可選 dualstack／自動靜態 IP 與 SSH 防火牆）；OCI 新增（AD／Shape／映像／子網／SSH 公鑰／開機磁碟／可選公網 IP 與 IPv6）；Wavelength（Zone 查詢／初始化 Carrier Gateway 與路由／instance-types／Carrier IP 建機）。
- **SSH 公鑰庫**：`/settings` 管理建機用公鑰（最多 50 筆）。
- **日誌**：操作稽核與查詢。
- **阿里雲守護**：與 console 同進程運行 `RunDaemonContext` 與 Telegram Bot；獨立 `guardhome/` 保存 config.json、state.json、heartbeat.json、cycle.lock、logs 與 backups；網頁提供狀態、守護實例 CRUD、排程、暫停、立即檢測、設定與日誌。
- **前端**：Vite + React 19 + HeroUI 3，保留原控制台樣式；頁面為登入、EC2、Lightsail、安全群組、OCI 執行個體、虛擬網路、保留 IP、監控、阿里雲 ECS（實例＋守護）、帳號管理、操作日誌、分享連結。

### 尚未包含（M3 後續）

Lightsail 防火牆、分享連結、EC2 安全組／ENI、OCI 網路、保留 IP、流量監控、成本與配額、IAM／租戶、IPv6／防火牆／root 密碼、DDNS、Captcha、SSH 公鑰、EC2／Lightsail／OCI／Wavelength 建機已於 M3.1–M3.5 完成。阿里雲守護的 S3 備份 UI、加密備份/還原 UI、per-instance 日誌與 Telegram 設定仍由 `guardhome/config.json` 管理，尚未搬進新面板。

## 建置

```bash
# 前端（產物會寫入 web/dist，供 go:embed）
cd web
pnpm install
pnpm build

# Go binary
cd ..
go build -trimpath -ldflags "-s -w" -o dist/cloud-console ./cmd/cloud-console
```

前端未建置時 `web/dist/index.html` 仍有 placeholder，`go build ./...` 不會失敗；但 SPA 只會顯示提示頁。

## 設定

以環境變數提供（systemd `EnvironmentFile` 或容器 env）：

| 變數 | 必填 | 說明 |
|---|---|---|
| `CREDENTIAL_ENCRYPTION_KEY` | 是 | 32 bytes 的 Base64 AES 主金鑰；更換後既有憑證無法解密 |
| `DB_PATH` | 否 | SQLite 路徑，預設 `data/cloud-console.db` |
| `ADDR` | 否 | 監聽位址，預設 `:8787` |
| `BASE_URL` | 否 | 對外網址，預設 `http://127.0.0.1:8787`；OIDC callback 由此推導 |
| `COOKIE_SECURE` | 否 | 預設 `true`；本機 HTTP 開發設 `false` |
| `ALIYUN_GUARD_ENABLED` | 否 | 預設 `true`；設為 `false` 可只跑多雲控制台 |
| `ALIYUN_GUARD_HOME` | 否 | 守護資料目錄，預設 `<DB 目錄>/guardhome` |
| `OIDC_ISSUER` / `OIDC_CLIENT_ID` / `OIDC_CLIENT_SECRET` / `OIDC_OWNER_EMAIL` | 否 | 未寫入 `sso_config` 時的備援設定 |
| `OIDC_REDIRECT_URL` | 否 | 覆寫 callback URL |
| `OIDC_SCOPES` | 否 | 預設 `openid profile email` |

正式環境建議把 SSO 設定寫入 DB（secret 會加密）：

```bash
cloud-console admin set-oidc \
  --issuer https://auth.example.com/application/o/cloud-console/ \
  --client-id cloud-console \
  --client-secret '<secret>' \
  --owner-email owner@example.com \
  --redirect-url https://console.example.com/api/auth/callback
```

## 啟動與登入

```bash
export CREDENTIAL_ENCRYPTION_KEY="$(head -c 32 /dev/urandom | base64)"
export COOKIE_SECURE=false
export BASE_URL=http://127.0.0.1:8787
./dist/cloud-console serve
```

瀏覽器開啟 `BASE_URL`。若 OIDC 尚未設定或故障，使用 CLI 應急登入：

```bash
cloud-console admin emergency-login --base-url http://127.0.0.1:8787
# 輸出一次性連結：http://127.0.0.1:8787/emergency#<token>
```

應急 session 有效期 2 小時；token 單次使用、只存 SHA-256。`admin emergency-revoke` 可撤銷所有未使用 token 與應急 session。

## 從 D1 匯入既有資料

```bash
pnpm exec wrangler d1 export DB --remote --output backup.sql   # 在舊版 next-app 目錄
scripts/import-d1.sh backup.sql data/cloud-console.db
```

匯入後必須使用與舊 Worker 相同的 `CREDENTIAL_ENCRYPTION_KEY`，否則既有 AWS/OCI 憑證無法解密。`scripts/import-d1.sh` 只在新 DB 檔不存在時執行，避免覆蓋。

若已用 Worker 的 `/api/export` 下載 JSON，可直接匯入並以目前金鑰重新加密：

```bash
CREDENTIAL_ENCRYPTION_KEY='<新 key>' DB_PATH=data/cloud-console.db   ./dist/cloud-console admin import-export-json --file cloud-console-export.json
```

可用下列命令檢查（不會印出任何 secret）：

```bash
CREDENTIAL_ENCRYPTION_KEY='<舊 Worker 的 key>' DB_PATH=data/cloud-console.db   ./dist/cloud-console admin check-credentials
```

輸出會顯示 AWS/OCI 各有幾筆可解密；全部可解密才代表金鑰正確。若舊 key 已遺失，只能在新面板重新輸入各帳號的 AK/SK（舊密文保留但無法使用）。

## 測試

```bash
go build ./... && go vet ./... && gofmt -l . && go test ./...
cd web && pnpm typecheck && pnpm build
```

單元測試使用假的 AWS/OCI client，不呼叫真實雲端 API；SQLite 使用暫存檔。

## 部署

`deploy/cloud-console.service` 為 systemd 模板。將 binary 與設定放到 `/opt/cloud-console`，環境檔 `/etc/cloud-console.env`，再 `systemctl enable --now cloud-console`。前端已內嵌於 binary，不需另外部署 `web/dist`。

## 阿里雲守護（M2）

守護使用獨立 `guardhome/`（`config.json`、`state.json`、`heartbeat.json`、`cycle.lock`、`logs/`、`backups/`），由 `serve` 以 context 化生命週期啟動；API 掛在 `/api/guard/*`，與 console 的 `/api/session`、`/api/logs` 不衝突。前端位於側欄「阿里雲 → ECS」的「守護」分頁（`/aliyun/ecs/guard`）；「實例」分頁（`/aliyun/ecs`）提供 ECS 機器列表與開機／關機／重開／調頻寬，守護分頁專注於監控、閾值、排程與檢測結果。舊路徑 `/aliyun/guard` 重導至 `/aliyun/ecs/guard`，`/aliyun` 重導至 `/aliyun/ecs`。

- `GET /api/guard/status`：檢測摘要與每實例狀態。
- `GET/POST/PUT/DELETE /api/guard/instances...`：守護實例 CRUD。
- `POST /api/guard/instances/{index}/power`：手動開關機（經 `guard.ControlInstance`）。
- `POST /api/guard/instances/{index}/schedule`：每日排程。
- `POST /api/guard/run`：立即檢測（cycle lock）。
- `GET/PUT /api/guard/settings`：檢測間隔、帳單快取、通知模式。
- `GET /api/guard/logs`：守護主日誌。

### 阿里雲帳號健康與隱形扣費體檢（第一輪 API 擴充）

在側欄「阿里雲 → 帳號與費用」／「隱形扣費體檢」（路由 `/aliyun/health`、`/aliyun/audit`），以「帳號管理 → 阿里雲」設定的站點（中國站／國際站）決定費用中心端點與 CDT 免費額度（中國內地 20 GB／非內地 200 GB）：

- **帳號與費用**：CDT 開通自檢與一鍵開通、按地域／產品拆解的 CDT 流量池、帳戶餘額、當月帳單（逐產品，國際站顯示截尾抹零）、代金券與資源包到期日；結果快取 10 分鐘，可強制刷新。
- **隱形扣費體檢**：全地域並行掃描（並行 6、60 秒預算），列出未開 CDT 按量高費實例、固定頻寬 ≥5 Mbps、停機仍扣費（KeepCharging）、閒置 EIP、未掛載雲碟、孤兒快照，附預估月損；可對實例重開、切換省錢停機（自動暫停守護監控以免被保活開回）與調整公網頻寬，並顯示系統事件預警。
- **守護決策整合**：每輪檢測識別 CDT 未開通（warning＋events 模式通知）、以實例所屬流量池口徑計算用量、顯示 CMS 即時出向速率（僅供觀測，不參與開關機門檻）。

### 阿里雲 ECS 生命週期與 SWAS（第二輪 API 擴充）

在側欄「阿里雲 → ECS 建機」／「ECS 資源」／「SWAS 輕量」（路由 `/aliyun/ecs/create`、`/aliyun/ecs/resources`、`/aliyun/swas`）：

- **ECS 建機**：分段載入地域／可用區／規格／庫存／系統與自訂映像／金鑰對／每小時價格；送出 `RunInstances`（支援按量與 Spot、系統碟、公網頻寬、SSH 金鑰或密碼、冪等 `ClientToken`），以 SSE 回報進度並等待 `Running`，可勾選「加入守護」。密碼以 POST body 傳送，绝不進 URL、操作日誌或錯誤訊息。
- **ECS 資源**：SSH 金鑰對建立（一次性 PEM 下載，不落盤）／匯入／綁定解綁／刪除；自訂映像建立／跨區複製／刪除；雲碟擴容（含 >2048 GiB 分區相容確認）／回滾／釋放；快照建立／刪除；實例變配、改名、刪除保護與更換系統碟。
- **SWAS 輕量應用伺服器**：並行 6／60 秒預算列出各地域實例與流量包用量，電源操作（start/stop/reboot），防火牆規則 CRUD（TCP/UDP/TCP+UDP/ICMP、CIDR 正規化）。
- 建機選項／SWAS 清單快取 10 分鐘；所有寫入操作記錄於 `operation_log`，並刷新相關快取。

### 阿里雲網路資源（第三輪）

在側欄「阿里雲 → 網路資源」（路由 `/aliyun/network`），並於「隱形扣費體檢」風險表提供一鍵清理：

- **EIP 四步無損更換**：讀取雲端 12 項屬性 → 配置新 EIP（複製計費／頻寬／ISP／共享頻寬包，冪等 `ClientToken`）→ 綁定新 EIP 至同一實例 → 移出舊 EIP 共享頻寬包並卸載／依選項釋放；SSE 串流回報每一步，失敗時保留舊 IP 並提供回滾指引。`keepOldIp` 保留的舊 IP 會上鎖 10 分鐘，避免被體檢清理誤刪。
- **共享頻寬包與 EIP 限速**：`DescribeCommonBandwidthPackages`、`ModifyEipAddressAttribute`（只改 Bandwidth／Name）。
- **安全群組 CRUD 與 JIT 規則**：單條 Authorize／Revoke，支援 1h／3h／24h 臨時規則（描述標記 `[JIT:Nh]` 與到期時間），端口／CIDR／方向／優先序正規化。
- **VPC／vSwitch 建立與刪除**：可一次建立 VPC＋vSwitch，或分開建立；ClientToken 保冪等。
- **體檢一鍵清理**：釋放閒置 EIP／未掛載雲碟／孤兒快照；強制校驗地域歸屬、刪除保護、舊 IP 回退鎖與二次確認（`confirm=true`），清除 audit 快取。

### 阿里雲編排與整合（第四輪）

在側欄「阿里雲 → 編排與整合」（路由 `/aliyun/orchestration`）：

- **多機輪換編排**：Shift 日／月排班、Balance 整點流量均衡、Composite 複合條件（AND／OR，支援流量百分比／GB、Running、探活、月費），先 DryRun 試算再確認套用。
- **月費預算接力／均攤**：國際站 `RoundDownDiscount` 抹零僅顯示、不扣減預算觸發值；超預算時可接力到下一台或均攤。
- **臨界自動限速緩衝**：Opt-In（預設 85% → 50 Mbps），流量回落後可恢復頻寬；套用時依 EIP 或實例公網頻寬調整。
- **SSRF 防護業務探活**：HTTP/HTTPS 與 TCP，拒絕私網、回環、link-local、CGNAT 與雲端中繼資料位址，禁止重定向、錯誤訊息脫敏。
- **DNS 聯動**：Cloudflare／AliDNS／DNSPod／華為 DNS，A／AAAA／BOTH，更新後可選 Cloudflare DoH 核验。
- **通知與審計**：Bark／Webhook／SMTP／Telegram 通道＋免打擾時段（支援跨午夜與緊急覆蓋）；RAM `ListAccessKeys` AK 帳齡 >180 天預警。
- **Prometheus 指標**：`GET /api/metrics`，接受 `METRICS_API_KEY` Bearer 或管理 session；標籤匿名化（僅帳號數、失敗數與編排 gauge）。

所需 RAM 最小權限（只讀監控＋基本運維；第二～四輪寫入權限見下）：

```json
{
  "Version": "1",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "ecs:DescribeRegions", "ecs:DescribeInstances", "ecs:DescribeDisks",
      "ecs:DescribeSnapshots", "ecs:DescribeInstanceHistoryEvents",
      "ecs:StartInstance", "ecs:StopInstance", "ecs:RebootInstance",
      "ecs:ModifyInstanceNetworkSpec",
      "vpc:DescribeEipAddresses",
      "cdt:GetCdtServiceStatus", "cdt:GetCdtCbServiceStatus",
      "cdt:ListCdtInternetTraffic", "cdt:OpenCdtService",
      "cms:QueryMetricLast", "cms:QueryMetricList",
      "bss:DescribeAcccount", "bss:DescribeBillList", "bss:DescribeCoupons", "bss:DescribeInstances"
    ],
    "Resource": "*"
  }]
}
```

第二輪 ECS／SWAS 寫入與選項權限（可另建政策附加）：

```json
{
  "Version": "1",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "ecs:DescribeZones", "ecs:DescribeInstanceTypes", "ecs:DescribeAvailableResource",
      "ecs:DescribePrice", "ecs:DescribeImages", "ecs:DescribeKeyPairs",
      "ecs:RunInstances", "ecs:DeleteInstance", "ecs:ModifyInstanceSpec",
      "ecs:ModifyInstanceAttribute", "ecs:ReplaceSystemDisk",
      "ecs:CreateKeyPair", "ecs:ImportKeyPair", "ecs:AttachKeyPair",
      "ecs:DetachKeyPair", "ecs:DeleteKeyPairs",
      "ecs:CreateImage", "ecs:CopyImage", "ecs:DeleteImage",
      "ecs:CreateSnapshot", "ecs:DeleteSnapshot", "ecs:DeleteDisk",
      "ecs:ResizeDisk", "ecs:ResetDisk",
      "swas-open:ListRegions", "swas-open:ListInstances",
      "swas-open:ListInstancesTrafficPackages", "swas-open:StartInstance",
      "swas-open:StopInstance", "swas-open:RebootInstance",
      "swas-open:ListFirewallRules", "swas-open:CreateFirewallRule",
      "swas-open:CreateFirewallRules", "swas-open:DeleteFirewallRule",
      "vpc:DescribeCommonBandwidthPackages", "vpc:AllocateEipAddress",
      "vpc:AssociateEipAddress", "vpc:UnassociateEipAddress",
      "vpc:ReleaseEipAddress", "vpc:ModifyEipAddressAttribute",
      "vpc:AddCommonBandwidthPackageIp", "vpc:RemoveCommonBandwidthPackageIp",
      "vpc:DescribeVpcs", "vpc:CreateVpc", "vpc:DeleteVpc",
      "vpc:DescribeVSwitches", "vpc:CreateVSwitch", "vpc:DeleteVSwitch",
      "ecs:AuthorizeSecurityGroupRule", "ecs:RevokeSecurityGroupRule",
      "ecs:StartInstance", "ecs:DescribeInstances",
      "ram:ListAccessKeys"
    ],
    "Resource": "*"
  }]
}
```

**遷移注意**：先停止舊 `aliyun-guard.service`，再啟動 cloud-console。兩者同時運行會搶 `cycle.lock` 與 Telegram `getUpdates` offset。若沿用舊資料，將舊 `/opt/aliyun-guard` 的 `config.json`、`state.json`、`logs/`、`backups/` 複製到 `ALIYUN_GUARD_HOME` 即可（config/state 契約不變）。

## 分支

- `go`（默認）：本 Go 實作（M2）。
- `main`：原 Next.js + Cloudflare Worker 版，保留回滾。
- `next-app/`：舊版原始碼，僅供對照。
