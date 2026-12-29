// Package httpapi 提供 Cloud Console 的 HTTP API 與 SPA 靜態服務。
package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
	"github.com/gakiyukr/cloud-console/web"
)

// AWSClient 是 handler 需要的 AWS 能力；測試可注入 fake。
type AWSClient interface {
	DescribeEC2(ctx context.Context, region string, ids []string) (map[string]aws.EC2Instance, error)
	EC2Action(ctx context.Context, region, id, action string) error
	ListLightsail(ctx context.Context, region string) ([]aws.LightsailInstance, error)
	LightsailAction(ctx context.Context, region, name, action string) error
	ListEC2Regions(ctx context.Context) ([]string, error)
	ListEnabledEC2Regions(ctx context.Context) ([]string, error)
	ListLightsailRegions(ctx context.Context) ([]string, error)
	ListLightsailFirewall(ctx context.Context, region, name string) ([]aws.FirewallRule, bool, error)
	PutLightsailFirewall(ctx context.Context, region, name string, rules []aws.FirewallRule) error
	AddLightsailFirewallRule(ctx context.Context, region, name string, rule aws.FirewallRule) error
	RemoveLightsailFirewallRule(ctx context.Context, region, name string, rule aws.FirewallRule) error
	ListVPCs(ctx context.Context, region string) ([]aws.VPCOption, error)
	ListSecurityGroups(ctx context.Context, region, vpcID string) ([]aws.SecurityGroup, error)
	CreateSecurityGroup(ctx context.Context, region, vpcID, name, description string) (aws.SecurityGroup, error)
	DeleteSecurityGroup(ctx context.Context, region, groupID string) error
	AddSecurityGroupRule(ctx context.Context, region, groupID string, rule aws.SecurityGroupRuleInput) error
	ModifySecurityGroupRule(ctx context.Context, region, groupID string, rule aws.SecurityGroupRuleInput) error
	RevokeSecurityGroupRule(ctx context.Context, region, groupID, direction, ruleID string) error
	ListNetworkInterfaces(ctx context.Context, region, vpcID string) ([]aws.NetworkInterface, error)
	ReplaceNetworkInterfaceGroups(ctx context.Context, region, networkInterfaceID string, groupIDs []string) ([]string, error)
	EnableRegion(ctx context.Context, region string) error
	DeployEC2(ctx context.Context, region, vpcID, osValue string, credential aws.Credential, enableIPv6 bool, progress func(stage, message string)) (*aws.DeployResult, error)
	ListLightsailBlueprints(ctx context.Context, region string) ([]map[string]any, error)
	ListLightsailBundles(ctx context.Context, region string) ([]map[string]any, error)
	DeployLightsail(ctx context.Context, region, blueprintID, bundleID, instanceName string, credential aws.Credential, enableIPv6 bool, progress func(stage, message string)) (*aws.LightsailDeployResult, error)
	ListWavelengthZones(ctx context.Context, region string) ([]aws.WavelengthZone, error)
	ListWavelengthInstanceTypes(ctx context.Context, region, zone string) ([]string, error)
	ListWavelengthSubnets(ctx context.Context, region, vpcID, zone string) ([]map[string]any, error)
	InitializeWavelengthZone(ctx context.Context, region, zone, vpcID string) (*aws.WavelengthInitResult, error)
	DeployWavelength(ctx context.Context, region, zone, vpcID, subnetID, osValue, instanceType string, credential aws.Credential, progress func(stage, message string)) (*aws.WavelengthDeployResult, error)
	ListWavelengthInstances(ctx context.Context, region, zone, vpcID string) ([]map[string]any, error)
	DeployWavelengthForwarder(ctx context.Context, region, zone, vpcID, targetInstanceID, osValue string, credential aws.Credential, progress func(stage, message string)) (*aws.WavelengthForwarderResult, error)
	RotateEC2PublicIP(ctx context.Context, region, instanceID string, includeIPv6 bool) (*aws.RotateIPOutcome, error)
	ListEC2Instances(ctx context.Context, region string) ([]aws.EC2Instance, error)
	RotateEC2IPv6(ctx context.Context, region, instanceID string) (string, string, error)
	RotateLightsailPublicIP(ctx context.Context, region, instanceName string, includeIPv6 bool) (*aws.RotateIPOutcome, error)
	EnableEC2IPv6(ctx context.Context, region, instanceID string) (*aws.IPv6EnableOutcome, error)
	EnableLightsailIPv6(ctx context.Context, region, instanceName string) (*aws.IPv6EnableOutcome, error)
}

