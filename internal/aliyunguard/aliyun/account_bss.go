// 費用中心（BSS OpenAPI）API：餘額、當月帳單總覽、代金券與資源包。
// 端點依帳號站點而定（中國站 business.aliyuncs.com／國際站 business.ap-southeast-1.aliyuncs.com）。
package aliyun

import (
	"errors"
	"fmt"
)

// AccountBalance 是帳戶可用餘額。
type AccountBalance struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// BillItem 是單一產品的當月應付金額。
type BillItem struct {
	ProductCode string  `json:"productCode"`
	ProductName string  `json:"productName"`
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
}

// BillOverview 是當月帳單總覽（依產品）。
type BillOverview struct {
	BillingCycle string     `json:"billingCycle"`
	Currency     string     `json:"currency"`
	Total        float64    `json:"total"`
	Items        []BillItem `json:"items"`
	// RoundDownDiscount 為國際站帳單截尾抹零金額（僅供顯示，不從應付金額扣除）。
	RoundDownDiscount float64 `json:"roundDownDiscount"`
}

// CashCoupon 是代金券。
type CashCoupon struct {
	ID            string  `json:"id"`
	No            string  `json:"no"`
	NominalValue  float64 `json:"nominalValue"`
	Balance       float64 `json:"balance"`
	Status        string  `json:"status"`
	EffectiveTime string  `json:"effectiveTime"`
	ExpiryTime    string  `json:"expiryTime"`
	Description   string  `json:"description"`
}

// ResourcePackage 是資源包（流量包等）的用量與到期日。
type ResourcePackage struct {
	InstanceID    string  `json:"instanceId"`
	CommodityCode string  `json:"commodityCode"`
	PackageType   string  `json:"packageType"`
	Region        string  `json:"region"`
	Status        string  `json:"status"`
	EffectiveTime string  `json:"effectiveTime"`
	ExpiryTime    string  `json:"expiryTime"`
	Total         float64 `json:"total"`
	Remaining     float64 `json:"remaining"`
	TotalUnit     string  `json:"totalUnit"`
	RemainingUnit string  `json:"remainingUnit"`
}

// QueryAccountBalance 查詢帳戶可用餘額。
func (a *Account) QueryAccountBalance() (AccountBalance, error) {
	data, err := a.call(a.bss(), "QueryAccountBalance", nil)
	if err != nil {
		return AccountBalance{}, err
	}
	d := nestedMap(data, "Data")
	if d == nil {
		return AccountBalance{}, errors.New("aliyun: QueryAccountBalance 回應缺少 Data")
	}
	return AccountBalance{Amount: floatAny(d["AvailableAmount"]), Currency: strAny(d["Currency"])}, nil
}

// QueryBillOverview 查詢帳期（YYYY-MM，北京時間）的帳單總覽，依產品列出應付金額。
// 帳單內出現多種幣別時不合計並回報錯誤，避免把不同幣別當成同一種相加。
func (a *Account) QueryBillOverview(billingCycle string) (BillOverview, error) {
	data, err := a.call(a.bss(), "QueryBillOverview", map[string]string{"BillingCycle": billingCycle})
	if err != nil {
		return BillOverview{}, err
	}
	d := nestedMap(data, "Data")
	if d == nil {
		return BillOverview{}, errors.New("aliyun: QueryBillOverview 回應缺少 Data")
	}
	overview := BillOverview{BillingCycle: billingCycle, Currency: strAny(d["Currency"]), Items: []BillItem{}}
	for _, item := range toMaps(listField(d, "Items", "Item")) {
		bill := BillItem{
			ProductCode: strAny(item["ProductCode"]),
			ProductName: strAny(item["ProductName"]),
			Amount:      floatAny(item["PretaxAmount"]),
			Currency:    strAny(item["Currency"]),
		}
		if bill.ProductName == "" {
			bill.ProductName = strAny(item["ProductDetail"])
		}
		overview.Items = append(overview.Items, bill)
		overview.Total += bill.Amount
		overview.RoundDownDiscount += floatAny(item["RoundDownDiscount"])
		if bill.Currency != "" {
			if overview.Currency == "" {
				overview.Currency = bill.Currency
			} else if overview.Currency != bill.Currency {
				return BillOverview{}, fmt.Errorf("aliyun: 帳單含多種幣別（%s 與 %s），無法合計", overview.Currency, bill.Currency)
			}
		}
	}
	// 中國站帳單沒有截尾抹零的機制。
	if a.Site != SiteInternational {
		overview.RoundDownDiscount = 0
	}
	return overview, nil
}

// QueryCashCoupons 列出有效中的代金券。
func (a *Account) QueryCashCoupons() ([]CashCoupon, error) {
	data, err := a.call(a.bss(), "QueryCashCoupons", map[string]string{"EffectiveOrNot": "true"})
	if err != nil {
		return nil, err
	}
	rows := toMaps(listField(nestedMap(data, "Data"), "CashCoupon"))
	out := make([]CashCoupon, 0, len(rows))
	for _, m := range rows {
		out = append(out, CashCoupon{
			ID:            strAny(m["CashCouponId"]),
			No:            strAny(m["CashCouponNo"]),
			NominalValue:  floatAny(m["NominalValue"]),
			Balance:       floatAny(m["Balance"]),
			Status:        strAny(m["Status"]),
			EffectiveTime: strAny(m["EffectiveTime"]),
			ExpiryTime:    strAny(m["ExpiryTime"]),
			Description:   strAny(m["Description"]),
		})
	}
	return out, nil
}

// QueryResourcePackageInstances 列出資源包（最多 10 頁）。
func (a *Account) QueryResourcePackageInstances() ([]ResourcePackage, error) {
	out := []ResourcePackage{}
	for page := 1; page <= 10; page++ {
		data, err := a.call(a.bss(), "QueryResourcePackageInstances", map[string]string{
			"PageNum": itoa(page), "PageSize": "100",
		})
		if err != nil {
			return nil, err
		}
		d := nestedMap(data, "Data")
		if d == nil {
			break
		}
		rows := toMaps(listField(d, "Instances", "Instance"))
		for _, m := range rows {
			out = append(out, ResourcePackage{
				InstanceID:    strAny(m["InstanceId"]),
				CommodityCode: strAny(m["CommodityCode"]),
				PackageType:   strAny(m["PackageType"]),
				Region:        strAny(m["Region"]),
				Status:        strAny(m["Status"]),
				EffectiveTime: strAny(m["EffectiveTime"]),
				ExpiryTime:    strAny(m["ExpiryTime"]),
				Total:         floatAny(m["TotalAmount"]),
				Remaining:     floatAny(m["RemainingAmount"]),
				TotalUnit:     strAny(m["TotalAmountUnit"]),
				RemainingUnit: strAny(m["RemainingAmountUnit"]),
			})
		}
		total := floatAny(d["Total"])
		if total == 0 {
			total = floatAny(d["TotalCount"])
		}
		if len(rows) < 100 || (total > 0 && float64(len(out)) >= total) {
			break
		}
	}
	return out, nil
}
