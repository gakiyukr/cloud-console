// AWS Wavelength Zone 查詢、初始化與建機。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

// wavelengthAccount 只解析帳號；供「列 Region 清單」這類不需要 region 的端點使用。
func (s *Server) wavelengthAccount(w http.ResponseWriter, r *http.Request) (*store.AWSAccount, AWSClient, bool) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return nil, nil, false
	}
	account, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	return account, client, true
}

// wavelengthAWS 解析帳號並要求 region 查詢參數（Region 清單以外的端點使用）。
func (s *Server) wavelengthAWS(w http.ResponseWriter, r *http.Request) (*store.AWSAccount, AWSClient, string, bool) {
	account, client, ok := s.wavelengthAccount(w, r)
	if !ok {
		return nil, nil, "", false
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return nil, nil, "", false
	}
	return account, client, region, true
}

func (s *Server) handleWavelengthZones(w http.ResponseWriter, r *http.Request) {
	_, client, region, ok := s.wavelengthAWS(w, r)
	if !ok {
		return
	}
	zones, err := client.ListWavelengthZones(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Wavelength Zone 失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"zones": zones})
}

func (s *Server) handleWavelengthInstanceTypes(w http.ResponseWriter, r *http.Request) {
	_, client, region, ok := s.wavelengthAWS(w, r)
	if !ok {
		return
	}
	zone := strings.TrimSpace(r.URL.Query().Get("zone"))
	if zone == "" {
		writeError(w, http.StatusBadRequest, "請提供 zone")
		return
	}
	types, err := client.ListWavelengthInstanceTypes(r.Context(), region, zone)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取執行個體類型失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instanceTypes": types})
}

func (s *Server) handleWavelengthSubnets(w http.ResponseWriter, r *http.Request) {
	_, client, region, ok := s.wavelengthAWS(w, r)
	if !ok {
		return
	}
	vpcID := strings.TrimSpace(r.URL.Query().Get("vpc_id"))
	if !strings.HasPrefix(vpcID, "vpc-") {
		writeError(w, http.StatusBadRequest, "VPC ID 格式無效")
		return
	}
	subnets, err := client.ListWavelengthSubnets(r.Context(), region, vpcID, strings.TrimSpace(r.URL.Query().Get("zone")))
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取子網失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subnets": subnets})
}