// OCIClient 是 handler 需要的 OCI 能力。
type OCIClient interface {
	ListRegions(ctx context.Context) ([]oci.Region, error)
	ListInstances(ctx context.Context, region, compartment string) ([]oci.Instance, error)
	GetInstance(ctx context.Context, region, id string) (*oci.Instance, error)
	Action(ctx context.Context, region, id, action string) error
	Terminate(ctx context.Context, region, id string) error
	UpdateInstanceName(ctx context.Context, region, id, name string) error
	UpdateInstanceShape(ctx context.Context, region, id string, ocpus, memoryInGBs *float32) error
	ListVCNs(ctx context.Context, region, compartment string) ([]oci.NetworkVCN, error)
	ListSubnets(ctx context.Context, region, compartment, vcnID string) ([]oci.NetworkSubnet, error)
	ListSecurityLists(ctx context.Context, region, compartment, vcnID string) ([]oci.NetworkSecurityList, error)
	CreateSecurityList(ctx context.Context, region, compartment, vcnID, name string) (oci.NetworkSecurityList, error)
	RenameSecurityList(ctx context.Context, region, listID, name string) error
	DeleteSecurityList(ctx context.Context, region, listID string) error
	DeleteVCN(ctx context.Context, region, vcnID string) error
	DeleteSubnet(ctx context.Context, region, subnetID string) error
	UpdateSubnetSecurityLists(ctx context.Context, region, subnetID string, listIDs []string) error
	AddNetworkRule(ctx context.Context, region, listID string, input oci.NetworkRuleInput) (bool, error)
	EditNetworkRule(ctx context.Context, region, listID, direction, ruleKey string, input oci.NetworkRuleInput) error
	RemoveNetworkRule(ctx context.Context, region, listID, direction, ruleKey string) error
	ListReservedPublicIPs(ctx context.Context, region, compartment string) ([]oci.ReservedIP, error)
	CreateReservedPublicIP(ctx context.Context, region, compartment, displayName, privateIPID string) (*oci.ReservedIP, error)
	UpdateReservedPublicIP(ctx context.Context, region, id, privateIPID, displayName string) (*oci.ReservedIP, error)
	DeleteReservedPublicIP(ctx context.Context, region, id string) error
	ReleaseEphemeralForPrivateIP(ctx context.Context, region, compartment, privateIPID, keepID string) error
	ListInstanceVNICs(ctx context.Context, region, compartment, instanceID string) ([]oci.VNICOption, error)
	ListInstanceNetworks(ctx context.Context, region, compartment string) (map[string]oci.InstanceNetwork, error)
	RotateEphemeralPublicIP(ctx context.Context, region, compartment, instanceID string, cidrs []string) (*oci.RotateIPResult, error)
	EnableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6EnableResult, error)
	DisableInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6DisableResult, error)
	RotateInstanceIPv6(ctx context.Context, region, compartment, instanceID string) (*oci.IPv6RotateResult, error)
	OpenInstanceSecurityList(ctx context.Context, region, compartment, instanceID string) ([]string, []string, error)
	CleanHostFirewall(ctx context.Context, region, compartment, instanceID string) (*oci.AgentCommandResult, error)
	SetRootPassword(ctx context.Context, region, compartment, instanceID, password string) (*oci.AgentCommandResult, error)
	GetTrafficData(ctx context.Context, region, compartment, vnicID string, start, end time.Time, interval string) (*oci.TrafficSeries, error)
	GetMonthlyTraffic(ctx context.Context, region, compartment, vnicID string, year, month int) (float64, float64, error)
	GetCostAnalysis(ctx context.Context, region, startDate, endDate, granularity, queryType, reportType string) (*oci.CostAnalysis, error)
	QueryLimits(ctx context.Context, region, compartment, service string) (*oci.LimitsReport, error)
	ListCreateOptions(ctx context.Context, region, compartment string) (*oci.CreateOptions, error)
	ListCreateImages(ctx context.Context, region, compartment, shape string) ([]map[string]any, error)
	ListCompartments(ctx context.Context, region, tenancy string) ([]oci.CompartmentOption, error)
	LaunchInstance(ctx context.Context, region string, input oci.LaunchInput) (*oci.Instance, error)
	InitializeNetwork(ctx context.Context, region, compartment string, progress ...func(stage, message string)) (*oci.NetworkInitResult, error)
	ListBootVolumes(ctx context.Context, region, compartment string) ([]oci.BootVolumeItem, error)
	UpdateBootVolume(ctx context.Context, region, id string, sizeInGBs, vpusPerGB *int64) error
	DeleteBootVolume(ctx context.Context, region, compartment, id string) error
	GetTenancy(ctx context.Context, region string) (*oci.Tenancy, error)
	ListIAMUsers(ctx context.Context, region string) ([]oci.IAMUser, error)
	CreateIAMUser(ctx context.Context, region, name, email, description string, admin bool) (*oci.IAMUser, error)
	UpdateIAMUser(ctx context.Context, region, userID string, email, description *string) error
	DeleteIAMUser(ctx context.Context, region, userID string) error
	ResetIAMUserPassword(ctx context.Context, region, userID string) (string, error)
	ClearIAMUserAPIKeys(ctx context.Context, region, userID string) (int, error)
	GetPlanType(ctx context.Context, region string) (*oci.PlanType, error)
	GetIAMSettings(ctx context.Context, region string) (*oci.IAMSettings, error)
	SetIAMPasswordExpiry(ctx context.Context, region string, days int) (int, error)
	SetIAMNotificationRecipients(ctx context.Context, region string, recipients []string) ([]string, error)
}

