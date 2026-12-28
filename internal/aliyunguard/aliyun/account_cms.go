// 雲監控（CMS）API：實例級公網出向速率。CDT 帳本有延遲且只有帳號/地域粒度，
// 即時速率用來判斷「哪一台正在跑流量」，僅供顯示與警示，不用於開關機決策。
package aliyun

import (
	"fmt"
	"strings"
	"time"
)

// cmsAlternateVersions 是官方版本被拒時的備援版本（部分帳號/地域僅接受舊版）。
var cmsAlternateVersions = []string{"2019-01-01"}

// CMSTarget 是查詢目標：IP 非空時會額外查 VPC_PublicIP_InternetOutRate 指標。
type CMSTarget struct {
	InstanceID string
	IP         string
}

// cmsBatchSize 是單次 DescribeMetricLast 可帶的實例數上限。
const cmsBatchSize = 50

// InstancesOutboundMbps 回傳 instanceID → 最新一分鐘公網出向速率（Mbps）。
// 兩個出向指標取較大者而非相加（兩者可能涵蓋同一位元組）；查不到資料的實例不會出現在結果中。
func (a *Account) InstancesOutboundMbps(region string, targets []CMSTarget, now time.Time) (map[string]float64, error) {
	out := map[string]float64{}
	for start := 0; start < len(targets); start += cmsBatchSize {
		end := start + cmsBatchSize
		if end > len(targets) {
			end = len(targets)
		}
		batch := targets[start:end]
		latest := map[string]struct {
			ts    float64
			value float64
		}{}
		collect := func(metric string, withIP bool) error {
			dims := make([]map[string]string, 0, len(batch))
			for _, target := range batch {
				dim := map[string]string{"instanceId": target.InstanceID}
				if withIP {
					dim["ip"] = target.IP
				}
				dims = append(dims, dim)
			}
			points, err := a.describeMetricLast(region, metric, dims, now)
			if err != nil {
				return err
			}
			for _, point := range points {
				m, ok := point.(map[string]any)
				if !ok {
					continue
				}
				id := strAny(m["instanceId"])
				ts := floatAny(m["timestamp"])
				value := floatAny(m["Average"])
				if value == 0 {
					value = floatAny(m["Value"])
				}
				if id == "" {
					continue
				}
				current, exists := latest[id]
				// 取最新時間點；同時間點則取較大值。
				if !exists || ts > current.ts || (ts == current.ts && value > current.value) {
					latest[id] = struct {
						ts    float64
						value float64
					}{ts, value}
				}
			}
			return nil
		}
		if err := collect("InternetOutRate", false); err != nil {
			return nil, err
		}
		if anyTargetHasIP(batch) {
			if err := collect("VPC_PublicIP_InternetOutRate", true); err != nil {
				return nil, err
			}
		}
		for id, point := range latest {
			out[id] = point.value / 1_000_000 // bit/s → Mbps
		}
	}
	return out, nil
}

func anyTargetHasIP(targets []CMSTarget) bool {
	for _, target := range targets {
		if target.IP != "" {
			return true
		}
	}
	return false
}

// describeMetricLast 執行 DescribeMetricLast 並回傳 Datapoints；
// 官方版本被拒（InvalidVersion）時退備援版本再試一次。
func (a *Account) describeMetricLast(region, metric string, dims []map[string]string, now time.Time) ([]any, error) {
	dimensions, err := jsonParam(dims)
	if err != nil {
		return nil, err
	}
	params := map[string]string{
		"Namespace":  "acs_ecs_dashboard",
		"MetricName": metric,
		"Dimensions": dimensions,
		"Period":     "60",
		"StartTime":  fmt.Sprintf("%d", now.Add(-10*time.Minute).UnixMilli()),
		"EndTime":    fmt.Sprintf("%d", now.UnixMilli()),
		"Length":     "1000",
	}
	s := a.cms(region)
	data, err := a.call(s, "DescribeMetricLast", params)
	if err != nil && isInvalidVersion(err) {
		for _, version := range cmsAlternateVersions {
			alt := service{domain: s.domain, version: version}
			if data, err = a.call(alt, "DescribeMetricLast", params); err == nil || !isInvalidVersion(err) {
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return sliceOrJSONString(data["Datapoints"]), nil
}

func isInvalidVersion(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalidversion") || strings.Contains(msg, "version is not valid")
}

// InstancesOutboundMbps 以憑證查詢實例最新出向速率（Mbps），只查 InternetOutRate。
func InstancesOutboundMbps(ak, sk, region string, instanceIDs []string) (map[string]float64, error) {
	targets := make([]CMSTarget, 0, len(instanceIDs))
	for _, id := range instanceIDs {
		targets = append(targets, CMSTarget{InstanceID: id})
	}
	return NewAccount(ak, sk, "").InstancesOutboundMbps(region, targets, time.Now())
}
