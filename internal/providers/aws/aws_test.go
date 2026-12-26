package aws

import (
	"testing"

	lightsailtypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
)

// AWS 實測回傳：「全開」規則的 protocol 是 "-1" 而非 "all"（2026-12-26 實測 KRVM）。
func TestLightsailFirewallRuleFromStateAllProtocol(t *testing.T) {
	rule, ok := lightsailFirewallRuleFromState(lightsailtypes.InstancePortState{
		State: lightsailtypes.PortStateOpen, Protocol: "-1",
		FromPort: 0, ToPort: 65535,
		Cidrs: []string{"0.0.0.0/0"}, Ipv6Cidrs: []string{"::/0"},
	})
	if !ok {
		t.Fatal("protocol=-1 不應被過濾掉（否則全開規則在 UI 顯示為空）")
	}
	if rule.Protocol != "all" || rule.FromPort != 0 || rule.ToPort != 65535 || len(rule.IPv6Cidrs) != 1 {
		t.Fatalf("轉換結果不符: %+v", rule)
	}
}

func TestLightsailFirewallRuleFromStateFilters(t *testing.T) {
	// closed 狀態不列出。
	if _, ok := lightsailFirewallRuleFromState(lightsailtypes.InstancePortState{
		State: lightsailtypes.PortStateClosed, Protocol: "tcp", FromPort: 22, ToPort: 22,
	}); ok {
		t.Fatal("closed 狀態不應列出")
	}
	// 普通 TCP 正常列出且保留來源。
	rule, ok := lightsailFirewallRuleFromState(lightsailtypes.InstancePortState{
		State: lightsailtypes.PortStateOpen, Protocol: "tcp", FromPort: 443, ToPort: 443,
		Cidrs: []string{"1.2.3.4"},
	})
	if !ok || rule.Protocol != "tcp" || rule.FromPort != 443 || rule.Key == "" {
		t.Fatalf("tcp 規則轉換失敗: %+v", rule)
	}
}