// AliyunClient 是單一阿里雲帳號的操作能力（健康／體檢／實例運維）；測試可注入 fake。
type AliyunClient interface {
	ListRegions() ([]string, error)
	ListInstances(region string) ([]aliyun.Instance, error)
	ListEIPs(region, status string) ([]aliyun.EIP, error)
	ListDisks(region, status string) ([]aliyun.Disk, error)
	ListSnapshots(region, status string) ([]aliyun.Snapshot, error)
	ListInstanceHistoryEvents(region string) ([]aliyun.InstanceEvent, error)
	InstancesOutboundMbps(region string, targets []aliyun.CMSTarget, now time.Time) (map[string]float64, error)
	GetCDTServiceStatus() aliyun.CDTServiceStatus
	ListCDTTrafficBreakdown() ([]aliyun.CDTRegionTraffic, error)
	OpenCDTService() (string, error)
	RebootInstance(region, instanceID string, forceStop bool) error
	StopInstanceWithMode(region, instanceID, mode string, forceStop bool) error
	StartInstance(region, instanceID string) error
	DescribeInstance(region, instanceID string) (aliyun.Instance, error)
	ModifyBandwidth(region, instanceID string, mbps int) error
	QueryAccountBalance() (aliyun.AccountBalance, error)
	QueryBillOverview(billingCycle string) (aliyun.BillOverview, error)
	QueryCashCoupons() ([]aliyun.CashCoupon, error)
	QueryResourcePackageInstances() ([]aliyun.ResourcePackage, error)
	ListECSZones(region string) ([]aliyun.ECSZone, error)
	ListECSInstanceTypes(types []string) ([]aliyun.ECSInstanceType, error)
	ListECSAvailableZones(region, instanceType, spotStrategy, diskCategory string) ([]aliyun.ECSZone, error)
	ListECSImages(region, owner string) ([]aliyun.ECSImage, error)
	ListECSKeyPairs(region string) ([]aliyun.ECSKeyPair, error)
	DescribeECSPrice(region, instanceType, zoneID, imageID, diskCategory string, diskSize, bandwidth int, spotStrategy string) (aliyun.ECSPrice, error)
	CreateECSInstance(in aliyun.RunInstancesInput) (aliyun.RunInstancesResult, error)
	WaitForInstanceRunning(ctx context.Context, region, instanceID string, timeout time.Duration) error
	DeleteECSInstance(region, instanceID string, force bool) error
	ModifyECSInstanceSpec(region, instanceID, instanceType string, bandwidth *int, clientToken string) error
	ModifyECSInstanceAttribute(region, instanceID, name, description string, deletionProtection *bool) error
	CreateECSKeyPair(region, name string) (aliyun.CreateECSKeyPairResult, error)
	ImportECSKeyPair(region, name, publicKey string) error
	AttachECSKeyPair(region, name string, instanceIDs []string) (aliyun.KeyPairBatchResult, error)
	DetachECSKeyPair(region, name string, instanceIDs []string) (aliyun.KeyPairBatchResult, error)
	DeleteECSKeyPairs(region string, names []string) error
	CreateECSImage(region, instanceID, snapshotID, name, description, clientToken string) (aliyun.CreateECSImageResult, error)
	CopyECSImage(region, imageID, destRegion, destName, clientToken string) (aliyun.CreateECSImageResult, error)
	DeleteECSImage(region, imageID string, force bool) error
	CreateECSSnapshot(region, diskID, name, description, clientToken string, retentionDays int) (string, error)
	DeleteECSSnapshot(region, snapshotID string) error
	DeleteECSDisk(region, diskID string) error
	ResizeECSDisk(region, diskID string, newSize int, diskType, clientToken string) (string, error)
	ResetECSDisk(region, diskID, snapshotID string) error
	ReplaceECSSystemDisk(in aliyun.ReplaceECSSystemDiskInput) (string, error)
	ListSWASRegions() ([]aliyun.SWASRegion, error)
	ListSWASInstances(region string) ([]aliyun.SWASInstance, error)
	ListSWASTrafficPackages(region string, instanceIDs []string) ([]aliyun.SWASTrafficPackage, error)
	SWASPower(region, instanceID, action string) error
	ListSWASFirewallRules(region, instanceID string) ([]aliyun.SWASFirewallRule, error)
	CreateSWASFirewallRules(region, instanceID string, rules []aliyun.SWASFirewallRule, clientToken string) ([]string, error)
	DeleteSWASFirewallRule(region, instanceID, ruleID, clientToken string) error
	DescribeEIPAttributes(region, allocationID string) (aliyun.EIPAttributes, error)
	ListCommonBandwidthPackages(region string) ([]aliyun.CommonBandwidthPackage, error)
	AllocateEIP(region string, attrs aliyun.EIPAttributes, clientToken string) (aliyun.EIPAttributes, error)
	ModifyEIPAttribute(region, allocationID string, bandwidth int, name string) error
	AssociateEIP(region, allocationID, instanceID, instanceType string) error
	UnassociateEIP(region, allocationID string, force bool) error
	ReleaseEIP(region, allocationID, bandwidthPackageID string) error
	SwapEIP(ctx context.Context, opts aliyun.EIPSwapOptions) (aliyun.EIPSwapResult, error)
	ListSecurityGroups(region, vpcID string) ([]aliyun.SecurityGroup, error)
	CreateSecurityGroup(region, name, description, vpcID, groupType string) (string, error)
	DeleteSecurityGroup(region, groupID string) error
	ListSecurityGroupRules(region, groupID string) ([]aliyun.SecurityGroupRule, error)
	AuthorizeSecurityGroupRule(region, groupID string, rule aliyun.SecurityGroupRule) (string, error)
	RevokeSecurityGroupRule(region, groupID, ruleID string) error
	ListVPCs(region string) ([]aliyun.VPC, error)
	ListVSwitches(region, vpcID string) ([]aliyun.VSwitch, error)
	CreateVPC(region, name, cidrBlock, description, clientToken string) (string, error)
	DeleteVPC(region, vpcID string) error
	CreateVSwitch(region, vpcID, zoneID, name, cidrBlock, description, clientToken string) (string, error)
	DeleteVSwitch(region, vswitchID string) error
}

// AWSCredentials 是解密後的 AWS 憑證（CLI 子進程以環境變數注入）。
type AWSCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	ProxyURL        string
}

// Deps 是伺服器依賴；測試可替換 factory。
type Deps struct {
	DB                   *sql.DB
	Config               config.Config
	Key                  []byte
	Now                  func() time.Time
	GuardPaths           guardconfig.Paths
	Version              string
	Commit               string
	StartedAt            time.Time
	AWSFactory           func(ctx context.Context, account store.AWSAccount) (AWSClient, error)
	AWSCredentialFactory func(account store.AWSAccount) (AWSCredentials, error)
	OCIFactory           func(account store.OCIAccount) (OCIClient, error)
	AliyunFactory        func(account store.AliyunAccount) (AliyunClient, error)
}

// Server 是 HTTP 處理器。
type Server struct {
	deps Deps

	shareMu   sync.Mutex
	shareJobs map[string]*shareJob
	systemMu  sync.Mutex
	// 公開分享頁的每 IP 速率限制（保護後端雲 API 呼叫不被匿名轟炸）。
	shareRateMu  sync.Mutex
	shareRateMap map[string]shareRateWindow
	// cliMu 保護 SSE 寫入（stdout/stderr 兩個幫浦 goroutine 共用 stream）。
	cliMu  sync.Mutex
	cliSem chan struct{}
	// aliyunMu 保護阿里雲帳號健康／體檢的記憶體快取（key 為帳號 ID）。
	aliyunMu       sync.Mutex
	aliyunHealth   map[int64]aliyunCacheEntry
	aliyunAudit    map[int64]aliyunCacheEntry
	aliyunEvents   map[int64]aliyunCacheEntry
	aliyunScanning map[int64]bool
}

// aliyunCacheEntry 是一次阿里雲查詢的快取結果；hadError 時效縮短以利重試。
type aliyunCacheEntry struct {
	at       time.Time
	payload  map[string]any
	hadError bool
}

// shareRateWindow 是單一 IP 的滑動分鐘計數。
type shareRateWindow struct {
	start time.Time
	count int
}

type sessionKey struct{}

