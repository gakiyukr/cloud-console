package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
)

func respBody(resp *http.Response) string {
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return string(raw)
}

func respMap(resp *http.Response) map[string]any {
	var out map[string]any
	_ = json.Unmarshal([]byte(respBody(resp)), &out)
	return out
}

// c.do 的最後參數是 withAuth；下列精簡封裝一律帶登入態。
func call(c *client, method, path string, body any) *http.Response {
	return c.do(method, path, body, true)
}

func TestAliyunECSLifecycleEndpoints(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	c := f.client
	const base = "/api/aliyun-accounts/1"

	// 建機選項與價格
	resp := call(c, "GET", base+"/ecs/options?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("options: %d %s", resp.StatusCode, respBody(resp))
	}
	payload := respMap(resp)
	if zones, _ := payload["zones"].([]any); len(zones) != 1 {
		t.Fatalf("options zones: %+v", payload)
	}
	resp = call(c, "GET", base+"/ecs/price?region=cn-hangzhou&instanceType=ecs.t6-c1m1.large", nil)
	if resp.StatusCode != 200 || respMap(resp)["price"] == nil {
		t.Fatalf("price: %d %s", resp.StatusCode, respBody(resp))
	}

	// 建機 SSE：DryRun 回 409，不送 RPC
	resp = call(c, "POST", base+"/ecs/instances", map[string]any{"region": "cn-hangzhou", "dryRun": true})
	if resp.StatusCode != 409 {
		t.Fatalf("dryRun: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", base+"/ecs/instances", map[string]any{
		"region": "cn-hangzhou", "zoneId": "cn-hangzhou-a", "instanceType": "ecs.t6-c1m1.large",
		"imageId": "m-sys", "vSwitchId": "vsw-1", "securityGroupId": "sg-1",
		"password": "S3cretPass1!", "addToGuard": true, "trafficLimitGB": 50,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("deploy: %d %s", resp.StatusCode, respBody(resp))
	}
	body := respBody(resp)
	if !strings.Contains(body, "event: result") || !strings.Contains(body, "i-created") || strings.Contains(body, "S3cretPass1!") {
		t.Fatalf("SSE 結果不符或外洩密碼: %s", body)
	}
	if !strings.Contains(strings.Join(fake.ops, ","), "WaitForInstanceRunning") {
		t.Fatalf("未等待 Running: %+v", fake.ops)
	}

	// 實例運維
	inst := base + "/instances/cn-hangzhou/i-created"
	for _, tc := range []struct {
		method, path string
		payload      map[string]any
	}{
		{"POST", inst + "/start", nil},
		{"POST", inst + "/spec", map[string]any{"bandwidth": 10}},
		{"POST", inst + "/name", map[string]any{"name": "web-1"}},
		{"POST", inst + "/delete-protection", map[string]any{"enabled": true}},
		{"POST", inst + "/replace-system-disk", map[string]any{"imageId": "m-sys"}},
		{"POST", base + "/snapshots", map[string]any{"region": "cn-hangzhou", "diskId": "d-1"}},
		{"POST", base + "/disks/d-1/resize", map[string]any{"region": "cn-hangzhou", "newSize": 100}},
		{"POST", base + "/disks/d-1/reset", map[string]any{"region": "cn-hangzhou", "snapshotId": "s-new"}},
		{"DELETE", base + "/disks/d-1?region=cn-hangzhou", nil},
		{"DELETE", base + "/snapshots/s-new?region=cn-hangzhou", nil},
		{"POST", base + "/images", map[string]any{"region": "cn-hangzhou", "instanceId": "i-created"}},
		{"POST", base + "/images/copy", map[string]any{"region": "cn-hangzhou", "imageId": "m-new", "destinationRegion": "ap-southeast-1"}},
		{"DELETE", base + "/images/m-new?region=cn-hangzhou", nil},
		{"POST", base + "/keypairs", map[string]any{"region": "cn-hangzhou", "name": "kp-new"}},
		{"POST", base + "/keypairs/import", map[string]any{"region": "cn-hangzhou", "name": "kp-new", "publicKey": "ssh-rsa AAA"}},
		{"POST", base + "/keypairs/kp-new/attach", map[string]any{"region": "cn-hangzhou", "instanceIds": []string{"i-created"}}},
		{"POST", base + "/keypairs/kp-new/detach", map[string]any{"region": "cn-hangzhou", "instanceIds": []string{"i-created"}}},
		{"DELETE", base + "/keypairs/kp-new?region=cn-hangzhou", nil},
		{"DELETE", inst + "?force=1", nil},
	} {
		resp := call(c, tc.method, tc.path, tc.payload)
		if resp.StatusCode != 200 {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, resp.StatusCode, respBody(resp))
		}
	}
	// 私鑰只在建立金鑰對回應中出現，不可寫入操作日誌。
	resp = call(c, "GET", base+"/keypairs?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "kp-1") {
		t.Fatalf("keypairs list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", base+"/images?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "m-self") {
		t.Fatalf("images list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", base+"/snapshots?region=cn-hangzhou", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("snapshots list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", "/api/logs", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("logs: %d", resp.StatusCode)
	}
	if strings.Contains(respBody(resp), "BEGIN PRIVATE KEY") || strings.Contains(respBody(resp), "S3cretPass1!") {
		t.Fatal("操作日誌不得包含私鑰或密碼")
	}
}

func TestAliyunSWASEndpoints(t *testing.T) {
	fake := newFakeAliyun()
	f := newAliyunOpsFixture(t, fake)
	c := f.client
	const base = "/api/aliyun-accounts/1"

	resp := call(c, "GET", base+"/swas", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("swas list: %d %s", resp.StatusCode, respBody(resp))
	}
	payload := respMap(resp)
	snapshots, _ := payload["snapshots"].([]any)
	if len(snapshots) != 2 {
		t.Fatalf("swas snapshots 應覆蓋兩個地域: %+v", payload)
	}
	first, _ := snapshots[0].(map[string]any)
	if first["region"] != "ap-southeast-1" {
		t.Fatalf("swas 快照排序不符: %+v", snapshots)
	}
	// 快取命中
	resp = call(c, "GET", base+"/swas", nil)
	if resp.StatusCode != 200 || respMap(resp)["regions"] == nil {
		t.Fatalf("swas cache: %d", resp.StatusCode)
	}
	swas := base + "/swas/cn-hangzhou/swas-1"
	resp = call(c, "POST", swas+"/power", map[string]any{"action": "reboot"})
	if resp.StatusCode != 200 {
		t.Fatalf("swas power: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "GET", swas+"/firewall", nil)
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "fw-1") {
		t.Fatalf("swas firewall list: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", swas+"/firewall", map[string]any{
		"rules": []aliyun.SWASFirewallRule{{RuleProtocol: "TCP", Port: "443", SourceCidrIp: "0.0.0.0/0"}},
	})
	if resp.StatusCode != 200 || !strings.Contains(respBody(resp), "fw-2") {
		t.Fatalf("swas firewall create: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "DELETE", swas+"/firewall?ruleId=fw-2", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("swas firewall delete: %d %s", resp.StatusCode, respBody(resp))
	}
	resp = call(c, "POST", swas+"/power", map[string]any{"action": "invalid"})
	if resp.StatusCode != 400 {
		t.Fatalf("應拒絕非法電源操作: %d", resp.StatusCode)
	}
}
