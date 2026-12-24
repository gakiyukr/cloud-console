package httpapi

import (
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

var (
	sgIDPattern   = regexp.MustCompile(`^sg-[0-9a-f]{1,17}$`)
	eniIDPattern  = regexp.MustCompile(`^eni-[0-9a-f]{1,17}$`)
	vpcIDPattern  = regexp.MustCompile(`^vpc-[0-9a-f]{1,17}$`)
	ruleIDPattern = regexp.MustCompile(`^sgr-[0-9a-f]{1,17}$`)
	plIDPattern   = regexp.MustCompile(`^pl-[0-9a-f]{1,17}$`)
)

type sgRuleInput struct {
	Direction   string `json:"direction"`
	RuleID      string `json:"ruleId"`
	Protocol    string `json:"protocol"`
	FromPort    *int32 `json:"fromPort"`
	ToPort      *int32 `json:"toPort"`
	TargetType  string `json:"targetType"`
	Target      string `json:"target"`
	OwnerID     string `json:"ownerId"`
	Description string `json:"description"`
	AccountID   any    `json:"accountId"`
	Region      string `json:"region"`
}

func queryRegion(r *http.Request) (string, error) {
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)*-\d+$`).MatchString(region) {
		return "", fmt.Errorf("地區格式無效")
	}
	return region, nil
}

func optionalAccountID(raw any) (*int64, error) {
	text := strings.TrimSpace(fmt.Sprint(raw))
	if text == "" || text == "<nil>" {
		return nil, nil
	}
	var id int64
	if _, err := fmt.Sscanf(text, "%d", &id); err != nil || id <= 0 {
		return nil, fmt.Errorf("帳號 ID 無效")
	}
	return &id, nil
}

func (s *Server) handleVPCs(w http.ResponseWriter, r *http.Request) {
	region, err := queryRegion(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	accountPtr, err := optionalAccountID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	vpcs, err := client.ListVPCs(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 VPC 失敗: "+err.Error())
		return
	}
	if vpcs == nil {
		vpcs = []aws.VPCOption{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"region": region, "vpcs": vpcs})
}

func (s *Server) handleSecurityGroupsList(w http.ResponseWriter, r *http.Request) {
	region, err := queryRegion(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	vpcID := strings.TrimSpace(r.URL.Query().Get("vpc_id"))
	if vpcID != "" && !vpcIDPattern.MatchString(vpcID) {
		writeError(w, http.StatusBadRequest, "VPC ID 格式無效")
		return
	}
	accountPtr, err := optionalAccountID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	groups, err := client.ListSecurityGroups(r.Context(), region, vpcID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取安全群組失敗: "+err.Error())
		return
	}
	if groups == nil {
		groups = []aws.SecurityGroup{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) handleSecurityGroupCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID   any    `json:"accountId"`
		Region      string `json:"region"`
		VpcID       string `json:"vpcId"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	region := strings.TrimSpace(body.Region)
	if !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)*-\d+$`).MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	if !vpcIDPattern.MatchString(body.VpcID) {
		writeError(w, http.StatusBadRequest, "VPC ID 格式無效")
		return
	}
	name, description := strings.TrimSpace(body.Name), strings.TrimSpace(body.Description)
	if name == "" || description == "" {
		writeError(w, http.StatusBadRequest, "群組名稱與描述不可空白")
		return
	}
	if len(name) > 255 || len(description) > 255 {
		writeError(w, http.StatusBadRequest, "群組名稱與描述最多 255 個字元")
		return
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	group, err := client.CreateSecurityGroup(r.Context(), region, body.VpcID, name, description)
	if err != nil {
		writeError(w, http.StatusBadGateway, "建立安全群組失敗: "+err.Error())
		return
	}
	s.logEC2Network(account, "create-security-group", region, fmt.Sprintf(`{"groupId":%q,"vpcId":%q}`, group.GroupID, body.VpcID))
	writeJSON(w, http.StatusOK, map[string]any{"group": group})
}

func (s *Server) handleSecurityGroupDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !sgIDPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "安全群組 ID 格式無效。")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	region := strings.TrimSpace(body.Region)
	if !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)*-\d+$`).MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	groups, err := client.ListSecurityGroups(r.Context(), region, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取安全群組失敗: "+err.Error())
		return
	}
	var found *aws.SecurityGroup
	for i := range groups {
		if groups[i].GroupID == id {
			found = &groups[i]
			break
		}
	}
	if found == nil {
		writeError(w, http.StatusNotFound, "找不到指定的安全群組。")
		return
	}
	if found.IsDefault {
		writeError(w, http.StatusBadRequest, "無法刪除 VPC 的預設安全群組。")
		return
	}
	if err := client.DeleteSecurityGroup(r.Context(), region, id); err != nil {
		writeError(w, http.StatusBadGateway, "刪除安全群組失敗: "+err.Error())
		return
	}
	s.logEC2Network(account, "delete-security-group", region, fmt.Sprintf(`{"groupId":%q,"vpcId":%q}`, id, found.VpcID))
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleSecurityGroupRuleCreate(w http.ResponseWriter, r *http.Request) {
	s.handleSecurityGroupRule(w, r, "add")
}
func (s *Server) handleSecurityGroupRuleUpdate(w http.ResponseWriter, r *http.Request) {
	s.handleSecurityGroupRule(w, r, "modify")
}
func (s *Server) handleSecurityGroupRuleDelete(w http.ResponseWriter, r *http.Request) {
	s.handleSecurityGroupRule(w, r, "delete")
}

