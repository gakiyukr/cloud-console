// 本檔對應 Python 版 run_cycle / update_state / prefetch_instance_statuses /
// is_due / scheduler_wait_seconds / cdt_monthly_reset_due 等調度層函式。
package guard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	"github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	"github.com/gakiyukr/cloud-console/internal/aliyunguard/state"
	"github.com/gakiyukr/cloud-console/internal/aliyunguard/xtime"
)

// cachedTraffic 單輪檢測內的 CDT 帳號級流量快取（含負快取：失敗也快取），
// 對應 query_cdt_traffic_gb_for_cycle 的 cycle_cache。
type cachedTraffic struct {
	gb  float64
	err error
}

// statusResult 批量 ECS 狀態查詢的單實例結果（含錯誤，對應 cycle cache 的 (None, err)）。
type statusResult struct {
	status string
	err    error
}

// maxHistory 對應 Python 版 history[-576:] 的環形上限。
const maxHistory = 576

// 批量查詢鉤子，測試中可替換。
var batchStatusFn = aliyun.DescribeInstances

func cdtTrafficForCycle(ak, sk string, cache map[string]cachedTraffic) (float64, error) {
	sum := sha256.Sum256([]byte(ak + "\x00" + sk))
	key := string(sum[:])
	if cache != nil {
		if c, ok := cache[key]; ok {
			return c.gb, c.err
		}
	}
	gb, err := aliyunListTraffic(ak, sk)
	if cache != nil {
		cache[key] = cachedTraffic{gb: gb, err: err}
	}
	return gb, err
}

// aliyunListTraffic 包裝 CDT 流量查詢，var 形式便於測試時替換。
var aliyunListTraffic = func(ak, sk string) (float64, error) {
	return aliyun.ListCdtInternetTraffic(ak, sk)
}

// 以下鉤子預設為 nil：nil 時單輪不額外呼叫阿里雲 API，完全沿用舊行為；
// 主程式（cmd/cloud-console）會把它們接上 aliyun.Account 的新 API。
var (
	aliyunCDTStatusFn        func(ak, sk string) aliyun.CDTServiceStatus
	aliyunTrafficBreakdownFn func(ak, sk string) ([]aliyun.CDTRegionTraffic, error)
	aliyunInstanceRatesFn    func(ak, sk, region string, ids []string) (map[string]float64, error)
)

// cdtStatusCache 是單輪內以憑證為 key 的 CDT 狀態快取（含失敗負快取）。
type cdtStatusCacheEntry struct {
	status aliyun.CDTServiceStatus
}

// cdtStatusForCycle 回傳此憑證本輪的 CDT 開通狀態；未接線時回 Known=false。
func cdtStatusForCycle(ak, sk string, cache map[string]cdtStatusCacheEntry) aliyun.CDTServiceStatus {
	if aliyunCDTStatusFn == nil {
		return aliyun.CDTServiceStatus{}
	}
	sum := sha256.Sum256([]byte(ak + "\x00" + sk))
	key := string(sum[:])
	if cache != nil {
		if entry, ok := cache[key]; ok {
			return entry.status
		}
	}
	status := aliyunCDTStatusFn(ak, sk)
	if cache != nil {
		cache[key] = cdtStatusCacheEntry{status: status}
	}
	return status
}

// breakdownCache 是單輪內以憑證為 key 的 CDT 流量明細快取。
type breakdownCacheEntry struct {
	breakdown []aliyun.CDTRegionTraffic
	err       error
}

// poolTrafficForCycle 回傳指定地域所屬流量池的用量（GB）；
// 取不到明細時回 (0, false)，呼叫端退回帳號總量。
func poolTrafficForCycle(ak, sk, region string, cache map[string]breakdownCacheEntry) (float64, bool) {
	if aliyunTrafficBreakdownFn == nil {
		return 0, false
	}
	sum := sha256.Sum256([]byte(ak + "\x00" + sk))
	key := string(sum[:])
	var entry breakdownCacheEntry
	if cache != nil {
		if cached, ok := cache[key]; ok {
			entry = cached
		} else {
			entry.breakdown, entry.err = aliyunTrafficBreakdownFn(ak, sk)
			cache[key] = entry
		}
	} else {
		entry.breakdown, entry.err = aliyunTrafficBreakdownFn(ak, sk)
	}
	if entry.err != nil || entry.breakdown == nil {
		return 0, false
	}
	return aliyun.PoolTraffic(entry.breakdown, aliyun.TrafficPool(region)), true
}

