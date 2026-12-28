// 安全群組 CRUD 與 JIT 臨時規則（1h/3h/24h）。
// JIT 到期後由 httpapi 層排程或下次操作時呼叫 DeleteSecurityGroupRule 移除。
package aliyun

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

type SecurityGroup struct {
	Region            string `json:"region"`
	SecurityGroupID   string `json:"securityGroupId"`
	SecurityGroupName string `json:"securityGroupName"`
	Description       string `json:"description,omitempty"`
	VPCID             string `json:"vpcId,omitempty"`
	SecurityGroupType string `json:"securityGroupType,omitempty"`
	InnerAccessPolicy string `json:"innerAccessPolicy,omitempty"`
	ResourceGroupID   string `json:"resourceGroupId,omitempty"`
	CreationTime      string `json:"creationTime,omitempty"`
}

type SecurityGroupRule struct {
	SecurityGroupID    string `json:"securityGroupId,omitempty"`
	RuleID             string `json:"ruleId,omitempty"`
	Direction          string `json:"direction"`           // ingress / egress
	IPProtocol         string `json:"ipProtocol"`          // tcp/udp/icmp/gre/all
	PortRange          string `json:"portRange,omitempty"` // "22/22"、"-1/-1"（all/icmp）
	SourceCidrIp       string `json:"sourceCidrIp,omitempty"`
	DestCidrIp         string `json:"destCidrIp,omitempty"`
	SourcePrefixListID string `json:"sourcePrefixListId,omitempty"`
	Policy             string `json:"policy"` // Accept / Drop
	Priority           int    `json:"priority,omitempty"`
	Description        string `json:"description,omitempty"`
	ExpiresAt          int64  `json:"expiresAt,omitempty"` // JIT 到期 Unix ms（僅面板追蹤）
}

// ListSecurityGroups 列出地域的安全群組。
func (a *Account) ListSecurityGroups(region, vpcID string) ([]SecurityGroup, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	params := map[string]string{"RegionId": region}
	if vpcID != "" {
		params["VpcId"] = vpcID
	}
	rows, err := a.paged(a.ecs(region), "DescribeSecurityGroups", params, "SecurityGroups", "SecurityGroup")
	if err != nil {
		return nil, err
	}
	out := make([]SecurityGroup, 0, len(rows))
	for _, m := range rows {
		out = append(out, SecurityGroup{
			Region: region, SecurityGroupID: strAny(m["SecurityGroupId"]),
			SecurityGroupName: strAny(m["SecurityGroupName"]), Description: strAny(m["Description"]),
			VPCID: strAny(m["VpcId"]), SecurityGroupType: strAny(m["SecurityGroupType"]),
			InnerAccessPolicy: strAny(m["InnerAccessPolicy"]),
			ResourceGroupID:   strAny(m["ResourceGroupId"]), CreationTime: strAny(m["CreationTime"]),
		})
	}
	return out, nil
}

// CreateSecurityGroup 建立安全群組。
func (a *Account) CreateSecurityGroup(region, name, description, vpcID, groupType string) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	if err := validateName(name); err != nil {
		return "", err
	}
	if vpcID == "" {
		return "", fmt.Errorf("VpcId 為必填")
	}
	if groupType == "" {
		groupType = "normal"
	}
	if groupType != "normal" && groupType != "enterprise" {
		return "", fmt.Errorf("SecurityGroupType 必須是 normal 或 enterprise")
	}
	params := map[string]string{
		"RegionId": region, "SecurityGroupName": strings.TrimSpace(name),
		"VpcId": vpcID, "SecurityGroupType": groupType, "ClientToken": sanitizeClientToken("sg-", ""),
	}
	if description != "" {
		params["Description"] = description
	}
	data, err := a.call(a.ecs(region), "CreateSecurityGroup", params)
	if err != nil {
		return "", err
	}
	return strAny(data["SecurityGroupId"]), nil
}

// DeleteSecurityGroup 刪除安全群組。
func (a *Account) DeleteSecurityGroup(region, groupID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "DeleteSecurityGroup", map[string]string{
		"RegionId": region, "SecurityGroupId": groupID,
	})
	return err
}