func (s *Server) handleSecurityGroupRule(w http.ResponseWriter, r *http.Request, mode string) {
	groupID := r.PathValue("id")
	if !sgIDPattern.MatchString(groupID) {
		writeError(w, http.StatusBadRequest, "安全群組 ID 格式無效。")
		return
	}
	var in sgRuleInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	region := strings.TrimSpace(in.Region)
	if !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)*-\d+$`).MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	if err := validateSGRule(in, mode); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	accountPtr, err := optionalAccountID(in.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	groups, err := client.ListSecurityGroups(r.Context(), region, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取安全群組失敗: "+err.Error())
		return
	}
	var group *aws.SecurityGroup
	for i := range groups {
		if groups[i].GroupID == groupID {
			group = &groups[i]
			break
		}
	}
	if group == nil {
		writeError(w, http.StatusNotFound, "找不到指定的安全群組。")
		return
	}
	if mode == "modify" || mode == "delete" {
		var existing *aws.SecurityGroupRule
		for i := range group.Rules {
			if group.Rules[i].RuleID == in.RuleID {
				existing = &group.Rules[i]
				break
			}
		}
		if existing == nil || existing.Direction != in.Direction {
			writeError(w, http.StatusNotFound, "找不到屬於此安全群組與方向的規則。")
			return
		}
		if mode == "modify" && existing.TargetType != in.TargetType {
			writeError(w, http.StatusBadRequest, "編輯規則時不可變更目標類型。")
			return
		}
	}
	input := aws.SecurityGroupRuleInput{
		Direction: in.Direction, RuleID: in.RuleID, Protocol: in.Protocol,
		FromPort: in.FromPort, ToPort: in.ToPort, TargetType: in.TargetType,
		Target: strings.TrimSpace(in.Target), OwnerID: in.OwnerID, Description: in.Description,
	}
	switch mode {
	case "add":
		err = client.AddSecurityGroupRule(r.Context(), region, groupID, input)
	case "modify":
		err = client.ModifySecurityGroupRule(r.Context(), region, groupID, input)
	default:
		err = client.RevokeSecurityGroupRule(r.Context(), region, groupID, in.Direction, in.RuleID)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "更新安全群組規則失敗: "+err.Error())
		return
	}
	action := map[string]string{"add": "add-security-group-rule", "modify": "modify-security-group-rule", "delete": "delete-security-group-rule"}[mode]
	s.logEC2Network(account, action, region, fmt.Sprintf(`{"groupId":%q,"direction":%q,"ruleId":%q,"targetType":%q}`, groupID, in.Direction, in.RuleID, in.TargetType))
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleNetworkInterfacesList(w http.ResponseWriter, r *http.Request) {
	region, err := queryRegion(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	vpcID := strings.TrimSpace(r.URL.Query().Get("vpc_id"))
	if !vpcIDPattern.MatchString(vpcID) {
		writeError(w, http.StatusBadRequest, "VPC ID 格式無效")
		return
	}
	accountPtr, err := optionalAccountID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	interfaces, err := client.ListNetworkInterfaces(r.Context(), region, vpcID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取網路介面失敗: "+err.Error())
		return
	}
	if interfaces == nil {
		interfaces = []aws.NetworkInterface{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": interfaces})
}

func (s *Server) handleNetworkInterfaceGroupsUpdate(w http.ResponseWriter, r *http.Request) {
	eniID := r.PathValue("id")
	if !eniIDPattern.MatchString(eniID) {
		writeError(w, http.StatusBadRequest, "網路介面 ID 格式無效。")
		return
	}
	var body struct {
		AccountID any      `json:"accountId"`
		Region    string   `json:"region"`
		GroupIDs  []string `json:"groupIds"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	region := strings.TrimSpace(body.Region)
	if !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)*-\d+$`).MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	if len(body.GroupIDs) == 0 {
		writeError(w, http.StatusBadRequest, "至少需要選擇一個安全群組。")
		return
	}
	seen := map[string]bool{}
	for _, id := range body.GroupIDs {
		if !sgIDPattern.MatchString(id) || seen[id] {
			writeError(w, http.StatusBadRequest, "安全群組 ID 格式無效或重複。")
			return
		}
		seen[id] = true
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.awsFor(r.Context(), accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	groupIDs, err := client.ReplaceNetworkInterfaceGroups(r.Context(), region, eniID, body.GroupIDs)
	if err != nil {
		writeError(w, http.StatusBadGateway, "更新網路介面安全群組失敗: "+err.Error())
		return
	}
	s.logEC2Network(account, "replace-network-interface-security-groups", region, fmt.Sprintf(`{"networkInterfaceId":%q,"groupIds":%q}`, eniID, groupIDs))
	writeJSON(w, http.StatusOK, map[string]any{"interface": map[string]any{"networkInterfaceId": eniID, "groupIds": groupIDs}})
}

func (s *Server) handleAccountRegionsCache(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	platform := r.URL.Query().Get("platform")
	if platform != "ec2" && platform != "lightsail" {
		writeError(w, http.StatusBadRequest, "platform 參數須為 ec2 或 lightsail。")
		return
	}
	force := r.URL.Query().Get("refresh") == "1"
	if !force {
		cached, err := store.ListAccountRegions(s.deps.DB, id, platform)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "讀取區域快取失敗")
			return
		}
		if len(cached) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"regions": cached, "cached": true})
			return
		}
	}
	if r.URL.Query().Get("backfill") == "0" {
		writeJSON(w, http.StatusOK, map[string]any{"regions": []string{}, "cached": true})
		return
	}
	_, client, err := s.awsFor(r.Context(), &id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var regions []string
	if platform == "lightsail" {
		regions, err = client.ListLightsailRegions(r.Context())
	} else {
		regions, err = client.ListEC2Regions(r.Context())
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取區域失敗: "+err.Error())
		return
	}
	_ = store.ReplaceAccountRegions(s.deps.DB, id, platform, regions)
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions, "cached": false})
}

func (s *Server) handleAccountRegionsCacheRefresh(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, err := s.awsFor(r.Context(), &id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ec2Regions, err := client.ListEC2Regions(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 EC2 區域失敗: "+err.Error())
		return
	}
	lightsailRegions, err := client.ListLightsailRegions(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Lightsail 區域失敗: "+err.Error())
		return
	}
	_ = store.ReplaceAccountRegions(s.deps.DB, id, "ec2", ec2Regions)
	_ = store.ReplaceAccountRegions(s.deps.DB, id, "lightsail", lightsailRegions)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "ec2": len(ec2Regions), "lightsail": len(lightsailRegions),
		"message": fmt.Sprintf("區域快取已更新（EC2 %d 區、Lightsail %d 區）。", len(ec2Regions), len(lightsailRegions)),
	})
}

func (s *Server) logEC2Network(account *store.AWSAccount, action, region, detail string) {
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, Region: &region, Status: "success", Detail: &detail, AWSAccountID: &account.ID,
	})
}

func validateSGRule(in sgRuleInput, mode string) error {
	if in.Direction != "ingress" && in.Direction != "egress" {
		return fmt.Errorf("方向必須是 ingress 或 egress")
	}
	if mode != "add" {
		if !ruleIDPattern.MatchString(in.RuleID) {
			return fmt.Errorf("規則 ID 格式無效")
		}
	}
	if mode == "delete" {
		return nil
	}
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	if protocol == "" {
		return fmt.Errorf("通訊協定不可空白")
	}
	if protocol != "-1" && protocol != "tcp" && protocol != "udp" && protocol != "icmp" && protocol != "icmpv6" {
		var number int
		if _, err := fmt.Sscanf(protocol, "%d", &number); err != nil || number < 0 || number > 255 {
			return fmt.Errorf("通訊協定格式無效")
		}
	}
	switch in.TargetType {
	case "ipv4":
		if !validCIDROfFamily(in.Target, false) {
			return fmt.Errorf("IPv4 CIDR 格式無效")
		}
	case "ipv6":
		if !validCIDROfFamily(in.Target, true) {
			return fmt.Errorf("IPv6 CIDR 格式無效")
		}
	case "prefix-list":
		if !plIDPattern.MatchString(in.Target) {
			return fmt.Errorf("Prefix list ID 格式無效")
		}
	case "security-group":
		if !sgIDPattern.MatchString(in.Target) {
			return fmt.Errorf("安全群組 ID 格式無效")
		}
		if in.OwnerID != "" && !regexp.MustCompile(`^\d{12}$`).MatchString(in.OwnerID) {
			return fmt.Errorf("擁有者帳號 ID 格式無效")
		}
	default:
		return fmt.Errorf("目標類型無效")
	}
	if in.Target == "" {
		return fmt.Errorf("目標不能為空")
	}
	if in.Description != "" && len(in.Description) > 255 {
		return fmt.Errorf("規則描述最多 255 個字元")
	}
	needsPorts := protocol == "tcp" || protocol == "udp" || protocol == "icmp" || protocol == "icmpv6"
	if needsPorts {
		if in.FromPort == nil || in.ToPort == nil {
			return fmt.Errorf("通訊埠或 ICMP 類型／代碼不可空白")
		}
		max := int32(65535)
		if protocol == "icmp" || protocol == "icmpv6" {
			max = 255
		}
		if *in.FromPort < -1 || *in.ToPort < -1 || *in.FromPort > max || *in.ToPort > max || *in.FromPort > *in.ToPort {
			return fmt.Errorf("通訊埠或 ICMP 類型／代碼範圍無效")
		}
	}
	return nil
}

func validCIDROfFamily(value string, ipv6 bool) bool {
	if ip := net.ParseIP(value); ip != nil {
		return (ip.To4() == nil) == ipv6
	}
	_, network, err := net.ParseCIDR(value)
	if err != nil {
		return false
	}
	return (network.IP.To4() == nil) == ipv6
}
