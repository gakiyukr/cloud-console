// CDT（雲數據傳輸）API：服務開通狀態自檢與按地域/產品拆解的流量明細。
// 未開通 CDT 的帳號跑公網流量會按一般高價計費、完全沒有免費額度，
// 這是守護最需要先揭露的隱形扣費陷阱。
package aliyun

import "strings"

// CDTServiceStatus 是帳號的 CDT 開通狀態。
type CDTServiceStatus struct {
	// Enabled 僅在 Known 為 true 時有意義。
	Enabled bool `json:"enabled"`
	// Known=false 代表「待複核」：查詢失敗或回應格式不是預期的布林值。
	Known bool `json:"known"`
	// CrossBorder 為跨境 CDT 狀態；查不到時為 nil（盡力而為，不影響主狀態）。
	CrossBorder *bool  `json:"crossBorder,omitempty"`
	Error       string `json:"error,omitempty"`
}

// CDTProductTraffic 是單一產品（ecs/eip…）於某地域的流量。
type CDTProductTraffic struct {
	Product string  `json:"product"`
	Bytes   float64 `json:"bytes"`
}

// CDTRegionTraffic 是單一地域的 CDT 流量合計與產品拆解。
type CDTRegionTraffic struct {
	Region   string              `json:"region"`
	Bytes    float64             `json:"bytes"`
	Products []CDTProductTraffic `json:"products"`
}

// GetCDTServiceStatus 查詢 CDT 是否已開通；主狀態查詢失敗時回 Known=false 並帶錯誤，
// 跨境狀態查詢失敗則靜默忽略。
func (a *Account) GetCDTServiceStatus() CDTServiceStatus {
	status := CDTServiceStatus{}
	data, err := a.call(a.cdt(), "GetCdtServiceStatus", nil)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	// Enabled 必須是布林值；其他型別視為狀態未知而非「未開通」，避免誤判。
	if enabled, ok := data["Enabled"].(bool); ok {
		status.Known, status.Enabled = true, enabled
	}
	if cb, err := a.call(a.cdt(), "GetCdtCbServiceStatus", nil); err == nil {
		if enabled, ok := cb["Enabled"].(bool); ok {
			status.CrossBorder = &enabled
		}
	}
	return status
}

// ListCDTTrafficBreakdown 回傳各地域的 CDT 公網流量（位元組）與產品拆解。
// Traffic 為位元組；TrafficDetails/ProductTrafficDetails 可能是陣列或 JSON 字串。
func (a *Account) ListCDTTrafficBreakdown() ([]CDTRegionTraffic, error) {
	data, err := a.call(a.cdt(), "ListCdtInternetTraffic", nil)
	if err != nil {
		return nil, err
	}
	out := []CDTRegionTraffic{}
	index := map[string]int{}
	for _, item := range sliceOrJSONString(data["TrafficDetails"]) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		region := strAny(m["BusinessRegionId"])
		if region == "" {
			continue
		}
		i, exists := index[region]
		if !exists {
			i = len(out)
			index[region] = i
			out = append(out, CDTRegionTraffic{Region: region, Products: []CDTProductTraffic{}})
		}
		out[i].Bytes += floatAny(m["Traffic"])
		for _, product := range sliceOrJSONString(m["ProductTrafficDetails"]) {
			pm, ok := product.(map[string]any)
			if !ok {
				continue
			}
			name := strAny(pm["Product"])
			if name == "" {
				name = strAny(pm["ProductCode"])
			}
			out[i].Products = append(out[i].Products, CDTProductTraffic{Product: name, Bytes: floatAny(pm["Traffic"])})
		}
	}
	return out, nil
}

// OpenCDTService 申請開通 CDT（寫入操作，會建立訂單）；回傳訂單 ID。
func (a *Account) OpenCDTService() (string, error) {
	data, err := a.call(a.cdt(), "OpenCdtService", nil)
	if err != nil {
		return "", err
	}
	return strAny(data["OrderId"]), nil
}

// --- 套件級便捷函式（供 guard 等未持有 Account 的呼叫端使用） ---

// GetCdtServiceStatus 以憑證查詢 CDT 開通狀態。
func GetCdtServiceStatus(ak, sk string) CDTServiceStatus {
	return NewAccount(ak, sk, "").GetCDTServiceStatus()
}

// ListCdtInternetTrafficBreakdown 以憑證查詢各地域 CDT 流量明細。
func ListCdtInternetTrafficBreakdown(ak, sk string) ([]CDTRegionTraffic, error) {
	return NewAccount(ak, sk, "").ListCDTTrafficBreakdown()
}

// --- 流量池與免費額度 ---
//
// 阿里雲 CDT 免費額度分兩個獨立的流量池：中國內地 20 GB、非中國內地（含香港）200 GB。
// 帳號同時使用兩邊地域時，必須以實例所在池的用量判斷是否超額。

const (
	// PoolMainland 是中國內地流量池。
	PoolMainland = "mainland"
	// PoolOverseas 是非中國內地流量池（含香港與所有海外地域）。
	PoolOverseas = "overseas"
	// CDTMainlandFreeGB 是中國內地每月免費額度。
	CDTMainlandFreeGB = 20
	// CDTOverseasFreeGB 是非中國內地每月免費額度。
	CDTOverseasFreeGB = 200
)

// IsMainlandRegion 判斷地域是否屬於中國內地流量池（cn- 前綴但不含香港）。
func IsMainlandRegion(region string) bool {
	return strings.HasPrefix(region, "cn-") && region != "cn-hongkong"
}

// TrafficPool 回傳地域所屬的流量池。
func TrafficPool(region string) string {
	if IsMainlandRegion(region) {
		return PoolMainland
	}
	return PoolOverseas
}

// PoolFreeGB 回傳流量池的每月免費額度（GB）。
func PoolFreeGB(pool string) float64 {
	if pool == PoolMainland {
		return CDTMainlandFreeGB
	}
	return CDTOverseasFreeGB
}

// BytesToGB 把位元組換算為 GB（1 << 30），與 ListCdtInternetTraffic 的口徑一致。
func BytesToGB(bytes float64) float64 { return bytes / (1 << 30) }

// PoolTraffic 依流量池彙總各地域流量（GB）；同一池的多個地域會相加。
func PoolTraffic(breakdown []CDTRegionTraffic, pool string) float64 {
	var bytes float64
	for _, item := range breakdown {
		if TrafficPool(item.Region) == pool {
			bytes += item.Bytes
		}
	}
	return BytesToGB(bytes)
}