// prefetchTrafficRates 依 (ak,sk,region) 分組批量查 CMS 即時出向速率；
// 失敗靜默略過（僅供顯示，不參與開關機決策）。
func prefetchTrafficRates(users []map[string]any) map[string]float64 {
	if aliyunInstanceRatesFn == nil || len(users) == 0 {
		return nil
	}
	type group struct {
		ak, sk, region string
		ids            []string
	}
	groups := map[string]*group{}
	order := []string{}
	for _, user := range users {
		ak, sk := config.GetStr(user, "ak"), config.GetStr(user, "sk")
		region, id := config.GetStr(user, "region"), config.GetStr(user, "instance_id")
		if id == "" {
			continue
		}
		key := ak + "\x00" + sk + "\x00" + region
		g, ok := groups[key]
		if !ok {
			g = &group{ak: ak, sk: sk, region: region}
			groups[key] = g
			order = append(order, key)
		}
		g.ids = append(g.ids, id)
	}
	out := map[string]float64{}
	for _, key := range order {
		g := groups[key]
		rates, err := aliyunInstanceRatesFn(g.ak, g.sk, g.region, g.ids)
		if err != nil {
			continue
		}
		for _, id := range g.ids {
			if rate, ok := rates[id]; ok {
				out[statusCacheKey(g.ak, g.sk, g.region, id)] = rate
			}
		}
	}
	return out
}

// statusCacheKey 批量狀態快取的 key：憑證 + region + 實例 ID，對應 ecs_status_cache_key()。
func statusCacheKey(ak, sk, region, instanceID string) string {
	return ak + "\x00" + sk + "\x00" + region + "\x00" + instanceID
}

// prefetchStatuses 對應 query_instance_statuses / prefetch_instance_statuses：
// 依（憑證, region）分組，每組一次 DescribeInstances 批量查詢。
// 回傳 map[key]statusResult；無使用者時回傳 nil（CheckOne 退回單查路徑）。
func prefetchStatuses(users []map[string]any) map[string]statusResult {
	if len(users) == 0 {
		return nil
	}
	type group struct {
		ak, sk, region string
		ids            []string
	}
	groups := map[string]*group{}
	order := []string{}
	for _, u := range users {
		ak, sk := config.GetStr(u, "ak"), config.GetStr(u, "sk")
		region, id := config.GetStr(u, "region"), config.GetStr(u, "instance_id")
		if id == "" {
			continue
		}
		key := ak + "\x00" + sk + "\x00" + region
		g, ok := groups[key]
		if !ok {
			g = &group{ak: ak, sk: sk, region: region}
			groups[key] = g
			order = append(order, key)
		}
		g.ids = append(g.ids, id)
	}
	out := map[string]statusResult{}
	for _, key := range order {
		g := groups[key]
		statuses, err := batchStatusFn(g.ak, g.sk, g.region, g.ids)
		for _, id := range g.ids {
			k := statusCacheKey(g.ak, g.sk, g.region, id)
			switch {
			case err != nil:
				out[k] = statusResult{"", err}
			case statuses == nil:
				out[k] = statusResult{"", fmt.Errorf("ECS 批量查询缺少实例结果")}
			default:
				if s, ok := statuses[id]; ok && s != "" {
					out[k] = statusResult{s, nil}
				} else {
					out[k] = statusResult{"", fmt.Errorf("区域 %s 中未找到实例 %s", g.region, id)}
				}
			}
		}
	}
	return out
}

// IsDue 判斷是否該執行完整檢測輪，對應 is_due()：優先 epoch，fallback ISO 時間戳。
func IsDue(cfg, st map[string]any, now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	lastAny, exists := st["last_cycle_epoch"]
	if !exists || lastAny == nil || lastAny == float64(0) {
		lastAny = st["last_cycle_finished_at"]
	}
	if lastAny == nil {
		return true
	}
	last, ok := xtime.ParseStamp(lastAny)
	if !ok {
		return true
	}
	return now.Sub(last).Seconds() >= float64(config.GetInt(cfg, "interval_seconds", 300))
}

