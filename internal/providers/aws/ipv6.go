// EC2／Lightsail IPv6 開通。
package aws

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	lightsailtypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
)

type IPv6EnableOutcome struct {
	IPv6Address string   `json:"ipv6Address"`
	Warnings    []string `json:"warnings"`
	Rebooted    bool     `json:"rebooted"`
}

// EnableLightsailIPv6 將 Lightsail 執行個體切換為 dualstack。
func (p *Provider) EnableLightsailIPv6(ctx context.Context, region, instanceName string) (*IPv6EnableOutcome, error) {
	client := p.lightsailClient(region)
	if _, err := client.SetIpAddressType(ctx, &lightsail.SetIpAddressTypeInput{
		ResourceType:  lightsailtypes.ResourceTypeInstance,
		ResourceName:  aws.String(instanceName),
		IpAddressType: lightsailtypes.IpAddressTypeDualstack,
	}); err != nil {
		return nil, err
	}
	outcome := &IPv6EnableOutcome{Warnings: []string{}}
	for attempt := 0; attempt < 10; attempt++ {
		response, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(instanceName)})
		if err == nil && response.Instance != nil && len(response.Instance.Ipv6Addresses) > 0 {
			outcome.IPv6Address = response.Instance.Ipv6Addresses[0]
			return outcome, nil
		}
		if err := pauseContext(ctx, 2*time.Second); err != nil {
			return nil, err
		}
	}
	outcome.Warnings = append(outcome.Warnings, "已切換為 dualstack，但 IPv6 位址尚未回報；請稍後重新整理確認。")
	return outcome, nil
}

// EnableEC2IPv6 冪等開通：VPC /56 → 子網 /64 → IGW ::/0 路由 → SG ::/0 → 指派位址 → 重開機。
func (p *Provider) EnableEC2IPv6(ctx context.Context, region, instanceID string) (*IPv6EnableOutcome, error) {
	client := p.ec2Client(region)
	instance, err := describeEC2Instance(ctx, client, instanceID)
	if err != nil {
		return nil, err
	}
	vpcID := aws.ToString(instance.VpcId)
	subnetID := aws.ToString(instance.SubnetId)
	if vpcID == "" || subnetID == "" {
		return nil, fmt.Errorf("執行個體缺少 VPC／子網資訊，無法開通 IPv6")
	}
	outcome := &IPv6EnableOutcome{Warnings: []string{}}

	vpcCidr, err := ensureVPCIPv6(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	subnetCidr, err := ensureSubnetIPv6(ctx, client, vpcID, subnetID, vpcCidr)
	if err != nil {
		return nil, err
	}
	_ = subnetCidr

	if err := ensureIPv6Route(ctx, client, vpcID, subnetID); err != nil {
		outcome.Warnings = append(outcome.Warnings, "設定 ::/0 路由失敗："+err.Error())
	}
	if err := authorizeIPv6Ingress(ctx, client, instance.SecurityGroups); err != nil {
		outcome.Warnings = append(outcome.Warnings, "設定安全組 IPv6 規則失敗："+err.Error())
	}

	networkInterfaceID := ""
	existing := []string{}
	for _, nic := range instance.NetworkInterfaces {
		if networkInterfaceID == "" {
			networkInterfaceID = aws.ToString(nic.NetworkInterfaceId)
		}
		for _, address := range nic.Ipv6Addresses {
			if value := aws.ToString(address.Ipv6Address); value != "" {
				existing = append(existing, value)
			}
		}
	}
	if networkInterfaceID == "" {
		return nil, fmt.Errorf("執行個體缺少主要網路介面，無法指派 IPv6")
	}
	if len(existing) > 0 {
		outcome.IPv6Address = existing[0]
		outcome.Warnings = append(outcome.Warnings, "執行個體已有 IPv6 位址，直接沿用。")
		return outcome, nil
	}
	assigned, err := client.AssignIpv6Addresses(ctx, &ec2.AssignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(networkInterfaceID), Ipv6AddressCount: aws.Int32(1),
	})
	if err != nil {
		return nil, fmt.Errorf("指派 IPv6 位址失敗: %w", err)
	}
	if len(assigned.AssignedIpv6Addresses) > 0 {
		outcome.IPv6Address = assigned.AssignedIpv6Addresses[0]
	}
	if instance.State != nil && instance.State.Name == ec2types.InstanceStateNameRunning {
		if _, err := client.RebootInstances(ctx, &ec2.RebootInstancesInput{InstanceIds: []string{instanceID}}); err == nil {
			outcome.Rebooted = true
			for attempt := 0; attempt < 10; attempt++ {
				if err := pauseContext(ctx, 3*time.Second); err != nil {
					return nil, err
				}
				updated, err := describeEC2Instance(ctx, client, instanceID)
				if err != nil {
					continue
				}
				for _, nic := range updated.NetworkInterfaces {
					for _, address := range nic.Ipv6Addresses {
						if value := aws.ToString(address.Ipv6Address); value != "" {
							outcome.IPv6Address = value
							return outcome, nil
						}
					}
				}
			}
			outcome.Warnings = append(outcome.Warnings, "位址已指派，但重開機後尚未回報；請稍後重新整理或至 AWS 主控台確認。")
		}
	} else {
		outcome.Warnings = append(outcome.Warnings, "執行個體非 running，已指派位址但未重開機；開機後客體 OS 才會取得 IPv6。")
	}
	return outcome, nil
}

