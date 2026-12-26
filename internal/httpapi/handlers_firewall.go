package httpapi

import (
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

const (
	allPortsFrom = 0
	allPortsTo   = 65535
	maxRuleCIDRs = 60
)

type firewallRuleInput struct {
	Key             *string   `json:"key"`
	FromPort        *int32    `json:"fromPort"`
	ToPort          *int32    `json:"toPort"`
	Protocol        string    `json:"protocol"`
	Cidrs           []string  `json:"cidrs"`
	IPv6Cidrs       []string  `json:"ipv6Cidrs"`
	CidrListAliases *[]string `json:"cidrListAliases"`
}

func (s *Server) firewallTarget(w http.ResponseWriter, r *http.Request) (*store.Machine, AWSClient, bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "機器 ID 無效。")
		return nil, nil, false
	}
	machine, err := store.GetMachine(s.deps.DB, id)
	if err != nil || machine == nil {
		writeError(w, http.StatusBadRequest, "指定的機器不在清單內。")
		return nil, nil, false
	}
	if machine.Platform != "lightsail" {
		writeError(w, http.StatusBadRequest, "Lightsail 防火牆規則僅支援 Lightsail 執行個體。")
		return nil, nil, false
	}
	_, client, err := s.awsFor(r.Context(), machine.AWSAccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	return machine, client, true
}

