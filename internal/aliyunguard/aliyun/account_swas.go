// SWAS（輕量應用伺服器）API：2020-06-01，swas.<region>.aliyuncs.com。
// 含地域／實例／流量包／電源與防火牆規則 CRUD；全部經 Account 門面以利 httptest。
package aliyun

import (
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
)

const swasVersion = "2020-06-01"

func (a *Account) swas(region string) service {
	return service{"swas." + region + ".aliyuncs.com", swasVersion}
}

type SWASRegion struct {
	RegionID       string `json:"regionId"`
	LocalName      string `json:"localName,omitempty"`
	RegionEndpoint string `json:"regionEndpoint,omitempty"`
}

type SWASInstance struct {
	Region         string `json:"region"`
	InstanceID     string `json:"instanceId"`
	InstanceName   string `json:"instanceName"`
	Status         string `json:"status"`
	PublicIP       string `json:"publicIp,omitempty"`
	InnerIP        string `json:"innerIp,omitempty"`
	PlanID         string `json:"planId,omitempty"`
	ChargeType     string `json:"chargeType,omitempty"`
	BusinessStatus string `json:"businessStatus,omitempty"`
	ImageID        string `json:"imageId,omitempty"`
	ExpiredTime    string `json:"expiredTime,omitempty"`
	CreationTime   string `json:"creationTime,omitempty"`
	CPU            int    `json:"cpu"`
	MemoryGB       int    `json:"memoryGb"`
	DiskSizeGB     int    `json:"diskSizeGb"`
	BandwidthMbps  int    `json:"bandwidthMbps"`
	FlowGB         int    `json:"flowGb"`
}

type SWASTrafficPackage struct {
	InstanceID            string  `json:"instanceId"`
	TrafficUsedGB         float64 `json:"trafficUsedGb"`
	TrafficPackageTotalGB float64 `json:"trafficPackageTotalGb"`
	TrafficRemainingGB    float64 `json:"trafficPackageRemainingGb"`
	TrafficOverflow       bool    `json:"trafficOverflow"`
	UsedPercent           float64 `json:"usedPercent"`
}

type SWASFirewallRule struct {
	RuleID       string `json:"ruleId,omitempty"`
	RuleProtocol string `json:"ruleProtocol"`
	Port         string `json:"port,omitempty"`
	SourceCidrIp string `json:"sourceCidrIp,omitempty"`
	Policy       string `json:"policy,omitempty"`
	Remark       string `json:"remark,omitempty"`
}

// ListSWASRegions 回傳 SWAS 可用地域；若 RAM 未授 ListRegions 則回傳空清單（由呼叫端決定是否忽略）。
func (a *Account) ListSWASRegions() ([]SWASRegion, error) {
	data, err := a.call(a.swas("cn-hangzhou"), "ListRegions", nil)
	if err != nil {
		return nil, err
	}
	rows := toMaps(listField(data, "Regions", "Region"))
	out := make([]SWASRegion, 0, len(rows))
	for _, m := range rows {
		out = append(out, SWASRegion{
			RegionID: strAny(m["RegionId"]), LocalName: strAny(m["LocalName"]),
			RegionEndpoint: strAny(m["RegionEndpoint"]),
		})
	}
	return out, nil
}

// ListSWASInstances 列出地域內所有 SWAS 實例。
func (a *Account) ListSWASInstances(region string) ([]SWASInstance, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.swas(region), "ListInstances", map[string]string{"RegionId": region}, "Instances", "Instance")
	if err != nil {
		return nil, err
	}
	out := make([]SWASInstance, 0, len(rows))
	for _, m := range rows {
		inst := SWASInstance{
			Region: region, InstanceID: strAny(m["InstanceId"]), InstanceName: strAny(m["InstanceName"]),
			Status: strAny(m["Status"]), PublicIP: strAny(m["PublicIpAddress"]), InnerIP: strAny(m["InnerIpAddress"]),
			PlanID: strAny(m["PlanId"]), ChargeType: strAny(m["ChargeType"]),
			BusinessStatus: strAny(m["BusinessStatus"]), ImageID: strAny(m["ImageId"]),
			ExpiredTime: strAny(m["ExpiredTime"]), CreationTime: strAny(m["CreationTime"]),
		}
		if spec := nestedMap(m, "ResourceSpec"); spec != nil {
			inst.CPU = intAny(spec["Cpu"])
			inst.MemoryGB = intAny(spec["Memory"])
			inst.DiskSizeGB = intAny(spec["DiskSize"])
			inst.BandwidthMbps = intAny(spec["Bandwidth"])
			inst.FlowGB = intAny(spec["Flow"])
		}
		out = append(out, inst)
	}
	return out, nil
}

