package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type awsAccountInput struct {
	Name            string `json:"name"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
	Enabled         *bool  `json:"enabled"`
	IsDefault       *bool  `json:"isDefault"`
	ProxyID         *int64 `json:"proxyId"`
}

type ociAccountInput struct {
	Name            string `json:"name"`
	TenancyOCID     string `json:"tenancyOcid"`
	UserOCID        string `json:"userOcid"`
	Fingerprint     string `json:"fingerprint"`
	Region          string `json:"region"`
	CompartmentOCID string `json:"compartmentOcid"`
	PrivateKeyPEM   string `json:"privateKeyPem"`
	Enabled         *bool  `json:"enabled"`
	IsDefault       *bool  `json:"isDefault"`
	ProxyID         *int64 `json:"proxyId"`
}

func (s *Server) awsFor(ctx context.Context, accountID *int64) (*store.AWSAccount, AWSClient, error) {
	var account *store.AWSAccount
	var err error
	if accountID != nil && *accountID > 0 {
		account, err = store.GetAWSAccount(s.deps.DB, *accountID)
	} else {
		account, err = store.GetDefaultAWSAccount(s.deps.DB)
	}
	if err != nil {
		return nil, nil, err
	}
	if account == nil {
		return nil, nil, fmt.Errorf("尚未設定可用的 AWS 帳號")
	}
	if !account.Enabled {
		return nil, nil, fmt.Errorf("指定的 AWS 帳號已停用")
	}
	client, err := s.deps.AWSFactory(ctx, *account)
	if err != nil {
		return nil, nil, err
	}
	return account, client, nil
}

func (s *Server) ociFor(accountID *int64) (*store.OCIAccount, OCIClient, error) {
	var account *store.OCIAccount
	var err error
	if accountID != nil && *accountID > 0 {
		account, err = store.GetOCIAccount(s.deps.DB, *accountID)
	} else {
		account, err = store.GetDefaultOCIAccount(s.deps.DB)
	}
	if err != nil {
		return nil, nil, err
	}
	if account == nil {
		return nil, nil, fmt.Errorf("尚未設定可用的 OCI 帳號")
	}
	if !account.Enabled {
		return nil, nil, fmt.Errorf("指定的 OCI 帳號已停用")
	}
	client, err := s.deps.OCIFactory(*account)
	if err != nil {
		return nil, nil, err
	}
	return account, client, nil
}

func decodeAWSAccount(r *http.Request) (awsAccountInput, error) {
	var in awsAccountInput
	if err := readJSON(r, &in); err != nil {
		return in, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return in, fmt.Errorf("帳號名稱必須為 1 至 80 個字元")
	}
	return in, nil
}

func (s *Server) handleAccountsList(w http.ResponseWriter, r *http.Request) {
	accounts, err := store.ListAWSAccounts(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 AWS 帳號失敗")
		return
	}
	if accounts == nil {
		accounts = []store.AWSAccount{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Server) handleAccountsCreate(w http.ResponseWriter, r *http.Request) {
	in, err := decodeAWSAccount(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.AccessKeyID == "" || in.SecretAccessKey == "" {
		writeError(w, http.StatusBadRequest, "Access Key ID 與 Secret Access Key 為必填")
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	isDefault := in.IsDefault != nil && *in.IsDefault
	if !enabled && isDefault {
		writeError(w, http.StatusBadRequest, "預設 AWS 帳號必須保持啟用")
		return
	}
	plain, _ := json.Marshal(map[string]string{
		"accessKeyId":     strings.TrimSpace(in.AccessKeyID),
		"secretAccessKey": in.SecretAccessKey,
		"sessionToken":    in.SessionToken,
	})
	ciphertext, iv, err := crypto.Encrypt(s.deps.Key, plain, crypto.AWSAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "憑證加密失敗")
		return
	}
	hint := strings.TrimSpace(in.AccessKeyID)
	if len(hint) > 4 {
		hint = hint[len(hint)-4:]
	}
	id, err := store.CreateAWSAccount(s.deps.DB, store.NewAWSAccount{
		Name: in.Name, CredentialCiphertext: ciphertext, CredentialIV: iv,
		AccessKeyHint: hint, EncryptionKeyVersion: 1, Enabled: enabled, IsDefault: isDefault, ProxyID: in.ProxyID,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "AWS 帳號名稱已存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, _ := store.GetAWSAccount(s.deps.DB, id)
	warning := ""
	// best-effort 區域快取；憑證錯誤不阻擋帳號建立。
	if client, clientErr := s.deps.AWSFactory(r.Context(), *account); clientErr == nil {
		if regions, err := client.ListEC2Regions(r.Context()); err == nil {
			_ = store.ReplaceAccountRegions(s.deps.DB, id, "ec2", regions)
		}
		if regions, err := client.ListLightsailRegions(r.Context()); err == nil {
			_ = store.ReplaceAccountRegions(s.deps.DB, id, "lightsail", regions)
		}
	} else {
		warning = "帳號已建立，但區域快取尚未建立（" + clientErr.Error() + "）；開機器時會自動重試。"
	}
	writeJSON(w, http.StatusCreated, map[string]any{"account": account, "regionCacheWarning": nilIfEmpty(warning)})
}

func (s *Server) handleAccountsUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := store.GetAWSAccount(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "AWS 帳號不存在")
		return
	}
	in, err := decodeAWSAccount(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	enabled := existing.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	isDefault := existing.IsDefault
	if in.IsDefault != nil {
		isDefault = *in.IsDefault
	}
	if isDefault && !enabled {
		writeError(w, http.StatusBadRequest, "預設 AWS 帳號必須保持啟用")
		return
	}
	if existing.IsDefault && !isDefault {
		writeError(w, http.StatusConflict, "請先將另一個 AWS 帳號設為預設")
		return
	}
	ciphertext, iv, hint, version := existing.CredentialCiphertext, existing.CredentialIV, existing.AccessKeyHint, existing.EncryptionKeyVersion
	if in.AccessKeyID != "" || in.SecretAccessKey != "" {
		if in.AccessKeyID == "" || in.SecretAccessKey == "" {
			writeError(w, http.StatusBadRequest, "更新憑證時 Access Key ID 與 Secret Access Key 必須同時提供")
			return
		}
		plain, _ := json.Marshal(map[string]string{
			"accessKeyId": strings.TrimSpace(in.AccessKeyID), "secretAccessKey": in.SecretAccessKey, "sessionToken": in.SessionToken,
		})
		ciphertext, iv, err = crypto.Encrypt(s.deps.Key, plain, crypto.AWSAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "憑證加密失敗")
			return
		}
		hint = strings.TrimSpace(in.AccessKeyID)
		if len(hint) > 4 {
			hint = hint[len(hint)-4:]
		}
		version = 1
	}
	if err := store.UpdateAWSAccount(s.deps.DB, id, store.AWSAccountUpdate{
		Name: in.Name, CredentialCiphertext: ciphertext, CredentialIV: iv, AccessKeyHint: hint,
		EncryptionKeyVersion: version, Enabled: enabled, IsDefault: isDefault, ProxyID: in.ProxyID,
	}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "AWS 帳號名稱已存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, _ := store.GetAWSAccount(s.deps.DB, id)
	writeJSON(w, http.StatusOK, map[string]any{"account": account})
}

func (s *Server) handleAccountsDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	machines, err := store.ListMachines(s.deps.DB, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取機器清單失敗")
		return
	}
	for _, machine := range machines {
		if machine.AWSAccountID != nil && *machine.AWSAccountID == id {
			writeError(w, http.StatusConflict, "此帳號仍有受管機器，請先移除或轉移機器")
			return
		}
	}
	if err := store.DeleteAWSAccount(s.deps.DB, id); err != nil {
		writeError(w, http.StatusInternalServerError, "刪除 AWS 帳號失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAccountsTest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.awsFor(r.Context(), &id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := client.ListEC2Regions(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, "AWS 憑證驗證失敗: "+err.Error())
		return
	}
	_ = store.MarkAWSVerified(s.deps.DB, account.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "AWS 憑證驗證成功"})
}

func (s *Server) handleAccountRegions(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, err := s.awsFor(r.Context(), &id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	regions, err := client.ListEC2Regions(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 AWS 區域失敗: "+err.Error())
		return
	}
	out := make([]map[string]string, 0, len(regions))
	for _, region := range regions {
		out = append(out, map[string]string{"region": region, "optInStatus": "opt-in-not-required"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": out})
}

// ---------- OCI accounts ----------

func decodeOCIAccount(r *http.Request) (ociAccountInput, error) {
	var in ociAccountInput
	if err := readJSON(r, &in); err != nil {
		return in, err
	}
	in.Name = strings.TrimSpace(in.Name)
	in.TenancyOCID = strings.TrimSpace(in.TenancyOCID)
	in.UserOCID = strings.TrimSpace(in.UserOCID)
	in.Fingerprint = strings.TrimSpace(in.Fingerprint)
	in.Region = strings.TrimSpace(in.Region)
	in.CompartmentOCID = strings.TrimSpace(in.CompartmentOCID)
	if in.Name == "" || len(in.Name) > 80 {
		return in, fmt.Errorf("帳號名稱必須為 1 至 80 個字元")
	}
	if in.TenancyOCID == "" || in.UserOCID == "" || in.Fingerprint == "" || in.Region == "" {
		return in, fmt.Errorf("Tenancy OCID、User OCID、Fingerprint 與 Region 為必填")
	}
	return in, nil
}

func (s *Server) handleOCIAccountsList(w http.ResponseWriter, r *http.Request) {
	accounts, err := store.ListOCIAccounts(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 OCI 帳號失敗")
		return
	}
	if accounts == nil {
		accounts = []store.OCIAccount{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Server) handleOCIAccountsCreate(w http.ResponseWriter, r *http.Request) {
	in, err := decodeOCIAccount(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(in.PrivateKeyPEM) == "" {
		writeError(w, http.StatusBadRequest, "PEM 私鑰為必填")
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	isDefault := in.IsDefault != nil && *in.IsDefault
	if !enabled && isDefault {
		writeError(w, http.StatusBadRequest, "預設 OCI 帳號必須保持啟用")
		return
	}
	plain, _ := json.Marshal(map[string]string{"privateKeyPem": in.PrivateKeyPEM})
	ciphertext, iv, err := crypto.Encrypt(s.deps.Key, plain, crypto.OCIAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "憑證加密失敗")
		return
	}
	compartment := in.CompartmentOCID
	if compartment == "" {
		compartment = in.TenancyOCID
	}
	hint := in.Fingerprint
	if len(hint) > 5 {
		hint = hint[len(hint)-5:]
	}
	id, err := store.CreateOCIAccount(s.deps.DB, store.NewOCIAccount{
		Name: in.Name, TenancyOCID: in.TenancyOCID, UserOCID: in.UserOCID, Fingerprint: in.Fingerprint,
		Region: in.Region, CompartmentOCID: compartment, KeyCiphertext: ciphertext, KeyIV: iv, KeyHint: hint,
		EncryptionKeyVersion: 1, Enabled: enabled, IsDefault: isDefault, ProxyID: in.ProxyID,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "OCI 帳號名稱已存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, _ := store.GetOCIAccount(s.deps.DB, id)
	warning := ""
	if client, clientErr := s.deps.OCIFactory(*account); clientErr == nil {
		if regions, err := client.ListRegions(r.Context()); err == nil {
			_ = store.ReplaceOCIRegions(s.deps.DB, id, toStoreRegions(regions))
		}
	} else {
		warning = "帳號已建立，但訂閱區域快取尚未建立（" + clientErr.Error() + "）。"
	}
	writeJSON(w, http.StatusCreated, map[string]any{"account": account, "regionCacheWarning": nilIfEmpty(warning)})
}

func (s *Server) handleOCIAccountsUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := store.GetOCIAccount(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "OCI 帳號不存在")
		return
	}
	in, err := decodeOCIAccount(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	enabled := existing.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	isDefault := existing.IsDefault
	if in.IsDefault != nil {
		isDefault = *in.IsDefault
	}
	if isDefault && !enabled {
		writeError(w, http.StatusBadRequest, "預設 OCI 帳號必須保持啟用")
		return
	}
	if existing.IsDefault && !isDefault {
		writeError(w, http.StatusConflict, "請先將另一個 OCI 帳號設為預設")
		return
	}
	ciphertext, iv, hint := existing.KeyCiphertext, existing.KeyIV, existing.KeyHint
	if strings.TrimSpace(in.PrivateKeyPEM) != "" {
		plain, _ := json.Marshal(map[string]string{"privateKeyPem": in.PrivateKeyPEM})
		ciphertext, iv, err = crypto.Encrypt(s.deps.Key, plain, crypto.OCIAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "憑證加密失敗")
			return
		}
		hint = in.Fingerprint
		if len(hint) > 5 {
			hint = hint[len(hint)-5:]
		}
	}
	compartment := in.CompartmentOCID
	if compartment == "" {
		compartment = in.TenancyOCID
	}
	if err := store.UpdateOCIAccount(s.deps.DB, id, store.OCIAccountUpdate{
		Name: in.Name, TenancyOCID: in.TenancyOCID, UserOCID: in.UserOCID, Fingerprint: in.Fingerprint,
		Region: in.Region, CompartmentOCID: compartment, KeyCiphertext: ciphertext, KeyIV: iv, KeyHint: hint,
		Enabled: enabled, IsDefault: isDefault, ProxyID: in.ProxyID,
	}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "OCI 帳號名稱已存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, _ := store.GetOCIAccount(s.deps.DB, id)
	writeJSON(w, http.StatusOK, map[string]any{"account": account})
}

func (s *Server) handleOCIAccountsDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := store.DeleteOCIAccount(s.deps.DB, id); err != nil {
		writeError(w, http.StatusInternalServerError, "刪除 OCI 帳號失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOCIAccountsTest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, err := s.ociFor(&id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := client.ListRegions(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, "OCI 憑證驗證失敗: "+err.Error())
		return
	}
	_ = store.MarkOCIVerified(s.deps.DB, account.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "OCI 憑證驗證成功"})
}

func (s *Server) handleOCIRegionsGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	force := r.URL.Query().Get("refresh") == "1"
	if !force {
		regions, err := store.ListOCIRegions(s.deps.DB, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "讀取區域快取失敗")
			return
		}
		if len(regions) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"regions": regions, "cached": true})
			return
		}
	}
	regions, err := s.refreshOCIRegions(r, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions, "cached": false})
}

func (s *Server) handleOCIRegionsRefresh(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	regions, err := s.refreshOCIRegions(r, id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "regions": regions, "count": len(regions),
		"message": fmt.Sprintf("已更新訂閱區域快取（共 %d 區）。", len(regions)),
	})
}

func (s *Server) refreshOCIRegions(r *http.Request, id int64) ([]store.Region, error) {
	_, client, err := s.ociFor(&id)
	if err != nil {
		return nil, err
	}
	regions, err := client.ListRegions(r.Context())
	if err != nil {
		return nil, fmt.Errorf("讀取 OCI 訂閱區域失敗: %w", err)
	}
	stored := toStoreRegions(regions)
	if err := store.ReplaceOCIRegions(s.deps.DB, id, stored); err != nil {
		return nil, err
	}
	return stored, nil
}

func toStoreRegions(regions []oci.Region) []store.Region {
	out := make([]store.Region, 0, len(regions))
	for _, region := range regions {
		out = append(out, store.Region{
			Region: region.Name, RegionKey: region.Key, IsHome: region.IsHome, Status: region.Status,
		})
	}
	return out
}

func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// 保留 sql 匯入供未來查詢使用。
var _ = sql.ErrNoRows
var _ = errors.Is

func (s *Server) handleAccountRegionEnable(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region string `json:"region"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	region := strings.TrimSpace(body.Region)
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "Region 格式無效")
		return
	}
	account, client, err := s.awsFor(r.Context(), &id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.EnableRegion(r.Context(), region); err != nil {
		detail := err.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "enable_region", AWSAccountID: &account.ID, Region: &region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "開通 Region 失敗: "+err.Error())
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "enable_region", AWSAccountID: &account.ID, Region: &region, Status: "success",
	})
	_ = store.AddAccountRegion(s.deps.DB, account.ID, "ec2", region)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "message": "已送出開通 " + region + " 的請求，開通程序需數分鐘，稍後可重新載入確認狀態。",
	})
}
