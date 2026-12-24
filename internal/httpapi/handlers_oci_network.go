package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type ociRuleBody struct {
	AccountID  any    `json:"accountId"`
	Region     string `json:"region"`
	Direction  string `json:"direction"`
	RuleKey    string `json:"ruleKey"`
	Protocol   string `json:"protocol"`
	CIDR       string `json:"cidr"`
	TargetType string `json:"targetType"`
	PortMin    *int   `json:"portMin"`
	PortMax    *int   `json:"portMax"`
	ICMPType   *int   `json:"icmpType"`
	ICMPCode   *int   `json:"icmpCode"`
	Stateless  bool   `json:"stateless"`
}

func (s *Server) ociNetworkContext(rawAccountID any, region string) (*store.OCIAccount, OCIClient, string, string, error) {
	accountPtr, err := optionalAccountID(rawAccountID)
	if err != nil {
		return nil, nil, "", "", err
	}
	account, client, err := s.ociFor(accountPtr)
	if err != nil {
		return nil, nil, "", "", err
	}
	if strings.TrimSpace(region) == "" {
		region = account.Region
	}
	compartment := account.CompartmentOCID
	if compartment == "" {
		compartment = account.TenancyOCID
	}
	return account, client, region, compartment, nil
}

func ocidOK(value string) bool { return strings.HasPrefix(value, "ocid1.") }

func (s *Server) handleOCIVCNsList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	account, client, region, compartment, err := s.ociNetworkContext(query.Get("account_id"), query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = account
	vcns, err := client.ListVCNs(r.Context(), region, compartment)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 VCN 失敗: "+err.Error())
		return
	}
	subnets, _ := client.ListSubnets(r.Context(), region, compartment, "")
	lists, _ := client.ListSecurityLists(r.Context(), region, compartment, "")
	subnetCount := map[string]int{}
	for _, subnet := range subnets {
		subnetCount[subnet.VcnID]++
	}
	listCount := map[string]int{}
	for _, list := range lists {
		listCount[list.VcnID]++
	}
	for i := range vcns {
		vcns[i].SubnetCount = subnetCount[vcns[i].ID]
		vcns[i].SecurityListCount = listCount[vcns[i].ID]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": vcns, "region": region})
}

