// EC2 安全群組、VPC 與網路介面（M3.3）。
package aws

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// VPCOption 對應舊 UI 的 SelectOption。
type VPCOption struct {
	Value     string `json:"value"`
	Label     string `json:"label"`
	CIDRBlock string `json:"cidr_block"`
	IsDefault bool   `json:"is_default"`
	Name      string `json:"name"`
}

type SecurityGroupRule struct {
	RuleID      string `json:"ruleId"`
	Direction   string `json:"direction"`
	Protocol    string `json:"protocol"`
	FromPort    *int32 `json:"fromPort"`
	ToPort      *int32 `json:"toPort"`
	TargetType  string `json:"targetType"`
	Target      string `json:"target"`
	OwnerID     string `json:"ownerId"`
	Description string `json:"description"`
}

type SecurityGroup struct {
	GroupID     string              `json:"groupId"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	VpcID       string              `json:"vpcId"`
	IsDefault   bool                `json:"isDefault"`
	Rules       []SecurityGroupRule `json:"rules"`
}

type SecurityGroupRuleInput struct {
	Direction   string
	RuleID      string
	Protocol    string
	FromPort    *int32
	ToPort      *int32
	TargetType  string
	Target      string
	OwnerID     string
	Description string
}

type NetworkInterface struct {
	NetworkInterfaceID string `json:"networkInterfaceId"`
	VpcID              string `json:"vpcId"`
	SubnetID           string `json:"subnetId"`
	InstanceID         string `json:"instanceId"`
	Description        string `json:"description"`
	Status             string `json:"status"`
	RequesterManaged   bool   `json:"requesterManaged"`
	InterfaceType      string `json:"interfaceType"`
	DeviceIndex        *int32 `json:"deviceIndex"`
	Groups             []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"groups"`
}

// ListVPCs 列出區域內 VPC，預設 VPC 排前。
func (p *Provider) ListVPCs(ctx context.Context, region string) ([]VPCOption, error) {
	out, err := p.ec2Client(region).DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	if err != nil {
		return nil, err
	}
	options := make([]VPCOption, 0, len(out.Vpcs))
	for _, vpc := range out.Vpcs {
		name := ""
		for _, tag := range vpc.Tags {
			if aws.ToString(tag.Key) == "Name" {
				name = aws.ToString(tag.Value)
			}
		}
		vpcID := aws.ToString(vpc.VpcId)
		isDefault := aws.ToBool(vpc.IsDefault)
		label := vpcID
		if isDefault {
			label += "（預設）"
		}
		label += " " + aws.ToString(vpc.CidrBlock)
		options = append(options, VPCOption{
			Value: vpcID, Label: label, CIDRBlock: aws.ToString(vpc.CidrBlock), IsDefault: isDefault, Name: name,
		})
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].IsDefault == options[j].IsDefault {
			return options[i].Value < options[j].Value
		}
		return options[i].IsDefault
	})
	return options, nil
}

// ListSecurityGroups 列出 VPC（或全部）安全群組與規則。
func (p *Provider) ListSecurityGroups(ctx context.Context, region, vpcID string) ([]SecurityGroup, error) {
	client := p.ec2Client(region)
	input := &ec2.DescribeSecurityGroupsInput{}
	if vpcID != "" {
		input.Filters = []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}}
	}
	var raw []ec2types.SecurityGroup
	for {
		out, err := client.DescribeSecurityGroups(ctx, input)
		if err != nil {
			return nil, err
		}
		raw = append(raw, out.SecurityGroups...)
		if out.NextToken == nil || *out.NextToken == "" {
			break
		}
		input.NextToken = out.NextToken
	}
	groups := make([]SecurityGroup, 0, len(raw))
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		groupID := aws.ToString(item.GroupId)
		ids = append(ids, groupID)
		groups = append(groups, SecurityGroup{
			GroupID: groupID, Name: aws.ToString(item.GroupName), Description: aws.ToString(item.Description),
			VpcID: aws.ToString(item.VpcId), IsDefault: aws.ToString(item.GroupName) == "default",
			Rules: []SecurityGroupRule{},
		})
	}
	if len(ids) == 0 {
		return groups, nil
	}
	index := map[string]int{}
	for i, group := range groups {
		index[group.GroupID] = i
	}
	ruleInput := &ec2.DescribeSecurityGroupRulesInput{
		Filters: []ec2types.Filter{{Name: aws.String("group-id"), Values: ids}},
	}
	for {
		out, err := client.DescribeSecurityGroupRules(ctx, ruleInput)
		if err != nil {
			return nil, err
		}
		for _, item := range out.SecurityGroupRules {
			groupIndex, ok := index[aws.ToString(item.GroupId)]
			if !ok {
				continue
			}
			rule := SecurityGroupRule{
				RuleID: aws.ToString(item.SecurityGroupRuleId), Protocol: aws.ToString(item.IpProtocol),
				FromPort: item.FromPort, ToPort: item.ToPort, Description: aws.ToString(item.Description),
				Direction: "ingress",
			}
			if aws.ToBool(item.IsEgress) {
				rule.Direction = "egress"
			}
			switch {
			case item.CidrIpv4 != nil:
				rule.TargetType, rule.Target = "ipv4", aws.ToString(item.CidrIpv4)
			case item.CidrIpv6 != nil:
				rule.TargetType, rule.Target = "ipv6", aws.ToString(item.CidrIpv6)
			case item.PrefixListId != nil:
				rule.TargetType, rule.Target = "prefix-list", aws.ToString(item.PrefixListId)
			case item.ReferencedGroupInfo != nil:
				rule.TargetType, rule.Target = "security-group", aws.ToString(item.ReferencedGroupInfo.GroupId)
				rule.OwnerID = aws.ToString(item.ReferencedGroupInfo.UserId)
			}
			groups[groupIndex].Rules = append(groups[groupIndex].Rules, rule)
		}
		if out.NextToken == nil || *out.NextToken == "" {
			break
		}
		ruleInput.NextToken = out.NextToken
	}
	return groups, nil
}

