package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type fakeAWS struct {
	actions       []string
	firewallRules []aws.FirewallRule
	ec2State      string
	ec2IP         string
}

func (f *fakeAWS) DescribeEC2(ctx context.Context, region string, ids []string) (map[string]aws.EC2Instance, error) {
	state := f.ec2State
	if state == "" {
		state = "running"
	}
	ip := f.ec2IP
	if ip == "" {
		ip = "203.0.113.10"
	}
	out := map[string]aws.EC2Instance{}
	for _, id := range ids {
		out[id] = aws.EC2Instance{ID: id, State: state, PublicIP: ip, Region: region}
	}
	return out, nil
}
func (f *fakeAWS) EC2Action(ctx context.Context, region, id, action string) error {
	f.actions = append(f.actions, "ec2:"+action)
	switch action {
	case "stop":
		f.ec2State = "stopped"
	case "start":
		f.ec2State = "running"
		f.ec2IP = "198.51.100.20"
	}
	return nil
}
func (f *fakeAWS) ListLightsail(ctx context.Context, region string) ([]aws.LightsailInstance, error) {
	return nil, nil
}
func (f *fakeAWS) LightsailAction(ctx context.Context, region, name, action string) error {
	f.actions = append(f.actions, "lightsail:"+action)
	return nil
}
func (f *fakeAWS) ListEC2Instances(ctx context.Context, region string) ([]aws.EC2Instance, error) {
	return []aws.EC2Instance{{ID: "i-web", Name: "web", State: "running", PublicIP: "203.0.113.10", Region: region}}, nil
}
func (f *fakeAWS) RotateEC2IPv6(ctx context.Context, region, instanceID string) (string, string, error) {
	return "2001:db8::1", "2001:db8::2", nil
}
func (f *fakeAWS) RotateEC2PublicIP(ctx context.Context, region, instanceID string, includeIPv6 bool) (*aws.RotateIPOutcome, error) {
	f.actions = append(f.actions, "rotate-ip:ec2")
	return &aws.RotateIPOutcome{PreviousIP: "203.0.113.10", NewIP: "203.0.113.11", Method: "stop-start"}, nil
}
func (f *fakeAWS) RotateLightsailPublicIP(ctx context.Context, region, instanceName string, includeIPv6 bool) (*aws.RotateIPOutcome, error) {
	f.actions = append(f.actions, "rotate-ip:lightsail")
	return &aws.RotateIPOutcome{PreviousIP: "203.0.113.20", NewIP: "203.0.113.21", Method: "static-reassign"}, nil
}
func (f *fakeAWS) EnableEC2IPv6(ctx context.Context, region, instanceID string) (*aws.IPv6EnableOutcome, error) {
	f.actions = append(f.actions, "enable-ipv6:ec2")
	return &aws.IPv6EnableOutcome{IPv6Address: "2001:db8::1", Rebooted: true}, nil
}
func (f *fakeAWS) EnableLightsailIPv6(ctx context.Context, region, instanceName string) (*aws.IPv6EnableOutcome, error) {
	f.actions = append(f.actions, "enable-ipv6:lightsail")
	return &aws.IPv6EnableOutcome{IPv6Address: "2001:db8::2"}, nil
}
func (f *fakeAWS) ListLightsailBlueprints(ctx context.Context, region string) ([]map[string]any, error) {
	return []map[string]any{{"blueprintId": "ubuntu_24_04", "name": "Ubuntu 24.04"}}, nil
}
func (f *fakeAWS) ListLightsailBundles(ctx context.Context, region string) ([]map[string]any, error) {
	return []map[string]any{{"bundleId": "nano_3_0", "name": "Nano"}}, nil
}
func (f *fakeAWS) ListWavelengthZones(ctx context.Context, region string) ([]aws.WavelengthZone, error) {
	return []aws.WavelengthZone{{Zone: "us-east-1-wl1-nyc-wlz-1", Region: region, State: "available"}}, nil
}
func (f *fakeAWS) ListWavelengthInstanceTypes(ctx context.Context, region, zone string) ([]string, error) {
	return []string{"t3.medium"}, nil
}
func (f *fakeAWS) ListWavelengthSubnets(ctx context.Context, region, vpcID, zone string) ([]map[string]any, error) {
	return []map[string]any{{"id": "subnet-wl1", "cidrBlock": "10.0.1.0/26", "zone": zone}}, nil
}
func (f *fakeAWS) InitializeWavelengthZone(ctx context.Context, region, zone, vpcID string) (*aws.WavelengthInitResult, error) {
	return &aws.WavelengthInitResult{Zone: zone, SubnetID: "subnet-wl1", CarrierGatewayID: "cagw-1", RouteTableID: "rtb-1", SecurityGroupID: "sg-1"}, nil
}
func (f *fakeAWS) DeployWavelengthForwarder(ctx context.Context, region, zone, vpcID, targetInstanceID, osValue string, credential aws.Credential, progress func(stage, message string)) (*aws.WavelengthForwarderResult, error) {
	f.actions = append(f.actions, "deploy-forwarder:"+targetInstanceID)
	return &aws.WavelengthForwarderResult{InstanceID: "i-forwarder", PublicIP: "203.0.113.50", PublicDNS: "ec2.example.com", ListenPort: 22222, TargetID: targetInstanceID}, nil
}
func (f *fakeAWS) ListWavelengthInstances(ctx context.Context, region, zone, vpcID string) ([]map[string]any, error) {
	return []map[string]any{{"id": "i-wl1", "name": "wl", "state": "running", "publicIpAddress": "155.146.1.1"}}, nil
}
func (f *fakeAWS) DeployWavelength(ctx context.Context, region, zone, vpcID, subnetID, osValue, instanceType string, credential aws.Credential, progress func(stage, message string)) (*aws.WavelengthDeployResult, error) {
	f.actions = append(f.actions, "deploy-wavelength:"+zone)
	return &aws.WavelengthDeployResult{InstanceID: "i-wl1", State: "running", CarrierIP: "155.146.1.1", SubnetID: subnetID, InstanceType: instanceType, Ready: true, Warnings: []string{}}, nil
}
func (f *fakeAWS) DeployLightsail(ctx context.Context, region, blueprintID, bundleID, instanceName string, credential aws.Credential, enableIPv6 bool, progress func(stage, message string)) (*aws.LightsailDeployResult, error) {
	f.actions = append(f.actions, "deploy-lightsail:"+instanceName)
	return &aws.LightsailDeployResult{InstanceID: instanceName, InstanceName: instanceName, Region: region, PublicIP: "203.0.113.40", Ready: true, Warnings: []string{}}, nil
}
func (f *fakeAWS) DeployEC2(ctx context.Context, region, vpcID, osValue string, credential aws.Credential, enableIPv6 bool, progress func(stage, message string)) (*aws.DeployResult, error) {
	f.actions = append(f.actions, "deploy-ec2:"+region)
	return &aws.DeployResult{InstanceID: "i-deploy", State: "running", PublicIP: "203.0.113.30", SubnetID: vpcID, Ready: true, Warnings: []string{}}, nil
}
func (f *fakeAWS) EnableRegion(ctx context.Context, region string) error {
	f.actions = append(f.actions, "enable-region:"+region)
	return nil
}
func (f *fakeAWS) ListEC2Regions(ctx context.Context) ([]string, error) {
	return []string{"us-east-1", "eu-west-1"}, nil
}
func (f *fakeAWS) ListEnabledEC2Regions(ctx context.Context) ([]string, error) {
	return []string{"us-east-1", "ap-northeast-1", "eu-west-1", "eu-west-2", "eu-west-3"}, nil
}
func (f *fakeAWS) ListLightsailRegions(ctx context.Context) ([]string, error) {
	return []string{"us-east-1"}, nil
}
func (f *fakeAWS) ListLightsailFirewall(ctx context.Context, region, name string) ([]aws.FirewallRule, bool, error) {
	out := append([]aws.FirewallRule(nil), f.firewallRules...)
	for i := range out {
		out[i].Key = aws.FirewallRuleKey(out[i])
	}
	return out, true, nil
}
func (f *fakeAWS) PutLightsailFirewall(ctx context.Context, region, name string, rules []aws.FirewallRule) error {
	f.firewallRules = append([]aws.FirewallRule(nil), rules...)
	return nil
}
func (f *fakeAWS) AddLightsailFirewallRule(ctx context.Context, region, name string, rule aws.FirewallRule) error {
	rule.Key = aws.FirewallRuleKey(rule)
	f.firewallRules = append(f.firewallRules, rule)
	return nil
}
func (f *fakeAWS) RemoveLightsailFirewallRule(ctx context.Context, region, name string, rule aws.FirewallRule) error {
	for i, item := range f.firewallRules {
		if aws.FirewallRuleKey(item) == aws.FirewallRuleKey(rule) {
			f.firewallRules = append(f.firewallRules[:i], f.firewallRules[i+1:]...)
			return nil
		}
	}
	return nil
}
func (f *fakeAWS) ListVPCs(ctx context.Context, region string) ([]aws.VPCOption, error) {
	return []aws.VPCOption{{Value: "vpc-123", Label: "vpc-123（預設） 10.0.0.0/16", CIDRBlock: "10.0.0.0/16", IsDefault: true}}, nil
}
func (f *fakeAWS) ListSecurityGroups(ctx context.Context, region, vpcID string) ([]aws.SecurityGroup, error) {
	return []aws.SecurityGroup{{GroupID: "sg-123", Name: "web", Description: "web", VpcID: "vpc-123", Rules: []aws.SecurityGroupRule{{
		RuleID: "sgr-123", Direction: "ingress", Protocol: "tcp", TargetType: "ipv4", Target: "0.0.0.0/0",
	}}}}, nil
}
func (f *fakeAWS) CreateSecurityGroup(ctx context.Context, region, vpcID, name, description string) (aws.SecurityGroup, error) {
	return aws.SecurityGroup{GroupID: "sg-new", Name: name, Description: description, VpcID: vpcID, Rules: []aws.SecurityGroupRule{}}, nil
}
func (f *fakeAWS) DeleteSecurityGroup(ctx context.Context, region, groupID string) error { return nil }
func (f *fakeAWS) AddSecurityGroupRule(ctx context.Context, region, groupID string, rule aws.SecurityGroupRuleInput) error {
	return nil
}
func (f *fakeAWS) ModifySecurityGroupRule(ctx context.Context, region, groupID string, rule aws.SecurityGroupRuleInput) error {
	return nil
}
func (f *fakeAWS) RevokeSecurityGroupRule(ctx context.Context, region, groupID, direction, ruleID string) error {
	return nil
}
func (f *fakeAWS) ListNetworkInterfaces(ctx context.Context, region, vpcID string) ([]aws.NetworkInterface, error) {
	return []aws.NetworkInterface{{NetworkInterfaceID: "eni-123", VpcID: "vpc-123", Groups: []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{{ID: "sg-123", Name: "web"}}}}, nil
}
func (f *fakeAWS) ReplaceNetworkInterfaceGroups(ctx context.Context, region, networkInterfaceID string, groupIDs []string) ([]string, error) {
	return groupIDs, nil
}

