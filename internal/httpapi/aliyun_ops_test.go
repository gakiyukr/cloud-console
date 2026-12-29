package httpapi

// 阿里雲帳號健康／體檢／實例運維的端點測試（全部走 fakeAliyun，不碰真實雲端 API）。

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/config"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type fakeAliyun struct {
	cdtEnabled    bool
	cdtKnown      bool
	cdtOrderID    string
	regions       []string
	instances     map[string][]aliyun.Instance
	eips          map[string][]aliyun.EIP
	disks         map[string][]aliyun.Disk
	snapshots     map[string][]aliyun.Snapshot
	events        map[string][]aliyun.InstanceEvent
	traffic       []aliyun.CDTRegionTraffic
	balance       aliyun.AccountBalance
	bill          aliyun.BillOverview
	coupons       []aliyun.CashCoupon
	packages      []aliyun.ResourcePackage
	rates         map[string]float64
	ops           []string
	stopModeError error
}

func newFakeAliyun() *fakeAliyun {
	return &fakeAliyun{
		cdtEnabled: false, cdtKnown: true,
		regions:   []string{"cn-hangzhou", "ap-southeast-1"},
		instances: map[string][]aliyun.Instance{},
		eips:      map[string][]aliyun.EIP{},
		disks:     map[string][]aliyun.Disk{},
		snapshots: map[string][]aliyun.Snapshot{},
		events:    map[string][]aliyun.InstanceEvent{},
		rates:     map[string]float64{},
	}
}

func (f *fakeAliyun) ListRegions() ([]string, error) { return f.regions, nil }
func (f *fakeAliyun) ListInstances(region string) ([]aliyun.Instance, error) {
	return f.instances[region], nil
}
func (f *fakeAliyun) StartInstance(region, instanceID string) error {
	f.ops = append(f.ops, "StartInstance:"+region+":"+instanceID)
	return nil
}
func (f *fakeAliyun) DescribeInstance(region, instanceID string) (aliyun.Instance, error) {
	for _, inst := range f.instances[region] {
		if inst.InstanceID == instanceID {
			return inst, nil
		}
	}
	return aliyun.Instance{InstanceID: instanceID, Region: region}, nil
}
func (f *fakeAliyun) ListEIPs(region, status string) ([]aliyun.EIP, error) {
	out := make([]aliyun.EIP, 0, len(f.eips[region]))
	for _, eip := range f.eips[region] {
		if eip.Region == region || eip.Region == "" {
			out = append(out, eip)
		}
	}
	return out, nil
}
func (f *fakeAliyun) ListDisks(region, status string) ([]aliyun.Disk, error) {
	return f.disks[region], nil
}
func (f *fakeAliyun) ListSnapshots(region, status string) ([]aliyun.Snapshot, error) {
	return f.snapshots[region], nil
}
func (f *fakeAliyun) ListInstanceHistoryEvents(region string) ([]aliyun.InstanceEvent, error) {
	return f.events[region], nil
}
func (f *fakeAliyun) InstancesOutboundMbps(region string, targets []aliyun.CMSTarget, now time.Time) (map[string]float64, error) {
	return f.rates, nil
}
func (f *fakeAliyun) GetCDTServiceStatus() aliyun.CDTServiceStatus {
	enabled := f.cdtEnabled
	return aliyun.CDTServiceStatus{Enabled: enabled, Known: f.cdtKnown, CrossBorder: &enabled}
}
func (f *fakeAliyun) ListCDTTrafficBreakdown() ([]aliyun.CDTRegionTraffic, error) {
	return f.traffic, nil
}
func (f *fakeAliyun) OpenCDTService() (string, error) {
	f.ops = append(f.ops, "OpenCDTService")
	if f.cdtOrderID == "" {
		return "order-1", nil
	}
	return f.cdtOrderID, nil
}
func (f *fakeAliyun) RebootInstance(region, instanceID string, forceStop bool) error {
	f.ops = append(f.ops, fmt.Sprintf("RebootInstance:%s:%s:%t", region, instanceID, forceStop))
	return nil
}
func (f *fakeAliyun) StopInstanceWithMode(region, instanceID, mode string, forceStop bool) error {
	f.ops = append(f.ops, fmt.Sprintf("StopInstanceWithMode:%s:%s:%s", region, instanceID, mode))
	return f.stopModeError
}
func (f *fakeAliyun) ModifyBandwidth(region, instanceID string, mbps int) error {
	f.ops = append(f.ops, fmt.Sprintf("ModifyBandwidth:%s:%s:%d", region, instanceID, mbps))
	return nil
}
func (f *fakeAliyun) QueryAccountBalance() (aliyun.AccountBalance, error) {
	return f.balance, nil
}
func (f *fakeAliyun) QueryBillOverview(billingCycle string) (aliyun.BillOverview, error) {
	overview := f.bill
	overview.BillingCycle = billingCycle
	// 與真實 QueryBillOverview 一致：依明細加總應付金額。
	if len(overview.Items) > 0 {
		var total float64
		for _, item := range overview.Items {
			total += item.Amount
		}
		overview.Total = total
	}
	return overview, nil
}
func (f *fakeAliyun) QueryCashCoupons() ([]aliyun.CashCoupon, error) {
	return f.coupons, nil
}
func (f *fakeAliyun) QueryResourcePackageInstances() ([]aliyun.ResourcePackage, error) {
	return f.packages, nil
}

