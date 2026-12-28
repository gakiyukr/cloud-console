package aliyun

import "testing"

func TestSWASInstancesTrafficAndFirewall(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "ListRegions":
			return 200, `{"Regions":{"Region":[{"RegionId":"cn-hangzhou","LocalName":"華東 1"}]}}`
		case "ListInstances":
			return 200, `{"TotalCount":1,"Instances":{"Instance":[{
				"InstanceId":"swas-1","InstanceName":"blog","Status":"Running",
				"PublicIpAddress":"1.2.3.4","InnerIpAddress":"10.0.0.1",
				"PlanId":"plan-1","ChargeType":"PostPaid","BusinessStatus":"Normal",
				"ResourceSpec":{"Cpu":2,"Memory":2048,"DiskSize":60,"Bandwidth":5,"Flow":1000}}]}}`
		case "ListInstancesTrafficPackages":
			return 200, `{"InstanceTrafficPackageUsages":{"InstanceTrafficPackageUsage":[
				{"InstanceId":"swas-1","TrafficUsed":1073741824,"TrafficPackageTotal":10737418240,
				 "TrafficPackageRemaining":9663676416,"TrafficOverflow":false}]}}`
		case "StartInstance", "StopInstance", "RebootInstance":
			return 200, `{}`
		case "ListFirewallRules":
			return 200, `{"TotalCount":1,"FirewallRules":{"FirewallRule":[
				{"RuleId":"fw-1","RuleProtocol":"TCP","Port":"80/80","SourceCidrIp":"0.0.0.0/0","Policy":"Accept","Remark":"http"}]}}`
		case "CreateFirewallRules":
			return 200, `{"FirewallRuleIds":["fw-2"]}`
		case "CreateFirewallRule":
			return 200, `{"FirewallId":"fw-3"}`
		case "DeleteFirewallRule":
			return 200, `{}`
		}
		return 400, `{"Code":"InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	regions, err := account.ListSWASRegions()
	if err != nil || len(regions) != 1 || regions[0].RegionID != "cn-hangzhou" {
		t.Fatalf("ListSWASRegions: %v %+v", err, regions)
	}
	instances, err := account.ListSWASInstances("cn-hangzhou")
	if err != nil || len(instances) != 1 || instances[0].CPU != 2 || instances[0].MemoryGB != 2048 || instances[0].PublicIP != "1.2.3.4" {
		t.Fatalf("ListSWASInstances: %v %+v", err, instances)
	}
	packages, err := account.ListSWASTrafficPackages("cn-hangzhou", []string{"swas-1"})
	if err != nil || len(packages) != 1 || packages[0].TrafficUsedGB != 1 || packages[0].TrafficPackageTotalGB != 10 || packages[0].UsedPercent != 10 {
		t.Fatalf("ListSWASTrafficPackages: %v %+v", err, packages)
	}
	for _, action := range []string{"start", "stop", "reboot"} {
		if err := account.SWASPower("cn-hangzhou", "swas-1", action); err != nil {
			t.Fatalf("SWASPower %s: %v", action, err)
		}
	}
	if err := account.SWASPower("cn-hangzhou", "swas-1", "explode"); err == nil {
		t.Fatal("應拒絕未知電源操作")
	}
	rules, err := account.ListSWASFirewallRules("cn-hangzhou", "swas-1")
	if err != nil || len(rules) != 1 || rules[0].Port != "80/80" {
		t.Fatalf("ListSWASFirewallRules: %v %+v", err, rules)
	}
	ids, err := account.CreateSWASFirewallRules("cn-hangzhou", "swas-1", []SWASFirewallRule{
		{RuleProtocol: "TCP", Port: "443", SourceCidrIp: "1.2.3.4", Remark: "https"},
	}, "")
	if err != nil || len(ids) != 1 || ids[0] != "fw-2" {
		t.Fatalf("CreateSWASFirewallRules CIDR: %v %+v", err, ids)
	}
	ids, err = account.CreateSWASFirewallRules("cn-hangzhou", "swas-1", []SWASFirewallRule{
		{RuleProtocol: "ICMP"},
	}, "")
	if err != nil || len(ids) != 1 || ids[0] != "fw-3" {
		t.Fatalf("CreateSWASFirewallRule open: %v %+v", err, ids)
	}
	if err := account.DeleteSWASFirewallRule("cn-hangzhou", "swas-1", "fw-2", ""); err != nil {
		t.Fatal(err)
	}
	calls := cloud.actions("swas.cn-hangzhou.aliyuncs.com")
	for _, call := range calls {
		if call.Version != swasVersion {
			t.Fatalf("SWAS 版本不符: %s", call.Version)
		}
		if call.Action == "CreateFirewallRules" && call.Params["FirewallRules"] != `[{"Port":"443/443","Remark":"https","RuleProtocol":"TCP","SourceCidrIp":"1.2.3.4/32"}]` {
			t.Fatalf("FirewallRules 正規化不符: %+v", call.Params)
		}
		if call.Action == "CreateFirewallRule" && call.Params["Port"] != "-1/-1" {
			t.Fatalf("ICMP 端口不符: %+v", call.Params)
		}
	}
	if _, err := account.CreateSWASFirewallRules("cn-hangzhou", "swas-1", []SWASFirewallRule{
		{RuleProtocol: "TCP", Port: "80", SourceCidrIp: "not-a-cidr"},
	}, ""); err == nil {
		t.Fatal("應拒絕非法 CIDR")
	}
}
