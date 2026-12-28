// VPC 與 vSwitch 建立／刪除（ECS/VPC 2016-04-01）。
// 建立時回傳 (resourceId, vSwitchId or "")，並以 ClientToken 保冪等。
package aliyun

import (
	"fmt"
	"net"
	"strings"
)

type VPC struct {
	Region          string `json:"region"`
	VPCID           string `json:"vpcId"`
	Name            string `json:"name,omitempty"`
	CIDRBlock       string `json:"cidrBlock"`
	Status          string `json:"status,omitempty"`
	Description     string `json:"description,omitempty"`
	ResourceGroupID string `json:"resourceGroupId,omitempty"`
	CreationTime    string `json:"creationTime,omitempty"`
}

type VSwitch struct {
	Region      string `json:"region"`
	VSwitchID   string `json:"vSwitchId"`
	VPCID       string `json:"vpcId,omitempty"`
	ZoneID      string `json:"zoneId"`
	Name        string `json:"name,omitempty"`
	CIDRBlock   string `json:"cidrBlock"`
	Status      string `json:"status,omitempty"`
	Description string `json:"description,omitempty"`
}

func validateCIDR(cidr string) error {
	if _, _, err := net.ParseCIDR(strings.TrimSpace(cidr)); err != nil {
		return fmt.Errorf("CIDR 格式無效: %s", cidr)
	}
	return nil
}

// ListVPCs 列出地域 VPC。
func (a *Account) ListVPCs(region string) ([]VPC, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.vpc(region), "DescribeVpcs", map[string]string{"RegionId": region}, "Vpcs", "Vpc")
	if err != nil {
		return nil, err
	}
	out := make([]VPC, 0, len(rows))
	for _, m := range rows {
		out = append(out, VPC{
			Region: region, VPCID: strAny(m["VpcId"]), Name: strAny(m["VpcName"]),
			CIDRBlock: strAny(m["CidrBlock"]), Status: strAny(m["Status"]),
			Description: strAny(m["Description"]), ResourceGroupID: strAny(m["ResourceGroupId"]),
			CreationTime: strAny(m["CreationTime"]),
		})
	}
	return out, nil
}

// ListVSwitches 列出地域 vSwitch，可依 VPC 過濾。
func (a *Account) ListVSwitches(region, vpcID string) ([]VSwitch, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	params := map[string]string{"RegionId": region}
	if vpcID != "" {
		params["VpcId"] = vpcID
	}
	rows, err := a.paged(a.vpc(region), "DescribeVSwitches", params, "VSwitches", "VSwitch")
	if err != nil {
		return nil, err
	}
	out := make([]VSwitch, 0, len(rows))
	for _, m := range rows {
		out = append(out, VSwitch{
			Region: region, VSwitchID: strAny(m["VSwitchId"]), VPCID: strAny(m["VpcId"]),
			ZoneID: strAny(m["ZoneId"]), Name: strAny(m["VSwitchName"]),
			CIDRBlock: strAny(m["CidrBlock"]), Status: strAny(m["Status"]),
			Description: strAny(m["Description"]),
		})
	}
	return out, nil
}

// CreateVPC 建立 VPC，回傳 VpcId。
func (a *Account) CreateVPC(region, name, cidrBlock, description, clientToken string) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	if err := validateCIDR(cidrBlock); err != nil {
		return "", err
	}
	params := map[string]string{
		"RegionId": region, "CidrBlock": strings.TrimSpace(cidrBlock),
		"ClientToken": sanitizeClientToken("vpc-", clientToken),
	}
	if name != "" {
		if err := validateName(name); err != nil {
			return "", err
		}
		params["VpcName"] = strings.TrimSpace(name)
	}
	if description != "" {
		params["Description"] = description
	}
	data, err := a.call(a.vpc(region), "CreateVpc", params)
	if err != nil {
		return "", err
	}
	return strAny(data["VpcId"]), nil
}

// DeleteVPC 刪除 VPC。
func (a *Account) DeleteVPC(region, vpcID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.vpc(region), "DeleteVpc", map[string]string{
		"RegionId": region, "VpcId": vpcID,
	})
	return err
}

// CreateVSwitch 建立 vSwitch，回傳 VSwitchId。
func (a *Account) CreateVSwitch(region, vpcID, zoneID, name, cidrBlock, description, clientToken string) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	if vpcID == "" || zoneID == "" {
		return "", fmt.Errorf("VpcId 與 ZoneId 為必填")
	}
	if err := validateCIDR(cidrBlock); err != nil {
		return "", err
	}
	params := map[string]string{
		"RegionId": region, "VpcId": vpcID, "ZoneId": zoneID,
		"CidrBlock":   strings.TrimSpace(cidrBlock),
		"ClientToken": sanitizeClientToken("vsw-", clientToken),
	}
	if name != "" {
		if err := validateName(name); err != nil {
			return "", err
		}
		params["VSwitchName"] = strings.TrimSpace(name)
	}
	if description != "" {
		params["Description"] = description
	}
	data, err := a.call(a.vpc(region), "CreateVSwitch", params)
	if err != nil {
		return "", err
	}
	return strAny(data["VSwitchId"]), nil
}

// DeleteVSwitch 刪除 vSwitch。
func (a *Account) DeleteVSwitch(region, vswitchID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.vpc(region), "DeleteVSwitch", map[string]string{
		"RegionId": region, "VSwitchId": vswitchID,
	})
	return err
}