// New 建立路由與中介層。
func New(deps Deps) http.Handler {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	s := &Server{
		deps: deps, shareJobs: map[string]*shareJob{}, cliSem: make(chan struct{}, 2),
		shareRateMap: map[string]shareRateWindow{},
		aliyunHealth: map[int64]aliyunCacheEntry{}, aliyunAudit: map[int64]aliyunCacheEntry{},
		aliyunEvents: map[int64]aliyunCacheEntry{}, aliyunScanning: map[int64]bool{},
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/metrics", s.HandleMetrics)
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("GET /api/auth/oidc/start", s.handleOIDCStart)
	mux.HandleFunc("GET /api/auth/login", s.handleOIDCStart)
	mux.HandleFunc("GET /api/auth/callback", s.handleOIDCCallback)
	mux.HandleFunc("POST /api/auth/emergency", s.handleEmergency)
	mux.HandleFunc("POST /api/setup/test", s.handleSetupTest)
	mux.HandleFunc("POST /api/setup/start", s.handleSetupStart)

	mux.HandleFunc("POST /api/logout", s.mutation(s.handleLogout))
	mux.HandleFunc("GET /api/captcha-settings", s.protected(s.handleCaptchaSettingsGet))
	mux.HandleFunc("PUT /api/captcha-settings", s.mutation(s.handleCaptchaSettingsPut))
	mux.HandleFunc("DELETE /api/captcha-settings", s.mutation(s.handleCaptchaSettingsDelete))
	mux.HandleFunc("GET /api/ddns/domains", s.protected(s.handleDDNSDomainsList))
	mux.HandleFunc("POST /api/ddns/domains", s.mutation(s.handleDDNSDomainCreate))
	mux.HandleFunc("PUT /api/ddns/domains/{id}", s.mutation(s.handleDDNSDomainUpdate))
	mux.HandleFunc("DELETE /api/ddns/domains/{id}", s.mutation(s.handleDDNSDomainDelete))
	mux.HandleFunc("POST /api/ddns/domains/{id}/test", s.mutation(s.handleDDNSDomainTest))
	mux.HandleFunc("GET /api/ddns/bindings", s.protected(s.handleDDNSBindingsList))
	mux.HandleFunc("POST /api/ddns/bindings", s.mutation(s.handleDDNSBindingCreate))
	mux.HandleFunc("DELETE /api/ddns/bindings/{id}", s.mutation(s.handleDDNSBindingDelete))
	mux.HandleFunc("POST /api/ddns/bindings/{id}/sync", s.mutation(s.handleDDNSBindingSync))
	mux.HandleFunc("GET /api/proxies", s.protected(s.handleProxiesList))
	mux.HandleFunc("POST /api/proxies", s.mutation(s.handleProxyCreate))
	mux.HandleFunc("PUT /api/proxies/{id}", s.mutation(s.handleProxyUpdate))
	mux.HandleFunc("DELETE /api/proxies/{id}", s.mutation(s.handleProxyDelete))
	mux.HandleFunc("POST /api/proxies/test", s.mutation(s.handleProxyTest))
	mux.HandleFunc("POST /api/proxies/{id}/test", s.mutation(s.handleProxyTestSaved))
	mux.HandleFunc("GET /api/settings/oidc", s.protected(s.handleOIDCSettingsGet))
	mux.HandleFunc("PUT /api/settings/oidc", s.mutation(s.handleOIDCSettingsPut))
	mux.HandleFunc("POST /api/settings/oidc/test", s.mutation(s.handleOIDCSettingsTest))
	mux.HandleFunc("POST /api/settings/owner-sub/reset", s.mutation(s.handleOwnerSubReset))
	mux.HandleFunc("GET /api/accounts", s.protected(s.handleAccountsList))
	mux.HandleFunc("POST /api/accounts", s.mutation(s.handleAccountsCreate))
	mux.HandleFunc("PUT /api/accounts/{id}", s.mutation(s.handleAccountsUpdate))
	mux.HandleFunc("DELETE /api/accounts/{id}", s.mutation(s.handleAccountsDelete))
	mux.HandleFunc("POST /api/accounts/{id}/test", s.mutation(s.handleAccountsTest))
	mux.HandleFunc("GET /api/accounts/{id}/regions", s.protected(s.handleAccountRegions))
	mux.HandleFunc("GET /api/accounts/{id}/regions/cache", s.protected(s.handleAccountRegionsCache))
	mux.HandleFunc("POST /api/accounts/{id}/regions/cache", s.mutation(s.handleAccountRegionsCacheRefresh))
	mux.HandleFunc("POST /api/accounts/{id}/regions/enable", s.mutation(s.handleAccountRegionEnable))
	mux.HandleFunc("GET /api/ec2/vpcs", s.protected(s.handleVPCs))
	// AWS CLI 執行器：以儲存帳號憑證跑 aws 子進程，SSE 串流輸出。
	mux.HandleFunc("POST /api/aws-cli", s.mutation(s.handleAWSCLI))
	// 插件（伺服器端工具）狀態與一鍵安裝。
	mux.HandleFunc("GET /api/plugins", s.protected(s.handlePluginsList))
	mux.HandleFunc("POST /api/plugins/{plugin}/install", s.mutation(s.handlePluginInstall))
	mux.HandleFunc("GET /api/ec2/instances", s.protected(s.handleEC2InstancesList))
	mux.HandleFunc("GET /api/ec2/regions", s.protected(s.handleEC2RegionsList))
	mux.HandleFunc("GET /api/ec2/os-options", s.protected(s.handleEC2OSOptions))
	mux.HandleFunc("GET /api/lightsail/blueprints", s.protected(s.handleLightsailBlueprints))
	mux.HandleFunc("GET /api/lightsail/bundles", s.protected(s.handleLightsailBundles))
	mux.HandleFunc("GET /api/lightsail/regions", s.protected(s.handleLightsailRegions))
	mux.HandleFunc("POST /api/lightsail/deploy", s.mutation(s.handleLightsailDeploy))
	mux.HandleFunc("GET /api/lightsail/instances", s.protected(s.handleLightsailInstances))
	mux.HandleFunc("GET /api/wavelength/zones", s.protected(s.handleWavelengthZones))
	mux.HandleFunc("GET /api/wavelength/instance-types", s.protected(s.handleWavelengthInstanceTypes))
	mux.HandleFunc("GET /api/wavelength/subnets", s.protected(s.handleWavelengthSubnets))
	mux.HandleFunc("POST /api/wavelength/init", s.mutation(s.handleWavelengthInit))
	mux.HandleFunc("POST /api/wavelength/deploy", s.mutation(s.handleWavelengthDeploy))
	mux.HandleFunc("POST /api/wavelength/ec2-deploy", s.mutation(s.handleWavelengthDeploy))
	mux.HandleFunc("GET /api/wavelength/regions", s.protected(s.handleWavelengthRegions))
	mux.HandleFunc("GET /api/wavelength/vpcs", s.protected(s.handleWavelengthVPCs))
	mux.HandleFunc("GET /api/wavelength/os-options", s.protected(s.handleWavelengthOSOptions))
	mux.HandleFunc("GET /api/wavelength/instances", s.protected(s.handleWavelengthInstances))
	mux.HandleFunc("POST /api/wavelength/forwarder", s.mutation(s.handleWavelengthForwarder))
	mux.HandleFunc("GET /api/share-settings", s.protected(s.handleShareSettingsGet))
	mux.HandleFunc("PUT /api/share-settings", s.mutation(s.handleShareSettingsPut))
	mux.HandleFunc("POST /api/export", s.mutation(s.handleExport))
	mux.HandleFunc("POST /api/ec2/deploy", s.mutation(s.handleEC2Deploy))
	mux.HandleFunc("GET /api/ssh-keys", s.protected(s.handleSSHKeysList))
	mux.HandleFunc("POST /api/ssh-keys", s.mutation(s.handleSSHKeyCreate))
	mux.HandleFunc("DELETE /api/ssh-keys/{id}", s.mutation(s.handleSSHKeyDelete))
	mux.HandleFunc("GET /api/ec2/security-groups", s.protected(s.handleSecurityGroupsList))
	mux.HandleFunc("POST /api/ec2/security-groups", s.mutation(s.handleSecurityGroupCreate))
	mux.HandleFunc("DELETE /api/ec2/security-groups/{id}", s.mutation(s.handleSecurityGroupDelete))
	mux.HandleFunc("POST /api/ec2/security-groups/{id}/rules", s.mutation(s.handleSecurityGroupRuleCreate))
	mux.HandleFunc("PATCH /api/ec2/security-groups/{id}/rules", s.mutation(s.handleSecurityGroupRuleUpdate))
	mux.HandleFunc("DELETE /api/ec2/security-groups/{id}/rules", s.mutation(s.handleSecurityGroupRuleDelete))
	mux.HandleFunc("GET /api/network/vcns", s.protected(s.handleOCIVCNsList))
	mux.HandleFunc("DELETE /api/network/vcns/{id}", s.mutation(s.handleOCIVCNDelete))
	mux.HandleFunc("GET /api/network/subnets", s.protected(s.handleOCISubnetsList))
	mux.HandleFunc("DELETE /api/network/subnets/{id}", s.mutation(s.handleOCISubnetDelete))
	mux.HandleFunc("PUT /api/network/subnets/{id}", s.mutation(s.handleOCISubnetUpdate))
	mux.HandleFunc("GET /api/network/security-lists", s.protected(s.handleOCISecurityListsList))
	mux.HandleFunc("POST /api/network/security-lists", s.mutation(s.handleOCISecurityListCreate))
	mux.HandleFunc("PATCH /api/network/security-lists/{id}", s.mutation(s.handleOCISecurityListRename))
	mux.HandleFunc("DELETE /api/network/security-lists/{id}", s.mutation(s.handleOCISecurityListDelete))
	mux.HandleFunc("POST /api/network/security-lists/{id}/rules", s.mutation(s.handleOCISecurityRuleCreate))
	mux.HandleFunc("PATCH /api/network/security-lists/{id}/rules", s.mutation(s.handleOCISecurityRuleUpdate))
	mux.HandleFunc("DELETE /api/network/security-lists/{id}/rules", s.mutation(s.handleOCISecurityRuleDelete))
	mux.HandleFunc("GET /api/ec2/network-interfaces", s.protected(s.handleNetworkInterfacesList))
	mux.HandleFunc("PUT /api/ec2/network-interfaces/{id}/security-groups", s.mutation(s.handleNetworkInterfaceGroupsUpdate))
	mux.HandleFunc("GET /api/oci-accounts", s.protected(s.handleOCIAccountsList))
	mux.HandleFunc("GET /api/aliyun-accounts", s.protected(s.handleAliyunAccountsList))
	mux.HandleFunc("POST /api/aliyun-accounts", s.mutation(s.handleAliyunAccountCreate))
	mux.HandleFunc("PUT /api/aliyun-accounts/{id}", s.mutation(s.handleAliyunAccountUpdate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}", s.mutation(s.handleAliyunAccountDelete))
	// 阿里雲帳號：CDT 自檢／流量池／費用（health）、隱形扣費體檢（audit）、系統事件與實例運維。
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/health", s.protected(s.handleAliyunAccountHealth))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/cdt/open", s.mutation(s.handleAliyunOpenCDT))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/audit", s.protected(s.handleAliyunAccountAudit))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/events", s.protected(s.handleAliyunAccountEvents))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/start", s.mutation(s.handleAliyunInstanceStart))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/reboot", s.mutation(s.handleAliyunInstanceReboot))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/stop-mode", s.mutation(s.handleAliyunInstanceStopMode))
	mux.HandleFunc("PUT /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/bandwidth", s.mutation(s.handleAliyunInstanceBandwidth))
	// 阿里雲 ECS 生命週期（第二輪）
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/ecs/options", s.protected(s.handleAliyunECSOptions))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/ecs/available-zones", s.protected(s.handleAliyunECSAvailableZones))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/ecs/price", s.protected(s.handleAliyunECSPrice))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/ecs/instances", s.mutation(s.handleAliyunECSDeploy))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/instances/{region}/{instanceId}", s.mutation(s.handleAliyunECSInstanceDelete))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/spec", s.mutation(s.handleAliyunECSInstanceSpec))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/name", s.mutation(s.handleAliyunECSInstanceName))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/delete-protection", s.mutation(s.handleAliyunECSInstanceProtection))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/instances/{region}/{instanceId}/replace-system-disk", s.mutation(s.handleAliyunECSReplaceSystemDisk))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/keypairs", s.protected(s.handleAliyunECSKeyPairsList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/keypairs", s.mutation(s.handleAliyunECSKeyPairCreate))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/keypairs/import", s.mutation(s.handleAliyunECSKeyPairImport))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/keypairs/{name}", s.mutation(s.handleAliyunECSKeyPairDelete))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/keypairs/{name}/attach", s.mutation(func(w http.ResponseWriter, r *http.Request) { s.handleAliyunECSKeyPairInstances(w, r, true) }))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/keypairs/{name}/detach", s.mutation(func(w http.ResponseWriter, r *http.Request) { s.handleAliyunECSKeyPairInstances(w, r, false) }))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/images", s.protected(s.handleAliyunECSImagesList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/images", s.mutation(s.handleAliyunECSImageCreate))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/images/copy", s.mutation(s.handleAliyunECSImageCopy))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/images/{imageId}", s.mutation(s.handleAliyunECSImageDelete))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/snapshots", s.protected(s.handleAliyunECSSnapshotsList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/snapshots", s.mutation(s.handleAliyunECSSnapshotCreate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/snapshots/{snapId}", s.mutation(s.handleAliyunECSSnapshotDelete))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/disks/{diskId}", s.mutation(s.handleAliyunECSDiskDelete))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/disks/{diskId}/resize", s.mutation(s.handleAliyunECSDiskResize))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/disks/{diskId}/reset", s.mutation(s.handleAliyunECSDiskReset))
	// 阿里雲第三輪網路資源
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/eip", s.protected(s.handleAliyunEIPAttributes))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/bandwidth-packages", s.protected(s.handleAliyunBandwidthPackages))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/eip/swap", s.mutation(s.handleAliyunEIPSwap))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/eip/{allocationId}/bandwidth", s.mutation(s.handleAliyunEIPModifyBandwidth))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/security-groups", s.protected(s.handleAliyunSecurityGroupsList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/security-groups", s.mutation(s.handleAliyunSecurityGroupsCreate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/security-groups/{groupId}", s.mutation(s.handleAliyunSecurityGroupsDelete))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/security-groups/{groupId}/rules", s.protected(s.handleAliyunSecurityGroupRules))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/security-groups/{groupId}/rules", s.mutation(s.handleAliyunSecurityGroupRules))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/security-groups/{groupId}/rules", s.mutation(s.handleAliyunSecurityGroupRuleDelete))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/vpcs", s.protected(s.handleAliyunVPCsList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/vpcs", s.mutation(s.handleAliyunVPCCreate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/vpcs/{vpcId}", s.mutation(s.handleAliyunVPCDelete))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/vswitches", s.mutation(s.handleAliyunVSwitchCreate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/vswitches/{vswitchId}", s.mutation(s.handleAliyunVSwitchDelete))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/audit/cleanup", s.mutation(s.handleAliyunAuditCleanup))
	// 阿里雲第四輪編排與整合
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/orchestration/plan", s.mutation(s.handleAliyunOrchestrationPlan))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/probe", s.mutation(s.handleAliyunProbe))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/dns/update", s.mutation(s.handleAliyunDNSUpdate))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/notify/test", s.mutation(s.handleAliyunNotifyTest))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/ram/audit", s.protected(s.handleAliyunRAMAudit))
	// 阿里雲 SWAS 輕量應用伺服器（第二輪）
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/swas", s.protected(s.handleAliyunSWASList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/swas/{region}/{instanceId}/power", s.mutation(s.handleAliyunSWASPower))
	mux.HandleFunc("GET /api/aliyun-accounts/{id}/swas/{region}/{instanceId}/firewall", s.protected(s.handleAliyunSWASFirewallList))
	mux.HandleFunc("POST /api/aliyun-accounts/{id}/swas/{region}/{instanceId}/firewall", s.mutation(s.handleAliyunSWASFirewallCreate))
	mux.HandleFunc("DELETE /api/aliyun-accounts/{id}/swas/{region}/{instanceId}/firewall", s.mutation(s.handleAliyunSWASFirewallDelete))
	mux.HandleFunc("POST /api/oci-accounts", s.mutation(s.handleOCIAccountsCreate))
	mux.HandleFunc("PUT /api/oci-accounts/{id}", s.mutation(s.handleOCIAccountsUpdate))
	mux.HandleFunc("DELETE /api/oci-accounts/{id}", s.mutation(s.handleOCIAccountsDelete))
	mux.HandleFunc("POST /api/oci-accounts/{id}/test", s.mutation(s.handleOCIAccountsTest))
	mux.HandleFunc("GET /api/oci-accounts/{id}/regions", s.protected(s.handleOCIRegionsGet))
	mux.HandleFunc("POST /api/oci-accounts/{id}/regions", s.mutation(s.handleOCIRegionsRefresh))
	mux.HandleFunc("GET /api/machines", s.protected(s.handleMachinesList))
	mux.HandleFunc("POST /api/machines", s.mutation(s.handleMachinesCreate))
	mux.HandleFunc("DELETE /api/machines/{id}", s.mutation(s.handleMachinesDelete))
	mux.HandleFunc("POST /api/machines/{id}/action", s.mutation(s.handleMachinesAction))
	mux.HandleFunc("POST /api/machines/{id}/reboot-ip", s.mutation(s.handleMachineRebootIP))
	mux.HandleFunc("POST /api/machines/{id}/ipv6", s.mutation(s.handleMachineIPv6))
	mux.HandleFunc("POST /api/machines/{id}/rotate-ipv6", s.mutation(s.handleMachineRotateIPv6))
	mux.HandleFunc("GET /api/machines/{id}/firewall/rules", s.protected(s.handleFirewallRulesList))
	mux.HandleFunc("POST /api/machines/{id}/firewall", s.mutation(s.handleFirewallOpenAll))
	mux.HandleFunc("POST /api/machines/{id}/firewall/rules", s.mutation(s.handleFirewallRuleCreate))
	mux.HandleFunc("PATCH /api/machines/{id}/firewall/rules", s.mutation(s.handleFirewallRuleUpdate))
	mux.HandleFunc("DELETE /api/machines/{id}/firewall/rules", s.mutation(s.handleFirewallRuleDelete))
	mux.HandleFunc("GET /api/reserved-ips", s.protected(s.handleReservedIPsList))
	mux.HandleFunc("POST /api/reserved-ips", s.mutation(s.handleReservedIPCreate))
	mux.HandleFunc("PUT /api/reserved-ips/{id}", s.mutation(s.handleReservedIPUpdate))
	mux.HandleFunc("DELETE /api/reserved-ips/{id}", s.mutation(s.handleReservedIPDelete))
	mux.HandleFunc("GET /api/oci-accounts/{id}/vnics", s.protected(s.handleOCIVNICsList))
	mux.HandleFunc("GET /api/oci-accounts/{id}/traffic", s.protected(s.handleOCITraffic))
	mux.HandleFunc("GET /api/oci-accounts/{id}/traffic/summary", s.protected(s.handleOCITrafficSummary))
	mux.HandleFunc("GET /api/oci-accounts/{id}/cost", s.protected(s.handleOCICost))
	mux.HandleFunc("GET /api/oci-accounts/{id}/limits", s.protected(s.handleOCILimits))
	mux.HandleFunc("GET /api/oci-accounts/{id}/tenant", s.protected(s.handleOCITenant))
	mux.HandleFunc("GET /api/oci-accounts/{id}/iam/users", s.protected(s.handleOCIUsersList))
	mux.HandleFunc("POST /api/oci-accounts/{id}/iam/users", s.mutation(s.handleOCIUsersCreate))
	mux.HandleFunc("POST /api/oci-accounts/{id}/iam/users/{uid}/action", s.mutation(s.handleOCIUserAction))
	mux.HandleFunc("GET /api/oci-accounts/{id}/iam/settings", s.protected(s.handleOCIAMSettings))
	mux.HandleFunc("POST /api/oci-accounts/{id}/iam/settings/password-expiry", s.mutation(s.handleOCIPasswordExpirySet))
	mux.HandleFunc("POST /api/oci-accounts/{id}/iam/settings/notification-recipients", s.mutation(s.handleOCINotificationRecipientsSet))
	mux.HandleFunc("POST /api/oci-accounts/{id}/plan-type", s.mutation(s.handleOCIPlanType))
	mux.HandleFunc("GET /api/instances", s.protected(s.handleInstancesList))
	mux.HandleFunc("GET /api/instances/oci-cidrs", s.protected(s.handleOCICIDRs))
	mux.HandleFunc("GET /api/instances/create-options", s.protected(s.handleOCICreateOptions))
	mux.HandleFunc("GET /api/instances/create-options/images", s.protected(s.handleOCICreateImages))
	mux.HandleFunc("POST /api/instances/create", s.mutation(s.handleOCICreateInstance))
	mux.HandleFunc("POST /api/instances/network/init", s.mutation(s.handleOCINetworkInit))
	mux.HandleFunc("GET /api/boot-volumes", s.protected(s.handleBootVolumesList))
	mux.HandleFunc("PATCH /api/boot-volumes/{id}", s.mutation(s.handleBootVolumeUpdate))
	mux.HandleFunc("DELETE /api/boot-volumes/{id}", s.mutation(s.handleBootVolumeDelete))
	mux.HandleFunc("GET /api/instances/{id}", s.protected(s.handleInstanceGet))
	mux.HandleFunc("POST /api/instances/{id}/reboot-ip", s.mutation(s.handleInstanceRebootIP))
	mux.HandleFunc("POST /api/instances/{id}/dns", s.mutation(s.handleOCIInstanceDNS))
	mux.HandleFunc("POST /api/instances/{id}/ipv6", s.mutation(s.handleInstanceIPv6Enable))
	mux.HandleFunc("DELETE /api/instances/{id}/ipv6", s.mutation(s.handleInstanceIPv6Disable))
	mux.HandleFunc("POST /api/instances/{id}/rotate-ipv6", s.mutation(s.handleInstanceIPv6Rotate))
	mux.HandleFunc("POST /api/instances/{id}/firewall", s.mutation(s.handleInstanceFirewall))
	mux.HandleFunc("POST /api/instances/{id}/host-firewall", s.mutation(s.handleInstanceHostFirewall))
	mux.HandleFunc("POST /api/instances/{id}/root-password", s.mutation(s.handleInstanceRootPassword))
	mux.HandleFunc("GET /api/instances/{id}/alias", s.protected(s.handleInstanceAliasGet))
	mux.HandleFunc("PUT /api/instances/{id}/alias", s.mutation(s.handleInstanceAliasPut))
	mux.HandleFunc("PATCH /api/instances/{id}/name", s.mutation(s.handleInstanceNameUpdate))
	mux.HandleFunc("PATCH /api/instances/{id}/spec", s.mutation(s.handleInstanceSpecUpdate))
	mux.HandleFunc("DELETE /api/instances/{id}", s.mutation(s.handleInstanceDelete))
	mux.HandleFunc("POST /api/instances/{id}/action", s.mutation(s.handleInstanceAction))
	mux.HandleFunc("GET /api/logs", s.protected(s.handleLogs))

	// 系統資訊與版本更新（自架 binary + systemd）
	mux.HandleFunc("GET /api/system", s.protected(s.handleSystemInfo))
	mux.HandleFunc("GET /api/system/update", s.protected(s.handleSystemUpdateCheck))
	mux.HandleFunc("POST /api/system/update", s.mutation(s.handleSystemUpdateApply))
	mux.HandleFunc("POST /api/system/restart", s.mutation(s.handleSystemRestart))

	// 分享連結（管理需登入；公開端點 token 即憑證）
	mux.HandleFunc("GET /api/share-links", s.protected(s.handleShareLinksList))
	mux.HandleFunc("POST /api/share-links", s.mutation(s.handleShareLinkCreate))
	mux.HandleFunc("PATCH /api/share-links/{id}", s.mutation(s.handleShareLinkUpdate))
	mux.HandleFunc("DELETE /api/share-links/{id}", s.mutation(s.handleShareLinkDelete))
	mux.HandleFunc("GET /api/share/{token}/machines", s.handleShareMachines)
	mux.HandleFunc("POST /api/share/{token}/rotate", s.handleShareRotate)
	mux.HandleFunc("GET /api/share/{token}/job/{jobId}", s.handleShareJob)

	// 阿里雲守護（M2）：與 console 共用 session，資料在獨立 guard home。
	mux.HandleFunc("GET /api/guard/status", s.protected(s.handleGuardStatus))
	mux.HandleFunc("GET /api/guard/instances", s.protected(s.handleGuardInstances))
	mux.HandleFunc("POST /api/guard/instances", s.mutation(s.handleGuardInstanceCreate))
	mux.HandleFunc("PUT /api/guard/instances/{index}", s.mutation(s.handleGuardInstanceUpdate))
	mux.HandleFunc("DELETE /api/guard/instances/{index}", s.mutation(s.handleGuardInstanceDelete))
	mux.HandleFunc("POST /api/guard/instances/{index}/pause", s.mutation(s.handleGuardInstancePause))
	mux.HandleFunc("POST /api/guard/instances/{index}/schedule", s.mutation(s.handleGuardInstanceSchedule))
	mux.HandleFunc("POST /api/guard/instances/{index}/power", s.mutation(s.handleGuardInstancePower))
	mux.HandleFunc("POST /api/guard/run", s.mutation(s.handleGuardRun))
	mux.HandleFunc("GET /api/guard/logs", s.protected(s.handleGuardLogs))
	mux.HandleFunc("GET /api/guard/settings", s.protected(s.handleGuardSettingsGet))
	mux.HandleFunc("PUT /api/guard/settings", s.mutation(s.handleGuardSettingsPut))

	mux.HandleFunc("GET /", s.handleSPA)
	return s.ssoRedirect(mux)
}