func (f *fakeAliyun) ListECSZones(region string) ([]aliyun.ECSZone, error) {
	return []aliyun.ECSZone{{ZoneID: region + "-a"}}, nil
}
func (f *fakeAliyun) ListECSInstanceTypes(types []string) ([]aliyun.ECSInstanceType, error) {
	out := make([]aliyun.ECSInstanceType, 0, len(types))
	for _, t := range types {
		out = append(out, aliyun.ECSInstanceType{InstanceTypeID: t, CPU: 2, MemoryGB: 2})
	}
	return out, nil
}
func (f *fakeAliyun) ListECSAvailableZones(region, instanceType, spotStrategy, diskCategory string) ([]aliyun.ECSZone, error) {
	return []aliyun.ECSZone{{ZoneID: region + "-a"}}, nil
}
func (f *fakeAliyun) ListECSImages(region, owner string) ([]aliyun.ECSImage, error) {
	return []aliyun.ECSImage{{ImageID: "m-" + owner, OSName: "Ubuntu 22.04"}}, nil
}
func (f *fakeAliyun) ListECSKeyPairs(region string) ([]aliyun.ECSKeyPair, error) {
	return []aliyun.ECSKeyPair{{KeyPairName: "kp-1"}}, nil
}
func (f *fakeAliyun) DescribeECSPrice(region, instanceType, zoneID, imageID, diskCategory string, diskSize, bandwidth int, spotStrategy string) (aliyun.ECSPrice, error) {
	return aliyun.ECSPrice{Currency: "CNY", TradePrice: 0.5}, nil
}
func (f *fakeAliyun) CreateECSInstance(in aliyun.RunInstancesInput) (aliyun.RunInstancesResult, error) {
	f.ops = append(f.ops, "CreateECSInstance:"+in.Region+":"+in.InstanceType)
	return aliyun.RunInstancesResult{InstanceID: "i-created", PublicIP: "1.2.3.4"}, nil
}
func (f *fakeAliyun) WaitForInstanceRunning(ctx context.Context, region, instanceID string, timeout time.Duration) error {
	f.ops = append(f.ops, "WaitForInstanceRunning:"+region+":"+instanceID)
	return nil
}
func (f *fakeAliyun) DeleteECSInstance(region, instanceID string, force bool) error {
	f.ops = append(f.ops, fmt.Sprintf("DeleteECSInstance:%s:%s:%t", region, instanceID, force))
	return nil
}
func (f *fakeAliyun) ModifyECSInstanceSpec(region, instanceID, instanceType string, bandwidth *int, clientToken string) error {
	f.ops = append(f.ops, "ModifyECSInstanceSpec:"+region+":"+instanceID)
	return nil
}
func (f *fakeAliyun) ModifyECSInstanceAttribute(region, instanceID, name, description string, deletionProtection *bool) error {
	f.ops = append(f.ops, "ModifyECSInstanceAttribute:"+region+":"+instanceID+":"+name)
	return nil
}
func (f *fakeAliyun) CreateECSKeyPair(region, name string) (aliyun.CreateECSKeyPairResult, error) {
	f.ops = append(f.ops, "CreateECSKeyPair:"+name)
	return aliyun.CreateECSKeyPairResult{KeyPairName: name, PrivateKeyBody: "-----BEGIN PRIVATE KEY-----\nTEST"}, nil
}
func (f *fakeAliyun) ImportECSKeyPair(region, name, publicKey string) error {
	f.ops = append(f.ops, "ImportECSKeyPair:"+name)
	return nil
}
func (f *fakeAliyun) AttachECSKeyPair(region, name string, instanceIDs []string) (aliyun.KeyPairBatchResult, error) {
	f.ops = append(f.ops, "AttachECSKeyPair:"+name)
	return aliyun.KeyPairBatchResult{}, nil
}
func (f *fakeAliyun) DetachECSKeyPair(region, name string, instanceIDs []string) (aliyun.KeyPairBatchResult, error) {
	f.ops = append(f.ops, "DetachECSKeyPair:"+name)
	return aliyun.KeyPairBatchResult{}, nil
}
func (f *fakeAliyun) DeleteECSKeyPairs(region string, names []string) error {
	f.ops = append(f.ops, "DeleteECSKeyPairs:"+strings.Join(names, ","))
	return nil
}
func (f *fakeAliyun) CreateECSImage(region, instanceID, snapshotID, name, description, clientToken string) (aliyun.CreateECSImageResult, error) {
	f.ops = append(f.ops, "CreateECSImage:"+region)
	return aliyun.CreateECSImageResult{ImageID: "m-new"}, nil
}
func (f *fakeAliyun) CopyECSImage(region, imageID, destRegion, destName, clientToken string) (aliyun.CreateECSImageResult, error) {
	f.ops = append(f.ops, "CopyECSImage:"+destRegion)
	return aliyun.CreateECSImageResult{ImageID: "m-copied"}, nil
}
func (f *fakeAliyun) DeleteECSImage(region, imageID string, force bool) error {
	f.ops = append(f.ops, "DeleteECSImage:"+imageID)
	return nil
}
func (f *fakeAliyun) CreateECSSnapshot(region, diskID, name, description, clientToken string, retentionDays int) (string, error) {
	f.ops = append(f.ops, "CreateECSSnapshot:"+diskID)
	return "s-new", nil
}
func (f *fakeAliyun) DeleteECSSnapshot(region, snapshotID string) error {
	f.ops = append(f.ops, "DeleteECSSnapshot:"+snapshotID)
	return nil
}
func (f *fakeAliyun) DeleteECSDisk(region, diskID string) error {
	f.ops = append(f.ops, "DeleteECSDisk:"+diskID)
	return nil
}
func (f *fakeAliyun) ResizeECSDisk(region, diskID string, newSize int, diskType, clientToken string) (string, error) {
	f.ops = append(f.ops, fmt.Sprintf("ResizeECSDisk:%s:%d", diskID, newSize))
	return "order-1", nil
}
func (f *fakeAliyun) ResetECSDisk(region, diskID, snapshotID string) error {
	f.ops = append(f.ops, "ResetECSDisk:"+diskID+":"+snapshotID)
	return nil
}
func (f *fakeAliyun) ReplaceECSSystemDisk(in aliyun.ReplaceECSSystemDiskInput) (string, error) {
	f.ops = append(f.ops, "ReplaceECSSystemDisk:"+in.InstanceID)
	return "d-new", nil
}
func (f *fakeAliyun) ListSWASRegions() ([]aliyun.SWASRegion, error) {
	return []aliyun.SWASRegion{{RegionID: "cn-hangzhou"}, {RegionID: "ap-southeast-1"}}, nil
}
func (f *fakeAliyun) ListSWASInstances(region string) ([]aliyun.SWASInstance, error) {
	return []aliyun.SWASInstance{{Region: region, InstanceID: "swas-1", InstanceName: "blog", Status: "Running", CPU: 2}}, nil
}
func (f *fakeAliyun) ListSWASTrafficPackages(region string, instanceIDs []string) ([]aliyun.SWASTrafficPackage, error) {
	return []aliyun.SWASTrafficPackage{{InstanceID: "swas-1", TrafficUsedGB: 1, TrafficPackageTotalGB: 10, UsedPercent: 10}}, nil
}
func (f *fakeAliyun) SWASPower(region, instanceID, action string) error {
	f.ops = append(f.ops, "SWASPower:"+region+":"+instanceID+":"+action)
	return nil
}
func (f *fakeAliyun) ListSWASFirewallRules(region, instanceID string) ([]aliyun.SWASFirewallRule, error) {
	return []aliyun.SWASFirewallRule{{RuleID: "fw-1", RuleProtocol: "TCP", Port: "80/80"}}, nil
}
func (f *fakeAliyun) CreateSWASFirewallRules(region, instanceID string, rules []aliyun.SWASFirewallRule, clientToken string) ([]string, error) {
	f.ops = append(f.ops, "CreateSWASFirewallRules:"+instanceID)
	return []string{"fw-2"}, nil
}
func (f *fakeAliyun) DeleteSWASFirewallRule(region, instanceID, ruleID, clientToken string) error {
	f.ops = append(f.ops, "DeleteSWASFirewallRule:"+ruleID)
	return nil
}
func (f *fakeAliyun) DescribeEIPAttributes(region, allocationID string) (aliyun.EIPAttributes, error) {
	return aliyun.EIPAttributes{
		AllocationID: allocationID, IPAddress: "198.51.100.10", RegionID: region,
		Status: "InUse", InstanceID: "i-1", InstanceType: "EcsInstance",
		InternetChargeType: "PayByTraffic", ChargeType: "PostPaid", BandwidthMbps: 10,
		BandwidthPackageID: "cbp-1",
	}, nil
}
func (f *fakeAliyun) ListCommonBandwidthPackages(region string) ([]aliyun.CommonBandwidthPackage, error) {
	return []aliyun.CommonBandwidthPackage{{PackageID: "cbp-1", Name: "shared", Bandwidth: 50, IpCount: 1}}, nil
}
func (f *fakeAliyun) AllocateEIP(region string, attrs aliyun.EIPAttributes, clientToken string) (aliyun.EIPAttributes, error) {
	f.ops = append(f.ops, "AllocateEIP:"+region)
	attrs.AllocationID = "eip-new"
	attrs.IPAddress = "198.51.100.20"
	return attrs, nil
}
func (f *fakeAliyun) ModifyEIPAttribute(region, allocationID string, bandwidth int, name string) error {
	f.ops = append(f.ops, fmt.Sprintf("ModifyEIPAttribute:%s:%d", allocationID, bandwidth))
	return nil
}
func (f *fakeAliyun) AssociateEIP(region, allocationID, instanceID, instanceType string) error {
	f.ops = append(f.ops, "AssociateEIP:"+allocationID)
	return nil
}
func (f *fakeAliyun) UnassociateEIP(region, allocationID string, force bool) error {
	f.ops = append(f.ops, "UnassociateEIP:"+allocationID)
	return nil
}
func (f *fakeAliyun) ReleaseEIP(region, allocationID, bandwidthPackageID string) error {
	f.ops = append(f.ops, "ReleaseEIP:"+allocationID)
	return nil
}
func (f *fakeAliyun) SwapEIP(ctx context.Context, opts aliyun.EIPSwapOptions) (aliyun.EIPSwapResult, error) {
	f.ops = append(f.ops, "SwapEIP:"+opts.AllocationID)
	if opts.OnStep != nil {
		opts.OnStep(aliyun.EIPSwapStep{Step: "describe", Message: "已讀取屬性", Done: true})
		opts.OnStep(aliyun.EIPSwapStep{Step: "allocate", Message: "已配置新 EIP", Done: true})
		opts.OnStep(aliyun.EIPSwapStep{Step: "associate", Message: "已綁定", Done: true})
	}
	return aliyun.EIPSwapResult{
		OldAllocationID: opts.AllocationID, OldIPAddress: "198.51.100.10",
		NewAllocationID: "eip-new", NewIPAddress: "198.51.100.20",
		OldIPReleased: !opts.KeepOldIP, OldIPAllocationID: opts.AllocationID,
		Steps: []aliyun.EIPSwapStep{{Step: "describe", Done: true}, {Step: "allocate", Done: true}, {Step: "associate", Done: true}},
	}, nil
}
func (f *fakeAliyun) ListSecurityGroups(region, vpcID string) ([]aliyun.SecurityGroup, error) {
	return []aliyun.SecurityGroup{{Region: region, SecurityGroupID: "sg-1", SecurityGroupName: "web", VPCID: "vpc-1"}}, nil
}
func (f *fakeAliyun) CreateSecurityGroup(region, name, description, vpcID, groupType string) (string, error) {
	f.ops = append(f.ops, "CreateSecurityGroup:"+name)
	return "sg-new", nil
}
func (f *fakeAliyun) DeleteSecurityGroup(region, groupID string) error {
	f.ops = append(f.ops, "DeleteSecurityGroup:"+groupID)
	return nil
}
func (f *fakeAliyun) ListSecurityGroupRules(region, groupID string) ([]aliyun.SecurityGroupRule, error) {
	return []aliyun.SecurityGroupRule{{RuleID: "sgr-1", Direction: "ingress", IPProtocol: "tcp", PortRange: "22/22", SourceCidrIp: "0.0.0.0/0", Policy: "Accept"}}, nil
}
func (f *fakeAliyun) AuthorizeSecurityGroupRule(region, groupID string, rule aliyun.SecurityGroupRule) (string, error) {
	f.ops = append(f.ops, "AuthorizeSecurityGroupRule:"+groupID)
	return "sgr-new", nil
}
func (f *fakeAliyun) RevokeSecurityGroupRule(region, groupID, ruleID string) error {
	f.ops = append(f.ops, "RevokeSecurityGroupRule:"+ruleID)
	return nil
}
func (f *fakeAliyun) ListVPCs(region string) ([]aliyun.VPC, error) {
	return []aliyun.VPC{{Region: region, VPCID: "vpc-1", Name: "main", CIDRBlock: "10.0.0.0/16"}}, nil
}
func (f *fakeAliyun) ListVSwitches(region, vpcID string) ([]aliyun.VSwitch, error) {
	return []aliyun.VSwitch{{Region: region, VSwitchID: "vsw-1", VPCID: "vpc-1", ZoneID: "cn-hangzhou-a", CIDRBlock: "10.0.1.0/24"}}, nil
}
func (f *fakeAliyun) CreateVPC(region, name, cidrBlock, description, clientToken string) (string, error) {
	f.ops = append(f.ops, "CreateVPC:"+name)
	return "vpc-new", nil
}
func (f *fakeAliyun) DeleteVPC(region, vpcID string) error {
	f.ops = append(f.ops, "DeleteVPC:"+vpcID)
	return nil
}
func (f *fakeAliyun) CreateVSwitch(region, vpcID, zoneID, name, cidrBlock, description, clientToken string) (string, error) {
	f.ops = append(f.ops, "CreateVSwitch:"+name)
	return "vsw-new", nil
}
func (f *fakeAliyun) DeleteVSwitch(region, vswitchID string) error {
	f.ops = append(f.ops, "DeleteVSwitch:"+vswitchID)
	return nil
}