// ListSecurityGroupRules 列出安全群組的 ingress/egress 規則。
func (a *Account) ListSecurityGroupRules(region, groupID string) ([]SecurityGroupRule, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.ecs(region), "DescribeSecurityGroupRules", map[string]string{
		"RegionId": region, "SecurityGroupId": groupID,
	}, "SecurityGroupRules", "SecurityGroupRule")
	if err != nil {
		return nil, err
	}
	out := make([]SecurityGroupRule, 0, len(rows))
	for _, m := range rows {
		out = append(out, SecurityGroupRule{
			SecurityGroupID: strAny(m["SecurityGroupId"]), RuleID: strAny(m["SecurityGroupRuleId"]),
			Direction: strAny(m["Direction"]), IPProtocol: strAny(m["IpProtocol"]),
			PortRange: strAny(m["PortRange"]), SourceCidrIp: strAny(m["SourceCidrIp"]),
			DestCidrIp: strAny(m["DestCidrIp"]), SourcePrefixListID: strAny(m["SourcePrefixListId"]),
			Policy: strAny(m["Policy"]), Priority: intAny(m["Priority"]), Description: strAny(m["Description"]),
		})
	}
	return out, nil
}

// normalizeSecurityGroupRule 正規化單條規則：協定、端口、CIDR、方向與優先序。
func normalizeSecurityGroupRule(rule SecurityGroupRule) (map[string]string, error) {
	direction := strings.ToLower(strings.TrimSpace(rule.Direction))
	if direction != "ingress" && direction != "egress" {
		return nil, fmt.Errorf("Direction 必須是 ingress 或 egress")
	}
	protocol := strings.ToLower(strings.TrimSpace(rule.IPProtocol))
	switch protocol {
	case "tcp", "udp", "icmp", "gre", "all":
	default:
		return nil, fmt.Errorf("IPProtocol 必須是 tcp、udp、icmp、gre 或 all")
	}
	params := map[string]string{
		"Direction": direction, "IpProtocol": protocol,
		"Policy": "Accept", "Priority": "1",
	}
	if rule.Policy != "" {
		policy := strings.ToLower(rule.Policy)
		switch policy {
		case "accept", "drop":
			params["Policy"] = strings.ToUpper(policy[:1]) + policy[1:]
		default:
			return nil, fmt.Errorf("Policy 必須是 Accept 或 Drop")
		}
	}
	if rule.Priority > 0 {
		if rule.Priority > 100 {
			return nil, fmt.Errorf("Priority 須介於 1–100")
		}
		params["Priority"] = strconv.Itoa(rule.Priority)
	}
	port := strings.TrimSpace(rule.PortRange)
	if protocol == "all" || protocol == "icmp" || protocol == "gre" {
		if port == "" {
			port = "-1/-1"
		}
	}
	if strings.Contains(port, "/") {
		parts := strings.SplitN(port, "/", 2)
		start, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		end, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil || start < -1 || end > 65535 || (start >= 0 && start > end) {
			return nil, fmt.Errorf("PortRange 無效")
		}
		port = fmt.Sprintf("%d/%d", start, end)
	} else if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("PortRange 須為 1–65535 或 start/end")
		}
		port = fmt.Sprintf("%d/%d", p, p)
	}
	if port != "" {
		params["PortRange"] = port
	}
	cidr := strings.TrimSpace(rule.SourceCidrIp)
	if direction == "ingress" {
		if cidr == "" {
			cidr = "0.0.0.0/0"
		}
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
	} else {
		cidr = strings.TrimSpace(rule.DestCidrIp)
		if cidr == "" {
			cidr = "0.0.0.0/0"
		}
		if !strings.Contains(cidr, "/") {
			if strings.Contains(cidr, ":") {
				cidr += "/128"
			} else {
				cidr += "/32"
			}
		}
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return nil, fmt.Errorf("DestCidrIp 不是有效的 CIDR")
		}
		params["DestCidrIp"] = cidr
	}
	desc := strings.TrimSpace(rule.Description)
	if len([]rune(desc)) > 100 {
		return nil, fmt.Errorf("Description 不可超過 100 字元")
	}
	if desc != "" {
		params["Description"] = desc
	}
	return params, nil
}

// AuthorizeSecurityGroupRule 新增單條安全群組規則，回傳 RuleId。
func (a *Account) AuthorizeSecurityGroupRule(region, groupID string, rule SecurityGroupRule) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	params, err := normalizeSecurityGroupRule(rule)
	if err != nil {
		return "", err
	}
	params["RegionId"] = region
	params["SecurityGroupId"] = groupID
	params["ClientToken"] = sanitizeClientToken("sgr-", "")
	data, err := a.call(a.ecs(region), "AuthorizeSecurityGroupRule", params)
	if err != nil {
		return "", err
	}
	return strAny(data["SecurityGroupRuleId"]), nil
}

// RevokeSecurityGroupRule 刪除單條安全群組規則。
func (a *Account) RevokeSecurityGroupRule(region, groupID, ruleID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "RevokeSecurityGroupRule", map[string]string{
		"RegionId": region, "SecurityGroupId": groupID, "SecurityGroupRuleId": ruleID,
	})
	return err
}
