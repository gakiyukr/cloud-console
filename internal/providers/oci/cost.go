// OCI 成本分析（Usage API）。
package oci

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/usageapi"
)

type CostItem struct {
	Service         string  `json:"service"`
	Description     string  `json:"description"`
	SKUName         string  `json:"skuName"`
	CompartmentName string  `json:"compartmentName"`
	Region          string  `json:"region"`
	Date            string  `json:"date"`
	Cost            float64 `json:"cost"`
	Quantity        float64 `json:"quantity"`
	Currency        string  `json:"currency"`
	Unit            string  `json:"unit"`
}

type CostAnalysis struct {
	Items     []CostItem `json:"items"`
	Total     int        `json:"total"`
	Currency  string     `json:"currency"`
	TotalCost float64    `json:"totalCost"`
}

// costGroupBy 把前端報表類型映射到 Usage API 的 groupBy。
var costGroupBy = map[string][]string{
	"MONTHLY_COST":                    {"service"},
	"COST_BY_SERVICE":                 {"service"},
	"COST_BY_COMPARTMENT":             {"compartmentName"},
	"COST_BY_SERVICE_AND_SKU":         {"service", "skuName"},
	"COST_BY_SERVICE_AND_DESCRIPTION": {"service", "skuPartNumber"},
}

// GetCostAnalysis 查詢指定日期區間的成本明細；endDate 含當日。
func (p *Provider) GetCostAnalysis(ctx context.Context, region, startDate, endDate, granularity, queryType, reportType string) (*CostAnalysis, error) {
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, fmt.Errorf("日期格式不正確（YYYY-MM-DD）")
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, fmt.Errorf("日期格式不正確（YYYY-MM-DD）")
	}
	// Usage API 的結束時間不含當日，補一天涵蓋 endDate 全天。
	end = end.AddDate(0, 0, 1)
	if !end.After(start) {
		return nil, fmt.Errorf("日期範圍不正確")
	}
	groupBy, ok := costGroupBy[reportType]
	if !ok {
		groupBy = costGroupBy["COST_BY_SERVICE"]
	}
	gran := usageapi.RequestSummarizedUsagesDetailsGranularityDaily
	if strings.EqualFold(granularity, "MONTHLY") {
		gran = usageapi.RequestSummarizedUsagesDetailsGranularityMonthly
	}
	query := usageapi.RequestSummarizedUsagesDetailsQueryTypeCost
	if strings.EqualFold(queryType, "USAGE") {
		query = usageapi.RequestSummarizedUsagesDetailsQueryTypeUsage
	}
	client, err := usageapi.NewUsageapiClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	details := usageapi.RequestSummarizedUsagesDetails{
		TenantId:         common.String(p.creds.TenancyOCID),
		TimeUsageStarted: &common.SDKTime{Time: start},
		TimeUsageEnded:   &common.SDKTime{Time: end},
		Granularity:      gran,
		QueryType:        query,
		GroupBy:          groupBy,
	}
	result := &CostAnalysis{Items: []CostItem{}, Currency: "USD"}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.RequestSummarizedUsages(ctx, usageapi.RequestSummarizedUsagesRequest{
			RequestSummarizedUsagesDetails: details,
			Page:                           page,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range response.Items {
			currency := strValue(row.Currency)
			if currency != "" {
				result.Currency = currency
			}
			date := ""
			if row.TimeUsageStarted != nil {
				stamp := row.TimeUsageStarted.Time.UTC()
				if gran == usageapi.RequestSummarizedUsagesDetailsGranularityMonthly {
					date = stamp.Format("2006-01")
				} else {
					date = stamp.Format("2006-01-02")
				}
			}
			item := CostItem{
				Service:         strValue(row.Service),
				Description:     strValue(row.SkuPartNumber),
				SKUName:         strValue(row.SkuName),
				CompartmentName: strValue(row.CompartmentName),
				Region:          strValue(row.Region),
				Date:            date,
				Currency:        currency,
				Unit:            strValue(row.Unit),
			}
			if row.ComputedAmount != nil {
				item.Cost = float64(*row.ComputedAmount)
			}
			if row.ComputedQuantity != nil {
				item.Quantity = float64(*row.ComputedQuantity)
			}
			result.TotalCost += item.Cost
			result.Items = append(result.Items, item)
		}
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	result.Total = len(result.Items)
	return result, nil
}