// ssoRedirect 讓未登入的 Console 頁面直接跳轉至 IdP；API 與公開頁面不介入。
func (s *Server) ssoRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		if !s.requiresConsoleAuth(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if session, err := auth.LookupSession(s.deps.DB, auth.SessionToken(r), s.now()); err == nil && session != nil {
			next.ServeHTTP(w, r)
			return
		}
		if cfg, err := auth.LoadOIDCConfig(s.deps.DB, s.oidcEnv(), s.deps.Key); err != nil || cfg == nil {
			next.ServeHTTP(w, r)
			return
		}
		target := r.URL.RequestURI()
		http.Redirect(w, r, "/api/auth/oidc/start?next="+url.QueryEscape(target), http.StatusFound)
	})
}

func (s *Server) requiresConsoleAuth(path string) bool {
	if path == "" || path == "/" {
		return true
	}
	for _, prefix := range []string{
		"/api/", "/assets/", "/healthz", "/login", "/auth-error", "/logout",
		"/emergency", "/setup", "/401", "/403", "/404", "/500", "/503", "/share/",
	} {
		if strings.HasPrefix(path, prefix) {
			return false
		}
	}
	if strings.LastIndex(path, "/") >= 0 {
		last := path[strings.LastIndex(path, "/")+1:]
		if strings.Contains(last, ".") {
			return false
		}
	}
	return true
}