func (s *Server) handleWavelengthInit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID int64  `json:"account_id"`
		Region    string `json:"region"`
		Zone      string `json:"zone"`
		VPCID     string `json:"vpc_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if !ociRegionPattern.MatchString(strings.TrimSpace(body.Region)) || strings.TrimSpace(body.Zone) == "" || !strings.HasPrefix(body.VPCID, "vpc-") {
		writeError(w, http.StatusBadRequest, "Region／Zone／VPC 參數無效")
		return
	}
	accountPtr := body.AccountID
	account, client, err := s.awsFor(r.Context(), &accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := client.InitializeWavelengthZone(r.Context(), strings.TrimSpace(body.Region), strings.TrimSpace(body.Zone), body.VPCID)
	if err != nil {
		detail := err.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "init_zone", AWSAccountID: &account.ID, Region: &body.Region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "Zone 初始化失敗: "+err.Error())
		return
	}
	raw, _ := json.Marshal(map[string]any{"zone": result.Zone, "subnet_id": result.SubnetID})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "init_zone", AWSAccountID: &account.ID, Region: &body.Region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result, "message": "Zone 已初始化。"})
}

func (s *Server) handleWavelengthDeploy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID       int64  `json:"account_id"`
		Region          string `json:"region"`
		Zone            string `json:"zone"`
		VPCID           string `json:"vpc_id"`
		SubnetID        string `json:"subnet_id"`
		OS              string `json:"os"`
		InstanceType    string `json:"instance_type"`
		EnableForwarder bool   `json:"enable_forwarder"`
		CredentialType  string `json:"credential_type"`
		SSHKeyID        int64  `json:"ssh_key_id"`
		RootPassword    string `json:"root_password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if !ociRegionPattern.MatchString(strings.TrimSpace(body.Region)) || strings.TrimSpace(body.Zone) == "" ||
		!strings.HasPrefix(body.VPCID, "vpc-") || !strings.HasPrefix(body.SubnetID, "subnet-") ||
		strings.TrimSpace(body.OS) == "" || strings.TrimSpace(body.InstanceType) == "" {
		writeError(w, http.StatusBadRequest, "Region／Zone／VPC／子網／OS／類型為必填")
		return
	}
	credential := aws.Credential{Type: strings.ToLower(strings.TrimSpace(body.CredentialType))}
	switch credential.Type {
	case "ssh_key":
		key, err := store.GetSSHPublicKey(s.deps.DB, body.SSHKeyID)
		if err != nil || key == nil {
			writeError(w, http.StatusBadRequest, "找不到指定的 SSH 公鑰。")
			return
		}
		credential.Keys = []string{key.PublicKey}
	case "password":
		if len(body.RootPassword) < 8 || len(body.RootPassword) > 128 {
			writeError(w, http.StatusBadRequest, "root 密碼長度須為 8-128")
			return
		}
		credential.Password = body.RootPassword
	default:
		writeError(w, http.StatusBadRequest, "登入憑證類型無效。")
		return
	}
	accountPtr := body.AccountID
	account, client, err := s.awsFor(r.Context(), &accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stream := newSSEStream(w)
	result, deployErr := client.DeployWavelength(r.Context(), strings.TrimSpace(body.Region), strings.TrimSpace(body.Zone),
		body.VPCID, body.SubnetID, strings.TrimSpace(body.OS), strings.TrimSpace(body.InstanceType), credential,
		func(stage, message string) { stream.progress(stage, message) })
	if deployErr != nil {
		detail := deployErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "deploy_wavelength", AWSAccountID: &account.ID, Region: &body.Region, Status: "failure", Detail: &detail,
		})
		stream.failure("Wavelength 部署失敗：" + deployErr.Error())
		return
	}
	management := map[string]any{"registered": false}
	if machineID, err := store.CreateMachine(s.deps.DB, store.Machine{
		AWSAccountID: &account.ID, Region: body.Region, InstanceID: result.InstanceID,
		Name: body.Zone + "-" + result.InstanceID, Platform: "ec2", IsWavelength: true,
	}); err == nil {
		management["registered"] = true
		management["machineId"] = machineID
	}
	var forwarder any
	if body.EnableForwarder && result.Ready {
		if fw, fwErr := client.DeployWavelengthForwarder(r.Context(), strings.TrimSpace(body.Region), strings.TrimSpace(body.Zone),
			body.VPCID, result.InstanceID, strings.TrimSpace(body.OS), credential,
			func(stage, message string) { stream.progress(stage, message) }); fwErr == nil {
			forwarder = map[string]any{
				"instance_id": fw.InstanceID, "public_ip_address": fw.PublicIP,
				"public_dns_name": fw.PublicDNS, "listen_port": fw.ListenPort, "ssh_command": fw.SSHCommand,
			}
		}
	}
	stream.result(map[string]any{
		"instance_id": result.InstanceID, "state": result.State, "carrier_ip": result.CarrierIP,
		"forwarder":          forwarder,
		"private_ip_address": result.PrivateIP, "private_dns_name": result.PrivateDNS,
		"subnet_id": result.SubnetID, "security_group_id": result.SecurityGroupID,
		"instance_type": result.InstanceType, "username": result.Username,
		"credential_type": result.CredentialType, "ready": result.Ready,
		"warnings": result.Warnings, "management": management,
	})
	raw, _ := json.Marshal(map[string]any{"instance_id": result.InstanceID, "carrier_ip": result.CarrierIP})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "deploy_wavelength", AWSAccountID: &account.ID, Region: &body.Region,
		InstanceID: &result.InstanceID, Status: "success", Detail: &detail,
	})
}
func (s *Server) handleWavelengthRegions(w http.ResponseWriter, r *http.Request) {
	// 列 Region 清單時使用者還沒選 region，不能走 wavelengthAWS 的 region 檢查。
	_, client, ok := s.wavelengthAccount(w, r)
	if !ok {
		return
	}
	// 只列 Wavelength 支援的母 Region，再隱藏帳號未啟用的；
	// 查詢啟用狀態失敗時退回完整支援清單，避免下拉整個不可用。
	enabled, err := client.ListEnabledEC2Regions(r.Context())
	if err != nil {
		logf("查詢帳號啟用 Region 失敗，退回 Wavelength 支援清單: %v", err)
		writeJSON(w, http.StatusOK, map[string]any{"regions": aws.WavelengthParentRegions})
		return
	}
	enabledSet := make(map[string]bool, len(enabled))
	for _, region := range enabled {
		enabledSet[region] = true
	}
	regions := []string{}
	for _, region := range aws.WavelengthParentRegions {
		if enabledSet[region] {
			regions = append(regions, region)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions})
}

