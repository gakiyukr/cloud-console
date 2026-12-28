// EC2 建機（RunInstances）與 OS 映像解析。
package aws

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

type Credential struct {
	Type     string
	Keys     []string
	Password string
}

type DeployResult struct {
	InstanceID      string   `json:"instance_id"`
	State           string   `json:"state"`
	PublicIP        string   `json:"public_ip_address"`
	PublicDNS       string   `json:"public_dns_name"`
	PrivateIP       string   `json:"private_ip_address"`
	PrivateDNS      string   `json:"private_dns_name"`
	IPv6Address     string   `json:"ipv6_address"`
	SubnetID        string   `json:"subnet_id"`
	SecurityGroupID string   `json:"security_group_id"`
	InstanceType    string   `json:"instance_type"`
	CredentialType  string   `json:"credential_type"`
	Username        string   `json:"username"`
	Ready           bool     `json:"ready"`
	WaitError       string   `json:"wait_error,omitempty"`
	Warnings        []string `json:"warnings"`
}

type OSDefinition struct {
	Value    string            `json:"value"`
	Label    string            `json:"label"`
	Owners   []string          `json:"-"`
	Patterns map[string]string `json:"-"`
}

var deployOSOptions = []OSDefinition{
	{Value: "debian11", Label: "Debian 11", Owners: []string{"136693071363"}, Patterns: map[string]string{"x86_64": "debian-11-amd64-*", "arm64": "debian-11-arm64-*"}},
	{Value: "debian12", Label: "Debian 12", Owners: []string{"136693071363"}, Patterns: map[string]string{"x86_64": "debian-12-amd64-*", "arm64": "debian-12-arm64-*"}},
	{Value: "debian13", Label: "Debian 13", Owners: []string{"136693071363"}, Patterns: map[string]string{"x86_64": "debian-13-amd64-*", "arm64": "debian-13-arm64-*"}},
	{Value: "ubuntu22", Label: "Ubuntu 22.04 LTS", Owners: []string{"099720109477"}, Patterns: map[string]string{"x86_64": "*ubuntu-jammy-22.04-amd64-server-*", "arm64": "*ubuntu-jammy-22.04-arm64-server-*"}},
	{Value: "ubuntu24", Label: "Ubuntu 24.04 LTS", Owners: []string{"099720109477"}, Patterns: map[string]string{"x86_64": "*ubuntu-noble-24.04-amd64-server-*", "arm64": "*ubuntu-noble-24.04-arm64-server-*"}},
	{Value: "al2023", Label: "Amazon Linux 2023", Owners: []string{"137112412989"}, Patterns: map[string]string{"x86_64": "al2023-ami-2023.*-kernel-*-x86_64", "arm64": "al2023-ami-2023.*-kernel-*-arm64"}},
	{Value: "alma9", Label: "AlmaLinux 9", Owners: []string{"763139002136"}, Patterns: map[string]string{"x86_64": "AlmaLinux OS 9.* x86_64*", "arm64": "AlmaLinux OS 9.* aarch64*"}},
	{Value: "rocky9", Label: "Rocky Linux 9", Owners: []string{"792107900819"}, Patterns: map[string]string{"x86_64": "Rocky-9-EC2-Base-9.*x86_64*", "arm64": "Rocky-9-EC2-Base-9.*aarch64*"}},
	{Value: "alpine3", Label: "Alpine Linux 3", Owners: []string{"538276064967"}, Patterns: map[string]string{"x86_64": "alpine-3.*x86_64*cloudinit*", "arm64": "alpine-3.*aarch64*cloudinit*"}},
}

func DeployOSOptions() []map[string]string {
	out := make([]map[string]string, 0, len(deployOSOptions))
	for _, item := range deployOSOptions {
		out = append(out, map[string]string{"value": item.Value, "label": item.Label})
	}
	return out
}

func osDefinition(value string) (OSDefinition, bool) {
	for _, item := range deployOSOptions {
		if item.Value == value {
			return item, true
		}
	}
	return OSDefinition{}, false
}

