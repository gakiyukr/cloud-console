// AWS Wavelength：Zone 初始化、實例類型與建機。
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

type WavelengthZone struct {
	Zone   string `json:"zone"`
	Region string `json:"region"`
	Group  string `json:"group"`
	State  string `json:"state"`
}

type WavelengthInitResult struct {
	Zone             string `json:"zone"`
	SubnetID         string `json:"subnet_id"`
	CarrierGatewayID string `json:"carrier_gateway_id"`
	RouteTableID     string `json:"route_table_id"`
	SecurityGroupID  string `json:"security_group_id"`
}

type WavelengthDeployResult struct {
	InstanceID      string   `json:"instance_id"`
	State           string   `json:"state"`
	CarrierIP       string   `json:"carrier_ip"`
	PrivateIP       string   `json:"private_ip_address"`
	PrivateDNS      string   `json:"private_dns_name"`
	SubnetID        string   `json:"subnet_id"`
	SecurityGroupID string   `json:"security_group_id"`
	InstanceType    string   `json:"instance_type"`
	Username        string   `json:"username"`
	CredentialType  string   `json:"credential_type"`
	Ready           bool     `json:"ready"`
	Warnings        []string `json:"warnings"`
}

// WavelengthParentRegions 是目前提供 Wavelength Zone 的母 Region。
// 來源：AWS 官方 Wavelength locations 頁；2026-12 以真實帳號
// DescribeAvailabilityZones(AllAvailabilityZones) 全區掃描驗證：
// ap-northeast-1=KDDI 東京(nrt)/大阪(kix)、eu-west-2=BT 曼徹斯特、
// eu-west-3=Orange 卡薩布蘭卡/達卡。美國 Verizon 各點已不在清單。
// Wavelength 上新母 Region 時需同步更新此清單。
var WavelengthParentRegions = []string{"ap-northeast-1", "eu-west-2", "eu-west-3"}

// WavelengthSupportedRegion 判斷 region 是否為 Wavelength 支援的母 Region。
func WavelengthSupportedRegion(region string) bool {
	for _, candidate := range WavelengthParentRegions {
		if candidate == region {
			return true
		}
	}
	return false
}