const bytesPerGB = 1024 * 1024 * 1024

func bytesToGB(value any) float64 {
	return math.Round(floatAny(value)/bytesPerGB*100) / 100
}

// ListSWASTrafficPackages 回傳地域內實例的流量包用量（byte → GB）。
func (a *Account) ListSWASTrafficPackages(region string, instanceIDs []string) ([]SWASTrafficPackage, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	if len(instanceIDs) == 0 {
		return nil, nil
	}
	idsParam, err := jsonParam(instanceIDs)
	if err != nil {
		return nil, err
	}
	rows, err := a.paged(a.swas(region), "ListInstancesTrafficPackages", map[string]string{
		"RegionId": region, "InstanceIds": idsParam,
	}, "InstanceTrafficPackageUsages", "InstanceTrafficPackageUsage")
	if err != nil {
		return nil, err
	}
	out := make([]SWASTrafficPackage, 0, len(rows))
	for _, m := range rows {
		used := bytesToGB(m["TrafficUsed"])
		total := bytesToGB(m["TrafficPackageTotal"])
		remaining := bytesToGB(m["TrafficPackageRemaining"])
		pct := 0.0
		if total > 0 {
			pct = math.Round(used/total*1000) / 10
		}
		out = append(out, SWASTrafficPackage{
			InstanceID: strAny(m["InstanceId"]), TrafficUsedGB: used,
			TrafficPackageTotalGB: total, TrafficRemainingGB: remaining,
			TrafficOverflow: boolAny(m["TrafficOverflow"]), UsedPercent: pct,
		})
	}
	return out, nil
}

// SWASPower 對 SWAS 實例執行 Start/Stop/Reboot。
func (a *Account) SWASPower(region, instanceID, action string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	actions := map[string]string{
		"start": "StartInstance", "stop": "StopInstance", "reboot": "RebootInstance",
	}
	api, ok := actions[strings.ToLower(strings.TrimSpace(action))]
	if !ok {
		return fmt.Errorf("SWAS 電源操作無效: %s", action)
	}
	_, err := a.call(a.swas(region), api, map[string]string{
		"RegionId": region, "InstanceId": instanceID,
	})
	return err
}

// ListSWASFirewallRules 列出 SWAS 實例防火牆規則。
func (a *Account) ListSWASFirewallRules(region, instanceID string) ([]SWASFirewallRule, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.swas(region), "ListFirewallRules", map[string]string{
		"RegionId": region, "InstanceId": instanceID,
	}, "FirewallRules", "FirewallRule")
	if err != nil {
		return nil, err
	}
	out := make([]SWASFirewallRule, 0, len(rows))
	for _, m := range rows {
		out = append(out, SWASFirewallRule{
			RuleID: strAny(m["RuleId"]), RuleProtocol: strAny(m["RuleProtocol"]),
			Port: strAny(m["Port"]), SourceCidrIp: strAny(m["SourceCidrIp"]),
			Policy: strAny(m["Policy"]), Remark: strAny(m["Remark"]),
		})
	}
	return out, nil
}

