// Package aws 封裝 EC2 與 Lightsail 的最小操作集。
// 使用官方 AWS SDK v2，避免手寫 SigV4 的演算法名稱／編碼細節漂移。
package aws

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
)

// Credentials 是解密後的 AWS 憑證。
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// EC2Instance 是清單頁需要的 EC2 欄位。
type EC2Instance struct {
	ID        string
	Name      string
	State     string
	Type      string
	PublicDNS string
	PublicIP  string
	IPv6      string
	Region    string
}

// LightsailInstance 是清單頁需要的 Lightsail 欄位。
type LightsailInstance struct {
	Name      string
	State     string
	PublicIP  string
	IPv6      string
	Blueprint string
	Bundle    string
	Region    string
}

// Provider 以固定憑證建立 SDK 客戶端。
type Provider struct {
	cfg aws.Config
}

// New 建立 Provider；credentials 為空時回傳錯誤。
func New(ctx context.Context, creds Credentials) (*Provider, error) {
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return nil, fmt.Errorf("AWS 憑證不完整")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)),
	)
	if err != nil {
		return nil, err
	}
	return &Provider{cfg: cfg}, nil
}

func (p *Provider) ec2Client(region string) *ec2.Client {
	return ec2.NewFromConfig(p.cfg, func(o *ec2.Options) { o.Region = region })
}

func (p *Provider) lightsailClient(region string) *lightsail.Client {
	return lightsail.NewFromConfig(p.cfg, func(o *lightsail.Options) { o.Region = region })
}

// DescribeEC2 查詢指定實例；回傳 instanceID → 資訊。
func (p *Provider) DescribeEC2(ctx context.Context, region string, ids []string) (map[string]EC2Instance, error) {
	out := map[string]EC2Instance{}
	if len(ids) == 0 {
		return out, nil
	}
	result, err := p.ec2Client(region).DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: ids})
	if err != nil {
		return nil, err
	}
	for _, reservation := range result.Reservations {
		for _, inst := range reservation.Instances {
			item := EC2Instance{
				ID:        aws.ToString(inst.InstanceId),
				State:     string(inst.State.Name),
				Type:      string(inst.InstanceType),
				PublicDNS: aws.ToString(inst.PublicDnsName),
				PublicIP:  aws.ToString(inst.PublicIpAddress),
				Region:    region,
			}
			for _, tag := range inst.Tags {
				if aws.ToString(tag.Key) == "Name" {
					item.Name = aws.ToString(tag.Value)
				}
			}
			item.IPv6 = aws.ToString(inst.Ipv6Address)
			out[item.ID] = item
		}
	}
	return out, nil
}

// EC2Action 執行 start/stop/reboot/terminate。
func (p *Provider) EC2Action(ctx context.Context, region, id, action string) error {
	client := p.ec2Client(region)
	switch action {
	case "start":
		_, err := client.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: []string{id}})
		return err
	case "stop":
		_, err := client.StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: []string{id}})
		return err
	case "reboot":
		_, err := client.RebootInstances(ctx, &ec2.RebootInstancesInput{InstanceIds: []string{id}})
		return err
	case "terminate":
		_, err := client.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{id}})
		return err
	default:
		return fmt.Errorf("不支援的 EC2 動作: %s", action)
	}
}

// ListLightsail 列出區域內所有 Lightsail 實例。
func (p *Provider) ListLightsail(ctx context.Context, region string) ([]LightsailInstance, error) {
	result, err := p.lightsailClient(region).GetInstances(ctx, &lightsail.GetInstancesInput{})
	if err != nil {
		return nil, err
	}
	out := make([]LightsailInstance, 0, len(result.Instances))
	for _, inst := range result.Instances {
		item := LightsailInstance{
			Name:      aws.ToString(inst.Name),
			State:     aws.ToString(inst.State.Name),
			PublicIP:  aws.ToString(inst.PublicIpAddress),
			Blueprint: aws.ToString(inst.BlueprintId),
			Bundle:    aws.ToString(inst.BundleId),
			Region:    region,
		}
		if len(inst.Ipv6Addresses) > 0 {
			item.IPv6 = inst.Ipv6Addresses[0]
		}
		out = append(out, item)
	}
	return out, nil
}

// LightsailAction 執行 start/stop/reboot/terminate。
func (p *Provider) LightsailAction(ctx context.Context, region, name, action string) error {
	client := p.lightsailClient(region)
	switch action {
	case "start":
		_, err := client.StartInstance(ctx, &lightsail.StartInstanceInput{InstanceName: aws.String(name)})
		return err
	case "stop":
		_, err := client.StopInstance(ctx, &lightsail.StopInstanceInput{InstanceName: aws.String(name)})
		return err
	case "reboot":
		_, err := client.RebootInstance(ctx, &lightsail.RebootInstanceInput{InstanceName: aws.String(name)})
		return err
	case "terminate":
		_, err := client.DeleteInstance(ctx, &lightsail.DeleteInstanceInput{InstanceName: aws.String(name)})
		return err
	default:
		return fmt.Errorf("不支援的 Lightsail 動作: %s", action)
	}
}

// ListEC2Regions 回傳 EC2 可用區域（含 opt-in）。
func (p *Provider) ListEC2Regions(ctx context.Context) ([]string, error) {
	result, err := p.ec2Client("us-east-1").DescribeRegions(ctx, &ec2.DescribeRegionsInput{AllRegions: aws.Bool(true)})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, region := range result.Regions {
		if region.RegionName != nil {
			out = append(out, *region.RegionName)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListLightsailRegions 回傳 Lightsail 可用區域。
func (p *Provider) ListLightsailRegions(ctx context.Context) ([]string, error) {
	result, err := p.lightsailClient("us-east-1").GetRegions(ctx, &lightsail.GetRegionsInput{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, region := range result.Regions {
		if string(region.Name) != "" {
			out = append(out, string(region.Name))
		}
	}
	sort.Strings(out)
	return out, nil
}

// NameFromTags 從 EC2 tags 取 Name；沒有時退回 instance ID。
func NameFromTags(tags []ec2types.Tag, fallback string) string {
	for _, tag := range tags {
		if strings.EqualFold(aws.ToString(tag.Key), "Name") && aws.ToString(tag.Value) != "" {
			return aws.ToString(tag.Value)
		}
	}
	return fallback
}