// aliyunOpsFixture 建立暫存 DB + guardhome + 一組阿里雲帳號與登入 client。
type aliyunOpsFixture struct {
	conn   *sql.DB
	client *client
	fake   *fakeAliyun
	home   string
}

func newAliyunOpsFixture(t *testing.T, fake *fakeAliyun) *aliyunOpsFixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "aliyun-ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	home := t.TempDir()
	guardPaths := guardconfig.Paths{
		Config: filepath.Join(home, "config.json"),
		State:  filepath.Join(home, "state.json"),
	}
	now := time.Unix(1_700_000_000, 0)
	key := bytes.Repeat([]byte{7}, 32)
	handler := New(Deps{
		DB: conn, Config: config.Config{Addr: ":0", DBPath: "unused", BaseURL: "http://example.com"},
		Key: key, Now: func() time.Time { return now }, GuardPaths: guardPaths,
		AliyunFactory: func(account store.AliyunAccount) (AliyunClient, error) { return fake, nil },
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c := &client{t: t, base: server.URL, server: server}
	token, _, err := auth.CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	resp := c.do("POST", "/api/auth/emergency", map[string]string{"token": token}, false)
	if resp.StatusCode != 200 {
		t.Fatalf("登入失敗: %d", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case auth.SessionCookie:
			c.cookie = cookie.Name + "=" + cookie.Value
		case auth.CSRFCookie:
			c.csrf = cookie.Value
		}
	}
	ciphertext, iv, err := appcrypto.Encrypt(key, []byte("secret"), appcrypto.AliyunAAD)
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.CreateAliyunAccount(conn, "aliyun-test", "AKTEST", ciphertext, iv, "cret", "cn-hangzhou", "international", true)
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != 1 {
		t.Fatalf("帳號 ID 應為 1: %d", account.ID)
	}
	return &aliyunOpsFixture{conn: conn, client: c, fake: fake, home: home}
}

func TestAliyunAccountHealth(t *testing.T) {
	fake := newFakeAliyun()
	fake.cdtEnabled = false
	fake.balance = aliyun.AccountBalance{Amount: 12.34, Currency: "USD"}
	fake.bill = aliyun.BillOverview{
		Currency: "USD", RoundDownDiscount: 0.01,
		Items: []aliyun.BillItem{{ProductCode: "ecs", ProductName: "ECS", Amount: 0.43, Currency: "USD"}},
	}
	fake.traffic = []aliyun.CDTRegionTraffic{
		{Region: "cn-hangzhou", Bytes: 10 << 30, Products: []aliyun.CDTProductTraffic{{Product: "ecs", Bytes: 10 << 30}}},
		{Region: "ap-southeast-1", Bytes: 50 << 30, Products: []aliyun.CDTProductTraffic{{Product: "eip", Bytes: 50 << 30}}},
	}
	f := newAliyunOpsFixture(t, fake)

	// 未登入 → 401。
	unauth := &client{t: t, base: f.client.base, server: f.client.server}
	resp := unauth.do("GET", "/api/aliyun-accounts/1/health", nil, false)
	if resp.StatusCode != 401 {
		t.Fatalf("未登入應 401，got %d", resp.StatusCode)
	}
	readBody(t, resp)

	resp = f.client.do("GET", "/api/aliyun-accounts/1/health", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("健康查詢失敗: %d %v", resp.StatusCode, body)
	}
	cdt, _ := body["cdt"].(map[string]any)
	if cdt["enabled"] != false || cdt["known"] != true {
		t.Fatalf("CDT 狀態不正確: %v", cdt)
	}
	traffic, _ := body["traffic"].(map[string]any)
	pools, _ := traffic["pools"].([]any)
	if len(pools) != 2 {
		t.Fatalf("應有兩個流量池: %v", pools)
	}
	mainland, _ := pools[0].(map[string]any)
	overseas, _ := pools[1].(map[string]any)
	if mainland["quotaGb"] != float64(20) || mainland["usedGb"] != float64(10) || mainland["remainGb"] != float64(10) {
		t.Fatalf("中國內地池計算錯誤: %v", mainland)
	}
	if overseas["quotaGb"] != float64(200) || overseas["usedGb"] != float64(50) || overseas["remainGb"] != float64(150) {
		t.Fatalf("非內地池計算錯誤: %v", overseas)
	}
	balance, _ := body["balance"].(map[string]any)
	if balance["amount"] != 12.34 || balance["currency"] != "USD" {
		t.Fatalf("餘額不正確: %v", balance)
	}
	bill, _ := body["bill"].(map[string]any)
	if bill["total"] != 0.43 || bill["roundDownDiscount"] != 0.01 {
		t.Fatalf("帳單不正確: %v", bill)
	}
	// 快取命中：第二次不應再打 API（fake 未計數，但至少回相同結果）。
	resp = f.client.do("GET", "/api/aliyun-accounts/1/health", nil, true)
	body2 := readBody(t, resp)
	if body2["checkedAt"] != body["checkedAt"] {
		t.Fatal("短時間內兩次查詢應命中快取")
	}
	// 強制刷新：checkedAt 由固定 Now 提供，確認不報錯即可。
	resp = f.client.do("GET", "/api/aliyun-accounts/1/health?refresh=1", nil, true)
	if resp.StatusCode != 200 {
		t.Fatalf("強制刷新失敗: %d", resp.StatusCode)
	}
	readBody(t, resp)
}

func TestAliyunOpenCDT(t *testing.T) {
	fake := newFakeAliyun()
	fake.cdtOrderID = "order-42"
	f := newAliyunOpsFixture(t, fake)
	// 未帶 CSRF → 403。
	unauth := &client{t: t, base: f.client.base, server: f.client.server, cookie: f.client.cookie}
	resp := unauth.do("POST", "/api/aliyun-accounts/1/cdt/open", map[string]any{}, true)
	if resp.StatusCode != 403 {
		t.Fatalf("缺 CSRF 應 403，got %d", resp.StatusCode)
	}
	readBody(t, resp)

	resp = f.client.do("POST", "/api/aliyun-accounts/1/cdt/open", map[string]any{}, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || body["orderId"] != "order-42" {
		t.Fatalf("開通 CDT 失敗: %d %v", resp.StatusCode, body)
	}
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "aliyun_open_cdt", Limit: 10})
	if err != nil || len(logs) != 1 || logs[0].Status != "success" {
		t.Fatalf("應記錄 1 筆成功日誌: %+v %v", logs, err)
	}
}