// DeployEC2 建立一台執行個體，含 cloud-init 憑證與可選 IPv6。
func (p *Provider) DeployEC2(ctx context.Context, region, vpcID, osValue string, credential Credential, enableIPv6 bool, progress func(stage, message string)) (*DeployResult, error) {
	client := p.ec2Client(region)
	report := func(stage, message string) {
		if progress != nil {
			progress(stage, message)
		}
	}
	def, ok := osDefinition(osValue)
	if !ok {
		return nil, fmt.Errorf("不支援的作業系統: %s", osValue)
	}
	report("validating", "驗證參數與映像…")
	image, instanceType, err := resolveDeployImage(ctx, client, def)
	if err != nil {
		return nil, err
	}
	vpc, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}})
	if err != nil || len(vpc.Vpcs) == 0 {
		return nil, fmt.Errorf("找不到指定的 VPC")
	}
	report("resources_ready", "檢查子網與安全群組…")
	subnetID, err := ensureDeploySubnet(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	securityGroupID, err := ensureDeploySecurityGroup(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	if enableIPv6 {
		vpcCidr, err := ensureVPCIPv6(ctx, client, vpcID)
		if err != nil {
			return nil, err
		}
		if _, err := ensureSubnetIPv6(ctx, client, vpcID, subnetID, vpcCidr); err != nil {
			return nil, err
		}
		if err := ensureIPv6Route(ctx, client, vpcID, subnetID); err != nil {
			return nil, err
		}
	}
	report("credentials_ready", "產生 cloud-init…")
	userData := buildDeployCloudInit(credential)
	input := &ec2.RunInstancesInput{
		ImageId:      image.ImageId,
		InstanceType: ec2types.InstanceType(instanceType),
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
		UserData:     aws.String(base64.StdEncoding.EncodeToString([]byte(userData))),
		NetworkInterfaces: []ec2types.InstanceNetworkInterfaceSpecification{{
			DeviceIndex:              aws.Int32(0),
			SubnetId:                 aws.String(subnetID),
			AssociatePublicIpAddress: aws.Bool(true),
			Groups:                   []string{securityGroupID},
		}},
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeInstance,
			Tags:         []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String("cloud-console-" + region)}},
		}},
	}
	if enableIPv6 {
		input.NetworkInterfaces[0].Ipv6AddressCount = aws.Int32(1)
	}
	report("instance_launched", "送出 RunInstances…")
	output, err := client.RunInstances(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("EC2 啟動失敗: %w", err)
	}
	if len(output.Instances) == 0 {
		return nil, fmt.Errorf("EC2 啟動失敗：未回傳執行個體")
	}
	instanceID := aws.ToString(output.Instances[0].InstanceId)
	result := &DeployResult{
		InstanceID: instanceID, SubnetID: subnetID, SecurityGroupID: securityGroupID,
		InstanceType: instanceType, CredentialType: credential.Type, Username: "root",
		State: "pending", Warnings: []string{},
	}
	report("waiting_for_running", "等待執行個體 running…")
	var instance ec2types.Instance
	for attempt := 0; attempt < 40; attempt++ {
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return nil, err
		}
		current, err := describeEC2Instance(ctx, client, instanceID)
		if err != nil {
			continue
		}
		instance = current
		if current.State != nil && current.State.Name == ec2types.InstanceStateNameRunning {
			break
		}
	}
	if instance.State == nil || instance.State.Name != ec2types.InstanceStateNameRunning {
		result.State = "pending"
		result.WaitError = "等待 running 逾時"
		result.Warnings = append(result.Warnings, result.WaitError)
		return result, nil
	}
	result.State = "running"
	result.PublicIP = aws.ToString(instance.PublicIpAddress)
	result.PublicDNS = aws.ToString(instance.PublicDnsName)
	result.PrivateIP = aws.ToString(instance.PrivateIpAddress)
	result.PrivateDNS = aws.ToString(instance.PrivateDnsName)
	for _, nic := range instance.NetworkInterfaces {
		for _, address := range nic.Ipv6Addresses {
			if value := aws.ToString(address.Ipv6Address); value != "" {
				result.IPv6Address = value
			}
		}
	}
	report("instance_running", "執行個體已啟動，等待狀態檢查…")
	for attempt := 0; attempt < 20; attempt++ {
		status, err := client.DescribeInstanceStatus(ctx, &ec2.DescribeInstanceStatusInput{InstanceIds: []string{instanceID}})
		if err == nil && len(status.InstanceStatuses) > 0 {
			item := status.InstanceStatuses[0]
			if item.InstanceStatus != nil && item.InstanceStatus.Status == ec2types.SummaryStatusOk {
				result.Ready = true
				break
			}
		}
		if err := pauseContext(ctx, 5*time.Second); err != nil {
			return nil, err
		}
	}
	if !result.Ready {
		result.Warnings = append(result.Warnings, "狀態檢查尚未通過；執行個體可能仍在初始化。")
	} else {
		report("waiting_for_cloud_init", "等待 cloud-init 完成…")
		if !waitForCloudInit(ctx, client, instanceID) {
			result.Ready = false
			result.WaitError = "cloud-init 未在期限內完成"
			result.Warnings = append(result.Warnings, result.WaitError)
		} else {
			report("cloud_init_complete", "cloud-init 已完成")
		}
	}
	report("completed", "部署完成")
	return result, nil
}