func (s *Server) handleFirewallRulesList(w http.ResponseWriter, r *http.Request) {
	machine, client, ok := s.firewallTarget(w, r)
	if !ok {
		return
	}
	rules, ipv6, err := client.ListLightsailFirewall(r.Context(), machine.Region, machine.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取防火牆規則失敗: "+err.Error())
		return
	}
	if rules == nil {
		rules = []aws.FirewallRule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": rules, "ipv6Enabled": ipv6})
}

func (s *Server) handleFirewallOpenAll(w http.ResponseWriter, r *http.Request) {
	machine, client, ok := s.firewallTarget(w, r)
	if !ok {
		return
	}
	_, ipv6, err := client.ListLightsailFirewall(r.Context(), machine.Region, machine.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取防火牆狀態失敗: "+err.Error())
		return
	}
	rule := aws.FirewallRule{
		FromPort: allPortsFrom, ToPort: allPortsTo, Protocol: "all", Cidrs: []string{"0.0.0.0/0"},
	}
	if ipv6 {
		rule.IPv6Cidrs = []string{"::/0"}
	}
	if err := client.PutLightsailFirewall(r.Context(), machine.Region, machine.InstanceID, []aws.FirewallRule{rule}); err != nil {
		s.logFirewall(machine, "open-firewall", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "開啟防火牆失敗: "+err.Error())
		return
	}
	s.logFirewall(machine, "open-firewall", "success", fmt.Sprintf(`{"ipv6Opened":%t}`, ipv6))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已開啟全部防火牆", "ipv6Opened": ipv6})
}

func (s *Server) handleFirewallRuleCreate(w http.ResponseWriter, r *http.Request) {
	machine, client, ok := s.firewallTarget(w, r)
	if !ok {
		return
	}
	var in firewallRuleInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	rule, err := normalizeFirewallRule(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 只開這一條（OpenInstancePublicPorts）：不做「讀全部再全量覆寫」，
	// 避免漏讀既有規則時把它洗掉。
	if err := client.AddLightsailFirewallRule(r.Context(), machine.Region, machine.InstanceID, rule); err != nil {
		s.logFirewall(machine, "update-firewall", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "新增防火牆規則失敗: "+err.Error())
		return
	}
	key := aws.FirewallRuleKey(rule)
	s.logFirewall(machine, "update-firewall", "success", fmt.Sprintf(`{"operation":"add","key":%q}`, key))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": key, "rule": rule})
}

func (s *Server) handleFirewallRuleUpdate(w http.ResponseWriter, r *http.Request) {
	machine, client, ok := s.firewallTarget(w, r)
	if !ok {
		return
	}
	var in firewallRuleInput
	if err := readJSON(r, &in); err != nil || in.Key == nil || *in.Key == "" {
		writeError(w, http.StatusBadRequest, "缺少要編輯的規則 key。")
		return
	}
	current, _, err := client.ListLightsailFirewall(r.Context(), machine.Region, machine.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取防火牆規則失敗: "+err.Error())
		return
	}
	key := *in.Key
	index := -1
	for i, rule := range current {
		if rule.Key == key {
			index = i
			break
		}
	}
	if index < 0 {
		writeError(w, http.StatusConflict, "規則已不存在或已變更，請重新載入。")
		return
	}
	if in.CidrListAliases == nil && len(current[index].CidrListAliases) > 0 {
		aliases := append([]string(nil), current[index].CidrListAliases...)
		in.CidrListAliases = &aliases
	}
	next, err := normalizeFirewallRule(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 編輯＝關舊開新，不動其他規則。
	if err := client.RemoveLightsailFirewallRule(r.Context(), machine.Region, machine.InstanceID, current[index]); err != nil {
		s.logFirewall(machine, "update-firewall", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "移除舊防火牆規則失敗: "+err.Error())
		return
	}
	if err := client.AddLightsailFirewallRule(r.Context(), machine.Region, machine.InstanceID, next); err != nil {
		// 新規則開啟失敗時盡力把舊規則加回，避免直接少一條開放規則。
		_ = client.AddLightsailFirewallRule(r.Context(), machine.Region, machine.InstanceID, current[index])
		s.logFirewall(machine, "update-firewall", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "新增更新後防火牆規則失敗（已嘗試恢復原規則）: "+err.Error())
		return
	}
	nextKey := aws.FirewallRuleKey(next)
	s.logFirewall(machine, "update-firewall", "success", fmt.Sprintf(`{"operation":"edit","previousKey":%q,"key":%q}`, key, nextKey))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": nextKey, "rule": next})
}

func (s *Server) handleFirewallRuleDelete(w http.ResponseWriter, r *http.Request) {
	machine, client, ok := s.firewallTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if err := readJSON(r, &body); err != nil || body.Key == "" {
		writeError(w, http.StatusBadRequest, "缺少要刪除的規則 key。")
		return
	}
	current, _, err := client.ListLightsailFirewall(r.Context(), machine.Region, machine.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取防火牆規則失敗: "+err.Error())
		return
	}
	found := -1
	for i, rule := range current {
		if rule.Key == body.Key {
			found = i
			break
		}
	}
	if found < 0 {
		writeError(w, http.StatusConflict, "規則已不存在或已變更，請重新載入。")
		return
	}
	deleted := current[found]
	// 只關這一條（CloseInstancePublicPorts），不覆寫其他規則。
	if err := client.RemoveLightsailFirewallRule(r.Context(), machine.Region, machine.InstanceID, deleted); err != nil {
		s.logFirewall(machine, "update-firewall", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "刪除防火牆規則失敗: "+err.Error())
		return
	}
	s.logFirewall(machine, "update-firewall", "success", fmt.Sprintf(`{"operation":"delete","key":%q}`, body.Key))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func (s *Server) logFirewall(machine *store.Machine, action, status, detail string) {
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, Region: &machine.Region, InstanceID: &machine.InstanceID,
		Status: status, Detail: &detail, AWSAccountID: machine.AWSAccountID,
	})
}

func normalizeFirewallRule(in firewallRuleInput) (aws.FirewallRule, error) {
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	switch protocol {
	case "tcp", "udp", "icmp", "icmpv6", "all":
	default:
		return aws.FirewallRule{}, fmt.Errorf("protocol 必須為 tcp、udp、icmp、icmpv6 或 all")
	}
	cidrs, err := normalizeCIDRs(in.Cidrs, false, "IPv4 CIDR")
	if err != nil {
		return aws.FirewallRule{}, err
	}
	ipv6Cidrs, err := normalizeCIDRs(in.IPv6Cidrs, true, "IPv6 CIDR")
	if err != nil {
		return aws.FirewallRule{}, err
	}
	aliases, err := normalizeAliases(in.CidrListAliases)
	if err != nil {
		return aws.FirewallRule{}, err
	}
	if len(cidrs)+len(ipv6Cidrs)+len(aliases) == 0 {
		return aws.FirewallRule{}, fmt.Errorf("至少需要一個來源 CIDR（IPv4 或 IPv6）")
	}

	from, to := int32(-1), int32(-1)
	switch protocol {
	case "all":
		from, to = allPortsFrom, allPortsTo
		if in.FromPort != nil {
			from = *in.FromPort
		}
		if in.ToPort != nil {
			to = *in.ToPort
		}
		if from < 0 || to < 0 || from > to || to > 65535 {
			return aws.FirewallRule{}, fmt.Errorf("all 的埠範圍須在 0–65535 且起始不得大於結束")
		}
	case "tcp", "udp":
		if in.FromPort == nil || in.ToPort == nil {
			return aws.FirewallRule{}, fmt.Errorf("TCP／UDP 規則必須指定 fromPort 與 toPort")
		}
		from, to = *in.FromPort, *in.ToPort
		if from < 0 || to > 65535 || from > to {
			return aws.FirewallRule{}, fmt.Errorf("TCP／UDP 埠範圍須在 0–65535 且起始不得大於結束")
		}
	default:
		if in.FromPort != nil {
			from = *in.FromPort
		}
		if in.ToPort != nil {
			to = *in.ToPort
		}
		if from < -1 || to < -1 || from > 65535 || to > 65535 {
			return aws.FirewallRule{}, fmt.Errorf("ICMP 的 type／code 必須是 -1 到 65535")
		}
	}
	return aws.FirewallRule{
		FromPort: from, ToPort: to, Protocol: protocol, Cidrs: cidrs,
		IPv6Cidrs: ipv6Cidrs, CidrListAliases: aliases,
	}, nil
}

func normalizeCIDRs(values []string, ipv6 bool, label string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		if !validCIDR(value, ipv6) {
			return nil, fmt.Errorf("%s 格式無效：%s", label, value)
		}
		seen[value] = true
		out = append(out, value)
	}
	if len(out) > maxRuleCIDRs {
		return nil, fmt.Errorf("%s 最多 %d 筆", label, maxRuleCIDRs)
	}
	return out, nil
}

func validCIDR(value string, ipv6 bool) bool {
	if ip := net.ParseIP(value); ip != nil {
		return (ip.To4() == nil) == ipv6
	}
	_, network, err := net.ParseCIDR(value)
	if err != nil {
		return false
	}
	return (network.IP.To4() == nil) == ipv6
}

func normalizeAliases(values *[]string) ([]string, error) {
	if values == nil {
		return nil, nil
	}
	out := make([]string, 0, len(*values))
	seen := map[string]bool{}
	for _, raw := range *values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		if value != "lightsail-connect" {
			return nil, fmt.Errorf("不支援的 CIDR 別名：%s", value)
		}
		seen[value] = true
		out = append(out, value)
	}
	return out, nil
}
