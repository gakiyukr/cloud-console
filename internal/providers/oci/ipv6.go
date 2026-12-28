// OCI 執行個體 IPv6 開通、更換與關閉。
package oci

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type IPv6EnableResult struct {
	IPv6Address string   `json:"ipv6Address"`
	Warnings    []string `json:"warnings"`
}

type IPv6RotateResult struct {
	PreviousIP string   `json:"previousIp"`
	NewIP      string   `json:"newIp"`
	Opened     bool     `json:"opened"`
	Warnings   []string `json:"warnings"`
}

type IPv6DisableResult struct {
	Removed   int      `json:"removed"`
	Addresses []string `json:"addresses"`
}

// EnableInstanceIPv6 冪等開通：VCN /56 → 子網 /64 → IGW ::/0 路由 → 安全清單 → VNIC 指派。
func (p *Provider) EnableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*IPv6EnableResult, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	vnic, err := p.primaryVNIC(ctx, region, compartment, instanceID)
	if err != nil {
		return nil, err
	}
	if vnic.SubnetID == "" {
		return nil, fmt.Errorf("VNIC 缺少 subnet 資訊，無法開通 IPv6")
	}
	warnings := []string{}
	subnet, err := client.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: common.String(vnic.SubnetID)})
	if err != nil {
		return nil, err
	}
	vcnID := strValue(subnet.VcnId)
	if vcnID == "" {
		return nil, fmt.Errorf("子網缺少 vcnId 資訊")
	}
	vcn, err := client.GetVcn(ctx, core.GetVcnRequest{VcnId: common.String(vcnID)})
	if err != nil {
		return nil, err
	}
	if len(vcn.Ipv6CidrBlocks) == 0 {
		if _, err := client.AddIpv6VcnCidr(ctx, core.AddIpv6VcnCidrRequest{
			VcnId: common.String(vcnID),
			AddVcnIpv6CidrDetails: core.AddVcnIpv6CidrDetails{
				IsOracleGuaAllocationEnabled: common.Bool(true),
			},
		}); err != nil {
			return nil, err
		}
		vcn, err = p.pollVCNIPv6(ctx, client, vcnID)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, "IPv6 於 VCN／子網層級開通後即無法關閉。")
	}
	vcnCidrBlocks := vcn.Ipv6CidrBlocks

	subnetCIDR := strValue(subnet.Ipv6CidrBlock)
	if subnetCIDR == "" && len(subnet.Ipv6CidrBlocks) > 0 {
		subnetCIDR = subnet.Ipv6CidrBlocks[0]
	}
	if subnetCIDR == "" {
		subnets, err := client.ListSubnets(ctx, core.ListSubnetsRequest{
			CompartmentId: common.String(compartment), VcnId: common.String(vcnID),
		})
		if err != nil {
			return nil, err
		}
		used := []string{}
		for _, item := range subnets.Items {
			if block := strValue(item.Ipv6CidrBlock); block != "" {
				used = append(used, block)
			}
			used = append(used, item.Ipv6CidrBlocks...)
		}
		candidate := pickSubnetIPv6CIDR(vcnCidrBlocks, used)
		if candidate == "" {
			return nil, fmt.Errorf("無法從 VCN 的 /56 配出未使用的子網 /64")
		}
		if _, err := client.AddIpv6SubnetCidr(ctx, core.AddIpv6SubnetCidrRequest{
			SubnetId:                 common.String(vnic.SubnetID),
			AddSubnetIpv6CidrDetails: core.AddSubnetIpv6CidrDetails{Ipv6CidrBlock: common.String(candidate)},
		}); err != nil {
			return nil, err
		}
		subnetCIDR = candidate
	}

	gateways, err := client.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{
		CompartmentId: common.String(compartment), VcnId: common.String(vcnID),
	})
	if err != nil {
		return nil, err
	}
	var igwID string
	for _, item := range gateways.Items {
		if id := strValue(item.Id); id != "" {
			igwID = id
			break
		}
	}
	if igwID == "" {
		warnings = append(warnings, "VCN 沒有 Internet Gateway，已跳過 ::/0 路由；私有子網的 IPv6 無法對外通訊。")
	} else if routeTableID := strValue(subnet.RouteTableId); routeTableID != "" {
		routeTable, err := client.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: common.String(routeTableID)})
		if err != nil {
			return nil, err
		}
		hasDefault := false
		for _, rule := range routeTable.RouteRules {
			if strValue(rule.Destination) == "::/0" {
				hasDefault = true
				break
			}
		}
		if !hasDefault {
			rules := append([]core.RouteRule(nil), routeTable.RouteRules...)
			rules = append(rules, core.RouteRule{
				Destination:     common.String("::/0"),
				DestinationType: core.RouteRuleDestinationTypeCidrBlock,
				NetworkEntityId: common.String(igwID),
			})
			if _, err := client.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
				RtId:                    common.String(routeTableID),
				UpdateRouteTableDetails: core.UpdateRouteTableDetails{RouteRules: rules},
			}); err != nil {
				return nil, err
			}
		}
	} else {
		warnings = append(warnings, "子網未指定路由表，已跳過 ::/0 路由設定。")
	}

	securityListID := ""
	if len(subnet.SecurityListIds) > 0 {
		securityListID = subnet.SecurityListIds[0]
	}
	if securityListID != "" {
		_, firewallWarnings, err := p.openSecurityList(ctx, region, securityListID)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, firewallWarnings...)
	} else {
		warnings = append(warnings, "找不到子網的安全清單，已跳過雲層防火牆設定。")
	}

	ipv6Address := ""
	existing, err := client.ListIpv6s(ctx, core.ListIpv6sRequest{VnicId: common.String(vnic.VNICID)})
	if err != nil {
		return nil, err
	}
	for _, item := range existing.Items {
		if address := strValue(item.IpAddress); address != "" {
			ipv6Address = address
			break
		}
	}
	if ipv6Address == "" {
		created, err := client.CreateIpv6(ctx, core.CreateIpv6Request{
			CreateIpv6Details: core.CreateIpv6Details{
				VnicId:         common.String(vnic.VNICID),
				Ipv6SubnetCidr: common.String(subnetCIDR),
			},
		})
		if err != nil {
			return nil, err
		}
		ipv6Address = strValue(created.IpAddress)
	} else {
		warnings = append(warnings, "VNIC 已有 IPv6 位址，直接沿用。")
	}
	return &IPv6EnableResult{IPv6Address: ipv6Address, Warnings: warnings}, nil
}

