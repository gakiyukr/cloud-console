// Account 門面：以一組憑證存取多個阿里雲服務（ECS/VPC/CMS/CDT/BSS）。
// 既有 api.go 的函式各自寫死 domain/version 且無法導向假伺服器；
// 新增的 API 一律經過 Account 與套件級工廠鉤子 newAccountClient，
// 讓單元測試可以把請求導向 httptest。
package aliyun

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 帳號站點：決定 BSS 端點與 CDT 免費額度（中國內地 20 GB／非內地 200 GB）。
const (
	SiteChina         = "china"
	SiteInternational = "international"
)

// 各服務的 API 版本（阿里雲 POP 端點版本）。
const (
	ecsVersion = "2014-05-26"
	vpcVersion = "2016-04-28"
	cmsVersion = "2019-01-07"
	cdtVersion = "2021-08-13"
	bssVersion = "2017-12-14"
)

// newAccountClient 為套件級工廠鉤子：Account 的所有 API 都經此建立 Client，
// 測試可覆寫以導向 httptest（比照 discovery.go 的 NewDiscoveryClient）。
var newAccountClient = New

// Account 對應一組阿里雲憑證與其站點。
type Account struct {
	AK   string
	SK   string
	Site string
	// sleep 於唯讀重試的退避期間呼叫；測試可換成空操作。
	sleep func(time.Duration)
}

// NewAccount 建立 Account；site 非 international 一律視為 china。
func NewAccount(ak, sk, site string) *Account {
	if site != SiteInternational {
		site = SiteChina
	}
	return &Account{AK: ak, SK: sk, Site: site, sleep: time.Sleep}
}

// service 是（endpoint domain, API 版本）組合。
type service struct {
	domain  string
	version string
}

func (a *Account) ecs(region string) service {
	return service{"ecs." + region + ".aliyuncs.com", ecsVersion}
}

// ecsCentral 是帳號級 ECS 端點（DescribeRegions 等不綁地域的查詢）。
func (a *Account) ecsCentral() service { return service{"ecs.aliyuncs.com", ecsVersion} }

func (a *Account) vpc(region string) service {
	return service{"vpc." + region + ".aliyuncs.com", vpcVersion}
}

func (a *Account) cms(region string) service {
	return service{"metrics." + region + ".aliyuncs.com", cmsVersion}
}

func (a *Account) cdt() service { return service{"cdt.aliyuncs.com", cdtVersion} }

// bss 依站點選擇費用中心端點：國際站與中國站的帳號資料不互通。
func (a *Account) bss() service {
	if a.Site == SiteInternational {
		return service{"business.ap-southeast-1.aliyuncs.com", bssVersion}
	}
	return service{"business.aliyuncs.com", bssVersion}
}