func (s *Server) handleWavelengthVPCs(w http.ResponseWriter, r *http.Request) {
	_, client, region, ok := s.wavelengthAWS(w, r)
	if !ok {
		return
	}
	vpcs, err := client.ListVPCs(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 VPC 失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vpcs": vpcs})
}

func (s *Server) handleWavelengthOSOptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"os": aws.DeployOSOptions()})
}

func (s *Server) handleWavelengthInstances(w http.ResponseWriter, r *http.Request) {
	_, client, region, ok := s.wavelengthAWS(w, r)
	if !ok {
		return
	}
	zone := strings.TrimSpace(r.URL.Query().Get("zone"))
	vpcID := strings.TrimSpace(r.URL.Query().Get("vpc_id"))
	instances, err := client.ListWavelengthInstances(r.Context(), region, zone, vpcID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Wavelength 執行個體失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": instances})
}

func (s *Server) handleWavelengthForwarder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID      int64  `json:"account_id"`
		Region         string `json:"region"`
		Zone           string `json:"zone"`
		VPCID          string `json:"vpc_id"`
		InstanceID     string `json:"instance_id"`
		OS             string `json:"os"`
		CredentialType string `json:"credential_type"`
		SSHKeyID       int64  `json:"ssh_key_id"`
		RootPassword   string `json:"root_password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if strings.TrimSpace(body.Region) == "" || strings.TrimSpace(body.Zone) == "" || !strings.HasPrefix(body.VPCID, "vpc-") ||
		!strings.HasPrefix(body.InstanceID, "i-") || strings.TrimSpace(body.OS) == "" {
		writeError(w, http.StatusBadRequest, "Region／Zone／VPC／執行個體／OS 為必填")
		return
	}
	credential := aws.Credential{Type: strings.ToLower(strings.TrimSpace(body.CredentialType))}
	switch credential.Type {
	case "ssh_key":
		key, err := store.GetSSHPublicKey(s.deps.DB, body.SSHKeyID)
		if err != nil || key == nil {
			writeError(w, http.StatusBadRequest, "找不到指定的 SSH 公鑰。")
			return
		}
		credential.Keys = []string{key.PublicKey}
	case "password":
		if len(body.RootPassword) < 8 || len(body.RootPassword) > 128 {
			writeError(w, http.StatusBadRequest, "root 密碼長度須為 8-128")
			return
		}
		credential.Password = body.RootPassword
	default:
		writeError(w, http.StatusBadRequest, "登入憑證類型無效。")
		return
	}
	accountPtr := body.AccountID
	account, client, err := s.awsFor(r.Context(), &accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stream := newSSEStream(w)
	result, forwardErr := client.DeployWavelengthForwarder(r.Context(), strings.TrimSpace(body.Region), strings.TrimSpace(body.Zone),
		body.VPCID, body.InstanceID, strings.TrimSpace(body.OS), credential,
		func(stage, message string) { stream.progress(stage, message) })
	if forwardErr != nil {
		detail := forwardErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "deploy_forwarder", AWSAccountID: &account.ID, Region: &body.Region,
			InstanceID: &body.InstanceID, Status: "failure", Detail: &detail,
		})
		stream.failure("forwarder 部署失敗：" + forwardErr.Error())
		return
	}
	management := map[string]any{"registered": false}
	if machineID, err := store.CreateMachine(s.deps.DB, store.Machine{
		AWSAccountID: &account.ID, Region: body.Region, InstanceID: result.InstanceID,
		Name: body.Zone + "-forwarder", Platform: "ec2",
	}); err == nil {
		management["registered"] = true
		management["machineId"] = machineID
	}
	stream.result(map[string]any{
		"target_instance_id": result.TargetID, "target_private_ip": result.TargetPrivateIP,
		"forwarder": map[string]any{
			"instance_id": result.InstanceID, "public_ip_address": result.PublicIP,
			"public_dns_name": result.PublicDNS, "listen_port": result.ListenPort,
			"ssh_command": result.SSHCommand,
		},
		"management": management,
	})
	raw, _ := json.Marshal(map[string]any{"forwarder_instance_id": result.InstanceID, "listen_port": result.ListenPort})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "deploy_forwarder", AWSAccountID: &account.ID, Region: &body.Region,
		InstanceID: &result.InstanceID, Status: "success", Detail: &detail,
	})
}