type fakeOCI struct {
	actions []string
}

func (f *fakeOCI) ListRegions(ctx context.Context) ([]oci.Region, error) {
	return []oci.Region{{Name: "eu-frankfurt-1", Key: "FRA", Status: "READY", IsHome: true}}, nil
}
func (f *fakeOCI) ListInstances(ctx context.Context, region, compartment string) ([]oci.Instance, error) {
	return []oci.Instance{{
		ID: "ocid1.instance.oc1..test", DisplayName: "oci-vm", LifecycleState: "RUNNING",
		Shape: "VM.Standard.A1.Flex", AvailabilityDomain: "AD-1", Region: region,
	}}, nil
}
func (f *fakeOCI) GetInstance(ctx context.Context, region, id string) (*oci.Instance, error) {
	ocpus, memory := float32(1), float32(6)
	return &oci.Instance{ID: id, DisplayName: "oci-vm", LifecycleState: "RUNNING", Shape: "VM.Standard.A1.Flex", Region: region, OCPUs: &ocpus, MemoryInGBs: &memory}, nil
}
func (f *fakeOCI) Action(ctx context.Context, region, id, action string) error {
	f.actions = append(f.actions, "oci:"+action)
	return nil
}
func (f *fakeOCI) Terminate(ctx context.Context, region, id string) error {
	f.actions = append(f.actions, "oci:terminate")
	return nil
}
func (f *fakeOCI) UpdateInstanceName(ctx context.Context, region, id, name string) error {
	f.actions = append(f.actions, "oci:rename:"+name)
	return nil
}
func (f *fakeOCI) UpdateInstanceShape(ctx context.Context, region, id string, ocpus, memoryInGBs *float32) error {
	f.actions = append(f.actions, "oci:spec")
	return nil
}
func (f *fakeOCI) ListVCNs(ctx context.Context, region, compartment string) ([]oci.NetworkVCN, error) {
	return []oci.NetworkVCN{{ID: "ocid1.vcn.oc1..v", Name: "main", CIDRBlock: "10.0.0.0/16"}}, nil
}
func (f *fakeOCI) ListSubnets(ctx context.Context, region, compartment, vcnID string) ([]oci.NetworkSubnet, error) {
	return []oci.NetworkSubnet{{ID: "ocid1.subnet.oc1..s", Name: "subnet", VcnID: "ocid1.vcn.oc1..v", CIDRBlock: "10.0.0.0/24", SecurityListIDs: []string{"ocid1.securitylist.oc1..l"}}}, nil
}
func (f *fakeOCI) ListSecurityLists(ctx context.Context, region, compartment, vcnID string) ([]oci.NetworkSecurityList, error) {
	return []oci.NetworkSecurityList{{ID: "ocid1.securitylist.oc1..l", Name: "default", VcnID: "ocid1.vcn.oc1..v", Ingress: []oci.NetworkRule{{
		RuleKey: "6|CIDR_BLOCK|0.0.0.0/0|in|ports:22-22||stateless:false", Protocol: "6", Source: "0.0.0.0/0",
		TargetType: "CIDR_BLOCK", PortMin: intPtr(22), PortMax: intPtr(22), Direction: "ingress",
	}}, Egress: []oci.NetworkRule{}}}, nil
}
func (f *fakeOCI) CreateSecurityList(ctx context.Context, region, compartment, vcnID, name string) (oci.NetworkSecurityList, error) {
	return oci.NetworkSecurityList{ID: "ocid1.securitylist.oc1..new", Name: name, VcnID: vcnID}, nil
}
func (f *fakeOCI) RenameSecurityList(ctx context.Context, region, listID, name string) error {
	return nil
}
func (f *fakeOCI) DeleteSecurityList(ctx context.Context, region, listID string) error { return nil }
func (f *fakeOCI) DeleteVCN(ctx context.Context, region, vcnID string) error           { return nil }
func (f *fakeOCI) DeleteSubnet(ctx context.Context, region, subnetID string) error     { return nil }
func (f *fakeOCI) UpdateSubnetSecurityLists(ctx context.Context, region, subnetID string, listIDs []string) error {
	return nil
}
func (f *fakeOCI) AddNetworkRule(ctx context.Context, region, listID string, input oci.NetworkRuleInput) (bool, error) {
	return true, nil
}
func (f *fakeOCI) EditNetworkRule(ctx context.Context, region, listID, direction, ruleKey string, input oci.NetworkRuleInput) error {
	return nil
}
func (f *fakeOCI) RemoveNetworkRule(ctx context.Context, region, listID, direction, ruleKey string) error {
	return nil
}
func (f *fakeOCI) ListReservedPublicIPs(ctx context.Context, region, compartment string) ([]oci.ReservedIP, error) {
	return []oci.ReservedIP{{ID: "ocid1.publicip.oc1..r", IPAddress: "203.0.113.50", DisplayName: "reserved", LifecycleState: "AVAILABLE", Region: region}}, nil
}
func (f *fakeOCI) CreateReservedPublicIP(ctx context.Context, region, compartment, displayName, privateIPID string) (*oci.ReservedIP, error) {
	return &oci.ReservedIP{ID: "ocid1.publicip.oc1..new", IPAddress: "203.0.113.51", DisplayName: displayName, LifecycleState: "AVAILABLE", Region: region}, nil
}
func (f *fakeOCI) UpdateReservedPublicIP(ctx context.Context, region, id, privateIPID, displayName string) (*oci.ReservedIP, error) {
	return &oci.ReservedIP{ID: id, IPAddress: "203.0.113.50", DisplayName: displayName, PrivateIPID: privateIPID, Region: region}, nil
}
func (f *fakeOCI) DeleteReservedPublicIP(ctx context.Context, region, id string) error { return nil }
func (f *fakeOCI) ReleaseEphemeralForPrivateIP(ctx context.Context, region, compartment, privateIPID, keepID string) error {
	return nil
}
func (f *fakeOCI) ListInstanceNetworks(ctx context.Context, region, compartment string) (map[string]oci.InstanceNetwork, error) {
	return map[string]oci.InstanceNetwork{"ocid1.instance.oc1..test": {PublicIP: "203.0.113.52", IPv6: "2001:db8::5"}}, nil
}
func (f *fakeOCI) ListInstanceVNICs(ctx context.Context, region, compartment, instanceID string) ([]oci.VNICOption, error) {
	return []oci.VNICOption{{VNICID: "ocid1.vnic.oc1..v", DisplayName: "primary", PublicIP: "203.0.113.52", PrivateIPID: "ocid1.privateip.oc1..p"}}, nil
}
func (f *fakeOCI) RotateEphemeralPublicIP(ctx context.Context, region, compartment, instanceID string, cidrs []string) (*oci.RotateIPResult, error) {
	f.actions = append(f.actions, "oci:rotate-ip")
	return &oci.RotateIPResult{PreviousIP: "203.0.113.52", NewIP: "203.0.113.53", Deleted: true, Attempts: 1}, nil
}
func (f *fakeOCI) EnableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6EnableResult, error) {
	return &oci.IPv6EnableResult{IPv6Address: "2603:c023:8000:100::1", Warnings: []string{}}, nil
}
func (f *fakeOCI) DisableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6DisableResult, error) {
	return &oci.IPv6DisableResult{Removed: 1, Addresses: []string{"2603:c023:8000:100::1"}}, nil
}
func (f *fakeOCI) RotateInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6RotateResult, error) {
	return &oci.IPv6RotateResult{PreviousIP: "2603:c023:8000:100::1", NewIP: "2603:c023:8000:100::2", Warnings: []string{}}, nil
}
func (f *fakeOCI) OpenInstanceSecurityList(ctx context.Context, region, compartment, instanceID string) ([]string, []string, error) {
	f.actions = append(f.actions, "oci:open-firewall")
	return []string{"ingress 6 ← 0.0.0.0/0"}, []string{}, nil
}
func (f *fakeOCI) CleanHostFirewall(ctx context.Context, region, compartment, instanceID string) (*oci.AgentCommandResult, error) {
	return &oci.AgentCommandResult{CommandID: "ocid1.instanceagentcommand.oc1..c", Output: "ok"}, nil
}
func (f *fakeOCI) SetRootPassword(ctx context.Context, region, compartment, instanceID, password string) (*oci.AgentCommandResult, error) {
	return &oci.AgentCommandResult{CommandID: "ocid1.instanceagentcommand.oc1..p", Output: "root password updated"}, nil
}
func (f *fakeOCI) GetTrafficData(ctx context.Context, region, compartment, vnicID string, start, end time.Time, interval string) (*oci.TrafficSeries, error) {
	return &oci.TrafficSeries{Time: []string{"2026-12-24T00:00:00Z"}, Inbound: []float64{1024}, Outbound: []float64{2048}}, nil
}
func (f *fakeOCI) GetMonthlyTraffic(ctx context.Context, region, compartment, vnicID string, year, month int) (float64, float64, error) {
	return 1024, 2048, nil
}
func (f *fakeOCI) GetCostAnalysis(ctx context.Context, region, startDate, endDate, granularity, queryType, reportType string) (*oci.CostAnalysis, error) {
	return &oci.CostAnalysis{
		Items: []oci.CostItem{{
			Service: "Compute", Description: "B91217", SKUName: "VM.Standard.A1.Flex",
			CompartmentName: "root", Region: region, Date: startDate, Cost: 1.25, Quantity: 1, Currency: "USD", Unit: "OCPU Hours",
		}},
		Total: 1, Currency: "USD", TotalCost: 1.25,
	}, nil
}
func (f *fakeOCI) QueryLimits(ctx context.Context, region, compartment, service string) (*oci.LimitsReport, error) {
	used, available := int64(1), int64(3)
	return &oci.LimitsReport{
		Rows: []oci.LimitRow{{
			ServiceName: "compute", Name: "standard-a1-core-count", Description: "A1 cores",
			ScopeType: "REGIONAL", Value: 4, Used: &used, Available: &available,
		}},
		Services: []string{"compute"}, Warnings: []string{},
	}, nil
}
func (f *fakeOCI) ListCreateOptions(ctx context.Context, region, compartment string) (*oci.CreateOptions, error) {
	return &oci.CreateOptions{
		AvailabilityDomains: []string{"AD-1"},
		Shapes:              []oci.ShapeOption{{Shape: "VM.Standard.A1.Flex", OCPUs: 4, MemoryInGBs: 24, IsFlex: true}},
		Networks:            []oci.NetworkOption{{VcnID: "ocid1.vcn.oc1..v", VcnName: "main", Subnets: []oci.SubnetOption{{ID: "ocid1.subnet.oc1..s", DisplayName: "subnet"}}}},
	}, nil
}
func (f *fakeOCI) ListCompartments(ctx context.Context, region, tenancy string) ([]oci.CompartmentOption, error) {
	return []oci.CompartmentOption{{ID: tenancy, Name: "root", IsRoot: true}}, nil
}
func (f *fakeOCI) ListCreateImages(ctx context.Context, region, compartment, shape string) ([]map[string]any, error) {
	return []map[string]any{{"id": "ocid1.image.oc1..i", "displayName": "Oracle Linux 9", "os": "Oracle Linux", "osVersion": "9"}}, nil
}
func (f *fakeOCI) ListBootVolumes(ctx context.Context, region, compartment string) ([]oci.BootVolumeItem, error) {
	return []oci.BootVolumeItem{{ID: "ocid1.bootvolume.oc1..b", Name: "boot", SizeInGBs: 50, State: "AVAILABLE"}}, nil
}
func (f *fakeOCI) UpdateBootVolume(ctx context.Context, region, id string, sizeInGBs, vpusPerGB *int64) error {
	return nil
}
func (f *fakeOCI) DeleteBootVolume(ctx context.Context, region, compartment, id string) error {
	return nil
}
func (f *fakeOCI) InitializeNetwork(ctx context.Context, region, compartment string, progress ...func(stage, message string)) (*oci.NetworkInitResult, error) {
	return &oci.NetworkInitResult{VcnID: "ocid1.vcn.oc1..new", SubnetID: "ocid1.subnet.oc1..new", Warnings: []string{}}, nil
}
func (f *fakeOCI) LaunchInstance(ctx context.Context, region string, input oci.LaunchInput) (*oci.Instance, error) {
	f.actions = append(f.actions, "oci:launch:"+input.DisplayName)
	return &oci.Instance{ID: "ocid1.instance.oc1..new", DisplayName: input.DisplayName, LifecycleState: "PROVISIONING", Shape: input.Shape, Region: region}, nil
}
func (f *fakeOCI) GetTenancy(ctx context.Context, region string) (*oci.Tenancy, error) {
	return &oci.Tenancy{ID: "ocid1.tenancy.oc1..t", Name: "test-tenancy", HomeRegionKey: "FRA"}, nil
}
func (f *fakeOCI) ListIAMUsers(ctx context.Context, region string) ([]oci.IAMUser, error) {
	return []oci.IAMUser{{ID: "ocid1.user.oc1..u", Name: "alice", Email: "alice@example.com", State: "ACTIVE"}}, nil
}
func (f *fakeOCI) CreateIAMUser(ctx context.Context, region, name, email, description string, admin bool) (*oci.IAMUser, error) {
	return &oci.IAMUser{ID: "ocid1.user.oc1..new", Name: name, Email: email, Description: description, State: "ACTIVE", AdminGroupID: "ocid1.group.oc1..a"}, nil
}
func (f *fakeOCI) UpdateIAMUser(ctx context.Context, region, userID string, email, description *string) error {
	f.actions = append(f.actions, "oci:iam-update")
	return nil
}
func (f *fakeOCI) DeleteIAMUser(ctx context.Context, region, userID string) error {
	f.actions = append(f.actions, "oci:iam-delete")
	return nil
}
func (f *fakeOCI) ResetIAMUserPassword(ctx context.Context, region, userID string) (string, error) {
	return "one-time-password", nil
}
func (f *fakeOCI) ClearIAMUserAPIKeys(ctx context.Context, region, userID string) (int, error) {
	return 2, nil
}
func (f *fakeOCI) GetPlanType(ctx context.Context, region string) (*oci.PlanType, error) {
	return &oci.PlanType{PlanType: "PAYG", AccountType: "CORPORATE"}, nil
}
func (f *fakeOCI) GetIAMSettings(ctx context.Context, region string) (*oci.IAMSettings, error) {
	days := 90
	return &oci.IAMSettings{PasswordExpiresAfter: &days, Recipients: []string{"ops@example.com"}, DomainURL: "https://idcs.example.com"}, nil
}
func (f *fakeOCI) SetIAMPasswordExpiry(ctx context.Context, region string, days int) (int, error) {
	return days, nil
}
func (f *fakeOCI) SetIAMNotificationRecipients(ctx context.Context, region string, recipients []string) ([]string, error) {
	return recipients, nil
}
func intPtr(value int) *int { return &value }