func ensureVPCIPv6(ctx context.Context, client *ec2.Client, vpcID string) (string, error) {
	associated := func(response *ec2.DescribeVpcsOutput) string {
		for _, vpc := range response.Vpcs {
			for _, association := range vpc.Ipv6CidrBlockAssociationSet {
				if association.Ipv6CidrBlockState != nil && association.Ipv6CidrBlockState.State == ec2types.VpcCidrBlockStateCodeAssociated && aws.ToString(association.Ipv6CidrBlock) != "" {
					return aws.ToString(association.Ipv6CidrBlock)
				}
			}
		}
		return ""
	}
	response, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}})
	if err != nil {
		return "", err
	}
	if cidr := associated(response); cidr != "" {
		return cidr, nil
	}
	if _, err := client.AssociateVpcCidrBlock(ctx, &ec2.AssociateVpcCidrBlockInput{
		VpcId: aws.String(vpcID), AmazonProvidedIpv6CidrBlock: aws.Bool(true),
	}); err != nil {
		return "", fmt.Errorf("VPC 指派 IPv6 CIDR 失敗: %w", err)
	}
	for attempt := 0; attempt < 20; attempt++ {
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return "", err
		}
		response, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}})
		if err == nil {
			if cidr := associated(response); cidr != "" {
				return cidr, nil
			}
		}
	}
	return "", fmt.Errorf("VPC IPv6 CIDR 指派逾時")
}

func ensureSubnetIPv6(ctx context.Context, client *ec2.Client, vpcID, subnetID, vpcCidr string) (string, error) {
	subnets, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{SubnetIds: []string{subnetID}})
	if err != nil {
		return "", err
	}
	for _, subnet := range subnets.Subnets {
		for _, association := range subnet.Ipv6CidrBlockAssociationSet {
			if association.Ipv6CidrBlockState != nil && association.Ipv6CidrBlockState.State == ec2types.SubnetCidrBlockStateCodeAssociated {
				if value := aws.ToString(association.Ipv6CidrBlock); value != "" {
					return value, nil
				}
			}
		}
	}
	all, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}}})
	if err != nil {
		return "", err
	}
	used := []string{}
	for _, subnet := range all.Subnets {
		for _, association := range subnet.Ipv6CidrBlockAssociationSet {
			if value := aws.ToString(association.Ipv6CidrBlock); value != "" {
				used = append(used, value)
			}
		}
	}
	candidate := pickSubnetIPv6CIDR(vpcCidr, used)
	if candidate == "" {
		return "", fmt.Errorf("無法從 VPC 的 /56 配出未使用的子網 /64")
	}
	if _, err := client.AssociateSubnetCidrBlock(ctx, &ec2.AssociateSubnetCidrBlockInput{
		SubnetId: aws.String(subnetID), Ipv6CidrBlock: aws.String(candidate),
	}); err != nil {
		return "", fmt.Errorf("子網指派 IPv6 CIDR 失敗: %w", err)
	}
	return candidate, nil
}