// RotateInstanceIPv6 刪除既有 IPv6 後重新指派；尚無 IPv6 時自動走完整開通。
func (p *Provider) RotateInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*IPv6RotateResult, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	vnic, err := p.primaryVNIC(ctx, region, compartment, instanceID)
	if err != nil {
		return nil, err
	}
	existing, err := client.ListIpv6s(ctx, core.ListIpv6sRequest{VnicId: common.String(vnic.VNICID)})
	if err != nil {
		return nil, err
	}
	addresses := make([]core.Ipv6, 0, len(existing.Items))
	for _, item := range existing.Items {
		if strValue(item.Id) != "" && strValue(item.IpAddress) != "" {
			addresses = append(addresses, item)
		}
	}
	if len(addresses) == 0 {
		enabled, err := p.EnableInstanceIPv6(ctx, region, compartment, instanceID)
		if err != nil {
			return nil, err
		}
		return &IPv6RotateResult{
			NewIP: enabled.IPv6Address, Opened: true,
			Warnings: append(enabled.Warnings, "原先未指派 IPv6，已執行首次開通。"),
		}, nil
	}
	previousIP := strValue(addresses[0].IpAddress)
	// 先查子網的 IPv6 CIDR：CreateIpv6 帶上可避免多 CIDR 子網的 400 錯誤。
	subnetCIDR := ""
	if vnic.SubnetID != "" {
		if subnet, err := client.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: common.String(vnic.SubnetID)}); err == nil {
			subnetCIDR = strValue(subnet.Ipv6CidrBlock)
			if subnetCIDR == "" && len(subnet.Ipv6CidrBlocks) > 0 {
				subnetCIDR = subnet.Ipv6CidrBlocks[0]
			}
		}
	}
	// 先建立新的 IPv6，成功後才刪舊的：任何建立失敗都不會讓 VNIC 的 IPv6 歸零。
	details := core.CreateIpv6Details{VnicId: common.String(vnic.VNICID)}
	if subnetCIDR != "" {
		details.Ipv6SubnetCidr = common.String(subnetCIDR)
	}
	var created core.CreateIpv6Response
	var createErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := pauseContext(ctx, 1200*time.Millisecond); err != nil {
				return nil, err
			}
		}
		created, createErr = client.CreateIpv6(ctx, core.CreateIpv6Request{CreateIpv6Details: details})
		if createErr == nil && strValue(created.IpAddress) != "" {
			break
		}
	}
	if createErr != nil {
		return nil, fmt.Errorf("建立新 IPv6 失敗（舊位址仍保留）: %w", createErr)
	}
	newIP := strValue(created.IpAddress)
	if newIP == "" {
		return nil, fmt.Errorf("IPv6 重新指派失敗（OCI 未回傳位址；舊位址仍保留）")
	}
	warnings := []string{}
	for _, item := range addresses {
		if _, err := client.DeleteIpv6(ctx, core.DeleteIpv6Request{Ipv6Id: item.Id}); err != nil {
			warnings = append(warnings, fmt.Sprintf("移除舊 IPv6 %s 失敗：%v", strValue(item.IpAddress), err))
		}
	}
	return &IPv6RotateResult{PreviousIP: previousIP, NewIP: newIP, Warnings: warnings}, nil
}