type client struct {
	t      *testing.T
	base   string
	server *httptest.Server
	cookie string
	csrf   string
}

func (c *client) do(method, path string, body any, withAuth bool) *http.Response {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", c.base)
	if withAuth {
		req.Header.Set("Cookie", c.cookie)
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	resp, err := c.server.Client().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var out map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestServerFlow(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "http.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	key := bytes.Repeat([]byte{9}, 32)
	now := time.Unix(1_700_000_000, 0)
	awsFake := &fakeAWS{}
	ociFake := &fakeOCI{}
	handler := New(Deps{
		DB:     conn,
		Config: config.Config{Addr: ":0", DBPath: "unused", BaseURL: "http://example.com", CookieSecure: false},
		Key:    key,
		Now:    func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) {
			return awsFake, nil
		},
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) {
			return ociFake, nil
		},
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	c := &client{t: t, base: server.URL, server: server}

	if resp := c.do("GET", "/healthz", nil, false); resp.StatusCode != 200 {
		t.Fatalf("healthz: %d", resp.StatusCode)
	}
	resp := c.do("GET", "/api/session", nil, false)
	body := readBody(t, resp)
	if body["authenticated"] != false {
		t.Fatalf("未登入 session 回應不符: %v", body)
	}
	if resp := c.do("GET", "/api/accounts", nil, false); resp.StatusCode != 401 {
		t.Fatalf("未登入應 401，got %d", resp.StatusCode)
	}

	token, _, err := auth.CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	resp = c.do("POST", "/api/auth/emergency", map[string]string{"token": token}, false)
	if resp.StatusCode != 200 {
		t.Fatalf("emergency 登入失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.SessionCookie {
			c.cookie = cookie.Name + "=" + cookie.Value
		}
		if cookie.Name == auth.CSRFCookie {
			c.csrf = cookie.Value
			c.cookie += "; " + cookie.Name + "=" + cookie.Value
		}
	}
	if c.cookie == "" || c.csrf == "" {
		t.Fatal("登入後未取得 cookie")
	}

	resp = c.do("GET", "/api/accounts", nil, true)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body["accounts"] == nil {
		t.Fatalf("accounts 清單失敗: %d %v", resp.StatusCode, body)
	}

	resp = c.do("POST", "/api/accounts", map[string]any{
		"name": "aws-main", "accessKeyId": "AKIATEST1234", "secretAccessKey": "secret",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立 AWS 帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}

	resp = c.do("POST", "/api/machines", map[string]any{
		"awsAccountId": 1, "region": "us-east-1", "instanceId": "i-123", "name": "web",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立機器失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/machines?platform=ec2", nil, true)
	var machines []map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &machines)
	resp.Body.Close()
	if len(machines) != 1 || machines[0]["state"] != "running" {
		t.Fatalf("機器清單不符: %s", string(raw))
	}
	resp = c.do("POST", "/api/machines/1/action", map[string]string{"action": "start"}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("機器操作失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if len(awsFake.actions) != 1 || awsFake.actions[0] != "ec2:start" {
		t.Fatalf("未呼叫 EC2 start: %v", awsFake.actions)
	}

	resp = c.do("POST", "/api/oci-accounts", map[string]any{
		"name": "oci-main", "tenancyOcid": "ocid1.tenancy.oc1..t", "userOcid": "ocid1.user.oc1..u",
		"fingerprint": "aa:bb:cc:dd:ee", "region": "eu-frankfurt-1",
		"privateKeyPem": "-----BEGIN PRIVATE KEY-----\ntest\n-----END PRIVATE KEY-----",
	}, true)
	if resp.StatusCode != 201 {
		t.Fatalf("建立 OCI 帳號失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	resp = c.do("GET", "/api/instances", nil, true)
	body = readBody(t, resp)
	instances, _ := body["instances"].([]any)
	if resp.StatusCode != 200 || len(instances) != 1 {
		t.Fatalf("OCI 實例清單不符: %d %v", resp.StatusCode, body)
	}
	resp = c.do("POST", "/api/instances/ocid1.instance.oc1..test/action", map[string]any{
		"action": "start", "accountId": 1, "region": "eu-frankfurt-1",
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("OCI 電源操作失敗: %d %v", resp.StatusCode, readBody(t, resp))
	}
	if len(ociFake.actions) != 1 || ociFake.actions[0] != "oci:start" {
		t.Fatalf("未呼叫 OCI start: %v", ociFake.actions)
	}

	resp = c.do("GET", "/api/logs", nil, true)
	body = readBody(t, resp)
	logs, _ := body["logs"].([]any)
	if len(logs) < 2 {
		t.Fatalf("操作日誌不足: %v", body)
	}

	resp = c.do("POST", "/api/logout", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("登出失敗: %d", resp.StatusCode)
	}
	if resp := c.do("GET", "/api/accounts", nil, true); resp.StatusCode != 401 {
		t.Fatalf("登出後應 401，got %d", resp.StatusCode)
	}
}

func TestProtectedRejectsMissingCSRF(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "csrf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	key := bytes.Repeat([]byte{3}, 32)
	now := time.Now()
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: key, Now: func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return &fakeAWS{}, nil },
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return &fakeOCI{}, nil },
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	token, csrf, err := auth.CreateSession(conn, "emergency", "cli", "owner@example.com", "CLI", "127.0.0.1", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", server.URL+"/api/accounts", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", server.URL)
	req.Header.Set("Cookie", auth.SessionCookie+"="+token+"; "+auth.CSRFCookie+"="+csrf)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("缺少 CSRF 應 403，got %d", resp.StatusCode)
	}
}

var _ = sql.ErrNoRows