func TestAliyunAuditSixRisks(t *testing.T) {
	fake := newFakeAliyun()
	fake.cdtEnabled = false
	fake.instances["cn-hangzhou"] = []aliyun.Instance{
		// (a) 未開 CDT + Running + PayByTraffic + 公網 → high
		{InstanceID: "i-trap", Name: "trap", Region: "cn-hangzhou", Status: "Running",
			InternetChargeType: "PayByTraffic", PublicIP: "203.0.113.1"},
		// (b) Running + PayByBandwidth ≥5 → medium
		{InstanceID: "i-bw", Name: "bw", Region: "cn-hangzhou", Status: "Running",
			InternetChargeType: "PayByBandwidth", BandwidthMbps: 10},
		// (c) Stopped + KeepCharging + 按量 → low
		{InstanceID: "i-keep", Name: "keep", Region: "cn-hangzhou", Status: "Stopped",
			StoppedMode: "KeepCharging", InstanceChargeType: "PostPaid"},
	}
	fake.eips["cn-hangzhou"] = []aliyun.EIP{
		{AllocationID: "eip-idle", IPAddress: "203.0.113.9", Region: "cn-hangzhou", Status: "Available"},
		{AllocationID: "eip-bound", IPAddress: "203.0.113.10", Region: "cn-hangzhou", Status: "InUse", AssociatedInstanceID: "i-trap"},
	}
	fake.disks["cn-hangzhou"] = []aliyun.Disk{
		{DiskID: "d-loose", Status: "Available", SizeGB: 40, Portable: true},
		{DiskID: "d-used", Status: "InUse", InstanceID: "i-trap", SizeGB: 20},
	}
	fake.snapshots["cn-hangzhou"] = []aliyun.Snapshot{
		{SnapshotID: "s-old", Status: "accomplished", Usage: "none", SizeGB: 40},
		{SnapshotID: "s-image", Status: "accomplished", Usage: "image_disk", SizeGB: 20},
	}
	fake.rates["i-trap"] = 12.5
	f := newAliyunOpsFixture(t, fake)

	resp := f.client.do("GET", "/api/aliyun-accounts/1/audit", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("體檢失敗: %d %v", resp.StatusCode, body)
	}
	items, _ := body["items"].([]any)
	types := map[string]bool{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		types[fmt.Sprint(item["type"])] = true
	}
	for _, want := range []string{
		"non_cdt_traffic", "pay_by_bandwidth", "keep_charging_stopped",
		"idle_eip", "unattached_disk", "old_snapshot",
	} {
		if !types[want] {
			t.Fatalf("體檢未檢出 %s，實際：%v", want, types)
		}
	}
	if len(items) != 6 {
		t.Fatalf("應恰好 6 項風險，got %d: %v", len(items), items)
	}
	// 完全成功時 skipped/errors 必須序列化為 [] 而非 null，否則前端 .length 會丟 TypeError。
	if _, ok := body["skipped"].([]any); !ok {
		t.Fatalf("skipped 應為空陣列而非 null: %#v", body["skipped"])
	}
	if _, ok := body["errors"].([]any); !ok {
		t.Fatalf("errors 應為空陣列而非 null: %#v", body["errors"])
	}
	instances, _ := body["instances"].([]any)
	if len(instances) != 3 {
		t.Fatalf("應列出 3 台實例: %v", instances)
	}
	summary, _ := body["summary"].(map[string]any)
	// high=1(non_cdt_traffic)、medium=3(pay_by_bandwidth+idle_eip+unattached_disk)、low=2(keep_charging_stopped+old_snapshot)
	if summary["high"] != float64(1) || summary["medium"] != float64(3) || summary["low"] != float64(2) {
		t.Fatalf("風險摘要不符: %v", summary)
	}
}

