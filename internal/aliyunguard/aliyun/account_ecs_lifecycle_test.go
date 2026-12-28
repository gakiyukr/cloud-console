package aliyun

import (
	"context"
	"strings"
	"testing"
)

func TestECSLifecycleOptions(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "DescribeZones":
			return 200, `{"Zones":{"Zone":[{"ZoneId":"cn-hangzhou-a","LocalName":"可用區 A"},{"ZoneId":"cn-hangzhou-b"}]}}`
		case "DescribeInstanceTypes":
			return 200, `{"InstanceTypes":{"InstanceType":[{"InstanceTypeId":"ecs.t6-c1m1.large","CpuCountCore":2,"MemorySizeGiB":2.0,"CpuArchitecture":"X86"}]}}`
		case "DescribeAvailableResource":
			if req.Params["StatusCategory"] != "" || req.Params["DestinationResource"] == "" {
				return 400, `{"Code":"InvalidParameter"}`
			}
			return 200, `{"AvailableZones":{"AvailableZone":[
				{"ZoneId":"cn-hangzhou-a","Status":"Available","StatusCategory":"available"},
				{"ZoneId":"cn-hangzhou-b","Status":"SoldOut","StatusCategory":"soldout"}]}}`
		case "DescribeImages":
			if req.Params["ImageOwnerAlias"] == "self" {
				return 200, `{"Images":{"Image":[{"ImageId":"m-self","ImageName":"my-img","Status":"Available"}]}}`
			}
			return 200, `{"Images":{"Image":[{"ImageId":"m-sys","OSName":"Ubuntu 22.04","ImageName":"ubuntu_22_04_x64"}]}}`
		case "DescribeKeyPairs":
			return 200, `{"KeyPairs":{"KeyPair":[{"KeyPairName":"kp-1","KeyPairFingerPrint":"fp"}]}}`
		case "DescribePrice":
			return 200, `{"PriceInfo":{"Price":{"Currency":"CNY","OriginalPrice":0.5,"DiscountPrice":0.4,"TradePrice":0.3}}}`
		}
		return 400, `{"Code":"InvalidAction","Message":"unexpected"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	zones, err := account.ListECSZones("cn-hangzhou")
	if err != nil || len(zones) != 2 || zones[0].ZoneID != "cn-hangzhou-a" {
		t.Fatalf("ListECSZones: %v %+v", err, zones)
	}
	types, err := account.ListECSInstanceTypes([]string{"ecs.t6-c1m1.large"})
	if err != nil || len(types) != 1 || types[0].CPU != 2 || types[0].CpuArchitecture != "X86" {
		t.Fatalf("ListECSInstanceTypes: %v %+v", err, types)
	}
	typesReq := cloud.actions("ecs.aliyuncs.com")[0]
	if _, hasRegion := typesReq.Params["RegionId"]; hasRegion || typesReq.Params["InstanceTypes.1"] != "ecs.t6-c1m1.large" {
		t.Fatalf("DescribeInstanceTypes 參數錯誤: %+v", typesReq.Params)
	}
	avail, err := account.ListECSAvailableZones("cn-hangzhou", "ecs.t6-c1m1.large", "NoSpot", "cloud_essd")
	if err != nil || len(avail) != 1 || avail[0].ZoneID != "cn-hangzhou-a" {
		t.Fatalf("ListECSAvailableZones: %v %+v", err, avail)
	}
	sys, err := account.ListECSImages("cn-hangzhou", "system")
	if err != nil || len(sys) != 1 || sys[0].OSName != "Ubuntu 22.04" {
		t.Fatalf("ListECSImages system: %v %+v", err, sys)
	}
	self, err := account.ListECSImages("cn-hangzhou", "self")
	if err != nil || len(self) != 1 || self[0].ImageID != "m-self" {
		t.Fatalf("ListECSImages self: %v %+v", err, self)
	}
	keys, err := account.ListECSKeyPairs("cn-hangzhou")
	if err != nil || len(keys) != 1 || keys[0].KeyPairName != "kp-1" {
		t.Fatalf("ListECSKeyPairs: %v %+v", err, keys)
	}
	price, err := account.DescribeECSPrice("cn-hangzhou", "ecs.t6-c1m1.large", "cn-hangzhou-a", "m-sys", "cloud_essd", 40, 5, "NoSpot")
	if err != nil || price.TradePrice != 0.3 || price.Currency != "CNY" {
		t.Fatalf("DescribeECSPrice: %v %+v", err, price)
	}
	if _, err := account.ListECSZones("CN-hangzhou/../bad"); err == nil {
		t.Fatal("應拒絕非法地域")
	}
}

func TestECSRunInstancesAndOps(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "RunInstances":
			if req.Params["ClientToken"] == "ecs-error" {
				return 400, `{"Code":"InvalidParameter","Message":"S3cretPass1!"}`
			}
			return 200, `{"InstanceId":"i-abc123","PublicIpAddress":{"IpAddress":["1.2.3.4"]}}`
		case "DescribeInstances":
			return 200, `{"Instances":{"Instance":[{"InstanceId":"i-abc123","Status":"Running"}]}}`
		case "DeleteInstance", "ModifyInstanceSpec", "ModifyInstanceAttribute":
			return 200, `{}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	in := RunInstancesInput{
		Region: "cn-hangzhou", ZoneID: "cn-hangzhou-a", InstanceType: "ecs.t6-c1m1.large",
		ImageID: "m-sys", VSwitchID: "vsw-1", SecurityGroupID: "sg-1",
		Password: "S3cretPass1!", SystemDiskCategory: "cloud_essd", SystemDiskSize: 40,
		InternetMaxBandwidthOut: 5, ClientToken: "ecs-fixed",
	}
	in.ClientToken = "ecs-fixed"
	if _, err := account.CreateECSInstance(in); err != nil {
		t.Fatal(err)
	}
	// 同一 ClientToken 重試時後端回傳含密碼明文的錯誤，必須被脫敏。
	in.ClientToken = "ecs-error"
	if _, err := account.CreateECSInstance(in); err == nil || !strings.Contains(err.Error(), "***") || strings.Contains(err.Error(), "S3cretPass1!") {
		t.Fatalf("錯誤應脫敏密碼: %v", err)
	}
	in.ClientToken = "ecs-fixed"
	if err := account.WaitForInstanceRunning(context.Background(), "cn-hangzhou", "i-abc123", 10_000_000_000); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteECSInstance("cn-hangzhou", "i-abc123", true); err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := account.ModifyECSInstanceSpec("cn-hangzhou", "i-abc123", "", &zero, ""); err != nil {
		t.Fatal(err)
	}
	if err := account.ModifyECSInstanceSpec("cn-hangzhou", "i-abc123", "ecs.t6-c1m2.large", &zero, ""); err == nil {
		t.Fatal("InstanceType 與頻寬應二選一")
	}
	protect := true
	if err := account.ModifyECSInstanceAttribute("cn-hangzhou", "i-abc123", "web-1", "", &protect); err != nil {
		t.Fatal(err)
	}
	runCalls := cloud.actions("ecs.cn-hangzhou.aliyuncs.com")
	var found bool
	for _, call := range runCalls {
		if call.Action == "RunInstances" && call.Params["ClientToken"] == "ecs-fixed" {
			found = true
			if call.Params["SystemDisk.PerformanceLevel"] != "PL0" {
				t.Fatalf("RunInstances 參數不符: %+v", call.Params)
			}
			if _, leaked := call.Query["Password"]; leaked || call.Body["Password"] != "S3cretPass1!" {
				t.Fatalf("密碼應只在 POST body: query=%+v body=%+v", call.Query, call.Body)
			}
		}
		if call.Action == "ModifyInstanceAttribute" && (call.Params["StoppedMode"] != "" || call.Params["DeletionProtection"] != "true") {
			t.Fatalf("ModifyInstanceAttribute 參數不符: %+v", call.Params)
		}
	}
	if !found {
		t.Fatal("未記錄 RunInstances")
	}
	// DryRun 在 handler 之前攔截，不送 RPC。
	if _, err := (NewAccount("ak", "sk", SiteChina)).CreateECSInstance(RunInstancesInput{Region: "cn-hangzhou", DryRun: true}); err == nil || !strings.Contains(err.Error(), "DRY_RUN") {
		t.Fatalf("DryRun 未攔截: %v", err)
	}
}