func (p *Provider) CreateSecurityGroup(ctx context.Context, region, vpcID, name, description string) (SecurityGroup, error) {
	out, err := p.ec2Client(region).CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		VpcId: aws.String(vpcID), GroupName: aws.String(name), Description: aws.String(description),
	})
	if err != nil {
		return SecurityGroup{}, err
	}
	return SecurityGroup{
		GroupID: aws.ToString(out.GroupId), Name: name, Description: description,
		VpcID: vpcID, Rules: []SecurityGroupRule{},
	}, nil
}

func (p *Provider) DeleteSecurityGroup(ctx context.Context, region, groupID string) error {
	_, err := p.ec2Client(region).DeleteSecurityGroup(ctx, &ec2.DeleteSecurityGroupInput{GroupId: aws.String(groupID)})
	return err
}

func permissionForRule(rule SecurityGroupRuleInput) ec2types.IpPermission {
	permission := ec2types.IpPermission{
		IpProtocol: aws.String(rule.Protocol), FromPort: rule.FromPort, ToPort: rule.ToPort,
	}
	target := strings.TrimSpace(rule.Target)
	description := rule.Description
	switch rule.TargetType {
	case "ipv4":
		permission.IpRanges = []ec2types.IpRange{{CidrIp: aws.String(target), Description: stringPtr(description)}}
	case "ipv6":
		permission.Ipv6Ranges = []ec2types.Ipv6Range{{CidrIpv6: aws.String(target), Description: stringPtr(description)}}
	case "prefix-list":
		permission.PrefixListIds = []ec2types.PrefixListId{{PrefixListId: aws.String(target), Description: stringPtr(description)}}
	case "security-group":
		permission.UserIdGroupPairs = []ec2types.UserIdGroupPair{{GroupId: aws.String(target), UserId: stringPtr(rule.OwnerID), Description: stringPtr(description)}}
	}
	return permission
}

func (p *Provider) AddSecurityGroupRule(ctx context.Context, region, groupID string, rule SecurityGroupRuleInput) error {
	client := p.ec2Client(region)
	permission := permissionForRule(rule)
	if rule.Direction == "egress" {
		_, err := client.AuthorizeSecurityGroupEgress(ctx, &ec2.AuthorizeSecurityGroupEgressInput{
			GroupId: aws.String(groupID), IpPermissions: []ec2types.IpPermission{permission},
		})
		return err
	}
	_, err := client.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: aws.String(groupID), IpPermissions: []ec2types.IpPermission{permission},
	})
	return err
}

