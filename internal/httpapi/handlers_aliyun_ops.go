// 阿里雲帳號層級功能：CDT 開通自檢、流量池與免費額度、費用（餘額／帳單／代金券／資源包）、
// 隱形扣費體檢、系統事件預警與實例運維（重開／停機模式／頻寬）。
// 查詢結果以帳號為單位做記憶體快取，避免每次開頁都重打整套阿里雲 API。
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
	"github.com/gakiyukr/cloud-console/internal/store"
)

const (
	// aliyunCacheTTL 是查詢結果的一般快取時效。
	aliyunCacheTTL = 10 * time.Minute
	// aliyunCacheErrorTTL 是查詢部分失敗時的快取時效（縮短以利重試）。
	aliyunCacheErrorTTL = time.Minute
	// aliyunAuditBudget 是全地域掃描的總時間預算；超過的地域標記為未掃描。
	aliyunAuditBudget = 60 * time.Second
	// aliyunScanWorkers 是全地域掃描的並行度。
	aliyunScanWorkers = 6
	// aliyunMaxErrors 是回傳給前端的掃描錯誤數上限。
	aliyunMaxErrors = 20
)

var (
	aliyunInstanceIDPattern = regexp.MustCompile(`^i-[A-Za-z0-9_-]+$`)
	// aliyunRegionPattern 匹配阿里雲地域（cn-hangzhou、ap-southeast-1、us-west-1…）。
	aliyunRegionPattern = regexp.MustCompile(`^[a-z]{2}-[a-z0-9-]+$`)
	// billingCycleLocation 是阿里雲帳單的帳期時區（北京時間）。
	billingCycleLocation = time.FixedZone("UTC+8", 8*3600)
)

