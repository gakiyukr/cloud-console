// EC2／Lightsail 公網 IP 更換。
package aws

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	lightsailtypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
)

type RotateIPOutcome struct {
	PreviousIP  string   `json:"previousIp"`
	NewIP       string   `json:"newIp"`
	Method      string   `json:"method"`
	IPv6Rotated bool     `json:"ipv6Rotated"`
	Warnings    []string `json:"warnings"`
}

// RotateEC2PublicIP 以 stop → start 更換臨時公網 IP；includeIPv6 時一併更換 IPv6。
func (p *Provider) RotateEC2PublicIP(ctx context.Context, region, instanceID string, includeIPv6 bool) (*RotateIPOutcome, error) {
	client := p.ec2Client(region)
	before, err := describeEC2Instance(ctx, client, instanceID)
	if err != nil {
		return nil, err
	}
	if before.State == nil || before.State.Name != ec2types.InstanceStateNameRunning {
		return nil, fmt.Errorf("執行個體必須處於 running 狀態才能更換公網 IP")
	}
	previousIP := aws.ToString(before.PublicIpAddress)
	networkInterfaceID := ""
	previousIPv6 := []string{}
	if before.NetworkInterfaces != nil {
		for _, nic := range before.NetworkInterfaces {
			if networkInterfaceID == "" {
				networkInterfaceID = aws.ToString(nic.NetworkInterfaceId)
			}
			for _, address := range nic.Ipv6Addresses {
				if value := aws.ToString(address.Ipv6Address); value != "" {
					previousIPv6 = append(previousIPv6, value)
				}
			}
		}
	}

	if _, err := client.StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: []string{instanceID}}); err != nil {
		return nil, fmt.Errorf("停止執行個體失敗: %w", err)
	}
	// 大記憶體／Windows 實例的停止常超過一分鐘；最多等 200 秒，
	// 等待期間尊重 ctx 取消（客戶端斷線即停止輪詢）。
	stopped := false
	for attempt := 0; attempt < 40; attempt++ {
		if err := pauseContext(ctx, 5*time.Second); err != nil {
			return nil, fmt.Errorf("等待執行個體停止時取消: %w", err)
		}
		instance, err := describeEC2Instance(ctx, client, instanceID)
		if err == nil && instance.State != nil && instance.State.Name == ec2types.InstanceStateNameStopped {
			stopped = true
			break
		}
	}
	if !stopped {
		// 恢復啟動可能被拒（實例仍在 stopping）；兩種結果都如實回報，
		// 不可以在啟動失敗時宣稱「已送出恢復啟動請求」。
		if _, startErr := client.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: []string{instanceID}}); startErr != nil {
			return nil, fmt.Errorf("等待執行個體停止逾時（200 秒），且恢復啟動失敗（%v）；實例可能仍在停止中，請稍後確認狀態", startErr)
		}
		return nil, fmt.Errorf("等待執行個體停止逾時（200 秒）；已送出恢復啟動請求，實例可能仍在停止程序中，請稍後確認狀態")
	}
	if _, err := client.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: []string{instanceID}}); err != nil {
		return nil, fmt.Errorf("啟動執行個體失敗: %w", err)
	}

	outcome := &RotateIPOutcome{PreviousIP: previousIP, Method: "stop-start", Warnings: []string{}}
	newIP := ""
	for attempt := 0; attempt < 24; attempt++ {
		if err := pauseContext(ctx, 5*time.Second); err != nil {
			return outcome, fmt.Errorf("等待新公網 IP 時取消: %w", err)
		}
		instance, err := describeEC2Instance(ctx, client, instanceID)
		if err != nil {
			continue
		}
		if instance.State != nil && instance.State.Name == ec2types.InstanceStateNameRunning {
			newIP = aws.ToString(instance.PublicIpAddress)
			if newIP != "" && newIP != previousIP {
				break
			}
			if newIP == previousIP {
				return outcome, fmt.Errorf("更換後公網 IP 未變（%s）；執行個體可能綁定 Elastic IP，請先解除後再試", newIP)
			}
		}
	}
	if newIP == "" {
		return outcome, fmt.Errorf("執行個體已啟動，但尚未取得新的公網 IP，請稍後重新整理確認")
	}
	outcome.NewIP = newIP

	if includeIPv6 {
		if networkInterfaceID == "" || len(previousIPv6) == 0 {
			outcome.Warnings = append(outcome.Warnings, "此執行個體尚未指派 IPv6，已略過 IPv6 更換。")
		} else {
			if _, err := client.UnassignIpv6Addresses(ctx, &ec2.UnassignIpv6AddressesInput{
				NetworkInterfaceId: aws.String(networkInterfaceID), Ipv6Addresses: previousIPv6,
			}); err != nil {
				outcome.Warnings = append(outcome.Warnings, "解除舊 IPv6 失敗："+err.Error())
			} else if _, err := client.AssignIpv6Addresses(ctx, &ec2.AssignIpv6AddressesInput{
				NetworkInterfaceId: aws.String(networkInterfaceID), Ipv6AddressCount: aws.Int32(1),
			}); err != nil {
				outcome.Warnings = append(outcome.Warnings, "指派新 IPv6 失敗："+err.Error())
			} else {
				outcome.IPv6Rotated = true
			}
		}
	}
	return outcome, nil
}