// swasFirewallRuleParam 正規化單條規則：協定、端口、CIDR 與備註。
func swasFirewallRuleParam(rule SWASFirewallRule) (map[string]string, error) {
	protocol := strings.ToUpper(strings.TrimSpace(rule.RuleProtocol))
	switch protocol {
	case "TCP", "UDP", "TCP+UDP", "ICMP":
	default:
		return nil, fmt.Errorf("RuleProtocol 必須是 TCP、UDP、TCP+UDP 或 ICMP")
	}
	params := map[string]string{"RuleProtocol": protocol}
	if protocol == "ICMP" {
		params["Port"] = "-1/-1"
	} else {
		port := strings.TrimSpace(rule.Port)
		if !strings.Contains(port, "/") {
			p, err := strconv.Atoi(port)
			if err != nil || p < 1 || p > 65535 {
				return nil, fmt.Errorf("Port 須為 1–65535 或 start/end 格式")
			}
			port = fmt.Sprintf("%d/%d", p, p)
		} else {
			parts := strings.SplitN(port, "/", 2)
			start, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			end, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err1 != nil || err2 != nil || start < 1 || end > 65535 || start > end {
				return nil, fmt.Errorf("Port 區間無效")
			}
			port = fmt.Sprintf("%d/%d", start, end)
		}
		params["Port"] = port
	}
	cidr := strings.TrimSpace(rule.SourceCidrIp)
	if cidr != "" {
		if !strings.Contains(cidr, "/") {
			if strings.Contains(cidr, ":") {
				cidr += "/128"
			} else {
				cidr += "/32"
			}
		}
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return nil, fmt.Errorf("SourceCidrIp 不是有效的 CIDR")
		}
		params["SourceCidrIp"] = cidr
	}
	remark := strings.TrimSpace(rule.Remark)
	if len([]rune(remark)) > 100 {
		return nil, fmt.Errorf("Remark 不可超過 100 字元")
	}
	if remark != "" {
		params["Remark"] = remark
	}
	return params, nil
}

// CreateSWASFirewallRules 建立一或多條防火牆規則：
// 帶 SourceCidrIp 時走 CreateFirewallRules（批次），否則走 CreateFirewallRule（全來源）。
func (a *Account) CreateSWASFirewallRules(region, instanceID string, rules []SWASFirewallRule, clientToken string) ([]string, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, fmt.Errorf("至少須提供一條規則")
	}
	withCIDR := []map[string]string{}
	var openRule map[string]string
	for _, rule := range rules {
		params, err := swasFirewallRuleParam(rule)
		if err != nil {
			return nil, err
		}
		if params["SourceCidrIp"] != "" {
			withCIDR = append(withCIDR, params)
		} else {
			if openRule != nil {
				return nil, fmt.Errorf("無 SourceCidrIp 的規則每次只能建立一條")
			}
			openRule = params
		}
	}
	ids := []string{}
	if len(withCIDR) > 0 {
		rulesJSON, err := jsonParam(withCIDR)
		if err != nil {
			return nil, err
		}
		data, err := a.call(a.swas(region), "CreateFirewallRules", map[string]string{
			"RegionId": region, "InstanceId": instanceID, "FirewallRules": rulesJSON,
			"ClientToken": sanitizeClientToken("swas-fws-", clientToken),
		})
		if err != nil {
			return nil, err
		}
		for _, id := range sliceOrJSONString(data["FirewallRuleIds"]) {
			if s := strAny(id); s != "" {
				ids = append(ids, s)
			}
		}
	}
	if openRule != nil {
		params := map[string]string{
			"RegionId": region, "InstanceId": instanceID,
			"ClientToken": sanitizeClientToken("swas-fw-", clientToken),
		}
		for k, v := range openRule {
			params[k] = v
		}
		data, err := a.call(a.swas(region), "CreateFirewallRule", params)
		if err != nil {
			return nil, err
		}
		if id := strAny(data["FirewallId"]); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// DeleteSWASFirewallRule 刪除單條防火牆規則。
func (a *Account) DeleteSWASFirewallRule(region, instanceID, ruleID string, clientToken string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.swas(region), "DeleteFirewallRule", map[string]string{
		"RegionId": region, "InstanceId": instanceID, "RuleId": ruleID,
		"ClientToken": sanitizeClientToken("swas-fdel-", clientToken),
	})
	return err
}