func waitForCloudInit(ctx context.Context, client *ec2.Client, instanceID string) bool {
	for attempt := 0; attempt < 20; attempt++ {
		response, err := client.GetConsoleOutput(ctx, &ec2.GetConsoleOutputInput{
			InstanceId: aws.String(instanceID), Latest: aws.Bool(true),
		})
		if err == nil {
			raw := ""
			if response.Output != nil {
				if decoded, err := base64.StdEncoding.DecodeString(*response.Output); err == nil {
					raw = string(decoded)
				}
			}
			if strings.Contains(raw, cloudInitDoneMarker) {
				return true
			}
		}
		_ = pauseContext(ctx, 5*time.Second)
	}
	return false
}

func resolveDeployImage(ctx context.Context, client *ec2.Client, def OSDefinition) (ec2types.Image, string, error) {
	architectures := []struct {
		arch     string
		instance string
	}{{"x86_64", "t3.nano"}, {"arm64", "t4g.nano"}}
	var lastErr error
	for _, candidate := range architectures {
		pattern, ok := def.Patterns[candidate.arch]
		if !ok {
			continue
		}
		images, err := client.DescribeImages(ctx, &ec2.DescribeImagesInput{
			Owners: def.Owners,
			Filters: []ec2types.Filter{
				{Name: aws.String("name"), Values: []string{pattern}},
				{Name: aws.String("state"), Values: []string{"available"}},
				{Name: aws.String("architecture"), Values: []string{candidate.arch}},
			},
		})
		if err != nil {
			lastErr = err
			continue
		}
		if len(images.Images) == 0 {
			continue
		}
		sort.Slice(images.Images, func(i, j int) bool {
			return aws.ToString(images.Images[i].CreationDate) > aws.ToString(images.Images[j].CreationDate)
		})
		return images.Images[0], candidate.instance, nil
	}
	if lastErr != nil {
		return ec2types.Image{}, "", lastErr
	}
	return ec2types.Image{}, "", fmt.Errorf("找不到 %s 的可用 AMI", def.Label)
}

func ensureDeploySubnet(ctx context.Context, client *ec2.Client, vpcID string) (string, error) {
	subnets, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{
		Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}},
	})
	if err != nil {
		return "", err
	}
	for _, subnet := range subnets.Subnets {
		if aws.ToBool(subnet.DefaultForAz) {
			return aws.ToString(subnet.SubnetId), nil
		}
	}
	if len(subnets.Subnets) > 0 {
		return aws.ToString(subnets.Subnets[0].SubnetId), nil
	}
	zones, err := client.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{
		Filters: []ec2types.Filter{{Name: aws.String("state"), Values: []string{"available"}}},
	})
	if err != nil || len(zones.AvailabilityZones) == 0 {
		return "", fmt.Errorf("找不到可用的可用區，無法建立子網")
	}
	cidr, err := availableIPv4Subnet(ctx, client, vpcID)
	if err != nil {
		return "", err
	}
	created, err := client.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: aws.String(vpcID), CidrBlock: aws.String(cidr), AvailabilityZone: zones.AvailabilityZones[0].ZoneName,
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(created.Subnet.SubnetId), nil
}

