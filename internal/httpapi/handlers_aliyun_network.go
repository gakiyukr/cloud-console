// 阿里雲第三輪網路資源端點：EIP 四步無損更換、共享頻寬包、安全群組與 JIT 規則、
// VPC／vSwitch CRUD、體檢項目一鍵清理。
// 寫入皆記 operation_log 並清相關快取；EIP 更換以 SSE 回報四步進度。
package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
)

// --- EIP 與共享頻寬包 ---

func (s *Server) handleAliyunEIPAttributes(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	allocationID := strings.TrimSpace(r.URL.Query().Get("allocationId"))
	if err := aliyun.ValidateRegion(region); err != nil || allocationID == "" {
		writeError(w, http.StatusBadRequest, "region 與 allocationId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	attrs, err := client.DescribeEIPAttributes(region, allocationID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 EIP 屬性失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"eip": attrs})
}

func (s *Server) handleAliyunBandwidthPackages(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	packages, err := client.ListCommonBandwidthPackages(region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢共享頻寬包失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"packages": packages})
}

func (s *Server) handleAliyunEIPModifyBandwidth(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	allocationID := strings.TrimSpace(r.PathValue("allocationId"))
	var body struct {
		Region    string `json:"region"`
		Bandwidth int    `json:"bandwidth"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.Bandwidth < 1 || body.Bandwidth > 200 {
		writeError(w, http.StatusBadRequest, "region 與 bandwidth（1–200 Mbps）為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ModifyEIPAttribute(body.Region, allocationID, body.Bandwidth, body.Name); err != nil {
		s.logAliyunOp(id, "aliyun_eip_bandwidth", "failure", fmt.Sprintf(`{"allocationId":%q,"bandwidth":%d,"error":%q}`, allocationID, body.Bandwidth, err.Error()))
		writeError(w, http.StatusBadGateway, "調整 EIP 頻寬失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_eip_bandwidth", "success", fmt.Sprintf(`{"allocationId":%q,"bandwidth":%d}`, allocationID, body.Bandwidth))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAliyunEIPSwap 以 SSE 回報四步無損更換進度。
func (s *Server) handleAliyunEIPSwap(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region              string `json:"region"`
		AllocationID        string `json:"allocationId"`
		KeepOldIP           bool   `json:"keepOldIp"`
		ReleaseOldOnSuccess bool   `json:"releaseOldOnSuccess"`
		ClientToken         string `json:"clientToken"`
		ConfirmLossless     bool   `json:"confirmLossless"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.AllocationID == "" {
		writeError(w, http.StatusBadRequest, "region 與 allocationId 為必填。")
		return
	}
	if !body.ConfirmLossless {
		writeError(w, http.StatusConflict, "EIP 更換會短暫影響公網連線，請先確認無損更換流程（confirmLossless=true）")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	stream := newSSEStream(w)
	result, err := client.SwapEIP(r.Context(), aliyun.EIPSwapOptions{
		Region: body.Region, AllocationID: body.AllocationID,
		KeepOldIP: body.KeepOldIP, ReleaseOldOnSuccess: body.ReleaseOldOnSuccess,
		ClientToken: body.ClientToken,
		OnStep: func(step aliyun.EIPSwapStep) {
			stream.progress(step.Step, step.Message)
		},
	})
	if err != nil {
		s.logAliyunOp(id, "aliyun_eip_swap", "failure", fmt.Sprintf(`{"allocationId":%q,"error":%q}`, body.AllocationID, err.Error()))
		stream.failure("EIP 更換未完成：" + err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_eip_swap", "success", fmt.Sprintf(`{"old":%q,"new":%q,"keepOldIp":%t,"released":%t}`,
		result.OldAllocationID, result.NewAllocationID, body.KeepOldIP, result.OldIPReleased))
	if body.KeepOldIP {
		s.markEIPFallbackLock(id, body.Region, result.OldAllocationID)
	}
	s.dropAliyunInstanceCaches(id)
	stream.result(map[string]any{"ok": true, "swap": result})
}

// --- 安全群組與 JIT 規則 ---

func (s *Server) handleAliyunSecurityGroupsList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	groups, err := client.ListSecurityGroups(region, r.URL.Query().Get("vpcId"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢安全群組失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"securityGroups": groups})
}

func (s *Server) handleAliyunSecurityGroupsCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region      string `json:"region"`
		Name        string `json:"name"`
		Description string `json:"description"`
		VPCID       string `json:"vpcId"`
		GroupType   string `json:"groupType"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil {
		writeError(w, http.StatusBadRequest, "region 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	groupID, err := client.CreateSecurityGroup(body.Region, body.Name, body.Description, body.VPCID, body.GroupType)
	if err != nil {
		s.logAliyunOp(id, "aliyun_sg_create", "failure", fmt.Sprintf(`{"name":%q,"error":%q}`, body.Name, err.Error()))
		writeError(w, http.StatusBadGateway, "建立安全群組失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_sg_create", "success", fmt.Sprintf(`{"securityGroupId":%q}`, groupID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "securityGroupId": groupID})
}

func (s *Server) handleAliyunSecurityGroupsDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	groupID := strings.TrimSpace(r.PathValue("groupId"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil || groupID == "" {
		writeError(w, http.StatusBadRequest, "region 與 groupId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteSecurityGroup(region, groupID); err != nil {
		s.logAliyunOp(id, "aliyun_sg_delete", "failure", fmt.Sprintf(`{"securityGroupId":%q,"error":%q}`, groupID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除安全群組失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_sg_delete", "success", fmt.Sprintf(`{"securityGroupId":%q}`, groupID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunSecurityGroupRules(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	groupID := strings.TrimSpace(r.PathValue("groupId"))
	// 先讀完整 body（最多 1 MiB），再解析 region；GET 則用 query string。
	var raw []byte
	if r.Method == http.MethodPost {
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "請求內容無效。")
			return
		}
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if r.Method == http.MethodPost {
		var pre struct {
			Region string `json:"region"`
		}
		if err := json.Unmarshal(raw, &pre); err != nil {
			writeError(w, http.StatusBadRequest, "請求內容無效。")
			return
		}
		region = strings.TrimSpace(pre.Region)
	}
	if err := aliyun.ValidateRegion(region); err != nil || groupID == "" {
		writeError(w, http.StatusBadRequest, "region 與 groupId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		rules, err := client.ListSecurityGroupRules(region, groupID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "查詢安全群組規則失敗: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
		return
	}
	var body struct {
		Region       string                   `json:"region"`
		Rule         aliyun.SecurityGroupRule `json:"rule"`
		JITDurationH int                      `json:"jitDurationHours"` // 1 / 3 / 24；>0 時到期自動標記
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if body.JITDurationH != 0 && body.JITDurationH != 1 && body.JITDurationH != 3 && body.JITDurationH != 24 {
		writeError(w, http.StatusBadRequest, "jitDurationHours 必須是 1、3 或 24。")
		return
	}
	if body.JITDurationH > 0 {
		if body.Rule.Description == "" {
			body.Rule.Description = fmt.Sprintf("JIT %dh", body.JITDurationH)
		}
		body.Rule.Description = fmt.Sprintf("%s [JIT:%dh]", body.Rule.Description, body.JITDurationH)
	}
	ruleID, err := client.AuthorizeSecurityGroupRule(region, groupID, body.Rule)
	if err != nil {
		s.logAliyunOp(id, "aliyun_sg_rule_add", "failure", fmt.Sprintf(`{"securityGroupId":%q,"error":%q}`, groupID, err.Error()))
		writeError(w, http.StatusBadGateway, "新增安全群組規則失敗: "+err.Error())
		return
	}
	expiresAt := int64(0)
	if body.JITDurationH > 0 {
		expiresAt = s.now().Add(time.Duration(body.JITDurationH) * time.Hour).UnixMilli()
	}
	s.logAliyunOp(id, "aliyun_sg_rule_add", "success", fmt.Sprintf(`{"securityGroupId":%q,"ruleId":%q,"jitHours":%d}`, groupID, ruleID, body.JITDurationH))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleId": ruleID, "expiresAt": expiresAt})
}

func (s *Server) handleAliyunSecurityGroupRuleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	groupID := strings.TrimSpace(r.PathValue("groupId"))
	ruleID := strings.TrimSpace(r.URL.Query().Get("ruleId"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil || groupID == "" || ruleID == "" {
		writeError(w, http.StatusBadRequest, "region、groupId 與 ruleId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.RevokeSecurityGroupRule(region, groupID, ruleID); err != nil {
		s.logAliyunOp(id, "aliyun_sg_rule_delete", "failure", fmt.Sprintf(`{"ruleId":%q,"error":%q}`, ruleID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除安全群組規則失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_sg_rule_delete", "success", fmt.Sprintf(`{"ruleId":%q}`, ruleID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- VPC / vSwitch ---

func (s *Server) handleAliyunVPCsList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	vpcs, err := client.ListVPCs(region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 VPC 失敗: "+err.Error())
		return
	}
	vswitches, err := client.ListVSwitches(region, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 vSwitch 失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vpcs": vpcs, "vSwitches": vswitches})
}

func (s *Server) handleAliyunVPCCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region      string `json:"region"`
		Name        string `json:"name"`
		CIDRBlock   string `json:"cidrBlock"`
		Description string `json:"description"`
		ClientToken string `json:"clientToken"`
		VSwitch     struct {
			ZoneID      string `json:"zoneId"`
			Name        string `json:"name"`
			CIDRBlock   string `json:"cidrBlock"`
			Description string `json:"description"`
		} `json:"vSwitch"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil {
		writeError(w, http.StatusBadRequest, "region 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	vpcID, err := client.CreateVPC(body.Region, body.Name, body.CIDRBlock, body.Description, body.ClientToken)
	if err != nil {
		s.logAliyunOp(id, "aliyun_vpc_create", "failure", fmt.Sprintf(`{"name":%q,"error":%q}`, body.Name, err.Error()))
		writeError(w, http.StatusBadGateway, "建立 VPC 失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_vpc_create", "success", fmt.Sprintf(`{"vpcId":%q}`, vpcID))
	var vswitchID string
	if body.VSwitch.ZoneID != "" || body.VSwitch.CIDRBlock != "" {
		vswitchID, err = client.CreateVSwitch(body.Region, vpcID, body.VSwitch.ZoneID, body.VSwitch.Name,
			body.VSwitch.CIDRBlock, body.VSwitch.Description, body.ClientToken)
		if err != nil {
			s.logAliyunOp(id, "aliyun_vswitch_create", "failure", fmt.Sprintf(`{"vpcId":%q,"error":%q}`, vpcID, err.Error()))
			writeError(w, http.StatusBadGateway, "VPC 已建立但 vSwitch 建立失敗: "+err.Error()+"；請手動補建或清理 VPC "+vpcID)
			return
		}
		s.logAliyunOp(id, "aliyun_vswitch_create", "success", fmt.Sprintf(`{"vpcId":%q,"vSwitchId":%q}`, vpcID, vswitchID))
	}
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "vpcId": vpcID, "vSwitchId": vswitchID})
}

func (s *Server) handleAliyunVPCDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	vpcID := strings.TrimSpace(r.PathValue("vpcId"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil || vpcID == "" {
		writeError(w, http.StatusBadRequest, "region 與 vpcId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteVPC(region, vpcID); err != nil {
		s.logAliyunOp(id, "aliyun_vpc_delete", "failure", fmt.Sprintf(`{"vpcId":%q,"error":%q}`, vpcID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除 VPC 失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_vpc_delete", "success", fmt.Sprintf(`{"vpcId":%q}`, vpcID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunVSwitchCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region      string `json:"region"`
		VPCID       string `json:"vpcId"`
		ZoneID      string `json:"zoneId"`
		Name        string `json:"name"`
		CIDRBlock   string `json:"cidrBlock"`
		Description string `json:"description"`
		ClientToken string `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil {
		writeError(w, http.StatusBadRequest, "region 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	vswitchID, err := client.CreateVSwitch(body.Region, body.VPCID, body.ZoneID, body.Name, body.CIDRBlock, body.Description, body.ClientToken)
	if err != nil {
		s.logAliyunOp(id, "aliyun_vswitch_create", "failure", fmt.Sprintf(`{"vpcId":%q,"error":%q}`, body.VPCID, err.Error()))
		writeError(w, http.StatusBadGateway, "建立 vSwitch 失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_vswitch_create", "success", fmt.Sprintf(`{"vSwitchId":%q}`, vswitchID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "vSwitchId": vswitchID})
}

func (s *Server) handleAliyunVSwitchDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	vswitchID := strings.TrimSpace(r.PathValue("vswitchId"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil || vswitchID == "" {
		writeError(w, http.StatusBadRequest, "region 與 vSwitchId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteVSwitch(region, vswitchID); err != nil {
		s.logAliyunOp(id, "aliyun_vswitch_delete", "failure", fmt.Sprintf(`{"vSwitchId":%q,"error":%q}`, vswitchID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除 vSwitch 失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_vswitch_delete", "success", fmt.Sprintf(`{"vSwitchId":%q}`, vswitchID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAliyunAuditCleanup 對體檢項目執行一鍵清理：
// 強制校驗地域歸屬、移除舊 IP 回退鎖（SwapEIP 產生的保留 EIP 不視為閒置）、
// 刪除保護與二次確認（confirm=true）。
func (s *Server) handleAliyunAuditCleanup(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Type        string `json:"type"` // idle_eip / unattached_disk / old_snapshot
		Region      string `json:"region"`
		ResourceID  string `json:"resourceId"`
		BandwidthID string `json:"bandwidthPackageId"`
		Confirm     bool   `json:"confirm"`
		KeepOldIP   bool   `json:"keepOldIp"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.ResourceID == "" {
		writeError(w, http.StatusBadRequest, "type、region 與 resourceId 為必填。")
		return
	}
	if !body.Confirm {
		writeError(w, http.StatusConflict, "清理雲端資源不可復原，請先二次確認（confirm=true）")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	var action string
	switch body.Type {
	case "idle_eip":
		eips, err := client.ListEIPs(body.Region, "")
		if err != nil {
			writeError(w, http.StatusBadGateway, "校驗 EIP 歸屬失敗: "+err.Error())
			return
		}
		var target *aliyun.EIP
		for i := range eips {
			if eips[i].AllocationID == body.ResourceID && (eips[i].Region == body.Region || eips[i].Region == "") {
				target = &eips[i]
				break
			}
		}
		if target == nil || !target.IsIdle() {
			writeError(w, http.StatusConflict, "EIP 不屬於指定地域或已綁定執行個體，拒絕清理")
			return
		}
		if target.DeletionProtection || strings.EqualFold(target.ChargeType, "PrePaid") {
			writeError(w, http.StatusConflict, "EIP 具備刪除保護或為訂閱制，拒絕清理")
			return
		}
		if s.isEIPFallbackLocked(id, body.Region, body.ResourceID) {
			writeError(w, http.StatusConflict, "此 EIP 為更換作業保留的回退 IP，請先解除鎖定")
			return
		}
		bandwidthID := target.BandwidthPackageID
		if body.BandwidthID != "" {
			bandwidthID = body.BandwidthID
		}
		action = "aliyun_cleanup_eip"
		err = client.ReleaseEIP(body.Region, body.ResourceID, bandwidthID)
		if err != nil {
			s.logAliyunOp(id, action, "failure", fmt.Sprintf(`{"region":%q,"resourceId":%q,"error":%q}`, body.Region, body.ResourceID, err.Error()))
			writeError(w, http.StatusBadGateway, "釋放 EIP 失敗: "+err.Error())
			return
		}
	case "unattached_disk":
		// 從 audit 快取或雲端重新校驗雲碟歸屬與狀態。
		action = "aliyun_cleanup_disk"
		if err := s.verifyAuditResourceRegion(id, body.Region, "unattached_disk", body.ResourceID); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		err := client.DeleteECSDisk(body.Region, body.ResourceID)
		if err != nil {
			s.logAliyunOp(id, action, "failure", fmt.Sprintf(`{"region":%q,"resourceId":%q,"error":%q}`, body.Region, body.ResourceID, err.Error()))
			writeError(w, http.StatusBadGateway, "釋放雲碟失敗: "+err.Error())
			return
		}
	case "old_snapshot":
		action = "aliyun_cleanup_snapshot"
		if err := s.verifyAuditResourceRegion(id, body.Region, "old_snapshot", body.ResourceID); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		err := client.DeleteECSSnapshot(body.Region, body.ResourceID)
		if err != nil {
			s.logAliyunOp(id, action, "failure", fmt.Sprintf(`{"region":%q,"resourceId":%q,"error":%q}`, body.Region, body.ResourceID, err.Error()))
			writeError(w, http.StatusBadGateway, "刪除快照失敗: "+err.Error())
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "不支援的清理類型。")
		return
	}
	s.logAliyunOp(id, action, "success", fmt.Sprintf(`{"region":%q,"resourceId":%q}`, body.Region, body.ResourceID))
	s.dropAliyunInstanceCaches(id)
	aliyunCacheDrop(&s.aliyunMu, s.aliyunAudit, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "type": body.Type, "resourceId": body.ResourceID})
}

// isEIPFallbackLocked 檢查該 EIP 是否曾被 EIP 更換保留為回退 IP（10 分鐘內）。
func (s *Server) isEIPFallbackLocked(accountID int64, region, allocationID string) bool {
	key := fmt.Sprintf("eip-fallback:%d:%s:%s", accountID, region, allocationID)
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	entry, ok := aliyunFallbackLocks[key]
	return ok && s.now().Sub(entry.at) < 10*time.Minute
}

var aliyunFallbackLocks = map[string]aliyunCacheEntry{}

func (s *Server) markEIPFallbackLock(accountID int64, region, allocationID string) {
	if allocationID == "" {
		return
	}
	key := fmt.Sprintf("eip-fallback:%d:%s:%s", accountID, region, allocationID)
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	aliyunFallbackLocks[key] = aliyunCacheEntry{at: s.now()}
}

// verifyAuditResourceRegion 從最近一次 audit 快取確認資源確實屬於指定地域與類型。
func (s *Server) verifyAuditResourceRegion(accountID int64, region, itemType, resourceID string) error {
	payload, ok := aliyunCacheLookup(&s.aliyunMu, s.aliyunAudit, accountID, false, s.now())
	if !ok {
		return fmt.Errorf("請先執行體檢以取得最新資源清單，再執行清理")
	}
	items, _ := payload["items"].([]any)
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == itemType && m["region"] == region && m["resourceId"] == resourceID {
			if can, _ := m["canCleanup"].(bool); !can {
				return fmt.Errorf("該資源不具備安全清理條件（刪除保護或非可釋放類型）")
			}
			return nil
		}
	}
	return fmt.Errorf("資源 %s 不在指定地域 %s 的體檢清單中", resourceID, region)
}
