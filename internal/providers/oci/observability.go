// OCI 流量監控（Monitoring，oci_vcn namespace）。
package oci

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/monitoring"
)

type TrafficSeries struct {
	Time     []string  `json:"time"`
	Inbound  []float64 `json:"inbound"`
	Outbound []float64 `json:"outbound"`
}

// GetTrafficData 查詢單一 VNIC 的入站/出站時間序列（bytes）。
func (p *Provider) GetTrafficData(ctx context.Context, region, compartment, vnicID string, start, end time.Time, interval string) (*TrafficSeries, error) {
	if vnicID == "" {
		return nil, fmt.Errorf("請選擇 VNIC")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("結束時間必須晚於開始時間")
	}
	client, err := monitoring.NewMonitoringClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	query := func(metric string) (map[string]float64, error) {
		mql := fmt.Sprintf(`%s[%s]{resourceId = "%s"}.sum()`, metric, interval, vnicID)
		result, err := client.SummarizeMetricsData(ctx, monitoring.SummarizeMetricsDataRequest{
			CompartmentId: common.String(compartment),
			SummarizeMetricsDataDetails: monitoring.SummarizeMetricsDataDetails{
				Namespace: common.String("oci_vcn"),
				Query:     common.String(mql),
				StartTime: &common.SDKTime{Time: start},
				EndTime:   &common.SDKTime{Time: end},
			},
		})
		if err != nil {
			return nil, err
		}
		points := map[string]float64{}
		for _, metric := range result.Items {
			for _, point := range metric.AggregatedDatapoints {
				if point.Timestamp == nil || point.Value == nil {
					continue
				}
				points[point.Timestamp.UTC().Format(time.RFC3339)] = *point.Value
			}
		}
		return points, nil
	}
	inbound, err := query("VnicToNetworkBytes")
	if err != nil {
		return nil, err
	}
	outbound, err := query("VnicFromNetworkBytes")
	if err != nil {
		return nil, err
	}
	times := make([]string, 0, len(inbound))
	for stamp := range inbound {
		if _, ok := outbound[stamp]; ok {
			times = append(times, stamp)
		}
	}
	sort.Strings(times)
	series := &TrafficSeries{Time: times, Inbound: make([]float64, 0, len(times)), Outbound: make([]float64, 0, len(times))}
	for _, stamp := range times {
		series.Inbound = append(series.Inbound, inbound[stamp])
		series.Outbound = append(series.Outbound, outbound[stamp])
	}
	return series, nil
}

// GetMonthlyTraffic 回傳單一 VNIC 當月（UTC）入站/出站合計 bytes。
func (p *Provider) GetMonthlyTraffic(ctx context.Context, region, compartment, vnicID string, year, month int) (float64, float64, error) {
	if vnicID == "" {
		return 0, 0, fmt.Errorf("請選擇 VNIC")
	}
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	client, err := monitoring.NewMonitoringClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return 0, 0, err
	}
	total := func(metric string) (float64, error) {
		mql := fmt.Sprintf(`%s[1440m]{resourceId = "%s"}.sum()`, metric, vnicID)
		result, err := client.SummarizeMetricsData(ctx, monitoring.SummarizeMetricsDataRequest{
			CompartmentId: common.String(compartment),
			SummarizeMetricsDataDetails: monitoring.SummarizeMetricsDataDetails{
				Namespace: common.String("oci_vcn"),
				Query:     common.String(mql),
				StartTime: &common.SDKTime{Time: start},
				EndTime:   &common.SDKTime{Time: end},
			},
		})
		if err != nil {
			return 0, err
		}
		var sum float64
		for _, metric := range result.Items {
			for _, point := range metric.AggregatedDatapoints {
				if point.Value != nil {
					sum += *point.Value
				}
			}
		}
		return sum, nil
	}
	inbound, err := total("VnicToNetworkBytes")
	if err != nil {
		return 0, 0, err
	}
	outbound, err := total("VnicFromNetworkBytes")
	if err != nil {
		return 0, 0, err
	}
	return inbound, outbound, nil
}