func (s *Server) now() time.Time { return s.deps.Now() }

func (s *Server) session(r *http.Request) *auth.Session {
	value := r.Context().Value(sessionKey{})
	session, _ := value.(*auth.Session)
	return session
}

func (s *Server) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, err := auth.LookupSession(s.deps.DB, auth.SessionToken(r), s.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "session 查詢失敗")
			return
		}
		if session == nil {
			writeError(w, http.StatusUnauthorized, "登入已過期，請重新登入")
			return
		}
		if session.AuthMethod != "emergency" && !s.ssoSessionAllowed(session) {
			writeError(w, http.StatusUnauthorized, "登入已失效，請重新登入")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, session)))
	}
}

func (s *Server) mutation(next http.HandlerFunc) http.HandlerFunc {
	return s.protected(func(w http.ResponseWriter, r *http.Request) {
		if err := auth.VerifyCSRF(r, s.session(r), true); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		next(w, r)
	})
}

func (s *Server) ssoSessionAllowed(session *auth.Session) bool {
	cfg, err := auth.LoadOIDCConfig(s.deps.DB, s.oidcEnv(), s.deps.Key)
	if err != nil || cfg == nil {
		return false
	}
	if cfg.OwnerEmail != "" && !strings.EqualFold(cfg.OwnerEmail, session.Email) {
		return false
	}
	if cfg.OwnerSub != "" && cfg.OwnerSub != session.Subject {
		return false
	}
	return true
}

