package aliyun

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestEIPAttributesAndSwap(t *testing.T) {
	var calls []string
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		calls = append(calls, req.Action)
		switch req.Action {
		case "DescribeEipAddresses":
			if req.Params["AllocationId"] == "eip-new" {
				return 200, `{"EipAddresses":{"EipAddress":[{"AllocationId":"eip-new","IpAddress":"198.51.100.20","Status":"InUse","InstanceId":"i-1","Bandwidth":10}]}}`
			}
			return 200, `{"EipAddresses":{"EipAddress":[{
				"AllocationId":"eip-old","IpAddress":"198.51.100.10","RegionId":"cn-hangzhou",
				"ZoneId":"cn-hangzhou-a","Name":"prod","Description":"web","Status":"InUse",
				"InstanceId":"i-1","InstanceType":"EcsInstance","InternetChargeType":"PayByTraffic",
				"ChargeType":"PostPaid","Bandwidth":10,"BandwidthPackageId":"cbp-1","Isp":"BGP",
				"DeletionProtection":false,"ResourceGroupId":"rg-1","AllocationTime":"2026-01-01T00:00:00Z"}]}}`
		case "DescribeCommonBandwidthPackages":
			return 200, `{"CommonBandwidthPackages":{"CommonBandwidthPackage":[{"CommonBandwidthPackageId":"cbp-1","Name":"shared","Bandwidth":50,"IpCount":2}]}}`
		case "AllocateEipAddress":
			return 200, `{"AllocationId":"eip-new","EipAddress":"198.51.100.20","Bandwidth":10}`
		case "AddCommonBandwidthPackageIp", "AssociateEipAddress", "RemoveCommonBandwidthPackageIp",
			"UnassociateEipAddress", "ReleaseEipAddress", "ModifyEipAddressAttribute":
			return 200, `{}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	attrs, err := account.DescribeEIPAttributes("cn-hangzhou", "eip-old")
	if err != nil || attrs.InstanceID != "i-1" || attrs.BandwidthMbps != 10 || attrs.BandwidthPackageID != "cbp-1" || attrs.ZoneID != "cn-hangzhou-a" {
		t.Fatalf("DescribeEIPAttributes: %v %+v", err, attrs)
	}
	packages, err := account.ListCommonBandwidthPackages("cn-hangzhou")
	if err != nil || len(packages) != 1 || packages[0].PackageID != "cbp-1" {
		t.Fatalf("ListCommonBandwidthPackages: %v %+v", err, packages)
	}
	if err := account.ModifyEIPAttribute("cn-hangzhou", "eip-new", 20, "prod"); err != nil {
		t.Fatal(err)
	}
	if err := account.ModifyEIPAttribute("cn-hangzhou", "eip-new", 0, ""); err == nil {
		t.Fatal("頻寬 0 應被拒絕")
	}

	var steps []string
	res, err := account.SwapEIP(context.Background(), EIPSwapOptions{
		Region: "cn-hangzhou", AllocationID: "eip-old", ReleaseOldOnSuccess: true,
		WaitInterval: time.Millisecond, WaitTimeout: time.Second,
		OnStep: func(s EIPSwapStep) { steps = append(steps, s.Step) },
	})
	if err != nil {
		t.Fatalf("SwapEIP: %v", err)
	}
	if res.NewAllocationID != "eip-new" || res.NewIPAddress != "198.51.100.20" || !res.OldIPReleased {
		t.Fatalf("SwapEIP 結果: %+v", res)
	}
	joined := strings.Join(steps, ",")
	if !strings.Contains(joined, "describe") || !strings.Contains(joined, "allocate") || !strings.Contains(joined, "associate") || !strings.Contains(joined, "release") {
		t.Fatalf("步驟不完整: %s", joined)
	}
	wantOrder := []string{"DescribeEipAddresses", "AddCommonBandwidthPackageIp", "AssociateEipAddress", "RemoveCommonBandwidthPackageIp", "UnassociateEipAddress", "ReleaseEipAddress"}
	last := -1
	for _, want := range wantOrder {
		idx := -1
		for i, call := range calls {
			if call == want && i > last {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("缺少或順序錯誤的 RPC %s: %v", want, calls)
		}
		last = idx
	}
	// KeepOldIP 模式不卸載舊 IP。
	calls = nil
	res, err = account.SwapEIP(context.Background(), EIPSwapOptions{
		Region: "cn-hangzhou", AllocationID: "eip-old", KeepOldIP: true,
		WaitInterval: time.Millisecond,
	})
	if err != nil || res.OldIPReleased || res.OldIPAllocationID != "eip-old" {
		t.Fatalf("KeepOldIP: %v %+v", err, res)
	}
	for _, call := range calls {
		if call == "UnassociateEipAddress" || call == "ReleaseEipAddress" {
			t.Fatalf("KeepOldIP 不應卸載或釋放舊 IP: %v", calls)
		}
	}
	_ = cloud
}

func TestEIPSwapAssociationFailureRollback(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "DescribeEipAddresses":
			if req.Params["AllocationId"] == "eip-new" {
				return 200, `{"EipAddresses":{"EipAddress":[{"AllocationId":"eip-new","Status":"Available"}]}}`
			}
			return 200, `{"EipAddresses":{"EipAddress":[{"AllocationId":"eip-old","IpAddress":"198.51.100.10","Status":"InUse","InstanceId":"i-1","Bandwidth":5}]}}`
		case "AllocateEipAddress":
			return 200, `{"AllocationId":"eip-new","EipAddress":"198.51.100.20"}`
		case "AssociateEipAddress":
			return 400, `{"Code":"InvalidInstanceId.NotFound"}`
		case "ReleaseEipAddress":
			return 200, `{}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	_, err := account.SwapEIP(context.Background(), EIPSwapOptions{Region: "cn-hangzhou", AllocationID: "eip-old"})
	if err == nil || !strings.Contains(err.Error(), "已清理新 EIP") {
		t.Fatalf("應回報清理與回退指引: %v", err)
	}
	actions := cloud.actions("vpc.cn-hangzhou.aliyuncs.com")
	var released bool
	for _, call := range actions {
		if call.Action == "ReleaseEipAddress" && call.Params["AllocationId"] == "eip-new" {
			released = true
		}
		if call.Action == "UnassociateEipAddress" {
			t.Fatal("綁定失敗時不可卸載舊 EIP")
		}
	}
	if !released {
		t.Fatalf("應釋放孤兒新 EIP: %+v", actions)
	}
}

func TestSecurityGroupAndVPCAPIs(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "DescribeSecurityGroups":
			return 200, `{"SecurityGroups":{"SecurityGroup":[{"SecurityGroupId":"sg-1","SecurityGroupName":"web","VpcId":"vpc-1"}]}}`
		case "CreateSecurityGroup":
			return 200, `{"SecurityGroupId":"sg-new"}`
		case "DeleteSecurityGroup", "RevokeSecurityGroupRule":
			return 200, `{}`
		case "DescribeSecurityGroupRules":
			return 200, `{"SecurityGroupRules":{"SecurityGroupRule":[{"SecurityGroupRuleId":"sgr-1","Direction":"ingress","IpProtocol":"tcp","PortRange":"22/22","SourceCidrIp":"0.0.0.0/0","Policy":"Accept"}]}}`
		case "AuthorizeSecurityGroupRule":
			return 200, `{"SecurityGroupRuleId":"sgr-new"}`
		case "DescribeVpcs":
			return 200, `{"Vpcs":{"Vpc":[{"VpcId":"vpc-1","VpcName":"main","CidrBlock":"10.0.0.0/16"}]}}`
		case "DescribeVSwitches":
			return 200, `{"VSwitches":{"VSwitch":[{"VSwitchId":"vsw-1","VpcId":"vpc-1","ZoneId":"cn-hangzhou-a","CidrBlock":"10.0.1.0/24"}]}}`
		case "CreateVpc":
			return 200, `{"VpcId":"vpc-new"}`
		case "DeleteVpc", "DeleteVSwitch":
			return 200, `{}`
		case "CreateVSwitch":
			return 200, `{"VSwitchId":"vsw-new"}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	groups, err := account.ListSecurityGroups("cn-hangzhou", "vpc-1")
	if err != nil || len(groups) != 1 || groups[0].SecurityGroupID != "sg-1" {
		t.Fatalf("ListSecurityGroups: %v %+v", err, groups)
	}
	sgID, err := account.CreateSecurityGroup("cn-hangzhou", "web-sg", "web", "vpc-1", "")
	if err != nil || sgID != "sg-new" {
		t.Fatalf("CreateSecurityGroup: %v %q", err, sgID)
	}
	rules, err := account.ListSecurityGroupRules("cn-hangzhou", "sg-1")
	if err != nil || len(rules) != 1 || rules[0].PortRange != "22/22" {
		t.Fatalf("ListSecurityGroupRules: %v %+v", err, rules)
	}
	ruleID, err := account.AuthorizeSecurityGroupRule("cn-hangzhou", "sg-1", SecurityGroupRule{
		Direction: "ingress", IPProtocol: "tcp", PortRange: "443", SourceCidrIp: "1.2.3.4",
		Description: "https",
	})
	if err != nil || ruleID != "sgr-new" {
		t.Fatalf("AuthorizeSecurityGroupRule: %v %q", err, ruleID)
	}
	if err := account.RevokeSecurityGroupRule("cn-hangzhou", "sg-1", "sgr-new"); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteSecurityGroup("cn-hangzhou", "sg-new"); err != nil {
		t.Fatal(err)
	}
	vpcs, err := account.ListVPCs("cn-hangzhou")
	if err != nil || len(vpcs) != 1 || vpcs[0].CIDRBlock != "10.0.0.0/16" {
		t.Fatalf("ListVPCs: %v %+v", err, vpcs)
	}
	switches, err := account.ListVSwitches("cn-hangzhou", "vpc-1")
	if err != nil || len(switches) != 1 || switches[0].VSwitchID != "vsw-1" {
		t.Fatalf("ListVSwitches: %v %+v", err, switches)
	}
	vpcID, err := account.CreateVPC("cn-hangzhou", "new-vpc", "10.1.0.0/16", "", "vpc-fixed")
	if err != nil || vpcID != "vpc-new" {
		t.Fatalf("CreateVPC: %v %q", err, vpcID)
	}
	vswID, err := account.CreateVSwitch("cn-hangzhou", "vpc-new", "cn-hangzhou-a", "new-vsw", "10.1.1.0/24", "", "vsw-fixed")
	if err != nil || vswID != "vsw-new" {
		t.Fatalf("CreateVSwitch: %v %q", err, vswID)
	}
	if err := account.DeleteVSwitch("cn-hangzhou", "vsw-new"); err != nil {
		t.Fatal(err)
	}
	if err := account.DeleteVPC("cn-hangzhou", "vpc-new"); err != nil {
		t.Fatal(err)
	}
	if _, err := account.CreateVPC("cn-hangzhou", "bad", "not-a-cidr", "", ""); err == nil {
		t.Fatal("應拒絕非法 CIDR")
	}
	if _, err := account.AuthorizeSecurityGroupRule("cn-hangzhou", "sg-1", SecurityGroupRule{
		Direction: "ingress", IPProtocol: "tcp", PortRange: "99999", SourceCidrIp: "0.0.0.0/0",
	}); err == nil {
		t.Fatal("應拒絕非法端口")
	}
	calls := cloud.actions("vpc.cn-hangzhou.aliyuncs.com")
	for _, call := range calls {
		if call.Action == "CreateVpc" && call.Params["ClientToken"] != "vpc-fixed" {
			t.Fatalf("ClientToken 未保留: %+v", call.Params)
		}
	}
	ecsCalls := cloud.actions("ecs.cn-hangzhou.aliyuncs.com")
	for _, call := range ecsCalls {
		if call.Action == "AuthorizeSecurityGroupRule" && (call.Params["SourceCidrIp"] != "1.2.3.4/32" || call.Params["PortRange"] != "443/443") {
			t.Fatalf("規則正規化不符: %+v", call.Params)
		}
	}
}