// DisableInstanceIPv6 刪除 VNIC 上的全部 IPv6 位址（不動公網 IPv4 與 VCN／子網 CIDR）。
func (p *Provider) DisableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*IPv6DisableResult, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	vnic, err := p.primaryVNIC(ctx, region, compartment, instanceID)
	if err != nil {
		return nil, err
	}
	existing, err := client.ListIpv6s(ctx, core.ListIpv6sRequest{VnicId: common.String(vnic.VNICID)})
	if err != nil {
		return nil, err
	}
	addresses := make([]string, 0, len(existing.Items))
	for _, item := range existing.Items {
		address := strValue(item.IpAddress)
		if address != "" {
			addresses = append(addresses, address)
		}
		if strValue(item.Id) != "" {
			if _, err := client.DeleteIpv6(ctx, core.DeleteIpv6Request{Ipv6Id: item.Id}); err != nil {
				return nil, err
			}
		}
	}
	if len(addresses) == 0 {
		return &IPv6DisableResult{Removed: 0, Addresses: []string{}}, nil
	}
	removed := 0
	for attempt := 0; attempt < 8; attempt++ {
		left, err := client.ListIpv6s(ctx, core.ListIpv6sRequest{VnicId: common.String(vnic.VNICID)})
		if err != nil {
			return nil, err
		}
		removed = len(addresses) - len(left.Items)
		if removed < 0 {
			removed = 0
		}
		if len(left.Items) == 0 {
			break
		}
		if attempt == 7 {
			return &IPv6DisableResult{Removed: removed, Addresses: addresses},
				fmt.Errorf("IPv6 關閉未完全生效：仍有 %d 個位址尚未移除，請稍後重試", len(left.Items))
		}
		if err := pauseContext(ctx, 1200*time.Millisecond); err != nil {
			return nil, err
		}
	}
	return &IPv6DisableResult{Removed: removed, Addresses: addresses}, nil
}

func (p *Provider) primaryVNIC(ctx context.Context, region, compartment, instanceID string) (VNICOption, error) {
	vnics, err := p.ListInstanceVNICs(ctx, region, compartment, instanceID)
	if err != nil {
		return VNICOption{}, err
	}
	// 優先以 core.Vnic.IsPrimary 判定，避免多 VNIC 時誤動次要網卡。
	for _, vnic := range vnics {
		if vnic.IsPrimary && vnic.VNICID != "" {
			return vnic, nil
		}
	}
	for _, vnic := range vnics {
		if vnic.VNICID != "" {
			return vnic, nil
		}
	}
	return VNICOption{}, fmt.Errorf("此執行個體沒有附加的 VNIC")
}

func (p *Provider) pollVCNIPv6(ctx context.Context, client core.VirtualNetworkClient, vcnID string) (core.GetVcnResponse, error) {
	for attempt := 0; attempt < 20; attempt++ {
		vcn, err := client.GetVcn(ctx, core.GetVcnRequest{VcnId: common.String(vcnID)})
		if err == nil && vcn.LifecycleState == core.VcnLifecycleStateAvailable && len(vcn.Ipv6CidrBlocks) > 0 {
			return vcn, nil
		}
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return core.GetVcnResponse{}, err
		}
	}
	return core.GetVcnResponse{}, fmt.Errorf("VCN IPv6 指派逾時（等待 AVAILABLE 超時）")
}