// aliyunFor 解析帳號並建立客戶端；失敗時已寫入錯誤回應。
func (s *Server) aliyunFor(w http.ResponseWriter, id int64) (*store.AliyunAccount, AliyunClient, bool) {
	if s.deps.AliyunFactory == nil {
		writeError(w, http.StatusServiceUnavailable, "此建置未設定阿里雲 API")
		return nil, nil, false
	}
	account, _, _, err := s.aliyunCredentials(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	client, err := s.deps.AliyunFactory(*account)
	if err != nil {
		writeError(w, http.StatusBadGateway, "建立阿里雲客戶端失敗")
		return nil, nil, false
	}
	return account, client, true
}

// --- 快取 ---

func aliyunCacheLookup(mu *sync.Mutex, cache map[int64]aliyunCacheEntry, id int64, refresh bool, now time.Time) (map[string]any, bool) {
	if refresh {
		return nil, false
	}
	mu.Lock()
	defer mu.Unlock()
	entry, ok := cache[id]
	if !ok {
		return nil, false
	}
	ttl := aliyunCacheTTL
	if entry.hadError {
		ttl = aliyunCacheErrorTTL
	}
	if now.Sub(entry.at) > ttl {
		return nil, false
	}
	return entry.payload, true
}

func aliyunCacheSave(mu *sync.Mutex, cache map[int64]aliyunCacheEntry, id int64, payload map[string]any, hadError bool, now time.Time) {
	mu.Lock()
	defer mu.Unlock()
	cache[id] = aliyunCacheEntry{at: now, payload: payload, hadError: hadError}
}

func aliyunCacheDrop(mu *sync.Mutex, caches map[int64]aliyunCacheEntry, id int64) {
	mu.Lock()
	defer mu.Unlock()
	delete(caches, id)
}

// --- 帳號健康：CDT、流量池、費用 ---

func (s *Server) handleAliyunAccountHealth(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	if payload, ok := aliyunCacheLookup(&s.aliyunMu, s.aliyunHealth, id, refresh, s.now()); ok {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	account, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	payload := s.buildAliyunHealth(account, client)
	hadError, _ := payload["partialFailure"].(bool)
	aliyunCacheSave(&s.aliyunMu, s.aliyunHealth, id, payload, hadError, s.now())
	writeJSON(w, http.StatusOK, payload)
}

// buildAliyunHealth 彙整 CDT 狀態、兩個流量池與費用資訊；任一部分失敗只標註該部分的 error，不讓整頁失敗。
func (s *Server) buildAliyunHealth(account *store.AliyunAccount, client AliyunClient) map[string]any {
	now := s.now()
	siteMismatch := false
	partial := false

	cdtStatus := client.GetCDTServiceStatus()
	if cdtStatus.Error != "" {
		partial = true
	}
	cdt := map[string]any{
		"enabled": cdtStatus.Enabled, "known": cdtStatus.Known,
		"crossBorder": cdtStatus.CrossBorder, "error": cdtStatus.Error,
	}

	breakdown, trafficErr := client.ListCDTTrafficBreakdown()
	pools := []map[string]any{}
	for _, pool := range []string{aliyun.PoolMainland, aliyun.PoolOverseas} {
		regions := []map[string]any{}
		var usedBytes float64
		for _, item := range breakdown {
			if aliyun.TrafficPool(item.Region) != pool {
				continue
			}
			usedBytes += item.Bytes
			products := []map[string]any{}
			for _, product := range item.Products {
				products = append(products, map[string]any{"product": product.Product, "gb": roundGB(aliyun.BytesToGB(product.Bytes))})
			}
			regions = append(regions, map[string]any{
				"region": item.Region, "gb": roundGB(aliyun.BytesToGB(item.Bytes)), "products": products,
			})
		}
		sort.SliceStable(regions, func(i, j int) bool {
			return regions[i]["gb"].(float64) > regions[j]["gb"].(float64)
		})
		quota := float64(aliyun.PoolFreeGB(pool))
		used := roundGB(aliyun.BytesToGB(usedBytes))
		remain := quota - used
		if remain < 0 {
			remain = 0
		}
		pools = append(pools, map[string]any{
			"pool": pool, "quotaGb": quota, "usedGb": used, "remainGb": roundGB(remain), "regions": regions,
		})
	}
	traffic := map[string]any{"pools": pools}
	if trafficErr != nil {
		traffic["error"] = trafficErr.Error()
		partial = true
	}

	// 費用中心四項查詢彼此獨立，並行執行；任一失敗不影響其他。
	var wg sync.WaitGroup
	var mu sync.Mutex
	var balance aliyun.AccountBalance
	var bill aliyun.BillOverview
	var coupons []aliyun.CashCoupon
	var packages []aliyun.ResourcePackage
	balanceErr, billErr, couponsErr, packagesErr := error(nil), error(nil), error(nil), error(nil)
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	run(func() {
		mu.Lock()
		defer mu.Unlock()
		balance, balanceErr = client.QueryAccountBalance()
	})
	run(func() {
		mu.Lock()
		defer mu.Unlock()
		bill, billErr = client.QueryBillOverview(now.In(billingCycleLocation).Format("2006-01"))
	})
	run(func() {
		mu.Lock()
		defer mu.Unlock()
		coupons, couponsErr = client.QueryCashCoupons()
	})
	run(func() {
		mu.Lock()
		defer mu.Unlock()
		packages, packagesErr = client.QueryResourcePackageInstances()
	})
	wg.Wait()

	balancePayload := map[string]any{"amount": balance.Amount, "currency": balance.Currency}
	billPayload := map[string]any{
		"billingCycle": bill.BillingCycle, "currency": bill.Currency, "total": bill.Total,
		"items": bill.Items, "roundDownDiscount": bill.RoundDownDiscount,
	}
	couponPayload := []aliyun.CashCoupon{}
	if coupons != nil {
		couponPayload = coupons
	}
	packagePayload := []aliyun.ResourcePackage{}
	if packages != nil {
		packagePayload = packages
	}
	if balanceErr != nil {
		balancePayload["error"] = balanceErr.Error()
		partial = true
		siteMismatch = siteMismatch || aliyun.IsSiteMismatch(balanceErr)
	}
	if billErr != nil {
		billPayload["error"] = billErr.Error()
		partial = true
		siteMismatch = siteMismatch || aliyun.IsSiteMismatch(billErr)
	}
	if couponsErr != nil {
		couponPayload = nil
		partial = true
	}
	if packagesErr != nil {
		packagePayload = nil
		partial = true
	}

	payload := map[string]any{
		"account":          map[string]any{"id": account.ID, "name": account.Name, "site": account.Site},
		"checkedAt":        now.UTC().Format(time.RFC3339),
		"cdt":              cdt,
		"traffic":          traffic,
		"balance":          balancePayload,
		"bill":             billPayload,
		"coupons":          couponPayload,
		"couponsError":     errText(couponsErr),
		"resourcePackages": packagePayload,
		"packagesError":    errText(packagesErr),
		"siteMismatch":     siteMismatch,
		"partialFailure":   partial,
	}
	return payload
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// roundGB 把 GB 精簡到小數後 3 位，避免前端顯示一長串浮點誤差。
func roundGB(value float64) float64 { return float64(int64(value*1000+0.5)) / 1000 }

// handleAliyunOpenCDT 一鍵申請開通 CDT（寫入操作；會建立訂單，狀態需數分鐘後才會反映）。
func (s *Server) handleAliyunOpenCDT(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	orderID, err := client.OpenCDTService()
	if err != nil {
		s.logAliyunOp(id, "aliyun_open_cdt", "failure", fmt.Sprintf(`{"error":%q}`, err.Error()))
		writeError(w, http.StatusBadGateway, "開通 CDT 失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_open_cdt", "success", fmt.Sprintf(`{"orderId":%q}`, orderID))
	// 開通後狀態會變，清掉快取讓下一次查詢重新取得。
	aliyunCacheDrop(&s.aliyunMu, s.aliyunHealth, id)
	aliyunCacheDrop(&s.aliyunMu, s.aliyunAudit, id)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "orderId": orderID, "message": "已提交 CDT 開通申請，狀態約需數分鐘才會更新",
	})
}

// --- 隱形扣費體檢 ---

// aliyunRegionScan 是單一地域的掃描結果。
type aliyunRegionScan struct {
	region    string
	instances []aliyun.Instance
	eips      []aliyun.EIP
	disks     []aliyun.Disk
	snapshots []aliyun.Snapshot
	outMbps   map[string]float64
	skipped   bool
	errs      []string
}

// handleAliyunAccountAudit 掃描全地域找出隱形扣費來源，並附上實例清單與即時出向速率。
func (s *Server) handleAliyunAccountAudit(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	if payload, ok := aliyunCacheLookup(&s.aliyunMu, s.aliyunAudit, id, refresh, s.now()); ok {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	// 同一帳號的全地域掃描很重，進行中時直接回報，避免重複觸發。
	s.aliyunMu.Lock()
	if s.aliyunScanning[id] {
		s.aliyunMu.Unlock()
		writeError(w, http.StatusAccepted, "體檢正在進行中，請稍後重新整理。")
		return
	}
	s.aliyunScanning[id] = true
	s.aliyunMu.Unlock()
	defer func() {
		s.aliyunMu.Lock()
		delete(s.aliyunScanning, id)
		s.aliyunMu.Unlock()
	}()

	account, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	now := s.now()
	// 掃描時間預算必須以真實時鐘計算，避免 Deps.Now 被注入固定時間時無限超時。
	scans, skipped, scanErrs := scanAliyunRegions(client, time.Now().Add(aliyunAuditBudget))
	guarded := s.guardedAliyunInstances(id)
	cdtStatus := client.GetCDTServiceStatus()

	items := []map[string]any{}
	instances := []map[string]any{}
	summary := map[string]int{"high": 0, "medium": 0, "low": 0}
	currency := "CNY"
	if account.Site == aliyun.SiteInternational {
		currency = "USD"
	}
	cost := func(amount float64) map[string]any {
		return map[string]any{"amount": roundGB(amount), "currency": currency}
	}
	for _, scan := range scans {
		for _, inst := range scan.instances {
			charge := strings.ToLower(inst.InternetChargeType)
			hasPublic := inst.PublicIP != "" || inst.EIPAllocationID != ""
			risk := ""
			switch {
			case strings.EqualFold(inst.Status, "Running") && cdtStatus.Known && !cdtStatus.Enabled && charge == "paybytraffic" && hasPublic:
				risk = "high"
				items = append(items, map[string]any{
					"type": "non_cdt_traffic", "risk": "high", "region": scan.region,
					"resourceId": inst.InstanceID, "name": inst.Name, "instanceId": inst.InstanceID,
					"detail":               "帳號未開通 CDT，此實例的公網流量按一般高價計費且沒有免費額度",
					"estimatedMonthlyCost": cost(0),
				})
			case strings.EqualFold(inst.Status, "Running") && charge == "paybybandwidth" && inst.BandwidthMbps >= 5:
				risk = "medium"
				items = append(items, map[string]any{
					"type": "pay_by_bandwidth", "risk": "medium", "region": scan.region,
					"resourceId": inst.InstanceID, "name": inst.Name, "instanceId": inst.InstanceID,
					"detail":               fmt.Sprintf("固定頻寬 %d Mbps 不享 CDT 免費額度，並按小時產生頻寬費", inst.BandwidthMbps),
					"estimatedMonthlyCost": cost(0),
				})
			}
			if strings.EqualFold(inst.Status, "Stopped") && strings.EqualFold(inst.StoppedMode, "KeepCharging") && !strings.EqualFold(inst.InstanceChargeType, "PrePaid") {
				risk = "low"
				items = append(items, map[string]any{
					"type": "keep_charging_stopped", "risk": "low", "region": scan.region,
					"resourceId": inst.InstanceID, "name": inst.Name, "instanceId": inst.InstanceID,
					// Spot 實例停止後可能無法再啟動，不提供一鍵改模式。
					"canFixStopMode":       !strings.HasPrefix(strings.ToLower(inst.SpotStrategy), "spot"),
					"detail":               "已關機但採保留停機模式，計算資源仍持續計費",
					"estimatedMonthlyCost": cost(priceKeepCharging(account.Site)),
				})
			}
			riskFlags := []string{}
			_ = risk
			outMbps := scan.outMbps[inst.InstanceID]
			instances = append(instances, map[string]any{
				"region": scan.region, "instanceId": inst.InstanceID, "name": inst.Name, "status": inst.Status,
				"stoppedMode": inst.StoppedMode, "instanceChargeType": inst.InstanceChargeType,
				"internetChargeType": inst.InternetChargeType, "bandwidthMbps": inst.BandwidthMbps,
				"publicIp": inst.PublicIP, "ipv6": inst.IPv6, "zoneId": inst.ZoneID, "instanceType": inst.InstanceType,
				"outMbps": roundGB(outMbps), "guarded": guarded[inst.InstanceID],
			})
			_ = riskFlags
		}
		for _, eip := range scan.eips {
			if !eip.IsIdle() {
				continue
			}
			items = append(items, map[string]any{
				"type": "idle_eip", "risk": "medium", "region": scan.region,
				"resourceId": eip.AllocationID, "name": eip.IPAddress,
				"detail":               fmt.Sprintf("閒置 EIP %s 未綁定任何執行個體，仍收取保有費", eip.IPAddress),
				"canCleanup":           !eip.DeletionProtection && !strings.EqualFold(eip.ChargeType, "PrePaid") && eip.BandwidthPackageID == "",
				"estimatedMonthlyCost": cost(priceIdleEIP(account.Site)),
			})
		}
		for _, disk := range scan.disks {
			if !disk.IsUnattached() {
				continue
			}
			items = append(items, map[string]any{
				"type": "unattached_disk", "risk": "medium", "region": scan.region,
				"resourceId": disk.DiskID, "name": disk.DiskName,
				"detail":               fmt.Sprintf("雲碟 %d GiB 未掛載（%s），仍持續計費", disk.SizeGB, disk.Status),
				"canCleanup":           disk.Portable && !strings.EqualFold(disk.DiskChargeType, "PrePaid") && !strings.EqualFold(disk.Type, "system"),
				"estimatedMonthlyCost": cost(priceDisk(account.Site) * pricedSize(disk.SizeGB)),
			})
		}
		for _, snapshot := range scan.snapshots {
			if !snapshot.IsOrphan() {
				continue
			}
			items = append(items, map[string]any{
				"type": "old_snapshot", "risk": "low", "region": scan.region,
				"resourceId": snapshot.SnapshotID, "name": snapshot.SnapshotName,
				"detail":               fmt.Sprintf("快照 %d GiB 未被任何自訂映像引用", snapshot.SizeGB),
				"canCleanup":           snapshot.Usage == "" || snapshot.Usage == "none",
				"estimatedMonthlyCost": cost(priceSnapshot(account.Site) * pricedSize(snapshot.SizeGB)),
			})
		}
	}
	for _, item := range items {
		if risk, _ := item["risk"].(string); risk != "" {
			summary[risk]++
		}
	}
	riskOrder := map[string]int{"high": 0, "medium": 1, "low": 2}
	sort.SliceStable(items, func(i, j int) bool {
		left, _ := items[i]["risk"].(string)
		right, _ := items[j]["risk"].(string)
		if riskOrder[left] != riskOrder[right] {
			return riskOrder[left] < riskOrder[right]
		}
		leftRegion, _ := items[i]["region"].(string)
		rightRegion, _ := items[j]["region"].(string)
		if leftRegion != rightRegion {
			return leftRegion < rightRegion
		}
		leftID, _ := items[i]["resourceId"].(string)
		rightID, _ := items[j]["resourceId"].(string)
		return leftID < rightID
	})
	if len(scanErrs) > aliyunMaxErrors {
		scanErrs = scanErrs[:aliyunMaxErrors]
	}
	payload := map[string]any{
		"account":        map[string]any{"id": account.ID, "name": account.Name, "site": account.Site},
		"checkedAt":      now.UTC().Format(time.RFC3339),
		"cdt":            map[string]any{"enabled": cdtStatus.Enabled, "known": cdtStatus.Known, "error": cdtStatus.Error},
		"regionsScanned": len(scans), "skipped": skipped, "errors": scanErrs,
		"instances": instances, "items": items, "summary": summary,
		"partialFailure": len(scanErrs) > 0 || len(skipped) > 0 || cdtStatus.Error != "",
	}
	aliyunCacheSave(&s.aliyunMu, s.aliyunAudit, id, payload, len(scanErrs) > 0 || len(skipped) > 0 || cdtStatus.Error != "", s.now())
	writeJSON(w, http.StatusOK, payload)
}

// pricedSize 是計費容量下限：雲碟與快照的最小計費容量為 20 GiB。
func pricedSize(sizeGB int) float64 {
	if sizeGB < 20 {
		return 20
	}
	return float64(sizeGB)
}

// 預估月損單價（沿用社群實測的概略值，僅供排序與警示，不代表實際帳單）。
func priceIdleEIP(site string) float64 {
	if site == aliyun.SiteInternational {
		return 2.16
	}
	return 14.4
}

func priceDisk(site string) float64 {
	if site == aliyun.SiteInternational {
		return 0.045
	}
	return 0.30
}

func priceSnapshot(site string) float64 {
	if site == aliyun.SiteInternational {
		return 0.018
	}
	return 0.12
}

func priceKeepCharging(site string) float64 {
	if site == aliyun.SiteInternational {
		return 5.0
	}
	return 35
}

// scanAliyunRegions 並行掃描所有地域的實例／閒置 EIP／未掛載雲碟／快照與實例即時出向速率。
// 超過預算的地域標記為 skipped；單一呼叫失敗只記錄錯誤，不中斷整個掃描。
func scanAliyunRegions(client AliyunClient, deadline time.Time) (scans []aliyunRegionScan, skipped []string, errs []string) {
	// 初始化為空 slice 而非 nil，确保 JSON 序列化為 [] 而非 null（前端直接讀 .length）。
	scans = []aliyunRegionScan{}
	skipped = []string{}
	errs = []string{}
	regions, err := client.ListRegions()
	if err != nil {
		return scans, skipped, []string{"ListRegions: " + err.Error()}
	}
	jobs := make(chan string)
	results := make(chan aliyunRegionScan, len(regions))
	var wg sync.WaitGroup
	for worker := 0; worker < aliyunScanWorkers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for region := range jobs {
				results <- scanAliyunRegion(client, region, deadline)
			}
		}()
	}
	go func() {
		for _, region := range regions {
			jobs <- region
		}
		close(jobs)
	}()
	wg.Wait()
	close(results)
	for result := range results {
		if result.skipped {
			skipped = append(skipped, result.region)
			continue
		}
		errs = append(errs, result.errs...)
		scans = append(scans, result)
	}
	sort.Slice(scans, func(i, j int) bool { return scans[i].region < scans[j].region })
	sort.Strings(skipped)
	return scans, skipped, errs
}

func scanAliyunRegion(client AliyunClient, region string, deadline time.Time) aliyunRegionScan {
	scan := aliyunRegionScan{region: region, outMbps: map[string]float64{}}
	// 每個呼叫前檢查預算；超過即放棄後續呼叫並標記為未完成。
	step := func(name string, fn func() error) bool {
		if time.Now().After(deadline) {
			scan.skipped = true
			return false
		}
		if err := fn(); err != nil {
			scan.errs = append(scan.errs, fmt.Sprintf("%s %s: %v", region, name, err))
		}
		return true
	}
	if !step("DescribeInstances", func() error {
		instances, err := client.ListInstances(region)
		if err == nil {
			scan.instances = instances
		}
		return err
	}) {
		return scan
	}
	if !step("DescribeEipAddresses", func() error {
		eips, err := client.ListEIPs(region, "Available")
		if err == nil {
			scan.eips = eips
		}
		return err
	}) {
		return scan
	}
	if !step("DescribeDisks", func() error {
		disks, err := client.ListDisks(region, "Available")
		if err == nil {
			scan.disks = disks
		}
		return err
	}) {
		return scan
	}
	if !step("DescribeSnapshots", func() error {
		snapshots, err := client.ListSnapshots(region, "accomplished")
		if err == nil {
			scan.snapshots = snapshots
		}
		return err
	}) {
		return scan
	}
	if len(scan.instances) > 0 {
		targets := make([]aliyun.CMSTarget, 0, len(scan.instances))
		for _, inst := range scan.instances {
			targets = append(targets, aliyun.CMSTarget{InstanceID: inst.InstanceID, IP: inst.PublicIP})
		}
		// 即時速率屬加值資訊，查詢失敗不記錄為錯誤。
		_ = step("DescribeMetricLast", func() error {
			rates, err := client.InstancesOutboundMbps(region, targets, time.Now())
			if err == nil && rates != nil {
				scan.outMbps = rates
			}
			return nil
		})
	}
	return scan
}

// guardedAliyunInstances 回傳守護設定中引用此帳號的實例 ID 集合。
func (s *Server) guardedAliyunInstances(accountID int64) map[string]bool {
	out := map[string]bool{}
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return out
	}
	for _, user := range guardconfig.Users(cfg) {
		if int64(guardconfig.GetFloat(user, "account_id", 0)) == accountID {
			if id := guardconfig.GetStr(user, "instance_id"); id != "" {
				out[id] = true
			}
		}
	}
	return out
}

