// Lightsail 建機（CreateInstances）與方案／映像查詢。
package aws

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	lightsailtypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
)

type LightsailDeployResult struct {
	InstanceID     string   `json:"instance_id"`
	InstanceName   string   `json:"instance_name"`
	Region         string   `json:"region"`
	BlueprintID    string   `json:"blueprint_id"`
	BundleID       string   `json:"bundle_id"`
	PublicIP       string   `json:"public_ip_address"`
	IPv6Address    string   `json:"ipv6_address"`
	IPAddressType  string   `json:"ip_address_type"`
	StaticIPName   string   `json:"static_ip_name"`
	Username       string   `json:"username"`
	CredentialType string   `json:"credential_type"`
	Ready          bool     `json:"ready"`
	Warnings       []string `json:"warnings"`
}

func (p *Provider) ListLightsailBlueprints(ctx context.Context, region string) ([]map[string]any, error) {
	response, err := p.lightsailClient(region).GetBlueprints(ctx, &lightsail.GetBlueprintsInput{})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, bp := range response.Blueprints {
		if string(bp.Type) != "os" || (bp.IsActive != nil && !*bp.IsActive) {
			continue
		}
		name := aws.ToString(bp.Name)
		out = append(out, map[string]any{
			"blueprintId": aws.ToString(bp.BlueprintId), "name": name,
			// 同名 OS（Debian／Ubuntu 各有多個版本）必須帶版本才能區分。
			"version":     aws.ToString(bp.Version),
			"description": aws.ToString(bp.Description), "platform": string(bp.Platform),
			"group": aws.ToString(bp.Group),
		})
	}
	return out, nil
}

func (p *Provider) ListLightsailBundles(ctx context.Context, region string) ([]map[string]any, error) {
	response, err := p.lightsailClient(region).GetBundles(ctx, &lightsail.GetBundlesInput{})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, bundle := range response.Bundles {
		out = append(out, map[string]any{
			"bundleId": aws.ToString(bundle.BundleId), "name": aws.ToString(bundle.Name),
			"price": bundle.Price, "cpuCount": bundle.CpuCount,
			"ramSizeInGb": bundle.RamSizeInGb, "diskSizeInGb": bundle.DiskSizeInGb,
			"transferPerMonthInGb": bundle.TransferPerMonthInGb,
		})
	}
	return out, nil
}