func (s *Server) handleOCIVCNDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "VCN OCID 格式無效")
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
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.DeleteVCN(r.Context(), region, id); err != nil {
		writeError(w, http.StatusBadGateway, "刪除 VCN 失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "vcn-delete", region, id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCISubnetsList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	account, client, region, compartment, err := s.ociNetworkContext(query.Get("account_id"), query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = account
	vcnFilter := strings.TrimSpace(query.Get("vcn_id"))
	subnets, err := client.ListSubnets(r.Context(), region, compartment, vcnFilter)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取子網失敗: "+err.Error())
		return
	}
	lists, _ := client.ListSecurityLists(r.Context(), region, compartment, "")
	vcns, _ := client.ListVCNs(r.Context(), region, compartment)
	listNames := map[string]string{}
	for _, list := range lists {
		listNames[list.ID] = list.Name
	}
	vcnNames := map[string]string{}
	for _, vcn := range vcns {
		vcnNames[vcn.ID] = vcn.Name
	}
	for i := range subnets {
		subnets[i].VcnName = vcnNames[subnets[i].VcnID]
		subnets[i].SecurityListNames = make([]string, 0, len(subnets[i].SecurityListIDs))
		for _, listID := range subnets[i].SecurityListIDs {
			name := listNames[listID]
			if name == "" {
				name = listID
			}
			subnets[i].SecurityListNames = append(subnets[i].SecurityListNames, name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": subnets, "region": region})
}

func (s *Server) handleOCISubnetDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "子網 OCID 格式無效")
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
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.DeleteSubnet(r.Context(), region, id); err != nil {
		writeError(w, http.StatusBadGateway, "刪除子網失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "subnet-delete", region, id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCISubnetUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "子網 OCID 格式無效")
		return
	}
	var body struct {
		AccountID       any      `json:"accountId"`
		Region          string   `json:"region"`
		SecurityListIDs []string `json:"securityListIds"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	if len(body.SecurityListIDs) == 0 {
		writeError(w, http.StatusBadRequest, "至少需要一份安全清單")
		return
	}
	for _, listID := range body.SecurityListIDs {
		if !ocidOK(strings.TrimSpace(listID)) {
			writeError(w, http.StatusBadRequest, "安全清單 OCID 格式無效")
			return
		}
	}
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.UpdateSubnetSecurityLists(r.Context(), region, id, body.SecurityListIDs); err != nil {
		writeError(w, http.StatusBadGateway, "更新子網安全清單失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "subnet-security-lists", region, id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCISecurityListsList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	_, client, region, compartment, err := s.ociNetworkContext(query.Get("account_id"), query.Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	lists, err := client.ListSecurityLists(r.Context(), region, compartment, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取安全清單失敗: "+err.Error())
		return
	}
	vcns, _ := client.ListVCNs(r.Context(), region, compartment)
	subnets, _ := client.ListSubnets(r.Context(), region, compartment, "")
	vcnNames := map[string]string{}
	for _, vcn := range vcns {
		vcnNames[vcn.ID] = vcn.Name
	}
	usage := map[string][]oci.NetworkListUse{}
	for _, subnet := range subnets {
		for i, listID := range subnet.SecurityListIDs {
			usage[listID] = append(usage[listID], oci.NetworkListUse{ID: subnet.ID, Name: subnet.Name, Primary: i == 0})
		}
	}
	filter := strings.TrimSpace(query.Get("vcn_id"))
	items := make([]oci.NetworkSecurityList, 0, len(lists))
	for _, list := range lists {
		if filter != "" && list.VcnID != filter {
			continue
		}
		list.VcnName = vcnNames[list.VcnID]
		list.Subnets = usage[list.ID]
		if list.Subnets == nil {
			list.Subnets = []oci.NetworkListUse{}
		}
		if list.Ingress == nil {
			list.Ingress = []oci.NetworkRule{}
		}
		if list.Egress == nil {
			list.Egress = []oci.NetworkRule{}
		}
		items = append(items, list)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "region": region})
}

func (s *Server) handleOCISecurityListCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		VcnID     string `json:"vcnId"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	if !ocidOK(body.VcnID) {
		writeError(w, http.StatusBadRequest, "VCN OCID 格式無效")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 255 {
		writeError(w, http.StatusBadRequest, "名稱必須為 1 至 255 個字元")
		return
	}
	account, client, region, compartment, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := client.CreateSecurityList(r.Context(), region, compartment, body.VcnID, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, "建立安全清單失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "security-list-create", region, item.ID, name)
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleOCISecurityListRename(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "安全清單 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		Name      string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 255 {
		writeError(w, http.StatusBadRequest, "安全清單名稱必須為 1 至 255 個字元")
		return
	}
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.RenameSecurityList(r.Context(), region, id, name); err != nil {
		writeError(w, http.StatusBadGateway, "重新命名安全清單失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "security-list-rename", region, id, name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCISecurityListDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "安全清單 OCID 格式無效")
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
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.DeleteSecurityList(r.Context(), region, id); err != nil {
		writeError(w, http.StatusBadGateway, "刪除安全清單失敗: "+err.Error())
		return
	}
	s.logOCIResource(account, "security-list-delete", region, id, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCISecurityRuleCreate(w http.ResponseWriter, r *http.Request) {
	s.handleOCISecurityRule(w, r, "add")
}
func (s *Server) handleOCISecurityRuleUpdate(w http.ResponseWriter, r *http.Request) {
	s.handleOCISecurityRule(w, r, "edit")
}
func (s *Server) handleOCISecurityRuleDelete(w http.ResponseWriter, r *http.Request) {
	s.handleOCISecurityRule(w, r, "delete")
}

func (s *Server) handleOCISecurityRule(w http.ResponseWriter, r *http.Request, mode string) {
	id := r.PathValue("id")
	if !ocidOK(id) {
		writeError(w, http.StatusBadRequest, "安全清單 OCID 格式無效")
		return
	}
	var body ociRuleBody
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容必須是有效 JSON。")
		return
	}
	if body.Direction != "ingress" && body.Direction != "egress" {
		writeError(w, http.StatusBadRequest, "規則方向無效")
		return
	}
	if mode != "add" && strings.TrimSpace(body.RuleKey) == "" {
		writeError(w, http.StatusBadRequest, "請提供 ruleKey")
		return
	}
	if mode != "delete" {
		if strings.TrimSpace(body.Protocol) == "" || strings.TrimSpace(body.CIDR) == "" {
			writeError(w, http.StatusBadRequest, "請提供 protocol 與 cidr")
			return
		}
	}
	account, client, region, _, err := s.ociNetworkContext(body.AccountID, body.Region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	input := oci.NetworkRuleInput{
		Direction: body.Direction, Protocol: body.Protocol, CIDR: body.CIDR,
		TargetType: body.TargetType, PortMin: body.PortMin, PortMax: body.PortMax,
		ICMPType: body.ICMPType, ICMPCode: body.ICMPCode, Stateless: body.Stateless,
	}
	switch mode {
	case "add":
		added, err := client.AddNetworkRule(r.Context(), region, id, input)
		if err != nil {
			writeError(w, http.StatusBadGateway, "新增安全清單規則失敗: "+err.Error())
			return
		}
		s.logOCIResource(account, "security-rule-add", region, id, body.Direction)
		writeJSON(w, http.StatusOK, map[string]any{"added": added})
	case "edit":
		if err := client.EditNetworkRule(r.Context(), region, id, body.Direction, body.RuleKey, input); err != nil {
			status := http.StatusBadGateway
			if strings.Contains(err.Error(), "規則已變更") {
				status = http.StatusConflict
			}
			writeError(w, status, "編輯安全清單規則失敗: "+err.Error())
			return
		}
		s.logOCIResource(account, "security-rule-edit", region, id, body.Direction)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		if err := client.RemoveNetworkRule(r.Context(), region, id, body.Direction, body.RuleKey); err != nil {
			status := http.StatusBadGateway
			if strings.Contains(err.Error(), "規則已變更") {
				status = http.StatusConflict
			}
			writeError(w, status, "刪除安全清單規則失敗: "+err.Error())
			return
		}
		s.logOCIResource(account, "security-rule-remove", region, id, body.Direction)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (s *Server) logOCIResource(account *store.OCIAccount, action, region, resourceID, displayName string) {
	detail := fmt.Sprintf(`{"resourceId":%q}`, resourceID)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, OCIAccountID: &account.ID, InstanceID: &resourceID,
		DisplayName: nilIfEmptyPtr(displayName), Region: &region, Status: "success", Detail: &detail,
	})
}

func nilIfEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