func (s *Server) oidcEnv() auth.OIDCEnv {
	return auth.OIDCEnv{
		Issuer:       s.deps.Config.OIDC.Issuer,
		ClientID:     s.deps.Config.OIDC.ClientID,
		ClientSecret: s.deps.Config.OIDC.ClientSecret,
		OwnerEmail:   s.deps.Config.OIDC.OwnerEmail,
		RedirectURL:  s.deps.Config.OIDC.RedirectURL,
		Scopes:       s.deps.Config.OIDC.Scopes,
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "cloud-console"})
}

// handleSPA 服務 Vite 建置產物；未命中回 index.html（history fallback）。
func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "API 不存在")
		return
	}
	clean := path.Clean(r.URL.Path)
	if clean == "/" {
		clean = "/index.html"
	}
	data, err := web.Dist.ReadFile("dist" + clean)
	if err != nil {
		data, err = web.Dist.ReadFile("dist/index.html")
		if err != nil {
			http.Error(w, "面板資源缺失（web/dist 未建置）", http.StatusInternalServerError)
			return
		}
		clean = "/index.html"
	}
	contentType := mime.TypeByExtension(path.Ext(clean))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if clean == "/index.html" {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	_, _ = w.Write(data)
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := decoder.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("請求內容不是有效的 JSON")
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	var id int64
	if _, err := fmt.Sscanf(raw, "%d", &id); err != nil || id <= 0 {
		return 0, fmt.Errorf("ID 無效")
	}
	return id, nil
}

func logf(format string, args ...any) {
	log.Printf(format, args...)
}