func ensureIPv6Route(ctx context.Context, client *ec2.Client, vpcID, subnetID string) error {
	gateways, err := client.DescribeInternetGateways(ctx, &ec2.DescribeInternetGatewaysInput{
		Filters: []ec2types.Filter{{Name: aws.String("attachment.vpc-id"), Values: []string{vpcID}}},
	})
	if err != nil {
		return err
	}
	if len(gateways.InternetGateways) == 0 {
		return fmt.Errorf("VPC 沒有 Internet Gateway，已跳過 ::/0 路由")
	}
	gatewayID := aws.ToString(gateways.InternetGateways[0].InternetGatewayId)
	tables, err := client.DescribeRouteTables(ctx, &ec2.DescribeRouteTablesInput{
		Filters: []ec2types.Filter{{Name: aws.String("association.subnet-id"), Values: []string{subnetID}}},
	})
	if err != nil {
		return err
	}
	tableID := ""
	rules := []ec2types.Route{}
	if len(tables.RouteTables) > 0 {
		tableID = aws.ToString(tables.RouteTables[0].RouteTableId)
		rules = tables.RouteTables[0].Routes
	} else {
		all, err := client.DescribeRouteTables(ctx, &ec2.DescribeRouteTablesInput{
			Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}},
		})
		if err != nil {
			return err
		}
		for _, table := range all.RouteTables {
			for _, association := range table.Associations {
				if aws.ToBool(association.Main) {
					tableID = aws.ToString(table.RouteTableId)
					rules = table.Routes
					break
				}
			}
			if tableID != "" {
				break
			}
		}
	}
	if tableID == "" {
		return fmt.Errorf("找不到子網的路由表")
	}
	for _, rule := range rules {
		if aws.ToString(rule.DestinationIpv6CidrBlock) == "::/0" {
			return nil
		}
	}
	_, err = client.CreateRoute(ctx, &ec2.CreateRouteInput{
		RouteTableId: aws.String(tableID), DestinationIpv6CidrBlock: aws.String("::/0"), GatewayId: aws.String(gatewayID),
	})
	return err
}

func authorizeIPv6Ingress(ctx context.Context, client *ec2.Client, groups []ec2types.GroupIdentifier) error {
	for _, group := range groups {
		groupID := aws.ToString(group.GroupId)
		if groupID == "" {
			continue
		}
		_, err := client.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
			GroupId: aws.String(groupID),
			IpPermissions: []ec2types.IpPermission{{
				IpProtocol: aws.String("-1"),
				Ipv6Ranges: []ec2types.Ipv6Range{{CidrIpv6: aws.String("::/0")}},
			}},
		})
		if err != nil && !strings.Contains(err.Error(), "InvalidPermission.Duplicate") {
			return err
		}
	}
	return nil
}

func pickSubnetIPv6CIDR(vpcCidr string, used []string) string {
	address := strings.TrimSuffix(vpcCidr, "/56")
	parsed := net.ParseIP(address)
	if parsed == nil {
		return ""
	}
	base := parsed.To16()
	if base == nil {
		return ""
	}
	prefix := make(net.IP, net.IPv6len)
	copy(prefix, base[:8])
	usedSet := map[string]struct{}{}
	for _, cidr := range used {
		value := cidr
		if index := strings.Index(value, "/"); index >= 0 {
			value = value[:index]
		}
		if ip := net.ParseIP(value); ip != nil {
			usedSet[string(ip.To16()[:8])] = struct{}{}
		}
	}
	for low := 0; low <= 0xff; low++ {
		candidate := make(net.IP, net.IPv6len)
		copy(candidate, prefix)
		candidate[7] = byte(low)
		if _, ok := usedSet[string(candidate[:8])]; ok {
			continue
		}
		return candidate.String() + "/64"
	}
	return ""
}