func availableIPv4Subnet(ctx context.Context, client *ec2.Client, vpcID string) (string, error) {
	vpcs, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{vpcID}})
	if err != nil || len(vpcs.Vpcs) == 0 {
		return "", fmt.Errorf("找不到 VPC")
	}
	cidr := aws.ToString(vpcs.Vpcs[0].CidrBlock)
	var a, b, c, d, bits int
	if _, err := fmt.Sscanf(cidr, "%d.%d.%d.%d/%d", &a, &b, &c, &d, &bits); err != nil {
		return "", fmt.Errorf("VPC CIDR 格式無效")
	}
	if bits > 26 {
		return "", fmt.Errorf("VPC CIDR 太小，無法切出 /26 子網")
	}
	subnets, _ := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{
		Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}},
	})
	used := map[string]struct{}{}
	if subnets != nil {
		for _, subnet := range subnets.Subnets {
			used[aws.ToString(subnet.CidrBlock)] = struct{}{}
		}
	}
	base := uint32(a)<<24 | uint32(b)<<16 | uint32(c)<<8 | uint32(d)
	step := uint32(1) << (32 - 26)
	for offset := uint32(0); offset < uint32(1)<<uint(32-bits); offset += step {
		value := base + offset
		candidate := fmt.Sprintf("%d.%d.%d.%d/26", value>>24&255, value>>16&255, value>>8&255, value&255)
		if _, ok := used[candidate]; !ok {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("找不到可用的 /26 子網")
}

func ensureDeploySecurityGroup(ctx context.Context, client *ec2.Client, vpcID string) (string, error) {
	groups, err := client.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{
		Filters: []ec2types.Filter{
			{Name: aws.String("vpc-id"), Values: []string{vpcID}},
			{Name: aws.String("group-name"), Values: []string{"cloud-console-full-access"}},
		},
	})
	if err != nil {
		return "", err
	}
	groupID := ""
	if len(groups.SecurityGroups) > 0 {
		groupID = aws.ToString(groups.SecurityGroups[0].GroupId)
	} else {
		created, err := client.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
			GroupName: aws.String("cloud-console-full-access"), Description: aws.String("cloud-console full access"),
			VpcId: aws.String(vpcID),
		})
		if err != nil {
			return "", err
		}
		groupID = aws.ToString(created.GroupId)
	}
	permissions := []ec2types.IpPermission{
		{IpProtocol: aws.String("-1"), IpRanges: []ec2types.IpRange{{CidrIp: aws.String("0.0.0.0/0")}}},
		{IpProtocol: aws.String("-1"), Ipv6Ranges: []ec2types.Ipv6Range{{CidrIpv6: aws.String("::/0")}}},
	}
	var authErrs []string
	for _, permission := range permissions {
		if _, err := client.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
			GroupId: aws.String(groupID), IpPermissions: []ec2types.IpPermission{permission},
		}); err != nil && !strings.Contains(err.Error(), "InvalidPermission.Duplicate") {
			authErrs = append(authErrs, err.Error())
		}
	}
	if len(authErrs) > 0 {
		// 不再靜默吞掉：授權失敗會導致建出的實例 SSH 不通，须明確回報。
		return "", fmt.Errorf("安全群組 %s 放行規則授權失敗（實際 SSH 連通性無法保證）: %s", groupID, strings.Join(authErrs, "; "))
	}
	return groupID, nil
}

// cloudInitDoneMarker 是部署 user-data 完成後 echo 到 console 的標記，
// DeployEC2 以 GetConsoleOutput 掃描它判斷 cloud-init 完成（對應舊 JS 版）。
const cloudInitDoneMarker = "WAVELENGTH_CLOUD_INIT_DONE"

func buildDeployCloudInit(credential Credential) string {
	if credential.Type == "ssh_key" && len(credential.Keys) > 0 {
		var keys strings.Builder
		for _, key := range credential.Keys {
			keys.WriteString("      " + strings.TrimSpace(key) + "\n")
		}
		return "#cloud-config\n\n" +
			"disable_root: false\nssh_pwauth: false\n\n" +
			"write_files:\n  - path: /root/.ssh/authorized_keys\n    permissions: \"0600\"\n    content: |\n" +
			keys.String() + "\n" +
			"runcmd:\n" +
			"  - chmod 700 /root/.ssh\n" +
			"  - sed -i 's/^#*PermitRootLogin.*/PermitRootLogin without-password/' /etc/ssh/sshd_config\n" +
			"  - sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication no/' /etc/ssh/sshd_config\n" +
			"  - systemctl restart ssh 2>/dev/null || systemctl restart sshd 2>/dev/null || rc-service sshd restart\n" +
			"  - echo " + cloudInitDoneMarker + " >/dev/console\n"
	}
	password := strings.ReplaceAll(credential.Password, "\"", "\\\"")
	return "#cloud-config\n\n" +
		"ssh_pwauth: true\ndisable_root: false\n\n" +
		"chpasswd:\n  expire: false\n  users:\n    - name: root\n      password: \"" + password + "\"\n      type: text\n\n" +
		"runcmd:\n" +
		"  - passwd -u root\n" +
		"  - sed -i 's/^#*PermitRootLogin.*/PermitRootLogin yes/' /etc/ssh/sshd_config\n" +
		"  - sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config\n" +
		"  - systemctl restart ssh 2>/dev/null || systemctl restart sshd 2>/dev/null || rc-service sshd restart\n" +
		"  - echo " + cloudInitDoneMarker + " >/dev/console\n"
}