func (p *Provider) ListWavelengthZones(ctx context.Context, region string) ([]WavelengthZone, error) {
	client := p.ec2Client(region)
	// Wavelength Zone 必須帶 AllAvailabilityZones 才會出現在回應裡
	// （預設只回普通 AZ，導致 Zone 下拉恆空）。
	response, err := client.DescribeAvailabilityZones(ctx, &ec2.DescribeAvailabilityZonesInput{
		AllAvailabilityZones: aws.Bool(true),
		Filters: []ec2types.Filter{
			{Name: aws.String("zone-type"), Values: []string{"wavelength-zone"}},
			{Name: aws.String("state"), Values: []string{"available"}},
		},
	})
	if err != nil {
		return nil, err
	}
	out := []WavelengthZone{}
	for _, zone := range response.AvailabilityZones {
		out = append(out, WavelengthZone{
			Zone: aws.ToString(zone.ZoneName), Region: aws.ToString(zone.RegionName),
			Group: aws.ToString(zone.GroupName), State: string(zone.State),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Zone < out[j].Zone })
	return out, nil
}

func (p *Provider) ListWavelengthInstanceTypes(ctx context.Context, region, zone string) ([]string, error) {
	client := p.ec2Client(region)
	response, err := client.DescribeInstanceTypeOfferings(ctx, &ec2.DescribeInstanceTypeOfferingsInput{
		LocationType: ec2types.LocationTypeAvailabilityZone,
		Filters:      []ec2types.Filter{{Name: aws.String("location"), Values: []string{zone}}},
	})
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, offering := range response.InstanceTypeOfferings {
		if value := string(offering.InstanceType); value != "" {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (p *Provider) ListWavelengthSubnets(ctx context.Context, region, vpcID, zone string) ([]map[string]any, error) {
	client := p.ec2Client(region)
	filters := []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}}
	if zone != "" {
		filters = append(filters, ec2types.Filter{Name: aws.String("availability-zone"), Values: []string{zone}})
	}
	response, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{Filters: filters})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, subnet := range response.Subnets {
		out = append(out, map[string]any{
			"id": aws.ToString(subnet.SubnetId), "name": aws.ToString(subnet.AvailabilityZone),
			"cidrBlock": aws.ToString(subnet.CidrBlock), "zone": aws.ToString(subnet.AvailabilityZone),
		})
	}
	return out, nil
}

// InitializeWavelengthZone 建立 Wavelength 子網、Carrier Gateway、路由表與安全群組。
func (p *Provider) InitializeWavelengthZone(ctx context.Context, region, zone, vpcID string) (*WavelengthInitResult, error) {
	client := p.ec2Client(region)
	subnets, err := p.ListWavelengthSubnets(ctx, region, vpcID, zone)
	if err != nil {
		return nil, err
	}
	subnetID := ""
	if len(subnets) > 0 {
		subnetID = subnets[0]["id"].(string)
	} else {
		cidr, err := availableIPv4Subnet(ctx, client, vpcID)
		if err != nil {
			return nil, err
		}
		created, err := client.CreateSubnet(ctx, &ec2.CreateSubnetInput{
			VpcId: aws.String(vpcID), CidrBlock: aws.String(cidr), AvailabilityZone: aws.String(zone),
		})
		if err != nil {
			return nil, fmt.Errorf("建立 Wavelength 子網失敗: %w", err)
		}
		subnetID = aws.ToString(created.Subnet.SubnetId)
	}
	carrierGatewayID, err := ensureCarrierGateway(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	routeTableID, err := ensureWavelengthRouteTable(ctx, client, vpcID, subnetID, carrierGatewayID)
	if err != nil {
		return nil, err
	}
	securityGroupID, err := ensureDeploySecurityGroup(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	return &WavelengthInitResult{
		Zone: zone, SubnetID: subnetID, CarrierGatewayID: carrierGatewayID,
		RouteTableID: routeTableID, SecurityGroupID: securityGroupID,
	}, nil
}

func ensureCarrierGateway(ctx context.Context, client *ec2.Client, vpcID string) (string, error) {
	response, err := client.DescribeCarrierGateways(ctx, &ec2.DescribeCarrierGatewaysInput{
		Filters: []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{vpcID}}},
	})
	if err != nil {
		return "", err
	}
	for _, gateway := range response.CarrierGateways {
		if id := aws.ToString(gateway.CarrierGatewayId); id != "" {
			return id, nil
		}
	}
	created, err := client.CreateCarrierGateway(ctx, &ec2.CreateCarrierGatewayInput{VpcId: aws.String(vpcID)})
	if err != nil {
		return "", fmt.Errorf("建立 Carrier Gateway 失敗: %w", err)
	}
	gatewayID := aws.ToString(created.CarrierGateway.CarrierGatewayId)
	for attempt := 0; attempt < 20; attempt++ {
		if gatewayID == "" {
			break
		}
		probe, err := client.DescribeCarrierGateways(ctx, &ec2.DescribeCarrierGatewaysInput{CarrierGatewayIds: []string{gatewayID}})
		if err == nil && len(probe.CarrierGateways) > 0 && string(probe.CarrierGateways[0].State) == "available" {
			break
		}
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return "", err
		}
	}
	return gatewayID, nil
}

func ensureWavelengthRouteTable(ctx context.Context, client *ec2.Client, vpcID, subnetID, carrierGatewayID string) (string, error) {
	tables, err := client.DescribeRouteTables(ctx, &ec2.DescribeRouteTablesInput{
		Filters: []ec2types.Filter{{Name: aws.String("association.subnet-id"), Values: []string{subnetID}}},
	})
	if err != nil {
		return "", err
	}
	routeTableID := ""
	if len(tables.RouteTables) > 0 {
		routeTableID = aws.ToString(tables.RouteTables[0].RouteTableId)
	} else {
		created, err := client.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{VpcId: aws.String(vpcID)})
		if err != nil {
			return "", fmt.Errorf("建立路由表失敗: %w", err)
		}
		routeTableID = aws.ToString(created.RouteTable.RouteTableId)
		if _, err := client.AssociateRouteTable(ctx, &ec2.AssociateRouteTableInput{
			RouteTableId: aws.String(routeTableID), SubnetId: aws.String(subnetID),
		}); err != nil {
			return "", fmt.Errorf("關聯路由表失敗: %w", err)
		}
	}
	if _, err := client.CreateRoute(ctx, &ec2.CreateRouteInput{
		RouteTableId: aws.String(routeTableID), DestinationCidrBlock: aws.String("0.0.0.0/0"),
		CarrierGatewayId: aws.String(carrierGatewayID),
	}); err != nil && !strings.Contains(err.Error(), "RouteAlreadyExists") {
		return "", fmt.Errorf("建立 Carrier Gateway 路由失敗: %w", err)
	}
	return routeTableID, nil
}

