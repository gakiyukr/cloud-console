'use client'

// 阿里雲帳號健康：CDT 開通自檢、流量池與免費額度、餘額、當月帳單、代金券與資源包。
// 資料由 GET /api/aliyun-accounts/{id}/health 提供（10 分鐘快取，?refresh=1 強制刷新）。
import { useCallback, useEffect, useState } from "react";
import { AlertTriangle, CheckCircle2, Loader2, RefreshCw } from "lucide-react";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Chip } from "@/components/chip";
import { useConfirm } from "@/components/confirm-provider";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { aliyunRegionLabel } from "@/lib/aliyun-regions";

interface RegionTraffic {
  region: string
  gb: number
  products: Array<{ product: string; gb: number }>
}

interface PoolTraffic {
  pool: string
  quotaGb: number
  usedGb: number
  remainGb: number
  regions: RegionTraffic[]
}

interface HealthData {
  account: { id: number; name: string; site: string }
  checkedAt: string
  cdt: { enabled: boolean; known: boolean; crossBorder: boolean | null; error: string }
  traffic: { pools: PoolTraffic[]; error?: string }
  balance: { amount: number; currency: string; error?: string }
  bill: {
    billingCycle: string
    currency: string
    total: number
    items: Array<{ productCode: string; productName: string; amount: number; currency: string }>
    roundDownDiscount: number
    error?: string
  }
  coupons: Array<{ id: string; no: string; nominalValue: number; balance: number; expiryTime: string; description: string }> | null
  couponsError?: string
  resourcePackages: Array<{ instanceId: string; packageType: string; commodityCode?: string; status: string; total: number; remaining: number; totalUnit: string; remainingUnit: string; expiryTime: string }> | null
  packagesError?: string
  siteMismatch: boolean
  partialFailure: boolean
}

