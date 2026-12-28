// OCI 一鍵初始化網路：VCN → IGW → IPv4/IPv6 路由 → 安全清單 → 公開子網。
// 每一步都回報進度，重要錯誤（如路由表更新失敗）不再靜默吞掉而回報假成功。
package oci

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

// 一鍵初始化使用的固定資源名稱。
const (
	initVCNName         = "cloud-console-vcn"
	initIGWName         = "cloud-console-igw"
	initPublicName      = "cloud-console-public"
	initDefaultVCNCIDR  = "10.0.0.0/16"
	initDefaultSubnet24 = "10.0.0.0/24"
)

type NetworkInitResult struct {
	VcnID    string   `json:"vcnId"`
	SubnetID string   `json:"subnetId"`
	Warnings []string `json:"warnings"`
}

// InitializeNetwork 建立或重用 VCN、Internet Gateway、路由、安全清單與公開子網。
// progress 為選用進度回呼（stage, message），供 SSE 逐階段推送。
func (p *Provider) InitializeNetwork(ctx context.Context, region, compartment string, progress ...func(stage, message string)) (*NetworkInitResult, error) {
	report := func(stage, message string) {
		if len(progress) > 0 && progress[0] != nil {
			progress[0](stage, message)
		}
	}
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	result := &NetworkInitResult{Warnings: []string{}}

	report("vcn", "檢查 VCN…")
	vcns, err := client.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(compartment)})
	if err != nil {
		return nil, fmt.Errorf("列出 VCN 失敗: %w", err)
	}
	var vcn core.Vcn
	for _, item := range vcns.Items {
		if item.LifecycleState == core.VcnLifecycleStateAvailable && strValue(item.DisplayName) == initVCNName {
			vcn = item
			break
		}
	}
	if strValue(vcn.Id) == "" {
		created, err := client.CreateVcn(ctx, core.CreateVcnRequest{
			CreateVcnDetails: core.CreateVcnDetails{
				CompartmentId: common.String(compartment), DisplayName: common.String(initVCNName),
				CidrBlock:    common.String(initDefaultVCNCIDR),
				FreeformTags: map[string]string{"managedBy": "cloud-console"},
			},
		})
		if err != nil {
			return nil, fmt.Errorf("建立 VCN 失敗: %w", err)
		}
		vcn = created.Vcn
		result.Warnings = append(result.Warnings, "已建立新 VCN 10.0.0.0/16。")
	}
	result.VcnID = strValue(vcn.Id)

	// 既有公開子網直接重用（冪等）。
	report("subnet", "檢查公開子網…")
	subnets, err := client.ListSubnets(ctx, core.ListSubnetsRequest{
		CompartmentId: common.String(compartment), VcnId: vcn.Id,
	})
	if err != nil {
		return nil, fmt.Errorf("列出子網失敗: %w", err)
	}
	for _, subnet := range subnets.Items {
		if subnet.LifecycleState == core.SubnetLifecycleStateAvailable && strValue(subnet.DisplayName) == initPublicName {
			result.SubnetID = strValue(subnet.Id)
			report("done", "已存在公開子網，直接沿用。")
			return result, nil
		}
	}

	// 挑選與 VCN CIDR 相容、且未與現有子網重疊的 /24 子網段。
	subnetCIDR, err := pickPublicSubnetCIDR(strValue(vcn.CidrBlock), subnets.Items)
	if err != nil {
		return nil, err
	}

	report("igw", "建立 Internet Gateway…")
	gateways, err := client.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{
		CompartmentId: common.String(compartment), VcnId: vcn.Id,
	})
	if err != nil {
		return nil, fmt.Errorf("列出 Internet Gateway 失敗: %w", err)
	}
	igwID := ""
	for _, gateway := range gateways.Items {
		if gateway.LifecycleState == core.InternetGatewayLifecycleStateAvailable {
			igwID = strValue(gateway.Id)
			break
		}
	}
	if igwID == "" {
		created, err := client.CreateInternetGateway(ctx, core.CreateInternetGatewayRequest{
			CreateInternetGatewayDetails: core.CreateInternetGatewayDetails{
				CompartmentId: common.String(compartment), VcnId: vcn.Id,
				DisplayName: common.String(initIGWName), IsEnabled: common.Bool(true),
			},
		})
		if err != nil {
			return nil, fmt.Errorf("建立 Internet Gateway 失敗: %w", err)
		}
		igwID = strValue(created.Id)
	}

	report("route", "設定預設路由（0.0.0.0/0）…")
	routeTableID := strValue(vcn.DefaultRouteTableId)
	if routeTableID == "" {
		return nil, fmt.Errorf("VCN %s 缺少預設路由表，無法設定公開子網路由", result.VcnID)
	}
	routeTable, err := client.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: common.String(routeTableID)})
	if err != nil {
		return nil, fmt.Errorf("讀取預設路由表失敗: %w", err)
	}
	hasDefault := false
	for _, rule := range routeTable.RouteRules {
		if strValue(rule.Destination) == "0.0.0.0/0" {
			hasDefault = true
			break
		}
	}
	if !hasDefault {
		rules := append([]core.RouteRule(nil), routeTable.RouteRules...)
		rules = append(rules, core.RouteRule{
			Destination: common.String("0.0.0.0/0"), DestinationType: core.RouteRuleDestinationTypeCidrBlock,
			NetworkEntityId: common.String(igwID),
		})
		// 路由是公開連線的必要條件：更新失敗必須中止，不可回報「可直接建立執行個體」。
		if _, err := client.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
			RtId: common.String(routeTableID), UpdateRouteTableDetails: core.UpdateRouteTableDetails{RouteRules: rules},
		}); err != nil {
			return nil, fmt.Errorf("更新預設路由表失敗（公開子網需要 0.0.0.0/0 路由）: %w", err)
		}
	}

	report("security-list", "建立或重用安全清單…")
	// 先查重：既有同名安全清單直接沿用，避免每次重試都堆疊一份。
	listID := ""
	securityLists, err := client.ListSecurityLists(ctx, core.ListSecurityListsRequest{
		CompartmentId: common.String(compartment), VcnId: vcn.Id,
	})
	if err != nil {
		return nil, fmt.Errorf("列出安全清單失敗: %w", err)
	}
	for _, list := range securityLists.Items {
		if strValue(list.DisplayName) == initPublicName {
			listID = strValue(list.Id)
			break
		}
	}
	if listID == "" {
		created, err := client.CreateSecurityList(ctx, core.CreateSecurityListRequest{
			CreateSecurityListDetails: core.CreateSecurityListDetails{
				CompartmentId: common.String(compartment), VcnId: vcn.Id,
				DisplayName: common.String(initPublicName),
				// OCI SDK 要求 EgressSecurityRules 不得為 nil（至少空陣列）。
				EgressSecurityRules: []core.EgressSecurityRule{},
				IngressSecurityRules: []core.IngressSecurityRule{
					{Protocol: common.String("6"), Source: common.String("0.0.0.0/0"), SourceType: core.IngressSecurityRuleSourceTypeCidrBlock,
						TcpOptions: &core.TcpOptions{DestinationPortRange: &core.PortRange{Min: common.Int(22), Max: common.Int(22)}}},
					{Protocol: common.String("6"), Source: common.String("0.0.0.0/0"), SourceType: core.IngressSecurityRuleSourceTypeCidrBlock,
						TcpOptions: &core.TcpOptions{DestinationPortRange: &core.PortRange{Min: common.Int(80), Max: common.Int(80)}}},
					{Protocol: common.String("6"), Source: common.String("0.0.0.0/0"), SourceType: core.IngressSecurityRuleSourceTypeCidrBlock,
						TcpOptions: &core.TcpOptions{DestinationPortRange: &core.PortRange{Min: common.Int(443), Max: common.Int(443)}}},
				},
			},
		})
		if err != nil {
			return nil, fmt.Errorf("建立安全清單失敗: %w", err)
		}
		listID = strValue(created.Id)
	}

	report("subnet", fmt.Sprintf("建立公開子網 %s…", subnetCIDR))
	subnet, err := client.CreateSubnet(ctx, core.CreateSubnetRequest{
		CreateSubnetDetails: core.CreateSubnetDetails{
			CompartmentId: common.String(compartment), VcnId: vcn.Id,
			DisplayName: common.String(initPublicName), CidrBlock: common.String(subnetCIDR),
			RouteTableId: common.String(routeTableID), SecurityListIds: []string{listID},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("建立子網失敗: %w", err)
	}
	result.SubnetID = strValue(subnet.Id)
	result.Warnings = append(result.Warnings, fmt.Sprintf("已建立公開子網 %s（開放 22/80/443）。", subnetCIDR))
	report("done", "網路初始化完成。")
	return result, nil
}

// pickPublicSubnetCIDR 從 VCN CIDR 切出第一個未使用的 /24 子網段。
// 傳統 VCN CIDR 為 /16（10.0.0.0/16 → 10.0.0.0/24、10.0.1.0/24…）；
// 較小的 VCN CIDR 則回退使用其本身（只要能容納 /24）。
func pickPublicSubnetCIDR(vcnCIDR string, existing []core.Subnet) (string, error) {
	_, vcnNet, err := net.ParseCIDR(vcnCIDR)
	if err != nil {
		return "", fmt.Errorf("VCN CIDR %q 格式無效: %w", vcnCIDR, err)
	}
	ones, bits := vcnNet.Mask.Size()
	if ones > 24 {
		return "", fmt.Errorf("VCN CIDR %s 小於 /24，無法建立公開子網", vcnCIDR)
	}
	used := make([]*net.IPNet, 0, len(existing))
	for _, subnet := range existing {
		if _, network, err := net.ParseCIDR(strValue(subnet.CidrBlock)); err == nil {
			used = append(used, network)
		}
	}
	overlaps := func(candidate *net.IPNet) bool {
		a, okA := netipPrefix(candidate)
		if !okA {
			return false
		}
		for _, network := range used {
			b, okB := netipPrefix(network)
			if okB && a.Overlaps(b) {
				return true
			}
		}
		return false
	}
	// 由 VCN 網路起始位置逐個 /24 試，最多 256 個（/16 剛好 256 段）。
	start := vcnNet.IP.Mask(net.CIDRMask(24, bits)).To4()
	if start == nil {
		return "", fmt.Errorf("僅支援 IPv4 VCN CIDR：%s", vcnCIDR)
	}
	limit := 1 << (24 - ones)
	if limit > 256 {
		limit = 256
	}
	baseAddr := uint32(start[0])<<24 | uint32(start[1])<<16 | uint32(start[2])<<8 | uint32(start[3])
	for offset := 0; offset < limit; offset++ {
		addr := baseAddr + uint32(offset)<<8
		candidate := &net.IPNet{
			IP:   net.IPv4(byte(addr>>24), byte(addr>>16), byte(addr>>8), byte(addr)),
			Mask: net.CIDRMask(24, bits),
		}
		if !vcnNet.Contains(candidate.IP) {
			break
		}
		if !overlaps(candidate) {
			return candidate.String(), nil
		}
	}
	// 既有子網塞滿 /24：若 VCN 本身就是 /24 且可用，回退到 VCN 原 CIDR。
	if ones == 24 && !overlaps(vcnNet) {
		return vcnNet.String(), nil
	}
	return "", fmt.Errorf("VCN %s 中找不到未使用的 /24 子網段", vcnCIDR)
}

// sortedSubnetCIDRs 供未來除錯使用，保持子網 CIDR 排序穩定。
func sortedSubnetCIDRs(existing []core.Subnet) []string {
	out := make([]string, 0, len(existing))
	for _, subnet := range existing {
		if cidr := strValue(subnet.CidrBlock); cidr != "" {
			out = append(out, cidr)
		}
	}
	sort.Strings(out)
	return out
}

// netipPrefix 把 *net.IPNet 轉為 netip.Prefix，供 CIDR 重疊判斷使用。
func netipPrefix(network *net.IPNet) (netip.Prefix, bool) {
	if network == nil {
		return netip.Prefix{}, false
	}
	addr, ok := netip.AddrFromSlice(network.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	ones, _ := network.Mask.Size()
	return netip.PrefixFrom(addr.Unmap(), ones), true
}