func TestECSKeyPairsImagesAndDisks(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "CreateKeyPair":
			return 200, `{"KeyPairName":"kp-new","KeyPairFingerPrint":"fp","PrivateKeyBody":"-----BEGIN RSA PRIVATE KEY-----\nsecret"}`
		case "ImportKeyPair":
			if req.Body["PublicKeyBody"] != "ssh-rsa AAA" {
				return 400, `{"Code":"InvalidParameter"}`
			}
			return 200, `{}`
		case "AttachKeyPair", "DetachKeyPair":
			return 200, `{"FailCount":0,"Results":{"Result":[{"Success":true,"InstanceId":"i-1"}]}}`
		case "DeleteKeyPairs":
			return 200, `{}`
		case "CreateImage", "CopyImage":
			return 200, `{"ImageId":"m-new"}`
		case "DeleteImage", "DeleteSnapshot", "DeleteDisk", "ResetDisk":
			return 200, `{}`
		case "CreateSnapshot":
			return 200, `{"SnapshotId":"s-new"}`
		case "ResizeDisk":
			return 200, `{"OrderId":"order-1"}`
		case "ReplaceSystemDisk":
			if req.Body["Password"] != "S3cretPass1!" {
				return 400, `{"Code":"InvalidParameter"}`
			}
			return 200, `{"DiskId":"d-new"}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	kp, err := account.CreateECSKeyPair("cn-hangzhou", "kp-new")
	if err != nil || kp.PrivateKeyBody == "" || kp.KeyPairName != "kp-new" {
		t.Fatalf("CreateECSKeyPair: %v %+v", err, kp)
	}
	if err := account.ImportECSKeyPair("cn-hangzhou", "kp-new", "ssh-rsa AAA"); err != nil {
		t.Fatal(err)
	}
	if _, err := account.AttachECSKeyPair("cn-hangzhou", "kp-new", []string{"i-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.DetachECSKeyPair("cn-hangzhou", "kp-new", []string{"i-1"}); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteECSKeyPairs("cn-hangzhou", []string{"kp-new"}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.CreateECSImage("cn-hangzhou", "i-1", "", "img-1", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := account.CopyECSImage("cn-hangzhou", "m-new", "ap-southeast-1", "img-copy", ""); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteECSImage("cn-hangzhou", "m-new", true); err != nil {
		t.Fatal(err)
	}
	snapID, err := account.CreateECSSnapshot("cn-hangzhou", "d-1", "snap-1", "", "snap-fixed", 7)
	if err != nil || snapID != "s-new" {
		t.Fatalf("CreateECSSnapshot: %v %q", err, snapID)
	}
	if err := account.ResetECSDisk("cn-hangzhou", "d-1", "s-new"); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteECSSnapshot("cn-hangzhou", "s-new"); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteECSDisk("cn-hangzhou", "d-1"); err != nil {
		t.Fatal(err)
	}
	order, err := account.ResizeECSDisk("cn-hangzhou", "d-1", 100, "online", "rdisk-fixed")
	if err != nil || order != "order-1" {
		t.Fatalf("ResizeECSDisk: %v %q", err, order)
	}
	diskID, err := account.ReplaceECSSystemDisk(ReplaceECSSystemDiskInput{
		Region: "cn-hangzhou", InstanceID: "i-1", ImageID: "m-sys", Password: "S3cretPass1!",
	})
	if err != nil || diskID != "d-new" {
		t.Fatalf("ReplaceECSSystemDisk: %v %q", err, diskID)
	}
	attach := cloud.actions("ecs.cn-hangzhou.aliyuncs.com")
	for _, call := range attach {
		if call.Action == "AttachKeyPair" && call.Params["InstanceIds"] != `["i-1"]` {
			t.Fatalf("AttachKeyPair InstanceIds: %+v", call.Params)
		}
		if call.Action == "CreateSnapshot" && call.Params["ClientToken"] != "snap-fixed" {
			t.Fatalf("CreateSnapshot ClientToken: %+v", call.Params)
		}
	}
}