// DeployLightsail 建立 Lightsail 執行個體、配置靜態 IP 並開啟 22 埠。
func (p *Provider) DeployLightsail(ctx context.Context, region, blueprintID, bundleID, instanceName string, credential Credential, enableIPv6 bool, progress func(stage, message string)) (*LightsailDeployResult, error) {
	client := p.lightsailClient(region)
	report := func(stage, message string) {
		if progress != nil {
			progress(stage, message)
		}
	}
	name := strings.TrimSpace(instanceName)
	if name == "" {
		return nil, fmt.Errorf("執行個體名稱為必填")
	}
	report("validating", "驗證參數…")
	userData := buildLightsailUserData(credential)
	addressType := lightsailtypes.IpAddressTypeIpv4
	if enableIPv6 {
		addressType = lightsailtypes.IpAddressTypeDualstack
	}
	report("launching_instance", "建立 Lightsail 執行個體…")
	if _, err := client.CreateInstances(ctx, &lightsail.CreateInstancesInput{
		InstanceNames:    []string{name},
		AvailabilityZone: aws.String(region + "a"),
		BlueprintId:      aws.String(blueprintID),
		BundleId:         aws.String(bundleID),
		UserData:         aws.String(userData),
		IpAddressType:    addressType,
		Tags: []lightsailtypes.Tag{
			{Key: aws.String("ManagedBy"), Value: aws.String("cloud-console")},
		},
	}); err != nil {
		return nil, fmt.Errorf("Lightsail 建立失敗: %w", err)
	}
	result := &LightsailDeployResult{
		InstanceID: name, InstanceName: name, Region: region,
		BlueprintID: blueprintID, BundleID: bundleID, Username: "root",
		CredentialType: credential.Type, IPAddressType: string(addressType), Warnings: []string{},
	}
	report("waiting_for_running", "等待執行個體 running…")
	var instance *lightsailtypes.Instance
	for attempt := 0; attempt < 40; attempt++ {
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return nil, err
		}
		response, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(name)})
		if err != nil {
			continue
		}
		instance = response.Instance
		if instance != nil && instance.State != nil && aws.ToString(instance.State.Name) == "running" {
			break
		}
	}
	if instance == nil || instance.State == nil || aws.ToString(instance.State.Name) != "running" {
		// 實例已建立且持續計費：回傳部分結果（比照 DeployEC2 的逾時處理），
		// 讓 handler 註冊機器，避免產生主控台看不到的孤兒實例。
		result.Warnings = append(result.Warnings, "等待 running 逾時，實例仍在初始化；請稍後重新整理確認狀態")
		return result, nil
	}
	result.PublicIP = aws.ToString(instance.PublicIpAddress)
	if len(instance.Ipv6Addresses) > 0 {
		result.IPv6Address = instance.Ipv6Addresses[0]
	}
	report("instance_running", "執行個體已啟動，配置靜態 IP…")
	staticName := name + "-static-ip"
	if _, err := client.AllocateStaticIp(ctx, &lightsail.AllocateStaticIpInput{StaticIpName: aws.String(staticName)}); err == nil {
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return nil, err
		}
		if _, err := client.AttachStaticIp(ctx, &lightsail.AttachStaticIpInput{
			StaticIpName: aws.String(staticName), InstanceName: aws.String(name),
		}); err == nil {
			if probe, err := client.GetStaticIp(ctx, &lightsail.GetStaticIpInput{StaticIpName: aws.String(staticName)}); err == nil && probe.StaticIp != nil {
				if ip := aws.ToString(probe.StaticIp.IpAddress); ip != "" {
					result.PublicIP = ip
					result.StaticIPName = staticName
				}
			}
		} else {
			result.Warnings = append(result.Warnings, "靜態 IP 綁定失敗，沿用動態 IP。")
		}
	} else {
		result.Warnings = append(result.Warnings, "靜態 IP 配置失敗，沿用動態 IP。")
	}
	report("firewall_configured", "開啟 SSH 22 埠…")
	if _, err := client.PutInstancePublicPorts(ctx, &lightsail.PutInstancePublicPortsInput{
		InstanceName: aws.String(name),
		PortInfos: []lightsailtypes.PortInfo{{
			FromPort: 22, ToPort: 22, Protocol: lightsailtypes.NetworkProtocolTcp,
		}},
	}); err != nil {
		result.Warnings = append(result.Warnings, "SSH 防火牆規則設定失敗："+err.Error())
	}
	result.Ready = true
	report("completed", "部署完成")
	return result, nil
}

func buildLightsailUserData(credential Credential) string {
	lines := []string{"#!/bin/bash", "set -e"}
	if credential.Type == "ssh_key" && len(credential.Keys) > 0 {
		payload := base64.StdEncoding.EncodeToString([]byte(strings.Join(credential.Keys, "\n") + "\n"))
		lines = append(lines,
			"mkdir -p /root/.ssh", "chmod 700 /root/.ssh",
			fmt.Sprintf("printf '%%s' '%s' | base64 -d >> /root/.ssh/authorized_keys", payload),
			"chmod 600 /root/.ssh/authorized_keys",
			"sed -i 's/^#\\?PermitRootLogin.*/PermitRootLogin prohibit-password/' /etc/ssh/sshd_config",
			"sed -i 's/^#\\?PasswordAuthentication.*/PasswordAuthentication no/' /etc/ssh/sshd_config",
			"if [ -d /etc/ssh/sshd_config.d ]; then printf 'PermitRootLogin prohibit-password\\nPasswordAuthentication no\\n' > /etc/ssh/sshd_config.d/99-console-auth.conf; fi",
			"systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null || service sshd reload 2>/dev/null || service ssh reload 2>/dev/null || true",
		)
	} else {
		payload := base64.StdEncoding.EncodeToString([]byte("root:" + credential.Password + "\n"))
		lines = append(lines,
			fmt.Sprintf("printf '%%s' '%s' | base64 -d | chpasswd", payload),
			"passwd -u root 2>/dev/null || true",
			"sed -i 's/^#\\?PermitRootLogin.*/PermitRootLogin yes/' /etc/ssh/sshd_config",
			"sed -i 's/^#\\?PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config",
			"if [ -d /etc/ssh/sshd_config.d ]; then printf 'PermitRootLogin yes\\nPasswordAuthentication yes\\n' > /etc/ssh/sshd_config.d/99-console-auth.conf; fi",
			"systemctl restart sshd 2>/dev/null || systemctl restart ssh 2>/dev/null || service sshd restart 2>/dev/null || service ssh restart 2>/dev/null || true",
		)
	}
	return strings.Join(lines, "\n")
}