func describeEC2Instance(ctx context.Context, client *ec2.Client, instanceID string) (ec2types.Instance, error) {
	response, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instanceID}})
	if err != nil {
		return ec2types.Instance{}, err
	}
	for _, reservation := range response.Reservations {
		for _, instance := range reservation.Instances {
			if aws.ToString(instance.InstanceId) == instanceID {
				return instance, nil
			}
		}
	}
	return ec2types.Instance{}, fmt.Errorf("找不到執行個體")
}

// RotateLightsailPublicIP 更換 Lightsail 公網 IP：靜態 IP 走 Detach／Release／Allocate／Attach，
// 動態 IP 走 stop → start；includeIPv6 時以 ipAddressType 切換輪換 IPv6。
func (p *Provider) RotateLightsailPublicIP(ctx context.Context, region, instanceName string, includeIPv6 bool) (*RotateIPOutcome, error) {
	client := p.lightsailClient(region)
	current, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(instanceName)})
	if err != nil {
		return nil, err
	}
	previousIP := ""
	if current.Instance != nil {
		previousIP = aws.ToString(current.Instance.PublicIpAddress)
	}
	staticIPName := ""
	staticIPs, err := client.GetStaticIps(ctx, &lightsail.GetStaticIpsInput{})
	if err == nil {
		for _, item := range staticIPs.StaticIps {
			if strings.EqualFold(aws.ToString(item.AttachedTo), instanceName) {
				staticIPName = aws.ToString(item.Name)
				if ip := aws.ToString(item.IpAddress); ip != "" {
					previousIP = ip
				}
				break
			}
		}
	}
	outcome := &RotateIPOutcome{PreviousIP: previousIP, Warnings: []string{}}
	if staticIPName != "" {
		if _, err := client.DetachStaticIp(ctx, &lightsail.DetachStaticIpInput{StaticIpName: aws.String(staticIPName)}); err != nil {
			return nil, fmt.Errorf("卸離靜態 IP 失敗: %w", err)
		}
		if _, err := client.ReleaseStaticIp(ctx, &lightsail.ReleaseStaticIpInput{StaticIpName: aws.String(staticIPName)}); err != nil {
			return nil, fmt.Errorf("釋放靜態 IP 失敗: %w", err)
		}
		if _, err := client.AllocateStaticIp(ctx, &lightsail.AllocateStaticIpInput{StaticIpName: aws.String(staticIPName)}); err != nil {
			return nil, fmt.Errorf("配置靜態 IP 失敗: %w", err)
		}
		if _, err := client.AttachStaticIp(ctx, &lightsail.AttachStaticIpInput{
			StaticIpName: aws.String(staticIPName), InstanceName: aws.String(instanceName),
		}); err != nil {
			return nil, fmt.Errorf("綁定靜態 IP 失敗: %w", err)
		}
		newIP := ""
		for attempt := 0; attempt < 10; attempt++ {
			time.Sleep(3 * time.Second)
			probe, err := client.GetStaticIp(ctx, &lightsail.GetStaticIpInput{StaticIpName: aws.String(staticIPName)})
			if err == nil && probe.StaticIp != nil {
				newIP = aws.ToString(probe.StaticIp.IpAddress)
				if newIP != "" && newIP != previousIP {
					break
				}
			}
		}
		if newIP == "" || newIP == previousIP {
			return outcome, fmt.Errorf("靜態 IP 已重新配置，但尚未取得新位址，請稍後重新整理確認")
		}
		outcome.NewIP = newIP
		outcome.Method = "static-reassign"
	} else {
		if _, err := client.StopInstance(ctx, &lightsail.StopInstanceInput{InstanceName: aws.String(instanceName)}); err != nil {
			return nil, fmt.Errorf("停止執行個體失敗: %w", err)
		}
		if err := pollLightsailState(ctx, client, instanceName, "stopped"); err != nil {
			return nil, err
		}
		if _, err := client.StartInstance(ctx, &lightsail.StartInstanceInput{InstanceName: aws.String(instanceName)}); err != nil {
			return nil, fmt.Errorf("啟動執行個體失敗: %w", err)
		}
		if err := pollLightsailState(ctx, client, instanceName, "running"); err != nil {
			return nil, err
		}
		updated, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(instanceName)})
		if err != nil {
			return nil, err
		}
		if updated.Instance != nil {
			outcome.NewIP = aws.ToString(updated.Instance.PublicIpAddress)
		}
		if outcome.NewIP == "" {
			return outcome, fmt.Errorf("更換 IP 後未取得新的公網 IP，請稍後重新整理確認")
		}
		outcome.Method = "stop-start"
	}

	if includeIPv6 {
		if _, err := client.SetIpAddressType(ctx, &lightsail.SetIpAddressTypeInput{
			ResourceType: lightsailtypes.ResourceTypeInstance, ResourceName: aws.String(instanceName),
			IpAddressType: lightsailtypes.IpAddressTypeIpv4,
		}); err != nil {
			outcome.Warnings = append(outcome.Warnings, "切換 IPv4 失敗："+err.Error())
		} else if _, err := client.SetIpAddressType(ctx, &lightsail.SetIpAddressTypeInput{
			ResourceType: lightsailtypes.ResourceTypeInstance, ResourceName: aws.String(instanceName),
			IpAddressType: lightsailtypes.IpAddressTypeDualstack,
		}); err != nil {
			outcome.Warnings = append(outcome.Warnings, "切換 dualstack 失敗："+err.Error())
		} else {
			outcome.IPv6Rotated = true
		}
	}
	return outcome, nil
}

