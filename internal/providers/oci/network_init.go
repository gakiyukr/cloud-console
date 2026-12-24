// OCI 一鍵初始化網路：VCN → IGW → 路由 → 安全清單 → 公開子網。
package oci

import (
	"context"
	"fmt"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type NetworkInitResult struct {
	VcnID    string   `json:"vcnId"`
	SubnetID string   `json:"subnetId"`
	Warnings []string `json:"warnings"`
}

func (p *Provider) InitializeNetwork(ctx context.Context, region, compartment string) (*NetworkInitResult, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	result := &NetworkInitResult{Warnings: []string{}}
	vcns, err := client.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(compartment)})
	if err != nil {
		return nil, err
	}
	var vcn core.Vcn
	for _, item := range vcns.Items {
		if item.LifecycleState == core.VcnLifecycleStateAvailable && strValue(item.DisplayName) == "cloud-console-vcn" {
			vcn = item
			break
		}
	}
	if strValue(vcn.Id) == "" {
		created, err := client.CreateVcn(ctx, core.CreateVcnRequest{
			CreateVcnDetails: core.CreateVcnDetails{
				CompartmentId: common.String(compartment), DisplayName: common.String("cloud-console-vcn"),
				CidrBlock:    common.String("10.0.0.0/16"),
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
	subnets, err := client.ListSubnets(ctx, core.ListSubnetsRequest{
		CompartmentId: common.String(compartment), VcnId: vcn.Id,
	})
	if err != nil {
		return nil, err
	}
	for _, subnet := range subnets.Items {
		if subnet.LifecycleState == core.SubnetLifecycleStateAvailable && strValue(subnet.DisplayName) == "cloud-console-public" {
			result.SubnetID = strValue(subnet.Id)
			return result, nil
		}
	}

	gateways, err := client.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{
		CompartmentId: common.String(compartment), VcnId: vcn.Id,
	})
	if err != nil {
		return nil, err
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
				DisplayName: common.String("cloud-console-igw"), IsEnabled: common.Bool(true),
			},
		})
		if err != nil {
			return nil, fmt.Errorf("建立 Internet Gateway 失敗: %w", err)
		}
		igwID = strValue(created.Id)
	}
	routeTableID := strValue(vcn.DefaultRouteTableId)
	if routeTableID != "" {
		routeTable, err := client.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: common.String(routeTableID)})
		if err == nil {
			hasDefault := false
			for _, rule := range routeTable.RouteRules {
				if strValue(rule.Destination) == "0.0.0.0/0" {
					hasDefault = true
				}
			}
			if !hasDefault {
				rules := append([]core.RouteRule(nil), routeTable.RouteRules...)
				rules = append(rules, core.RouteRule{
					Destination: common.String("0.0.0.0/0"), DestinationType: core.RouteRuleDestinationTypeCidrBlock,
					NetworkEntityId: common.String(igwID),
				})
				_, _ = client.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
					RtId: common.String(routeTableID), UpdateRouteTableDetails: core.UpdateRouteTableDetails{RouteRules: rules},
				})
			}
		}
	}
	list, err := client.CreateSecurityList(ctx, core.CreateSecurityListRequest{
		CreateSecurityListDetails: core.CreateSecurityListDetails{
			CompartmentId: common.String(compartment), VcnId: vcn.Id,
			DisplayName: common.String("cloud-console-public"),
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
	subnet, err := client.CreateSubnet(ctx, core.CreateSubnetRequest{
		CreateSubnetDetails: core.CreateSubnetDetails{
			CompartmentId: common.String(compartment), VcnId: vcn.Id,
			DisplayName: common.String("cloud-console-public"), CidrBlock: common.String("10.0.0.0/24"),
			RouteTableId: common.String(routeTableID), SecurityListIds: []string{strValue(list.Id)},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("建立子網失敗: %w", err)
	}
	result.SubnetID = strValue(subnet.Id)
	result.Warnings = append(result.Warnings, "已建立公開子網 10.0.0.0/24（開放 22/80/443）。")
	return result, nil
}