// --- 系統事件 ---

func (s *Server) handleAliyunAccountEvents(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	if payload, ok := aliyunCacheLookup(&s.aliyunMu, s.aliyunEvents, id, refresh, s.now()); ok {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	now := s.now()
	regions, err := client.ListRegions()
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取地域清單失敗: "+err.Error())
		return
	}
	type regionEvents struct {
		region  string
		events  []aliyun.InstanceEvent
		errText string
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	all := []regionEvents{}
	deadline := time.Now().Add(aliyunAuditBudget)
	sem := make(chan struct{}, aliyunScanWorkers)
	for _, region := range regions {
		if time.Now().After(deadline) {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(region string) {
			defer wg.Done()
			defer func() { <-sem }()
			entry := regionEvents{region: region}
			if events, err := client.ListInstanceHistoryEvents(region); err != nil {
				entry.errText = err.Error()
			} else {
				entry.events = events
			}
			mu.Lock()
			all = append(all, entry)
			mu.Unlock()
		}(region)
	}
	wg.Wait()
	events := []map[string]any{}
	errs := []string{}
	for _, entry := range all {
		if entry.errText != "" {
			errs = append(errs, fmt.Sprintf("%s: %s", entry.region, entry.errText))
			continue
		}
		for _, event := range entry.events {
			events = append(events, map[string]any{
				"region": entry.region, "instanceId": event.InstanceID, "eventId": event.EventID, "type": event.Type,
				"cycleStatus": event.CycleStatus, "notBefore": event.NotBefore, "publishTime": event.PublishTime,
				"impactLevel": event.ImpactLevel, "reason": event.Reason,
			})
		}
	}
	sort.Slice(events, func(i, j int) bool {
		return fmt.Sprint(events[i]["notBefore"]) < fmt.Sprint(events[j]["notBefore"])
	})
	if len(errs) > aliyunMaxErrors {
		errs = errs[:aliyunMaxErrors]
	}
	payload := map[string]any{
		"checkedAt": now.UTC().Format(time.RFC3339), "events": events, "errors": errs,
		"partialFailure": len(errs) > 0,
	}
	aliyunCacheSave(&s.aliyunMu, s.aliyunEvents, id, payload, len(errs) > 0, s.now())
	writeJSON(w, http.StatusOK, payload)
}

// --- 實例運維 ---

func aliyunInstanceTarget(w http.ResponseWriter, r *http.Request) (int64, string, string, bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return 0, "", "", false
	}
	region := strings.TrimSpace(r.PathValue("region"))
	instanceID := strings.TrimSpace(r.PathValue("instanceId"))
	if !aliyunRegionPattern.MatchString(region) || !aliyunInstanceIDPattern.MatchString(instanceID) {
		writeError(w, http.StatusBadRequest, "地域或執行個體 ID 格式無效。")
		return 0, "", "", false
	}
	return id, region, instanceID, true
}

// handleAliyunInstanceStart 啟動 ECS 實例（機器管理頁的開機操作）。
func (s *Server) handleAliyunInstanceStart(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.StartInstance(region, instanceID); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_start", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "開機失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_start", "success", nil)
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已送出開機請求"})
}

func (s *Server) handleAliyunInstanceReboot(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		ForceStop bool `json:"forceStop"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.RebootInstance(region, instanceID, body.ForceStop); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_reboot", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "重開實例失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_reboot", "success", map[string]any{"forceStop": body.ForceStop})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已送出重開請求"})
}

// handleAliyunInstanceStopMode 以指定停機模式關機。若該實例受守護管理，成功後自動暫停其監控，
// 否則下一輪保活會把它重新開機。
func (s *Server) handleAliyunInstanceStopMode(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Mode      string `json:"mode"`
		ForceStop bool   `json:"forceStop"`
	}
	if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.Mode) == "" {
		writeError(w, http.StatusBadRequest, "mode 為必填（StopCharging 或 KeepCharging）")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if err := client.StopInstanceWithMode(region, instanceID, mode, body.ForceStop); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_stop_mode", "failure", map[string]any{"mode": mode, "error": err.Error()})
		if errors.Is(err, aliyun.ErrStopModeUnsupported) {
			writeError(w, http.StatusConflict, "此實例不支援省錢停機（StopCharging）："+err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "關機失敗: "+err.Error())
		return
	}
	paused := s.pauseGuardInstance(id, region, instanceID)
	s.logAliyunInstance(id, region, instanceID, "aliyun_stop_mode", "success", map[string]any{"mode": mode, "monitorPaused": paused})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "monitorPaused": paused,
		"message": "已送出關機請求" + map[bool]string{true: "，並已暫停此實例的守護監控", false: ""}[paused],
	})
}

// handleAliyunInstanceBandwidth 調整公網出向頻寬（1–100 Mbps），用於臨界限速。
func (s *Server) handleAliyunInstanceBandwidth(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Mbps *int `json:"mbps"`
	}
	if err := readJSON(r, &body); err != nil || body.Mbps == nil {
		writeError(w, http.StatusBadRequest, "mbps 為必填（1–100）")
		return
	}
	if *body.Mbps < 1 || *body.Mbps > 100 {
		writeError(w, http.StatusBadRequest, "按量實例的公網頻寬須介於 1–100 Mbps；填 0 會中斷網路")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ModifyBandwidth(region, instanceID, *body.Mbps); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_bandwidth", "failure", map[string]any{"mbps": *body.Mbps, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "調整頻寬失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_bandwidth", "success", map[string]any{"mbps": *body.Mbps})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": fmt.Sprintf("已將公網頻寬調整為 %d Mbps", *body.Mbps)})
}

// pauseGuardInstance 暫停監控引用此帳號實例的守護項目；回傳是否有調整。
func (s *Server) pauseGuardInstance(accountID int64, region, instanceID string) bool {
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return false
	}
	changed := false
	for _, user := range guardconfig.Users(cfg) {
		if int64(guardconfig.GetFloat(user, "account_id", 0)) != accountID ||
			guardconfig.GetStr(user, "instance_id") != instanceID {
			continue
		}
		if region != "" && guardconfig.GetStr(user, "region") != region {
			continue
		}
		user["paused"] = true
		changed = true
	}
	if changed {
		_ = guardconfig.Save(s.deps.GuardPaths.Config, cfg)
	}
	return changed
}

// dropAliyunInstanceCaches 在實例變更後清掉體檢與事件快取。
func (s *Server) dropAliyunInstanceCaches(accountID int64) {
	aliyunCacheDrop(&s.aliyunMu, s.aliyunAudit, accountID)
	aliyunCacheDrop(&s.aliyunMu, s.aliyunEvents, accountID)
}

func (s *Server) logAliyunOp(accountID int64, action, status, detail string) {
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, Status: status, Detail: &detail, AliyunAccountID: &accountID,
	})
}

func (s *Server) logAliyunInstance(accountID int64, region, instanceID, action, status string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	text := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, Region: &region, InstanceID: &instanceID, Status: status, Detail: &text, AliyunAccountID: &accountID,
	})
}