// DeployWavelength 在指定 Wavelength Zone 建立執行個體並配置 Carrier IP。
func (p *Provider) DeployWavelength(ctx context.Context, region, zone, vpcID, subnetID, osValue, instanceType string, credential Credential, progress func(stage, message string)) (*WavelengthDeployResult, error) {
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
	report("validating", "驗證 Zone 與映像…")
	image, _, err := resolveDeployImage(ctx, client, def)
	if err != nil {
		return nil, err
	}
	securityGroupID, err := ensureDeploySecurityGroup(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	report("resources_ready", "準備 Carrier IP 與網路…")
	carrierGatewayID, err := ensureCarrierGateway(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	if _, err := ensureWavelengthRouteTable(ctx, client, vpcID, subnetID, carrierGatewayID); err != nil {
		return nil, err
	}
	userData := buildDeployCloudInit(credential)
	report("instance_launched", "送出 RunInstances…")
	output, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: image.ImageId, InstanceType: ec2types.InstanceType(instanceType),
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		UserData: aws.String(base64.StdEncoding.EncodeToString([]byte(userData))),
		NetworkInterfaces: []ec2types.InstanceNetworkInterfaceSpecification{{
			DeviceIndex: aws.Int32(0), SubnetId: aws.String(subnetID),
			Groups: []string{securityGroupID}, AssociateCarrierIpAddress: aws.Bool(true),
		}},
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeInstance,
			Tags:         []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String("cloud-console-" + zone)}},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("Wavelength 執行個體啟動失敗: %w", err)
	}
	if len(output.Instances) == 0 {
		return nil, fmt.Errorf("Wavelength 執行個體啟動失敗：未回傳執行個體")
	}
	instanceID := aws.ToString(output.Instances[0].InstanceId)
	result := &WavelengthDeployResult{
		InstanceID: instanceID, SubnetID: subnetID, SecurityGroupID: securityGroupID,
		InstanceType: instanceType, Username: "root", CredentialType: credential.Type,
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
		result.Warnings = append(result.Warnings, "等待 running 逾時")
		return result, nil
	}
	result.State = "running"
	result.PrivateIP = aws.ToString(instance.PrivateIpAddress)
	result.PrivateDNS = aws.ToString(instance.PrivateDnsName)
	for _, nic := range instance.NetworkInterfaces {
		if nic.Association != nil {
			if carrier := aws.ToString(nic.Association.CarrierIp); carrier != "" {
				result.CarrierIP = carrier
			}
		}
	}
	result.Ready = true
	report("completed", "部署完成")
	return result, nil
}

// ListWavelengthInstances 列出指定 Zone／VPC 的 Wavelength 執行個體。
func (p *Provider) ListWavelengthInstances(ctx context.Context, region, zone, vpcID string) ([]map[string]any, error) {
	filters := []ec2types.Filter{}
	if zone != "" {
		filters = append(filters, ec2types.Filter{Name: aws.String("availability-zone"), Values: []string{zone}})
	}
	if vpcID != "" {
		filters = append(filters, ec2types.Filter{Name: aws.String("vpc-id"), Values: []string{vpcID}})
	}
	response, err := p.ec2Client(region).DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: filters})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, reservation := range response.Reservations {
		for _, instance := range reservation.Instances {
			state := ""
			if instance.State != nil {
				state = string(instance.State.Name)
			}
			carrierIP := ""
			for _, nic := range instance.NetworkInterfaces {
				if nic.Association != nil {
					if ip := aws.ToString(nic.Association.CarrierIp); ip != "" {
						carrierIP = ip
					}
				}
			}
			out = append(out, map[string]any{
				"id": aws.ToString(instance.InstanceId), "name": instanceNameTag(instance.Tags),
				"state": state, "privateIpAddress": aws.ToString(instance.PrivateIpAddress),
				"publicIpAddress": carrierIP, "instanceType": string(instance.InstanceType),
				"availabilityZone": aws.ToString(instance.Placement.AvailabilityZone),
			})
		}
	}
	return out, nil
}

func instanceNameTag(tags []ec2types.Tag) string {
	for _, tag := range tags {
		if aws.ToString(tag.Key) == "Name" {
			return aws.ToString(tag.Value)
		}
	}
	return ""
}

type WavelengthForwarderResult struct {
	InstanceID      string `json:"instance_id"`
	PublicIP        string `json:"public_ip_address"`
	PublicDNS       string `json:"public_dns_name"`
	ListenPort      int    `json:"listen_port"`
	SSHCommand      string `json:"ssh_command"`
	TargetID        string `json:"target_instance_id"`
	TargetPrivateIP string `json:"target_private_ip"`
}