// openSecurityList 將安全清單補齊 IPv4／IPv6 全開規則，回傳新增規則描述與警告。
func (p *Provider) openSecurityList(ctx context.Context, region, listID string) ([]string, []string, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, nil, err
	}
	current, err := client.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: common.String(listID)})
	if err != nil {
		return nil, nil, err
	}
	ingress := append([]core.IngressSecurityRule(nil), current.IngressSecurityRules...)
	egress := append([]core.EgressSecurityRule(nil), current.EgressSecurityRules...)
	ingressKeys := map[string]struct{}{}
	for _, rule := range ingress {
		ingressKeys[ingressKey(rule)] = struct{}{}
	}
	egressKeys := map[string]struct{}{}
	for _, rule := range egress {
		egressKeys[egressKey(rule)] = struct{}{}
	}
	added := []string{}
	ingressSpecs := []struct{ source, protocol string }{
		{"0.0.0.0/0", "6"}, {"0.0.0.0/0", "17"}, {"0.0.0.0/0", "1"},
		{"::/0", "6"}, {"::/0", "17"}, {"::/0", "58"},
	}
	for _, spec := range ingressSpecs {
		input := NetworkRuleInput{Direction: "ingress", Protocol: spec.protocol, CIDR: spec.source, TargetType: "CIDR_BLOCK"}
		key := ruleKeyForInput(input, "ingress")
		if _, ok := ingressKeys[key]; ok {
			continue
		}
		rule, err := buildRule(input, "ingress")
		if err != nil {
			return nil, nil, err
		}
		ingress = append(ingress, rule.ingress)
		ingressKeys[key] = struct{}{}
		added = append(added, "ingress "+spec.protocol+" ← "+spec.source)
	}
	egressSpecs := []struct{ destination, protocol string }{
		{"0.0.0.0/0", "all"}, {"::/0", "all"},
	}
	for _, spec := range egressSpecs {
		input := NetworkRuleInput{Direction: "egress", Protocol: spec.protocol, CIDR: spec.destination, TargetType: "CIDR_BLOCK"}
		key := ruleKeyForInput(input, "egress")
		if _, ok := egressKeys[key]; ok {
			continue
		}
		rule, err := buildRule(input, "egress")
		if err != nil {
			return nil, nil, err
		}
		egress = append(egress, rule.egress)
		egressKeys[key] = struct{}{}
		added = append(added, "egress "+spec.protocol+" → "+spec.destination)
	}
	warnings := []string{}
	if len(added) == 0 {
		return added, warnings, nil
	}
	if _, err := client.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: common.String(listID),
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			IngressSecurityRules: ingress, EgressSecurityRules: egress,
		},
	}); err != nil {
		return nil, nil, err
	}
	warnings = append(warnings,
		"雲層防火牆已全開；OCI 的 Ubuntu／Oracle Linux 映像出廠即在 iptables 擋掉 22 以外的埠，"+
			"其他埠仍不通時請於主機執行 iptables 清理。")
	return added, warnings, nil
}

// pickSubnetIPv6CIDR 自 VCN /56 挑選未使用的 /64（變動第 4 個 hextet 的低位元組）。
func pickSubnetIPv6CIDR(vcnBlocks, usedBlocks []string) string {
	var base net.IP
	for _, block := range vcnBlocks {
		if !strings.HasSuffix(block, "/56") {
			continue
		}
		address := strings.TrimSuffix(block, "/56")
		if parsed := net.ParseIP(address); parsed != nil {
			base = parsed.To16()
			break
		}
	}
	if base == nil {
		return ""
	}
	prefix := make(net.IP, net.IPv6len)
	copy(prefix, base[:8])
	used := map[string]struct{}{}
	for _, block := range usedBlocks {
		address := block
		if index := strings.Index(block, "/"); index >= 0 {
			address = block[:index]
		}
		if parsed := net.ParseIP(address); parsed != nil {
			used[string(parsed.To16()[:8])] = struct{}{}
		}
	}
	for low := 0; low <= 0xff; low++ {
		candidate := make(net.IP, net.IPv6len)
		copy(candidate, prefix)
		candidate[7] = byte(low)
		if _, ok := used[string(candidate[:8])]; ok {
			continue
		}
		return candidate.String() + "/64"
	}
	return ""
}