// call 執行一次 RPC。唯讀 action（Describe/List/Query/Get 前綴）遇到可重試的
// 傳輸錯誤或 5xx 時退避重試（1s、2s）；寫入 action 不重試，避免重複下單。
func (a *Account) call(s service, action string, params map[string]string) (map[string]any, error) {
	attempts := 1
	if isReadOnlyAction(action) {
		attempts = 3
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			a.sleep(time.Duration(attempt) * time.Second)
		}
		data, err := newAccountClient(a.AK, a.SK, s.domain, s.version).Call(action, params)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if !IsRetryable(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

func isReadOnlyAction(action string) bool {
	for _, prefix := range []string{"Describe", "List", "Query", "Get"} {
		if strings.HasPrefix(action, prefix) {
			return true
		}
	}
	return false
}

// callSensitive 執行含密碼／公鑰／Userdata 的寫入 RPC；敏感欄位走 POST body，
// 且不重試以避免重複下單。
func (a *Account) callSensitive(s service, action string, params map[string]string) (map[string]any, error) {
	return newAccountClient(a.AK, a.SK, s.domain, s.version).callSensitive(action, params)
}

// CredentialsValid 以一次只讀 RPC 驗證 AK/SK 是否有效（簽名錯誤視為無效）。
// 供 migrate 判別 DB 中的 SK 是否已輪換，避免將舊 SK 回寫 guard config。
func (a *Account) CredentialsValid() bool {
	if a.AK == "" || a.SK == "" {
		return false
	}
	_, err := a.call(a.ecsCentral(), "DescribeRegions", nil)
	if err == nil {
		return true
	}
	return !strings.Contains(err.Error(), "SignatureDoesNotMatch") &&
		!strings.Contains(err.Error(), "InvalidAccessKeyId") &&
		!strings.Contains(err.Error(), "Forbidden.RAM")
}

// paged 以 PageNumber/PageSize 翻頁，累加 listPath 指向的陣列；
// 不足一頁或達 TotalCount 即停止，最多 20 頁以防無限迴圈。
func (a *Account) paged(s service, action string, params map[string]string, listPath ...string) ([]map[string]any, error) {
	out := []map[string]any{}
	for page := 1; page <= 20; page++ {
		query := map[string]string{}
		for k, v := range params {
			query[k] = v
		}
		query["PageNumber"] = fmt.Sprintf("%d", page)
		query["PageSize"] = "100"
		data, err := a.call(s, action, query)
		if err != nil {
			return nil, err
		}
		items := nestedSlice(data, listPath...)
		out = append(out, toMaps(items)...)
		total := jsonFloat(data, "TotalCount")
		if len(items) < 100 || (total > 0 && float64(len(out)) >= total) {
			break
		}
	}
	return out, nil
}

// IsSiteMismatch 判斷 BSS 錯誤是否為「憑證不屬於此站點」（authsitefail/notapplicable），
// 供呼叫端提示使用者修正帳號的站點設定。
func IsSiteMismatch(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authsitefail") || strings.Contains(msg, "notapplicable")
}

// --- 通用 JSON 轉換輔助（供 Account API 使用） ---

// toMaps 過濾出 []any 中的 JSON 物件。
func toMaps(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// nestedMap 依路徑逐層取出 JSON 物件；任一層不是物件回傳 nil。
func nestedMap(m map[string]any, path ...string) map[string]any {
	cur := m
	for _, key := range path {
		next, ok := cur[key].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// sliceOrJSONString 接受 JSON 陣列或「JSON 字串形式的陣列」
// （CDT 的 TrafficDetails、CMS 的 Datapoints 兩種形式都會出現）。
func sliceOrJSONString(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case string:
		var out []any
		if json.Unmarshal([]byte(typed), &out) == nil {
			return out
		}
	}
	return nil
}

// listField 取出清單欄位：先試 m[key] 為陣列／JSON 字串；若 m[key] 是物件，
// 再依序試其內層 innerKey（BSS 常見的 {"Items":{"Item":[…]}} 形式）。
func listField(m map[string]any, key string, innerKey ...string) []any {
	if m == nil {
		return nil
	}
	if items := sliceOrJSONString(m[key]); items != nil {
		return items
	}
	if nested, ok := m[key].(map[string]any); ok {
		for _, inner := range innerKey {
			if items := sliceOrJSONString(nested[inner]); items != nil {
				return items
			}
		}
	}
	return nil
}

// floatAny 自 JSON 值取數值；接受數字、數字字串與 json.Number。
func floatAny(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case json.Number:
		f, _ := typed.Float64()
		return f
	case string:
		var f float64
		if json.Unmarshal([]byte(typed), &f) == nil {
			return f
		}
	}
	return 0
}

// intAny 自 JSON 值取整數（接受數字或數字字串）。
func intAny(value any) int { return int(floatAny(value)) }

// strAny 自 JSON 值取字串；接受字串或數字。
func strAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return fmt.Sprintf("%v", typed)
	case json.Number:
		return typed.String()
	case bool:
		if typed {
			return "true"
		}
		return "false"
	}
	return ""
}

// boolAny 自 JSON 值取布林；接受布林、"true"/"false" 字串與 0/1。
func boolAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(typed, "true") || typed == "1"
	case float64:
		return typed != 0
	}
	return false
}

// jsonParam 把值編成 JSON 字串，供需要陣列/物件形式的請求參數使用。
func jsonParam(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
