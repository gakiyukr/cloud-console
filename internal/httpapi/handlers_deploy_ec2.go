// EC2 建機（SSE）。
package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"encoding/json"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleEC2OSOptions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"os": aws.DeployOSOptions()})
}

func (s *Server) handleEC2Deploy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID      int64  `json:"account_id"`
		Region         string `json:"region"`
		VPCID          string `json:"vpc_id"`
		OS             string `json:"os"`
		IPv6           bool   `json:"ipv6"`
		CredentialType string `json:"credential_type"`
		SSHKeyID       int64  `json:"ssh_key_id"`
		RootPassword   string `json:"root_password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	region := strings.TrimSpace(body.Region)
	vpcID := strings.TrimSpace(body.VPCID)
	osValue := strings.TrimSpace(body.OS)
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	if !ocidOK(vpcID) && !strings.HasPrefix(vpcID, "vpc-") {
		writeError(w, http.StatusBadRequest, "VPC ID 格式無效")
		return
	}
	if osValue == "" {
		writeError(w, http.StatusBadRequest, "請選擇作業系統")
		return
	}
	credential := aws.Credential{Type: strings.ToLower(strings.TrimSpace(body.CredentialType))}
	switch credential.Type {
	case "ssh_key":
		key, err := store.GetSSHPublicKey(s.deps.DB, body.SSHKeyID)
		if err != nil || key == nil {
			writeError(w, http.StatusBadRequest, "找不到指定的 SSH 公鑰，請先在設定頁新增。")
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
		writeError(w, http.StatusBadRequest, "登入憑證類型無效，必須是 ssh_key 或 password。")
		return
	}
	accountPtr := body.AccountID
	account, client, err := s.awsFor(r.Context(), &accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	stream := newSSEStream(w)
	result, deployErr := client.DeployEC2(r.Context(), region, vpcID, osValue, credential, body.IPv6,
		func(stage, message string) { stream.progress(stage, message) })
	if deployErr != nil {
		detail := deployErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "deploy_regional", AWSAccountID: &account.ID, Region: &region, Status: "failure", Detail: &detail,
		})
		stream.failure("部署失敗：" + deployErr.Error())
		return
	}
	management := map[string]any{"registered": false}
	name := fmt.Sprintf("%s-%s", region, result.InstanceID)
	if machineID, err := store.CreateMachine(s.deps.DB, store.Machine{
		AWSAccountID: &account.ID, Region: region, InstanceID: result.InstanceID,
		Name: name, Platform: "ec2",
	}); err == nil {
		management["registered"] = true
		management["machineId"] = machineID
	}
	stream.result(map[string]any{
		"instance_id": result.InstanceID, "state": result.State,
		"public_ip_address": result.PublicIP, "public_dns_name": result.PublicDNS,
		"private_ip_address": result.PrivateIP, "private_dns_name": result.PrivateDNS,
		"ipv6_address": result.IPv6Address, "subnet_id": result.SubnetID,
		"security_group_id": result.SecurityGroupID, "instance_type": result.InstanceType,
		"credential_type": result.CredentialType, "username": result.Username,
		"ready": result.Ready, "wait_error": result.WaitError, "warnings": result.Warnings,
		"management": management,
	})
	raw, _ := json.Marshal(map[string]any{
		"instance_id": result.InstanceID, "public_ip": result.PublicIP, "subnet_id": result.SubnetID,
	})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "deploy_regional", AWSAccountID: &account.ID, Region: &region,
		InstanceID: &result.InstanceID, Status: "success", Detail: &detail,
	})
}
