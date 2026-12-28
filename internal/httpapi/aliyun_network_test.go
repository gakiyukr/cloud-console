package httpapi

import (
	"strings"
	"testing"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
)

func TestAliyunNetworkEndpoints(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	c := f.client
	const base = "/api/aliyun-accounts/1"

	resp := call(c, "GET", base+"/eip?region=cn-hangzhou&allocationId=eip-old", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "198.51.100.10") {
		t.Fatalf("eip attrs: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", base+"/bandwidth-packages?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "cbp-1") {
		t.Fatalf("bandwidth packages: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/eip/eip-old/bandwidth", map[string]any{"region": "cn-hangzhou", "bandwidth": 20})
	if resp.StatusCode != 200 {
		t.Fatalf("eip bandwidth: %d %s", resp.StatusCode, respBody(resp))
	}
	// 未確認時拒絕無損更換
	resp = call(c, "POST", base+"/eip/swap", map[string]any{"region": "cn-hangzhou", "allocationId": "eip-old"})
	if resp.StatusCode != 409 {
		t.Fatalf("eip swap 確認閘門: %d", resp.StatusCode)
	}
	resp = call(c, "POST", base+"/eip/swap", map[string]any{
		"region": "cn-hangzhou", "allocationId": "eip-old", "confirmLossless": true, "keepOldIp": true,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("eip swap: %d %s", resp.StatusCode, respBody(resp))
	}
	if body := respBody(resp); !strings.Contains(body, "event: result") || !strings.Contains(body, "eip-new") {
		t.Fatalf("eip swap SSE: %s", body)
	}

	// 安全群組與規則
	resp = call(c, "GET", base+"/security-groups?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "sg-1") {
		t.Fatalf("sg list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/security-groups", map[string]any{"region": "cn-hangzhou", "name": "web", "vpcId": "vpc-1"})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "sg-new") {
		t.Fatalf("sg create: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", base+"/security-groups/sg-1/rules?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "sgr-1") {
		t.Fatalf("sg rules: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/security-groups/sg-1/rules", map[string]any{
		"region":           "cn-hangzhou",
		"rule":             map[string]any{"direction": "ingress", "ipProtocol": "tcp", "portRange": "22", "sourceCidrIp": "1.2.3.4"},
		"jitDurationHours": 3,
	})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "sgr-new") {
		t.Fatalf("sg rule add JIT: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/security-groups/sg-1/rules", map[string]any{
		"region": "cn-hangzhou", "rule": map[string]any{"direction": "ingress"}, "jitDurationHours": 5,
	})
	if resp.StatusCode != 400 {
		t.Fatalf("非法 JIT 時長應拒絕: %d", resp.StatusCode)
	}
	resp = call(c, "DELETE", base+"/security-groups/sg-1/rules?region=cn-hangzhou&ruleId=sgr-new", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("sg rule delete: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "DELETE", base+"/security-groups/sg-new?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("sg delete: %d %s", resp.StatusCode, respBody(resp))
	}

	// VPC / vSwitch
	resp = call(c, "GET", base+"/vpcs?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "vsw-1") {
		t.Fatalf("vpcs list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/vpcs", map[string]any{
		"region": "cn-hangzhou", "name": "new-vpc", "cidrBlock": "10.1.0.0/16",
		"vSwitch": map[string]any{"zoneId": "cn-hangzhou-a", "name": "new-vsw", "cidrBlock": "10.1.1.0/24"},
	})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "vsw-new") {
		t.Fatalf("vpc+vswitch create: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/vswitches", map[string]any{
		"region": "cn-hangzhou", "vpcId": "vpc-new", "zoneId": "cn-hangzhou-a", "cidrBlock": "10.1.2.0/24",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("vswitch create: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "DELETE", base+"/vswitches/vsw-new?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("vswitch delete: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "DELETE", base+"/vpcs/vpc-new?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("vpc delete: %d %s", resp.StatusCode, respBody(resp))
	}
}

func TestAliyunAuditCleanupSafeguards(t *testing.T) {
	fake := newFakeAliyun()
	fake.eips["cn-hangzhou"] = []aliyun.EIP{
		{AllocationID: "eip-idle", IPAddress: "203.0.113.9", Region: "cn-hangzhou", Status: "Available"},
		{AllocationID: "eip-bound", IPAddress: "203.0.113.10", Region: "cn-hangzhou", Status: "InUse", AssociatedInstanceID: "i-trap"},
	}
	fake.disks["cn-hangzhou"] = []aliyun.Disk{{DiskID: "d-loose", Status: "Available", SizeGB: 40, Portable: true}}
	fake.snapshots["cn-hangzhou"] = []aliyun.Snapshot{{SnapshotID: "s-old", Status: "accomplished", Usage: "none", SizeGB: 40}}
	f := newAliyunOpsFixture(t, fake)
	c := f.client
	const base = "/api/aliyun-accounts/1"
	const cleanup = base + "/audit/cleanup"

	// 未二次確認一律 409
	resp := call(c, "POST", cleanup, map[string]any{"type": "idle_eip", "region": "cn-hangzhou", "resourceId": "eip-1"})
	if resp.StatusCode != 409 {
		t.Fatalf("確認閘門: %d", resp.StatusCode)
	}
	// 未體檢時雲碟／快照不可清理
	resp = call(c, "POST", cleanup, map[string]any{"type": "unattached_disk", "region": "cn-hangzhou", "resourceId": "d-1", "confirm": true})
	if resp.StatusCode != 409 {
		t.Fatalf("應要求先體檢: %d %s", resp.StatusCode, respBody(resp))
	}
	// 先跑體檢建立快取
	resp = call(c, "GET", base+"/audit", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("audit: %d %s", resp.StatusCode, respBody(resp))
	}
	// 不在體檢清單中的資源不得清理
	resp = call(c, "POST", cleanup, map[string]any{"type": "old_snapshot", "region": "ap-southeast-1", "resourceId": "s-unknown", "confirm": true})
	if resp.StatusCode != 409 {
		t.Fatalf("跨地域／未知資源應拒絕: %d %s", resp.StatusCode, respBody(resp))
	}
	// EIP 歸屬由 ListEIPs 校驗；綁定中的 EIP 不得清理
	resp = call(c, "POST", cleanup, map[string]any{"type": "idle_eip", "region": "cn-hangzhou", "resourceId": "eip-bound", "confirm": true})
	if resp.StatusCode != 409 {
		t.Fatalf("綁定中的 EIP 應拒絕: %d", resp.StatusCode)
	}
	resp = call(c, "POST", cleanup, map[string]any{"type": "idle_eip", "region": "cn-hangzhou", "resourceId": "eip-idle", "confirm": true})
	if resp.StatusCode != 200 || !strings.Contains(strings.Join(fake.ops, ","), "ReleaseEIP") {
		t.Fatalf("清理 EIP: %d %s ops=%+v", resp.StatusCode, respBody(resp), fake.ops)
	}
}
