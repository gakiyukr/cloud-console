// Lightsail 建機（SSE）與選項查詢。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/aws"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleLightsailBlueprints(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	blueprints, err := client.ListLightsailBlueprints(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Blueprint 失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"blueprints": blueprints})
}

func (s *Server) handleLightsailBundles(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	bundles, err := client.ListLightsailBundles(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取方案失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bundles": bundles})
}

func (s *Server) handleLightsailRegions(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	regions, err := client.ListLightsailRegions(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Lightsail 區域失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions})
}

func (s *Server) handleLightsailDeploy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID      int64  `json:"account_id"`
		Region         string `json:"region"`
		BlueprintID    string `json:"blueprint_id"`
		BundleID       string `json:"bundle_id"`
		InstanceName   string `json:"instance_name"`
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
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	if strings.TrimSpace(body.BlueprintID) == "" || strings.TrimSpace(body.BundleID) == "" || strings.TrimSpace(body.InstanceName) == "" {
		writeError(w, http.StatusBadRequest, "映像、方案與執行個體名稱為必填")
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
	result, deployErr := client.DeployLightsail(r.Context(), region, body.BlueprintID, body.BundleID,
		body.InstanceName, credential, body.IPv6, func(stage, message string) { stream.progress(stage, message) })
	if deployErr != nil {
		detail := deployErr.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "deploy_lightsail", AWSAccountID: &account.ID, Region: &region, Status: "failure", Detail: &detail,
		})
		stream.failure("部署失敗：" + deployErr.Error())
		return
	}
	management := map[string]any{"registered": false}
	if machineID, err := store.CreateMachine(s.deps.DB, store.Machine{
		AWSAccountID: &account.ID, Region: region, InstanceID: result.InstanceID,
		Name: result.InstanceName, Platform: "lightsail",
	}); err == nil {
		management["registered"] = true
		management["machineId"] = machineID
	}
	stream.result(map[string]any{
		"instance_id": result.InstanceID, "instance_name": result.InstanceName, "region": result.Region,
		"blueprint_id": result.BlueprintID, "bundle_id": result.BundleID,
		"public_ip_address": result.PublicIP, "ipv6_address": result.IPv6Address,
		"ip_address_type": result.IPAddressType, "static_ip_name": result.StaticIPName,
		"username": result.Username, "credential_type": result.CredentialType,
		"ready": result.Ready, "warnings": result.Warnings, "management": management,
	})
	raw, _ := json.Marshal(map[string]any{"instance_name": result.InstanceName, "public_ip": result.PublicIP})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "deploy_lightsail", AWSAccountID: &account.ID, Region: &region,
		InstanceID: &result.InstanceID, Status: "success", Detail: &detail,
	})
}

func (s *Server) handleLightsailInstances(w http.ResponseWriter, r *http.Request) {
	accountID, err := parseOptionalID(r.URL.Query().Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "地區格式無效")
		return
	}
	_, client, err := s.awsFor(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instances, err := client.ListLightsail(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 Lightsail 執行個體失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": instances, "region": region})
}