func (p *Provider) ModifySecurityGroupRule(ctx context.Context, region, groupID string, rule SecurityGroupRuleInput) error {
	request := &ec2types.SecurityGroupRuleRequest{
		IpProtocol: aws.String(rule.Protocol), FromPort: rule.FromPort, ToPort: rule.ToPort,
		Description: stringPtr(rule.Description),
	}
	switch rule.TargetType {
	case "ipv4":
		request.CidrIpv4 = aws.String(rule.Target)
	case "ipv6":
		request.CidrIpv6 = aws.String(rule.Target)
	case "prefix-list":
		request.PrefixListId = aws.String(rule.Target)
	case "security-group":
		request.ReferencedGroupId = aws.String(rule.Target)
	}
	_, err := p.ec2Client(region).ModifySecurityGroupRules(ctx, &ec2.ModifySecurityGroupRulesInput{
		GroupId: aws.String(groupID),
		SecurityGroupRules: []ec2types.SecurityGroupRuleUpdate{{
			SecurityGroupRuleId: aws.String(rule.RuleID), SecurityGroupRule: request,
		}},
	})
	return err
}

func (p *Provider) RevokeSecurityGroupRule(ctx context.Context, region, groupID, direction, ruleID string) error {
	client := p.ec2Client(region)
	if direction == "egress" {
		_, err := client.RevokeSecurityGroupEgress(ctx, &ec2.RevokeSecurityGroupEgressInput{
			GroupId: aws.String(groupID), SecurityGroupRuleIds: []string{ruleID},
		})
		return err
	}
	_, err := client.RevokeSecurityGroupIngress(ctx, &ec2.RevokeSecurityGroupIngressInput{
		GroupId: aws.String(groupID), SecurityGroupRuleIds: []string{ruleID},
	})
	return err
}

func (p *Provider) ListNetworkInterfaces(ctx context.Context, region, vpcID string) ([]NetworkInterface, error) {
	client := p.ec2Client(region)
	input := &ec2.DescribeNetworkInterfacesInput{
		Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}},
	}
	var out []NetworkInterface
	for {
		page, err := client.DescribeNetworkInterfaces(ctx, input)
		if err != nil {
			return nil, err
		}
		for _, nic := range page.NetworkInterfaces {
			item := NetworkInterface{
				NetworkInterfaceID: aws.ToString(nic.NetworkInterfaceId), VpcID: aws.ToString(nic.VpcId),
				SubnetID: aws.ToString(nic.SubnetId), Description: aws.ToString(nic.Description),
				Status: string(nic.Status), RequesterManaged: aws.ToBool(nic.RequesterManaged),
				InterfaceType: string(nic.InterfaceType),
			}
			if nic.Attachment != nil {
				item.InstanceID = aws.ToString(nic.Attachment.InstanceId)
				item.DeviceIndex = nic.Attachment.DeviceIndex
			}
			for _, group := range nic.Groups {
				item.Groups = append(item.Groups, struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				}{ID: aws.ToString(group.GroupId), Name: aws.ToString(group.GroupName)})
			}
			out = append(out, item)
		}
		if page.NextToken == nil || *page.NextToken == "" {
			break
		}
		input.NextToken = page.NextToken
	}
	return out, nil
}

func (p *Provider) ReplaceNetworkInterfaceGroups(ctx context.Context, region, networkInterfaceID string, groupIDs []string) ([]string, error) {
	client := p.ec2Client(region)
	nicOut, err := client.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{
		NetworkInterfaceIds: []string{networkInterfaceID},
	})
	if err != nil {
		return nil, err
	}
	if len(nicOut.NetworkInterfaces) == 0 {
		return nil, fmt.Errorf("找不到指定的網路介面。")
	}
	nic := nicOut.NetworkInterfaces[0]
	if aws.ToBool(nic.RequesterManaged) {
		return nil, fmt.Errorf("AWS 服務管理的網路介面不可修改安全群組。")
	}
	if nic.InterfaceType != "" && nic.InterfaceType != ec2types.NetworkInterfaceTypeInterface {
		return nil, fmt.Errorf("AWS 服務管理的網路介面不可修改安全群組。")
	}
	groupsOut, err := client.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{GroupIds: groupIDs})
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, group := range groupsOut.SecurityGroups {
		found[aws.ToString(group.GroupId)] = true
		if aws.ToString(group.VpcId) != aws.ToString(nic.VpcId) {
			return nil, fmt.Errorf("所有安全群組必須屬於網路介面所在的 VPC。")
		}
	}
	for _, groupID := range groupIDs {
		if !found[groupID] {
			return nil, fmt.Errorf("指定的安全群組不存在或無法存取。")
		}
	}
	if _, err := client.ModifyNetworkInterfaceAttribute(ctx, &ec2.ModifyNetworkInterfaceAttributeInput{
		NetworkInterfaceId: aws.String(networkInterfaceID), Groups: groupIDs,
	}); err != nil {
		return nil, err
	}
	return groupIDs, nil
}

func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