// DeployWavelengthForwarder 在一般區域建立 t3.nano，將指定埠 DNAT 到 WL 執行個體的 22。
func (p *Provider) DeployWavelengthForwarder(ctx context.Context, region, zone, vpcID, targetInstanceID, osValue string, credential Credential, progress func(stage, message string)) (*WavelengthForwarderResult, error) {
	client := p.ec2Client(region)
	report := func(stage, message string) {
		if progress != nil {
			progress(stage, message)
		}
	}
	target, err := describeEC2Instance(ctx, client, targetInstanceID)
	if err != nil {
		return nil, fmt.Errorf("找不到指定的 Wavelength 執行個體: %w", err)
	}
	if target.Placement == nil || aws.ToString(target.Placement.AvailabilityZone) != zone {
		return nil, fmt.Errorf("選中的執行個體不屬於指定 Zone")
	}
	if aws.ToString(target.VpcId) != vpcID {
		return nil, fmt.Errorf("選中的執行個體不屬於指定 VPC")
	}
	targetPrivateIP := aws.ToString(target.PrivateIpAddress)
	if targetPrivateIP == "" {
		return nil, fmt.Errorf("選中的執行個體沒有私網 IP")
	}
	def, ok := osDefinition(osValue)
	if !ok {
		return nil, fmt.Errorf("不支援的作業系統: %s", osValue)
	}
	report("preparing_forwarder", "準備區域型 SSH forwarder…")
	image, _, err := resolveDeployImage(ctx, client, def)
	if err != nil {
		return nil, err
	}
	subnetID, err := ensureDeploySubnet(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	securityGroupID, err := ensureDeploySecurityGroup(ctx, client, vpcID)
	if err != nil {
		return nil, err
	}
	listenPort := 20000 + int(time.Now().UnixNano()%40000)
	userData := buildForwarderUserData(credential, targetPrivateIP, listenPort)
	report("forwarder_launched", "建立 forwarder 執行個體…")
	output, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: image.ImageId, InstanceType: ec2types.InstanceType("t3.nano"),
		MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		UserData: aws.String(base64.StdEncoding.EncodeToString([]byte(userData))),
		NetworkInterfaces: []ec2types.InstanceNetworkInterfaceSpecification{{
			DeviceIndex: aws.Int32(0), SubnetId: aws.String(subnetID),
			AssociatePublicIpAddress: aws.Bool(true), Groups: []string{securityGroupID},
		}},
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeInstance,
			Tags:         []ec2types.Tag{{Key: aws.String("Name"), Value: aws.String("cloud-console-forwarder-" + zone)}},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("forwarder 啟動失敗: %w", err)
	}
	if len(output.Instances) == 0 {
		return nil, fmt.Errorf("forwarder 啟動失敗：未回傳執行個體")
	}
	forwarderID := aws.ToString(output.Instances[0].InstanceId)
	result := &WavelengthForwarderResult{
		InstanceID: forwarderID, ListenPort: listenPort, TargetID: targetInstanceID, TargetPrivateIP: targetPrivateIP,
	}
	report("waiting_for_forwarder_running", "等待 forwarder running…")
	for attempt := 0; attempt < 40; attempt++ {
		if err := pauseContext(ctx, 3*time.Second); err != nil {
			return nil, err
		}
		instance, err := describeEC2Instance(ctx, client, forwarderID)
		if err != nil {
			continue
		}
		if instance.State != nil && instance.State.Name == ec2types.InstanceStateNameRunning {
			result.PublicIP = aws.ToString(instance.PublicIpAddress)
			result.PublicDNS = aws.ToString(instance.PublicDnsName)
			break
		}
	}
	if result.PublicIP == "" {
		// forwarder 已建立且持續計費：回傳部分結果而非 error，
		// 避免產生主控台看不到的孤兒實例（實例 ID 一併回報方便處置）。
		return result, fmt.Errorf("等待 forwarder（%s）取得公網 IP 逾時；實例已建立，請稍後確認狀態", forwarderID)
	}
	result.SSHCommand = fmt.Sprintf("ssh -p %d root@%s", listenPort, result.PublicDNS)
	report("completed", "forwarder 部署完成")
	return result, nil
}

func buildForwarderUserData(credential Credential, targetPrivateIP string, listenPort int) string {
	base := buildDeployCloudInit(credential)
	// 以 cloud-config 的 runcmd 追加轉送規則（保留原憑證設定）。
	return strings.Replace(base, "runcmd:\n", "runcmd:\n"+
		"  - sysctl -w net.ipv4.ip_forward=1\n"+
		"  - printf 'net.ipv4.ip_forward=1\n' > /etc/sysctl.d/99-wavelength-forwarder.conf\n"+
		fmt.Sprintf("  - iptables -t nat -A PREROUTING -p tcp --dport %d -j DNAT --to-destination %s:22\n", listenPort, targetPrivateIP)+
		fmt.Sprintf("  - iptables -t nat -A POSTROUTING -p tcp -d %s --dport 22 -j MASQUERADE\n", targetPrivateIP), 1)
}