// MonthlyResetDue 判斷 CDT 月結算補檢是否到期，對應 cdt_monthly_reset_due()：
// 三級 fallback——cdt_month_checked 字串 → ISO 時間戳 → epoch。
func MonthlyResetDue(st map[string]any, now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	currentMonth := xtime.MonthKey(now)
	if checked, _ := st["cdt_month_checked"].(string); checked != "" {
		return checked != currentMonth
	}
	previous := st["last_cycle_started_at"]
	if previous == nil {
		previous = st["last_cycle_finished_at"]
	}
	if previous != nil {
		if t, ok := xtime.ParseStamp(previous); ok {
			return xtime.MonthKey(t) != currentMonth
		}
	}
	if epoch, ok := st["last_cycle_epoch"].(float64); ok {
		return xtime.MonthKey(time.Unix(int64(epoch), 0)) != currentMonth
	}
	return false
}

// SchedulerWait 計算守護迴圈睡眠秒數，對應 scheduler_wait_seconds()：
// 取「距下次完整檢測」與「距下一分鐘邊界」較小者，確保每分鐘醒來檢查排程。
func SchedulerWait(cfg, st map[string]any) time.Duration {
	now := float64(time.Now().UnixNano()) / 1e9
	regular := 60.0
	if last, ok := st["last_cycle_epoch"].(float64); ok && last > 0 {
		interval := float64(config.GetInt(cfg, "interval_seconds", 300))
		regular = interval - (now - last)
		if regular < 1 {
			regular = 1
		}
	}
	minuteWait := 60.05 - math.Mod(now, 60)
	wait := math.Min(regular, minuteWait)
	if wait < 1 {
		wait = 1
	}
	return time.Duration(wait * float64(time.Second))
}

// RunCycle 執行一輪完整檢測：批量預查 ECS 狀態、逐實例 CheckOne、
// 更新 state（含 history 環）、組裝彙總並通知。
func RunCycle(paths config.Paths, cfg, st map[string]any, dryRun, noNotify bool) []*CheckResult {
	now := time.Now()
	startedAt := now
	start := time.Now()

	// run_id / run_result 對稱日誌（借鑑上游 spot_ddns 主流程模式）：
	// 每輪以固定格式開始/結束各一行，result 為機器可讀枚舉，便於事後 grep 統計。
	runID := startedAt.Format("20060102-150405")
	if dryRun {
		runID += "-dry"
	}
	Logger.Printf("===== 检测轮开始 run_id=%s at=%s =====", runID, startedAt.Format(xtime.ISOFormat))

	users := config.Users(cfg)
	instances, _ := st["instances"].(map[string]any)
	if instances == nil {
		instances = map[string]any{}
	}
	prevInstances := instances // should_notify 需要比對更新前的狀態

	// 補檢旗標：跨月第一輪強制刷新帳單快取（cdt_month_checked 由 updateState 統一記錄）
	monthlyDue := MonthlyResetDue(st, now)

	ecsCache := prefetchStatuses(users)
	cdtCache := map[string]cachedTraffic{}
	cdtStatusCache := map[string]cdtStatusCacheEntry{}
	breakdownCache := map[string]breakdownCacheEntry{}
	rateCache := prefetchTrafficRates(users)
	results := make([]*CheckResult, 0, len(users))
	for _, user := range users {
		instanceID := config.GetStr(user, "instance_id")
		prev, _ := prevInstances[instanceID].(map[string]any)
		action := ScheduleTransition(user, prev, now)
		result := CheckOneWithContext(user, cfg, dryRun, now, action, cdtCache, ecsCache, st, monthlyDue && !dryRun,
			cdtStatusCache, breakdownCache, rateCache)
		results = append(results, result)
		// per-instance 獨立日誌（instance_log_enabled 時逐筆寫入）
		WriteInstanceLog(paths, user, CheckResultEntry(result), dryRun, "周期检测")
		if !dryRun {
			auditGuardResult(user, result)
		}
	}

	summary := BuildSummary(results, startedAt, dryRun)

	// 通知（notification_mode：always / events / errors；errors 模式下有錯誤仍通知）。
	// 沒有任何實例時不發通知，避免空守護設定每輪產生 Telegram 未配置錯誤。
	notifyErr := error(nil)
	if !noNotify && len(results) > 0 && ShouldNotify(cfg, results, prevInstances) {
		if err := notifySummary(cfg, results, startedAt, dryRun); err != nil {
			notifyErr = err
			Logger.Errorf("[Telegram] 通知发送失败: %v", err)
		}
	}

	updateState(st, results, startedAt, time.Since(start), summary, notifyErr, dryRun)
	_ = state.Save(paths.State, st)

	// 結束日誌：result 枚舉（errors=N 為實例錯誤數，notify_failed 為通知失敗）
	errorCount := 0
	actions := 0
	for _, r := range results {
		if r.Level == "error" {
			errorCount++
		}
		if r.ActionPerformed {
			actions++
		}
	}
	resultStr := "ok"
	switch {
	case errorCount > 0:
		resultStr = fmt.Sprintf("errors=%d", errorCount)
	case dryRun:
		resultStr = "dry_run"
	}
	if actions > 0 {
		resultStr += fmt.Sprintf(" actions=%d", actions)
	}
	if notifyErr != nil {
		resultStr += " notify_failed"
	}
	Logger.Printf("===== 检测轮结束 run_id=%s result=%s instances=%d cost=%.2fs =====",
		runID, resultStr, len(results), time.Since(start).Seconds())
	return results
}