func pollLightsailState(ctx context.Context, client *lightsail.Client, instanceName string, target string) error {
	for attempt := 0; attempt < 20; attempt++ {
		time.Sleep(3 * time.Second)
		response, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(instanceName)})
		if err == nil && response.Instance != nil && response.Instance.State != nil {
			if aws.ToString(response.Instance.State.Name) == target {
				return nil
			}
		}
	}
	return fmt.Errorf("等待 Lightsail 執行個體狀態 %s 逾時", target)
}

// RotateEC2IPv6 只更換 IPv6：Unassign 全部現有位址後重新 Assign 一個。
func (p *Provider) RotateEC2IPv6(ctx context.Context, region, instanceID string) (string, string, error) {
	client := p.ec2Client(region)
	instance, err := describeEC2Instance(ctx, client, instanceID)
	if err != nil {
		return "", "", err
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
		return "", "", fmt.Errorf("執行個體缺少主要網路介面")
	}
	if len(existing) == 0 {
		return "", "", fmt.Errorf("此機器尚未指派 IPv6，請先開通")
	}
	previous := existing[0]
	if _, err := client.UnassignIpv6Addresses(ctx, &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(networkInterfaceID), Ipv6Addresses: existing,
	}); err != nil {
		return "", "", err
	}
	if _, err := client.AssignIpv6Addresses(ctx, &ec2.AssignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(networkInterfaceID), Ipv6AddressCount: aws.Int32(1),
	}); err != nil {
		return "", "", err
	}
	for attempt := 0; attempt < 10; attempt++ {
		time.Sleep(2 * time.Second)
		updated, err := describeEC2Instance(ctx, client, instanceID)
		if err != nil {
			continue
		}
		for _, nic := range updated.NetworkInterfaces {
			for _, address := range nic.Ipv6Addresses {
				if value := aws.ToString(address.Ipv6Address); value != "" && value != previous {
					return previous, value, nil
				}
			}
		}
	}
	return previous, "", fmt.Errorf("位址已重新指派，但尚未取得新 IPv6，請稍後重新整理")
}

// pauseContext 等待指定時間，但可被 ctx 取消中斷（取代無視取消的 time.Sleep）。
func pauseContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
