// OCI 網路：VCN、子網、安全清單與規則（M3.4.2）。
package oci

import (
	"context"
	"fmt"
	"strings"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type NetworkVCN struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	CIDRBlock         string `json:"cidrBlock"`
	State             string `json:"state"`
	SubnetCount       int    `json:"subnetCount"`
	SecurityListCount int    `json:"securityListCount"`
}

type NetworkSubnet struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	VcnID              string   `json:"vcnId"`
	VcnName            string   `json:"vcnName"`
	CIDRBlock          string   `json:"cidrBlock"`
	AvailabilityDomain string   `json:"availabilityDomain"`
	SecurityListIDs    []string `json:"securityListIds"`
	SecurityListNames  []string `json:"securityListNames"`
}

type NetworkRule struct {
	RuleKey     string `json:"ruleKey"`
	Protocol    string `json:"protocol"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	TargetType  string `json:"targetType"`
	PortMin     *int   `json:"portMin"`
	PortMax     *int   `json:"portMax"`
	ICMPType    *int   `json:"icmpType"`
	ICMPCode    *int   `json:"icmpCode"`
	Description string `json:"description"`
	Stateless   bool   `json:"stateless"`
	Direction   string `json:"direction"`
}

type NetworkSecurityList struct {
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	VcnID   string           `json:"vcnId"`
	VcnName string           `json:"vcnName"`
	Ingress []NetworkRule    `json:"ingress"`
	Egress  []NetworkRule    `json:"egress"`
	Subnets []NetworkListUse `json:"subnets"`
}

type NetworkListUse struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Primary bool   `json:"primary"`
}

type NetworkRuleInput struct {
	Direction  string
	Protocol   string
	CIDR       string
	TargetType string
	PortMin    *int
	PortMax    *int
	ICMPType   *int
	ICMPCode   *int
	Stateless  bool
}

func (p *Provider) ListVCNs(ctx context.Context, region, compartment string) ([]NetworkVCN, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	var out []NetworkVCN
	request := core.ListVcnsRequest{CompartmentId: common.String(compartment)}
	for {
		page, err := client.ListVcns(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, vcn := range page.Items {
			out = append(out, NetworkVCN{
				ID: strValue(vcn.Id), Name: defaultName(vcn.DisplayName, vcn.Id),
				CIDRBlock: strValue(vcn.CidrBlock), State: string(vcn.LifecycleState),
			})
		}
		if page.OpcNextPage == nil || *page.OpcNextPage == "" {
			break
		}
		request.Page = page.OpcNextPage
	}
	return out, nil
}

func (p *Provider) ListSubnets(ctx context.Context, region, compartment, vcnID string) ([]NetworkSubnet, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	request := core.ListSubnetsRequest{CompartmentId: common.String(compartment)}
	if vcnID != "" {
		request.VcnId = common.String(vcnID)
	}
	var out []NetworkSubnet
	for {
		page, err := client.ListSubnets(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, subnet := range page.Items {
			out = append(out, NetworkSubnet{
				ID: strValue(subnet.Id), Name: defaultName(subnet.DisplayName, subnet.Id),
				VcnID: strValue(subnet.VcnId), CIDRBlock: strValue(subnet.CidrBlock),
				AvailabilityDomain: strValue(subnet.AvailabilityDomain),
				SecurityListIDs:    append([]string(nil), subnet.SecurityListIds...),
			})
		}
		if page.OpcNextPage == nil || *page.OpcNextPage == "" {
			break
		}
		request.Page = page.OpcNextPage
	}
	return out, nil
}

func (p *Provider) ListSecurityLists(ctx context.Context, region, compartment, vcnID string) ([]NetworkSecurityList, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	request := core.ListSecurityListsRequest{CompartmentId: common.String(compartment)}
	if vcnID != "" {
		request.VcnId = common.String(vcnID)
	}
	var out []NetworkSecurityList
	for {
		page, err := client.ListSecurityLists(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, list := range page.Items {
			item := NetworkSecurityList{
				ID: strValue(list.Id), Name: defaultName(list.DisplayName, list.Id),
				VcnID: strValue(list.VcnId), Ingress: []NetworkRule{}, Egress: []NetworkRule{}, Subnets: []NetworkListUse{},
			}
			for _, rule := range list.IngressSecurityRules {
				item.Ingress = append(item.Ingress, ingressView(rule))
			}
			for _, rule := range list.EgressSecurityRules {
				item.Egress = append(item.Egress, egressView(rule))
			}
			out = append(out, item)
		}
		if page.OpcNextPage == nil || *page.OpcNextPage == "" {
			break
		}
		request.Page = page.OpcNextPage
	}
	return out, nil
}

func (p *Provider) CreateSecurityList(ctx context.Context, region, compartment, vcnID, name string) (NetworkSecurityList, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return NetworkSecurityList{}, err
	}
	created, err := client.CreateSecurityList(ctx, core.CreateSecurityListRequest{
		CreateSecurityListDetails: core.CreateSecurityListDetails{
			CompartmentId: common.String(compartment), VcnId: common.String(vcnID),
			DisplayName:          common.String(name),
			IngressSecurityRules: []core.IngressSecurityRule{}, EgressSecurityRules: []core.EgressSecurityRule{},
		},
	})
	if err != nil {
		return NetworkSecurityList{}, err
	}
	return NetworkSecurityList{
		ID: strValue(created.Id), Name: defaultName(created.DisplayName, created.Id),
		VcnID: strValue(created.VcnId), Ingress: []NetworkRule{}, Egress: []NetworkRule{}, Subnets: []NetworkListUse{},
	}, nil
}

func (p *Provider) RenameSecurityList(ctx context.Context, region, listID, name string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	current, err := client.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: common.String(listID)})
	if err != nil {
		return err
	}
	_, err = client.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: common.String(listID),
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			DisplayName:          common.String(name),
			IngressSecurityRules: current.IngressSecurityRules,
			EgressSecurityRules:  current.EgressSecurityRules,
		},
	})
	return err
}

func (p *Provider) DeleteSecurityList(ctx context.Context, region, listID string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.DeleteSecurityList(ctx, core.DeleteSecurityListRequest{SecurityListId: common.String(listID)})
	return err
}

func (p *Provider) DeleteVCN(ctx context.Context, region, vcnID string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: common.String(vcnID)})
	return err
}

func (p *Provider) DeleteSubnet(ctx context.Context, region, subnetID string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.DeleteSubnet(ctx, core.DeleteSubnetRequest{SubnetId: common.String(subnetID)})
	return err
}

func (p *Provider) UpdateSubnetSecurityLists(ctx context.Context, region, subnetID string, listIDs []string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.UpdateSubnet(ctx, core.UpdateSubnetRequest{
		SubnetId:            common.String(subnetID),
		UpdateSubnetDetails: core.UpdateSubnetDetails{SecurityListIds: listIDs},
	})
	return err
}

func (p *Provider) AddNetworkRule(ctx context.Context, region, listID string, input NetworkRuleInput) (bool, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return false, err
	}
	current, err := client.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: common.String(listID)})
	if err != nil {
		return false, err
	}
	direction := "ingress"
	if input.Direction == "egress" {
		direction = "egress"
	}
	ingress := append([]core.IngressSecurityRule(nil), current.IngressSecurityRules...)
	egress := append([]core.EgressSecurityRule(nil), current.EgressSecurityRules...)
	rule, err := buildRule(input, direction)
	if err != nil {
		return false, err
	}
	key := ruleKeyForInput(input, direction)
	if direction == "ingress" {
		for _, existing := range ingress {
			if ingressKey(existing) == key {
				return false, nil
			}
		}
		ingress = append(ingress, rule.ingress)
	} else {
		for _, existing := range egress {
			if egressKey(existing) == key {
				return false, nil
			}
		}
		egress = append(egress, rule.egress)
	}
	_, err = client.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: common.String(listID),
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			IngressSecurityRules: ingress, EgressSecurityRules: egress,
		},
	})
	return err == nil, err
}

func (p *Provider) EditNetworkRule(ctx context.Context, region, listID, direction, ruleKey string, input NetworkRuleInput) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	current, err := client.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: common.String(listID)})
	if err != nil {
		return err
	}
	ingress := append([]core.IngressSecurityRule(nil), current.IngressSecurityRules...)
	egress := append([]core.EgressSecurityRule(nil), current.EgressSecurityRules...)
	rule, err := buildRule(input, direction)
	if err != nil {
		return err
	}
	if direction == "egress" {
		index := -1
		for i, existing := range egress {
			if egressKey(existing) == ruleKey {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("規則已變更，請重新載入")
		}
		egress[index] = rule.egress
	} else {
		index := -1
		for i, existing := range ingress {
			if ingressKey(existing) == ruleKey {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("規則已變更，請重新載入")
		}
		ingress[index] = rule.ingress
	}
	_, err = client.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: common.String(listID),
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			IngressSecurityRules: ingress, EgressSecurityRules: egress,
		},
	})
	return err
}

func (p *Provider) RemoveNetworkRule(ctx context.Context, region, listID, direction, ruleKey string) error {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	current, err := client.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: common.String(listID)})
	if err != nil {
		return err
	}
	ingress := append([]core.IngressSecurityRule(nil), current.IngressSecurityRules...)
	egress := append([]core.EgressSecurityRule(nil), current.EgressSecurityRules...)
	if direction == "egress" {
		index := -1
		for i, existing := range egress {
			if egressKey(existing) == ruleKey {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("規則已變更，請重新載入")
		}
		egress = append(egress[:index], egress[index+1:]...)
	} else {
		index := -1
		for i, existing := range ingress {
			if ingressKey(existing) == ruleKey {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("規則已變更，請重新載入")
		}
		ingress = append(ingress[:index], ingress[index+1:]...)
	}
	_, err = client.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: common.String(listID),
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			IngressSecurityRules: ingress, EgressSecurityRules: egress,
		},
	})
	return err
}

type builtRule struct {
	ingress core.IngressSecurityRule
	egress  core.EgressSecurityRule
}

func buildRule(input NetworkRuleInput, direction string) (builtRule, error) {
	protocol := strings.ToLower(strings.TrimSpace(input.Protocol))
	switch protocol {
	case "tcp":
		protocol = "6"
	case "udp":
		protocol = "17"
	case "icmp":
		protocol = "1"
	case "icmpv6":
		protocol = "58"
	case "all":
		protocol = "all"
	}
	if protocol != "all" {
		var number int
		if _, err := fmt.Sscanf(protocol, "%d", &number); err != nil || number < 0 || number > 255 {
			return builtRule{}, fmt.Errorf("協議無效（可用 TCP/UDP/ICMP/ICMPv6/all 或 0-255 的協議編號）")
		}
	}
	targetType := strings.ToUpper(strings.TrimSpace(input.TargetType))
	if targetType == "" {
		targetType = "CIDR_BLOCK"
	}
	if targetType != "CIDR_BLOCK" && targetType != "SERVICE_CIDR_BLOCK" {
		return builtRule{}, fmt.Errorf("安全清單規則僅支援 CIDR_BLOCK 或 SERVICE_CIDR_BLOCK 目標")
	}
	cidr := strings.TrimSpace(input.CIDR)
	if cidr == "" {
		return builtRule{}, fmt.Errorf("來源/目標 CIDR 或服務標籤不可空白")
	}
	ingress := core.IngressSecurityRule{Protocol: common.String(protocol), Source: common.String(cidr)}
	egress := core.EgressSecurityRule{Protocol: common.String(protocol), Destination: common.String(cidr)}
	if input.Stateless {
		ingress.IsStateless = common.Bool(true)
		egress.IsStateless = common.Bool(true)
	}
	if direction == "ingress" {
		ingress.SourceType = core.IngressSecurityRuleSourceTypeEnum(targetType)
	} else {
		egress.DestinationType = core.EgressSecurityRuleDestinationTypeEnum(targetType)
	}
	switch protocol {
	case "6", "17":
		min, max := 0, 65535
		if input.PortMin != nil {
			min = *input.PortMin
		}
		if input.PortMax != nil {
			max = *input.PortMax
		}
		if min < 0 || max > 65535 || min > max {
			return builtRule{}, fmt.Errorf("埠範圍無效（0-65535，起始不得大於結束）")
		}
		rangeOptions := &core.PortRange{Min: common.Int(min), Max: common.Int(max)}
		if protocol == "6" {
			ingress.TcpOptions = &core.TcpOptions{DestinationPortRange: rangeOptions}
			egress.TcpOptions = &core.TcpOptions{DestinationPortRange: rangeOptions}
		} else {
			ingress.UdpOptions = &core.UdpOptions{DestinationPortRange: rangeOptions}
			egress.UdpOptions = &core.UdpOptions{DestinationPortRange: rangeOptions}
		}
	case "1", "58":
		icmpType, icmpCode := 3, 4
		if input.ICMPType != nil {
			icmpType = *input.ICMPType
		}
		if input.ICMPCode != nil {
			icmpCode = *input.ICMPCode
		}
		if icmpType < 0 || icmpType > 255 || icmpCode < 0 || icmpCode > 255 {
			return builtRule{}, fmt.Errorf("ICMP type/code 無效（0-255）")
		}
		icmp := &core.IcmpOptions{Type: common.Int(icmpType), Code: common.Int(icmpCode)}
		ingress.IcmpOptions = icmp
		egress.IcmpOptions = icmp
	}
	return builtRule{ingress: ingress, egress: egress}, nil
}

func ingressView(rule core.IngressSecurityRule) NetworkRule {
	view := NetworkRule{
		Protocol: strValue(rule.Protocol), Source: strValue(rule.Source),
		TargetType: string(rule.SourceType), Direction: "ingress", Description: strValue(rule.Description),
		Stateless: boolValue(rule.IsStateless),
	}
	if view.TargetType == "" {
		view.TargetType = "CIDR_BLOCK"
	}
	if rule.TcpOptions != nil && rule.TcpOptions.DestinationPortRange != nil {
		view.PortMin, view.PortMax = rule.TcpOptions.DestinationPortRange.Min, rule.TcpOptions.DestinationPortRange.Max
	}
	if rule.UdpOptions != nil && rule.UdpOptions.DestinationPortRange != nil {
		view.PortMin, view.PortMax = rule.UdpOptions.DestinationPortRange.Min, rule.UdpOptions.DestinationPortRange.Max
	}
	if rule.IcmpOptions != nil {
		view.ICMPType, view.ICMPCode = rule.IcmpOptions.Type, rule.IcmpOptions.Code
	}
	view.RuleKey = networkRuleKey(view)
	return view
}

func egressView(rule core.EgressSecurityRule) NetworkRule {
	view := NetworkRule{
		Protocol: strValue(rule.Protocol), Destination: strValue(rule.Destination),
		TargetType: string(rule.DestinationType), Direction: "egress", Description: strValue(rule.Description),
		Stateless: boolValue(rule.IsStateless),
	}
	if view.TargetType == "" {
		view.TargetType = "CIDR_BLOCK"
	}
	if rule.TcpOptions != nil && rule.TcpOptions.DestinationPortRange != nil {
		view.PortMin, view.PortMax = rule.TcpOptions.DestinationPortRange.Min, rule.TcpOptions.DestinationPortRange.Max
	}
	if rule.UdpOptions != nil && rule.UdpOptions.DestinationPortRange != nil {
		view.PortMin, view.PortMax = rule.UdpOptions.DestinationPortRange.Min, rule.UdpOptions.DestinationPortRange.Max
	}
	if rule.IcmpOptions != nil {
		view.ICMPType, view.ICMPCode = rule.IcmpOptions.Type, rule.IcmpOptions.Code
	}
	view.RuleKey = networkRuleKey(view)
	return view
}

func networkRuleKey(rule NetworkRule) string {
	direction := "in"
	endpoint := rule.Source
	if rule.Direction == "egress" {
		direction = "out"
		endpoint = rule.Destination
	}
	portText := ""
	if rule.PortMin != nil && rule.PortMax != nil {
		portText = fmt.Sprintf("ports:%d-%d", *rule.PortMin, *rule.PortMax)
	}
	icmpText := ""
	if rule.ICMPType != nil {
		icmpText = fmt.Sprintf("icmp:%d:", *rule.ICMPType)
		if rule.ICMPCode != nil {
			icmpText = fmt.Sprintf("icmp:%d:%d", *rule.ICMPType, *rule.ICMPCode)
		}
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|stateless:%t",
		rule.Protocol, rule.TargetType, endpoint, direction, portText, icmpText, rule.Stateless)
}

func ingressKey(rule core.IngressSecurityRule) string { return ingressView(rule).RuleKey }
func egressKey(rule core.EgressSecurityRule) string   { return egressView(rule).RuleKey }

func ruleKeyForInput(input NetworkRuleInput, direction string) string {
	targetType := strings.ToUpper(strings.TrimSpace(input.TargetType))
	if targetType == "" {
		targetType = "CIDR_BLOCK"
	}
	view := NetworkRule{
		Protocol: input.Protocol, TargetType: targetType, Direction: direction,
		PortMin: input.PortMin, PortMax: input.PortMax, ICMPType: input.ICMPType, ICMPCode: input.ICMPCode,
		Stateless: input.Stateless,
	}
	switch input.Protocol {
	case "tcp":
		view.Protocol = "6"
	case "udp":
		view.Protocol = "17"
	case "icmp":
		view.Protocol = "1"
	case "icmpv6":
		view.Protocol = "58"
	}
	if direction == "egress" {
		view.Destination = input.CIDR
	} else {
		view.Source = input.CIDR
	}
	return networkRuleKey(view)
}

func defaultName(displayName, id *string) string {
	if name := strValue(displayName); name != "" {
		return name
	}
	return strValue(id)
}

func boolValue(value *bool) bool {
	if value == nil {
		return false
	}
	return *value
}