func TestAliyunInstanceOpsAndGuardPause(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	// 寫一個受守護管理的實例到 guard config。
	cfg := guardconfig.Default()
	cfg["users"] = []any{map[string]any{
		"name": "test-guard", "instance_id": "i-managed", "region": "cn-hangzhou",
		"account_id": float64(1), "ak": "AKTEST", "sk": "secret", "paused": false,
	}}
	if err := guardconfig.Save(guardPathsForTest(f.home).Config, cfg); err != nil {
		t.Fatal(err)
	}
	// 省錢停機 → 自動暫停守護監控。
	resp := f.client.do("POST", "/api/aliyun-accounts/1/instances/cn-hangzhou/i-managed/stop-mode",
		map[string]any{"mode": "StopCharging"}, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 || body["monitorPaused"] != true {
		t.Fatalf("停機模式失敗或未暫停守護: %d %v", resp.StatusCode, body)
	}
	saved, err := guardconfig.Load(guardPathsForTest(f.home).Config)
	if err != nil {
		t.Fatal(err)
	}
	users := guardconfig.Users(saved)
	if len(users) != 1 || users[0]["paused"] != true {
		t.Fatalf("守護實例應被暫停: %+v", users)
	}
	// StopCharging 不被支援 → 409，且不可靜默退回。
	fake.stopModeError = &aliyun.StopModeError{Mode: "StopCharging", Code: "OperationDenied", Message: "not supported", Unsupported: true}
	resp = f.client.do("POST", "/api/aliyun-accounts/1/instances/cn-hangzhou/i-managed/stop-mode",
		map[string]any{"mode": "StopCharging"}, true)
	if resp.StatusCode != 409 {
		t.Fatalf("不支援 StopCharging 應 409，got %d", resp.StatusCode)
	}
	readBody(t, resp)

	// 調整頻寬：0 與 >100 应 400，10 应 200。
	for _, mbps := range []int{0, 101} {
		resp = f.client.do("PUT", "/api/aliyun-accounts/1/instances/cn-hangzhou/i-managed/bandwidth",
			map[string]any{"mbps": mbps}, true)
		if resp.StatusCode != 400 {
			t.Fatalf("頻寬 %d 應 400，got %d", mbps, resp.StatusCode)
		}
		readBody(t, resp)
	}
	resp = f.client.do("PUT", "/api/aliyun-accounts/1/instances/cn-hangzhou/i-managed/bandwidth",
		map[string]any{"mbps": 10}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("頻寬 10 應 200，got %d", resp.StatusCode)
	}
	readBody(t, resp)

	// 重開（帶 forceStop）。
	resp = f.client.do("POST", "/api/aliyun-accounts/1/instances/cn-hangzhou/i-managed/reboot",
		map[string]any{"forceStop": true}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("重開失敗: %d", resp.StatusCode)
	}
	readBody(t, resp)
	joined := strings.Join(fake.ops, "\n")
	if !strings.Contains(joined, "ModifyBandwidth:cn-hangzhou:i-managed:10") ||
		!strings.Contains(joined, "RebootInstance:cn-hangzhou:i-managed:true") {
		t.Fatalf("操作未送達 provider: %v", fake.ops)
	}
	logs, err := store.ListOperationLogs(f.conn, store.LogFilter{Action: "aliyun_bandwidth", Limit: 10})
	if err != nil || len(logs) != 1 || !strings.Contains(*logs[0].Detail, `"mbps":10`) {
		t.Fatalf("應記錄頻寬操作日誌: %+v %v", logs, err)
	}
}

func TestAliyunAccountEvents(t *testing.T) {
	fake := newFakeAliyun()
	fake.events["ap-southeast-1"] = []aliyun.InstanceEvent{{
		InstanceID: "i-1", EventID: "e-1", Type: "SystemMaintenance.Reboot",
		CycleStatus: "Scheduled", NotBefore: "2026-12-30T02:00:00Z",
	}}
	f := newAliyunOpsFixture(t, fake)
	resp := f.client.do("GET", "/api/aliyun-accounts/1/events", nil, true)
	body := readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("事件查詢失敗: %d %v", resp.StatusCode, body)
	}
	events, _ := body["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("應有 1 筆系統事件: %v", events)
	}
	item, _ := events[0].(map[string]any)
	if item["cycleStatus"] != "Scheduled" || item["region"] != "ap-southeast-1" {
		t.Fatalf("事件內容不符: %v", item)
	}
}

func guardPathsForTest(home string) guardconfig.Paths {
	return guardconfig.Paths{Config: filepath.Join(home, "config.json"), State: filepath.Join(home, "state.json")}
}