// updateState 對應 Python 版 update_state()：
//   - last_cycle_epoch 與 cdt_month_checked 僅在非 dry-run 輪寫入
//   - schedule_signature / schedule_target 僅在非 dry-run 且未暫停時更新，否則沿用前值
//   - 非 dry-run 輪追加 history 環（上限 576 筆）
func updateState(
	st map[string]any,
	results []*CheckResult,
	startedAt time.Time,
	duration time.Duration,
	summary string,
	notifyErr error,
	dryRun bool,
) {
	finishedAt := time.Now()
	st["last_cycle_started_at"] = startedAt.Format(xtime.ISOFormat)
	st["last_cycle_finished_at"] = finishedAt.Format(xtime.ISOFormat)
	st["last_cycle_duration_seconds"] = math.Round(duration.Seconds()*1000) / 1000
	errorCount := 0
	for _, r := range results {
		if r.Level == "error" {
			errorCount++
		}
	}
	st["last_cycle_error_count"] = errorCount
	st["last_cycle_ok"] = errorCount == 0
	st["last_summary"] = summary
	st["cycle_count"] = toInt(st["cycle_count"]) + 1
	if notifyErr != nil {
		st["telegram_error"] = notifyErr.Error()
	} else {
		st["telegram_error"] = nil
	}
	if !dryRun {
		st["last_cycle_epoch"] = startedAt.Unix()
		st["cdt_month_checked"] = xtime.MonthKey(startedAt)
	}

	instances, _ := st["instances"].(map[string]any)
	if instances == nil {
		instances = map[string]any{}
		st["instances"] = instances
	}
	for _, item := range results {
		previous, _ := instances[item.InstanceID].(map[string]any)
		instanceState := map[string]any{
			"cdt_enabled":      item.CDTEnabled,
			"cdt_known":        item.CDTKnown,
			"cdt_error":        nilIfEmpty(item.CDTError),
			"pool":             item.Pool,
			"free_quota_gb":    item.FreeQuotaGB,
			"traffic_out_mbps": item.TrafficOutMbps,
			"name":             item.Name,
			"traffic_gb":       item.TrafficGB,
			"limit_gb":         item.LimitGB,
			"status_after":     item.StatusAfter,
			"bill_amount":      item.BillAmount,
			"bill_currency":    item.BillCurrency,
			"bill_error":       nilIfEmpty(item.BillError),
			"bill_checked_at":  item.BillCheckedAt,
			"bill_from_cache":  item.BillFromCache,
			"level":            item.Level,
			"message":          item.Message,
			"checked_at":       startedAt.Format(xtime.ISOFormat),
		}
		if !dryRun && !item.Paused {
			if item.ScheduleEnabled {
				instanceState["schedule_signature"] = ComposeScheduleSignature(item.ScheduleStartTime, item.ScheduleStopTime, item.ScheduleTimezone)
			} else {
				instanceState["schedule_signature"] = "disabled"
			}
			instanceState["schedule_target"] = item.ScheduleTarget
		} else {
			// dry-run 或暫停：沿用前值，避免污染排程遷移偵測的指紋
			for _, field := range []string{"schedule_signature", "schedule_target"} {
				if v, ok := previous[field]; ok {
					instanceState[field] = v
				}
			}
		}
		instances[item.InstanceID] = instanceState
	}

	if !dryRun {
		history, _ := st["history"].([]any)
		entry := map[string]any{
			"at": startedAt.Format(xtime.ISOFormat),
			"instances": func() map[string]any {
				m := map[string]any{}
				for _, item := range results {
					m[item.InstanceID] = map[string]any{
						"traffic_gb":       item.TrafficGB,
						"status":           item.StatusAfter,
						"status_before":    item.StatusBefore,
						"status_after":     item.StatusAfter,
						"bill_amount":      item.BillAmount,
						"action":           item.Action,
						"action_performed": item.ActionPerformed,
						"message":          item.Message,
						"level":            item.Level,
					}
				}
				return m
			}(),
		}
		history = append(history, entry)
		if len(history) > maxHistory {
			history = history[len(history)-maxHistory:]
		}
		st["history"] = history
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func toInt(v any) int {
	f, _ := v.(float64)
	return int(f)
}

// cycleLockStaleAfter 是鎖檔被視為陳舊的年齡；大幅放寬以容納慢速雲端 API 的長輪次。
const cycleLockStaleAfter = 4 * time.Hour

// acquireCycleLock / releaseCycleLock 以鎖檔防止多輪檢測並行，對應 cycle_lock()。
// 陳舊判定同時檢查 mtime 與鎖檔內 pid：pid 仍存活時不偷鎖；
// 釋放時先核對內容為自己寫入的 token，避免誤刪其他行程的鎖。
func acquireCycleLock(paths config.Paths) (func(), bool) {
	lockPath := filepath.Join(filepath.Dir(paths.Config), "cycle.lock")
	if info, err := os.Stat(lockPath); err == nil {
		stale := time.Since(info.ModTime()) >= cycleLockStaleAfter
		pid, pidErr := readLockPID(lockPath)
		if !stale || (pidErr == nil && pidAlive(pid)) {
			return nil, false
		}
		_ = os.Remove(lockPath)
	}
	token := fmt.Sprintf("pid=%d\nnonce=%d\n", os.Getpid(), time.Now().UnixNano())
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false
	}
	_, _ = f.WriteString(token)
	_ = f.Close()
	return func() {
		// 只移除仍由自己持有的鎖。
		raw, err := os.ReadFile(lockPath)
		if err == nil && string(raw) == token {
			_ = os.Remove(lockPath)
		}
	}, true
}

func readLockPID(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "pid=") {
			return strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid=")))
		}
	}
	return 0, fmt.Errorf("鎖檔缺少 pid")
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return errors.Is(err, syscall.EPERM)
	}
	return true
}

// WireAccountAPIs 接上 aliyun.Account 的 CDT 狀態／流量明細／CMS 速率 API；
// 由主程式呼叫一次，讓守護在每輪檢測中使用這些資料（未呼叫時完全維持舊行為）。
func WireAccountAPIs() {
	aliyunCDTStatusFn = func(ak, sk string) aliyun.CDTServiceStatus {
		return aliyun.NewAccount(ak, sk, "").GetCDTServiceStatus()
	}
	aliyunTrafficBreakdownFn = aliyun.ListCdtInternetTrafficBreakdown
	aliyunInstanceRatesFn = func(ak, sk, region string, ids []string) (map[string]float64, error) {
		return aliyun.InstancesOutboundMbps(ak, sk, region, ids)
	}
}