export function AliyunAccountHealth({ accountId }: { accountId: number }) {
  const confirm = useConfirm();
  const [data, setData] = useState<HealthData | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [openingCDT, setOpeningCDT] = useState(false);

  const load = useCallback(async (refresh = false) => {
    setRefreshing(true);
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/health${refresh ? "?refresh=1" : ""}`);
      if (!response.ok) throw new Error(await readError(response));
      setData(await readJson<HealthData>(response));
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入帳號健康失敗");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [accountId]);

  useEffect(() => {
    setLoading(true);
    setData(null);
    void load();
  }, [load]);

  async function openCDT() {
    if (!(await confirm({
      title: "開通 CDT 服務",
      message: "將向阿里雲提交 CDT（雲數據傳輸）開通訂單。開通後可享中國內地 20 GB／非內地 200 GB 每月免費流量額度，狀態約需數分鐘才會更新。",
      confirmLabel: "提交開通",
    }))) return;
    setOpeningCDT(true);
    try {
      const response = await apiFetch(`/api/aliyun-accounts/${accountId}/cdt/open`, {
        method: "POST", headers: { "Content-Type": "application/json" }, body: "{}",
      });
      const payload = await readJson<{ message?: string }>(response).catch(() => ({ message: undefined as string | undefined }));
      if (!response.ok) throw new Error(payload.message || await readError(response));
      toast.success(payload.message || "已提交 CDT 開通申請");
      await load(true);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "開通 CDT 失敗");
    } finally {
      setOpeningCDT(false);
    }
  }

  if (loading) {
    return <div className="flex items-center py-10 text-sm text-muted"><Loader2 aria-hidden size={16} className="mr-2 animate-spin" />載入帳號健康…</div>;
  }
  if (!data) return <p className="py-10 text-center text-sm text-muted">無法載入帳號健康資訊。</p>;

  const cdgKnown = data.cdt.known;
  const cdtEnabled = data.cdt.enabled;
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm text-muted">
          {data.account.name}（{data.account.site === "international" ? "國際站" : "中國站"}）・檢查於 {new Date(data.checkedAt).toLocaleString("zh-TW")}
        </div>
        <Button size="sm" variant="secondary" isDisabled={refreshing} onPress={() => void load(true)}>
          <RefreshCw aria-hidden size={14} className={refreshing ? "animate-spin" : ""} />
          重新檢查
        </Button>
      </div>

      {data.siteMismatch ? (
        <div className="flex items-start gap-2 rounded-lg border border-warning/40 bg-warning/10 p-3 text-sm">
          <AlertTriangle aria-hidden size={16} className="mt-0.5 shrink-0" />
          費用中心回報站點不符：請至「帳號管理 → 阿里雲」確認此帳號的站點設定（中國站／國際站）。
        </div>
      ) : null}

      {/* CDT 狀態卡：未開通時是高費陷阱，提供一鍵開通 */}
      <Card>
        <Card.Content className="flex flex-wrap items-center justify-between gap-3 p-5">
          <div className="flex items-center gap-3">
            {!cdgKnown ? (
              <AlertTriangle aria-hidden size={20} className="text-warning" />
            ) : cdtEnabled ? (
              <CheckCircle2 aria-hidden size={20} className="text-success" />
            ) : (
              <AlertTriangle aria-hidden size={20} className="text-danger" />
            )}
            <div>
              <div className="flex items-center gap-2">
                <h3 className="font-semibold">CDT 服務</h3>
                {!cdgKnown ? <Chip size="sm" variant="soft">待複核</Chip> : cdtEnabled ? <Chip size="sm" variant="primary">已開通</Chip> : <Chip size="sm" variant="soft">未開通</Chip>}
              </div>
              <p className="mt-0.5 text-xs text-muted">
                {!cdgKnown
                  ? `無法確認開通狀態${data.cdt.error ? "：" + data.cdt.error : ""}`
                  : cdtEnabled
                    ? "享有每月中國內地 20 GB／非內地 200 GB 免費流量額度"
                    : "未開通 CDT：公網流量將按一般高價計費，且沒有免費額度"}
              </p>
            </div>
          </div>
          {cdgKnown && !cdtEnabled ? (
            <Button size="sm" isDisabled={openingCDT} onPress={() => void openCDT()}>
              {openingCDT ? <Loader2 aria-hidden size={14} className="animate-spin" /> : null}
              一鍵開通 CDT
            </Button>
          ) : null}
        </Card.Content>
      </Card>

      {/* 流量池與各地域拆解 */}
      {(data.traffic.pools || []).map(pool => {
        const pct = Math.min(100, Math.round((pool.usedGb / pool.quotaGb) * 100));
        const maxRegion = Math.max(1, ...pool.regions.map(region => region.gb));
        return (
          <Card key={pool.pool}>
            <Card.Content className="grid gap-3 p-5">
              <div className="flex items-center justify-between">
                <h3 className="font-semibold">{pool.pool === "mainland" ? "中國內地流量池" : "非內地流量池（含香港）"}</h3>
                <span className="font-mono text-sm">{pool.usedGb.toFixed(2)} / {pool.quotaGb} GB（剩 {pool.remainGb.toFixed(2)} GB）</span>
              </div>
              <div className="h-2 w-full overflow-hidden rounded-full bg-default-200">
                <div className={`h-full rounded-full ${pct >= 90 ? "bg-danger" : pct >= 70 ? "bg-warning" : "bg-primary"}`} style={{ width: `${pct}%` }} />
              </div>
              {data.traffic.error ? <p className="text-xs text-muted">流量明細取得失敗：{data.traffic.error}</p> : null}
              {pool.regions.length > 0 ? (
                <div className="mt-1 grid gap-2">
                  {pool.regions.map(region => (
                    <div key={region.region} className="grid gap-1 text-xs">
                      <div className="flex items-center justify-between">
                        <span>{aliyunRegionLabel(region.region)}</span>
                        <span className="font-mono">{region.gb.toFixed(2)} GB</span>
                      </div>
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-default-100">
                        <div className="h-full rounded-full bg-default-400" style={{ width: `${Math.max(2, (region.gb / maxRegion) * 100)}%` }} />
                      </div>
                      {region.products.length > 0 ? (
                        <div className="flex flex-wrap gap-2 text-muted">
                          {region.products.map(product => (
                            <span key={product.product}>{product.product}: {product.gb.toFixed(2)} GB</span>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : null}
            </Card.Content>
          </Card>
        );
      })}

      {/* 餘額與當月帳單 */}
      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <Card.Content className="grid gap-1 p-5">
            <h3 className="text-sm font-medium text-muted">帳戶可用餘額</h3>
            {data.balance.error ? (
              <p className="text-xs text-muted">取得失敗：{data.balance.error}</p>
            ) : (
              <p className="font-mono text-2xl font-semibold">{data.balance.amount.toFixed(2)} <span className="text-sm text-muted">{data.balance.currency}</span></p>
            )}
          </Card.Content>
        </Card>
        <Card>
          <Card.Content className="grid gap-2 p-5">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-medium text-muted">當月帳單（{data.bill.billingCycle || "—"}）</h3>
              <span className="font-mono text-lg font-semibold">{data.bill.total.toFixed(4)} {data.bill.currency}</span>
            </div>
            {data.bill.error ? (
              <p className="text-xs text-muted">取得失敗：{data.bill.error}</p>
            ) : (
              <div className="grid gap-1 text-xs">
                {(data.bill.items || []).filter(item => item.amount > 0).map(item => (
                  <div key={item.productCode} className="flex items-center justify-between">
                    <span>{item.productName || item.productCode}</span>
                    <span className="font-mono">{item.amount.toFixed(4)}</span>
                  </div>
                ))}
                {data.bill.roundDownDiscount > 0 ? (
                  <p className="mt-1 text-muted">國際站截尾抹零參考：{data.bill.roundDownDiscount.toFixed(4)} {data.bill.currency}</p>
                ) : null}
              </div>
            )}
          </Card.Content>
        </Card>
      </div>

      {/* 代金券與資源包 */}
      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <Card.Content className="grid gap-2 p-5">
            <h3 className="text-sm font-semibold">有效代金券</h3>
            {data.couponsError ? <p className="text-xs text-muted">取得失敗：{data.couponsError}</p> : null}
            {(data.coupons || []).length === 0 ? <p className="text-xs text-muted">無有效代金券</p> : (
              <div className="grid gap-1 text-xs">
                {(data.coupons || []).map(coupon => (
                  <div key={coupon.id} className="flex items-center justify-between gap-2">
                    <span className="truncate">{coupon.description || coupon.no}</span>
                    <span className="shrink-0 font-mono">餘 {coupon.balance} / {coupon.nominalValue}（到期 {coupon.expiryTime?.slice(0, 10)}）</span>
                  </div>
                ))}
              </div>
            )}
          </Card.Content>
        </Card>
        <Card>
          <Card.Content className="grid gap-2 p-5">
            <h3 className="text-sm font-semibold">資源包</h3>
            {data.packagesError ? <p className="text-xs text-muted">取得失敗：{data.packagesError}</p> : null}
            {(data.resourcePackages || []).length === 0 ? <p className="text-xs text-muted">無資源包</p> : (
              <div className="grid gap-1 text-xs">
                {(data.resourcePackages || []).map(pkg => (
                  <div key={pkg.instanceId} className="flex items-center justify-between gap-2">
                    <span className="truncate">{pkg.packageType || pkg.commodityCode}（{pkg.status}）</span>
                    <span className="shrink-0 font-mono">餘 {pkg.remaining} / {pkg.total} {pkg.remainingUnit}（到期 {pkg.expiryTime?.slice(0, 10)}）</span>
                  </div>
                ))}
              </div>
            )}
          </Card.Content>
        </Card>
      </div>
    </div>
  );
}
