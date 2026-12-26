// Package aws 封裝 EC2 與 Lightsail 的最小操作集。
// 使用官方 AWS SDK v2，避免手寫 SigV4 的演算法名稱／編碼細節漂移。
package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	lightsailtypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
)

// Credentials 是解密後的 AWS 憑證。
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	ProxyURL        string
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
	options := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)),
	}
	if creds.ProxyURL != "" {
		proxyURL, err := url.Parse(creds.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("代理 URL 無效: %w", err)
		}
		options = append(options, awsconfig.WithHTTPClient(&http.Client{
			Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		}))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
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
			// Wavelength 的公網 IP 是 Carrier IP，掛在網路介面的 association 上。
			if item.PublicIP == "" {
				for _, nic := range inst.NetworkInterfaces {
					if nic.Association != nil {
						if carrier := aws.ToString(nic.Association.CarrierIp); carrier != "" {
							item.PublicIP = carrier
							break
						}
					}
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

// ListEnabledEC2Regions 回傳帳號已啟用的 Region（DescribeRegions 不帶
// AllRegions 時僅含啟用中區域，未開通的 opt-in 區域不會出現）。
func (p *Provider) ListEnabledEC2Regions(ctx context.Context) ([]string, error) {
	result, err := p.ec2Client("us-east-1").DescribeRegions(ctx, &ec2.DescribeRegionsInput{})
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

// FirewallRule 是 Lightsail 公網入站規則（API 與 UI 共用形狀）。
type FirewallRule struct {
	Key             string   `json:"key,omitempty"`
	FromPort        int32    `json:"fromPort"`
	ToPort          int32    `json:"toPort"`
	Protocol        string   `json:"protocol"`
	Cidrs           []string `json:"cidrs,omitempty"`
	IPv6Cidrs       []string `json:"ipv6Cidrs,omitempty"`
	CidrListAliases []string `json:"cidrListAliases,omitempty"`
	State           string   `json:"state,omitempty"`
}

// FirewallRuleKey 以排序後的欄位產生穩定鍵，供 PATCH/DELETE 樂觀鎖使用。
func FirewallRuleKey(rule FirewallRule) string {
	sorted := func(values []string) []string {
		out := append([]string(nil), values...)
		sort.Strings(out)
		return out
	}
	payload := struct {
		Protocol        string   `json:"protocol"`
		FromPort        int32    `json:"fromPort"`
		ToPort          int32    `json:"toPort"`
		Cidrs           []string `json:"cidrs"`
		IPv6Cidrs       []string `json:"ipv6Cidrs"`
		CidrListAliases []string `json:"cidrListAliases"`
	}{
		Protocol: strings.ToLower(rule.Protocol), FromPort: rule.FromPort, ToPort: rule.ToPort,
		Cidrs: sorted(rule.Cidrs), IPv6Cidrs: sorted(rule.IPv6Cidrs), CidrListAliases: sorted(rule.CidrListAliases),
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// ListLightsailFirewall 讀取執行個體目前開放的入站規則，並回報是否已啟用 IPv6。
func (p *Provider) ListLightsailFirewall(ctx context.Context, region, name string) ([]FirewallRule, bool, error) {
	client := p.lightsailClient(region)
	instanceOut, err := client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: aws.String(name)})
	if err != nil {
		return nil, false, err
	}
	ipv6 := false
	if instanceOut.Instance != nil {
		ipv6 = instanceOut.Instance.IpAddressType == lightsailtypes.IpAddressTypeDualstack || len(instanceOut.Instance.Ipv6Addresses) > 0
	}
	out, err := client.GetInstancePortStates(ctx, &lightsail.GetInstancePortStatesInput{InstanceName: aws.String(name)})
	if err != nil {
		return nil, ipv6, err
	}
	rules := make([]FirewallRule, 0, len(out.PortStates))
	for _, state := range out.PortStates {
		rule, ok := lightsailFirewallRuleFromState(state)
		if !ok {
			continue
		}
		rules = append(rules, rule)
	}
	return rules, ipv6, nil
}

// lightsailFirewallRuleFromState 轉換單一 port state；AWS 對「全協定」
// 回傳的 protocol 是 IANA 編號 "-1"（不是 "all"），必須映射回 "all"，
// 否則一鍵全開的規則會被丟掉、UI 誤顯示「沒有任何允許規則」。
func lightsailFirewallRuleFromState(state lightsailtypes.InstancePortState) (FirewallRule, bool) {
	if state.State != "" && state.State != lightsailtypes.PortStateOpen {
		return FirewallRule{}, false
	}
	protocol := strings.ToLower(string(state.Protocol))
	if protocol == "-1" {
		protocol = "all"
	}
	switch protocol {
	case "tcp", "udp", "icmp", "icmpv6", "all":
	default:
		return FirewallRule{}, false
	}
	rule := FirewallRule{
		FromPort: state.FromPort, ToPort: state.ToPort, Protocol: protocol,
		Cidrs: append([]string(nil), state.Cidrs...), IPv6Cidrs: append([]string(nil), state.Ipv6Cidrs...),
		CidrListAliases: append([]string(nil), state.CidrListAliases...), State: string(state.State),
	}
	if rule.State == "" {
		rule.State = "open"
	}
	rule.Key = FirewallRuleKey(rule)
	return rule, true
}

func firewallPortInfo(rule FirewallRule) lightsailtypes.PortInfo {
	// API 接受 "all"（Lightsail API PortInfo 文件明列 tcp | all | udp | icmp | icmpv6）。
	info := lightsailtypes.PortInfo{
		FromPort: rule.FromPort, ToPort: rule.ToPort,
		Protocol: lightsailtypes.NetworkProtocol(strings.ToLower(rule.Protocol)),
	}
	if len(rule.Cidrs) > 0 {
		info.Cidrs = append([]string(nil), rule.Cidrs...)
	}
	if len(rule.IPv6Cidrs) > 0 {
		info.Ipv6Cidrs = append([]string(nil), rule.IPv6Cidrs...)
	}
	if len(rule.CidrListAliases) > 0 {
		info.CidrListAliases = append([]string(nil), rule.CidrListAliases...)
	}
	return info
}

// PutLightsailFirewall 以傳入規則完整取代目前公網入站規則（僅供一鍵全開使用）。
func (p *Provider) PutLightsailFirewall(ctx context.Context, region, name string, rules []FirewallRule) error {
	portInfos := make([]lightsailtypes.PortInfo, 0, len(rules))
	for _, rule := range rules {
		portInfos = append(portInfos, firewallPortInfo(rule))
	}
	_, err := p.lightsailClient(region).PutInstancePublicPorts(ctx, &lightsail.PutInstancePublicPortsInput{
		InstanceName: aws.String(name), PortInfos: portInfos,
	})
	return err
}

// AddLightsailFirewallRule 只開啟單一規則（OpenInstancePublicPorts），
// 不影響其他已開放的規則——避免「先讀回再全量覆寫」因漏讀而洗掉既有規則。
func (p *Provider) AddLightsailFirewallRule(ctx context.Context, region, name string, rule FirewallRule) error {
	info := firewallPortInfo(rule)
	_, err := p.lightsailClient(region).OpenInstancePublicPorts(ctx, &lightsail.OpenInstancePublicPortsInput{
		InstanceName: aws.String(name), PortInfo: &info,
	})
	return err
}

// RemoveLightsailFirewallRule 只關閉單一規則（CloseInstancePublicPorts）。
func (p *Provider) RemoveLightsailFirewallRule(ctx context.Context, region, name string, rule FirewallRule) error {
	info := firewallPortInfo(rule)
	_, err := p.lightsailClient(region).CloseInstancePublicPorts(ctx, &lightsail.CloseInstancePublicPortsInput{
		InstanceName: aws.String(name), PortInfo: &info,
	})
	return err
}

// EnableRegion 送出 opt-in Region 開通請求（帳號層級，端點固定 us-east-1）。
// SDK v2 目前沒有對應操作，改以 SigV4 手動送出 EC2 Query 請求。
func (p *Provider) EnableRegion(ctx context.Context, region string) error {
	form := url.Values{
		"Action":     {"EnableRegion"},
		"Version":    {"2016-11-15"},
		"RegionName": {region},
	}
	body := form.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://ec2.us-east-1.amazonaws.com/", strings.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	credentials, err := p.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(body))
	if err := v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(digest[:]), "ec2", "us-east-1", time.Now()); err != nil {
		return err
	}
	client := p.cfg.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("AWS 回應 HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// ListEC2Instances 列出指定 Region 的全部 EC2 執行個體（供新增機器挑選）。
func (p *Provider) ListEC2Instances(ctx context.Context, region string) ([]EC2Instance, error) {
	result, err := p.ec2Client(region).DescribeInstances(ctx, &ec2.DescribeInstancesInput{})
	if err != nil {
		return nil, err
	}
	out := []EC2Instance{}
	for _, reservation := range result.Reservations {
		for _, inst := range reservation.Instances {
			item := EC2Instance{
				ID: aws.ToString(inst.InstanceId), State: string(inst.State.Name),
				Type: string(inst.InstanceType), PublicDNS: aws.ToString(inst.PublicDnsName),
				PublicIP: aws.ToString(inst.PublicIpAddress), Region: region,
			}
			for _, tag := range inst.Tags {
				if aws.ToString(tag.Key) == "Name" {
					item.Name = aws.ToString(tag.Value)
				}
			}
			out = append(out, item)
		}
	}
	return out, nil
}
