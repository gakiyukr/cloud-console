// 阿里雲帳號（AccessKey）管理。
package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

// validateAliyunSite 驗證站點欄位；空值代表不指定（沿用現值或預設中國站）。
func validateAliyunSite(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "", "china", "international":
		return ""
	}
	return "站點必須為 china（中國站）或 international（國際站）。"
}

// aliyunCredentials 解密帳號的 AccessKey／Secret；帳號不存在或已停用時回錯誤。
func (s *Server) aliyunCredentials(id int64) (*store.AliyunAccount, string, string, error) {
	account, err := store.GetAliyunAccount(s.deps.DB, id)
	if err != nil {
		return nil, "", "", err
	}
	if account == nil {
		return nil, "", "", fmt.Errorf("找不到指定的阿里雲帳號")
	}
	if !account.Enabled {
		return nil, "", "", fmt.Errorf("此阿里雲帳號已停用")
	}
	plain, err := appcrypto.Decrypt(s.deps.Key, account.SecretCiphertext, account.SecretIV, appcrypto.AliyunAAD)
	if err != nil {
		return nil, "", "", fmt.Errorf("解密阿里雲 Secret 失敗")
	}
	return account, account.AccessKeyID, string(plain), nil
}

func publicAliyunAccount(item store.AliyunAccount) map[string]any {
	return map[string]any{
		"id": item.ID, "name": item.Name, "accessKeyId": item.AccessKeyID,
		"secretHint": item.SecretHint, "enabled": item.Enabled,
		// region 有存但從未回傳；站點決定費用中心端點與 CDT 免費額度，一併送出。
		"region": item.Region, "site": item.Site,
		"createdAt": item.CreatedAt, "updatedAt": item.UpdatedAt,
	}
}

func (s *Server) handleAliyunAccountsList(w http.ResponseWriter, r *http.Request) {
	accounts, err := store.ListAliyunAccounts(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取阿里雲帳號失敗")
		return
	}
	out := make([]map[string]any, 0, len(accounts))
	for _, item := range accounts {
		out = append(out, publicAliyunAccount(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

func (s *Server) handleAliyunAccountCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		AccessKeyID string `json:"accessKeyId"`
		Secret      string `json:"secret"`
		Region      string `json:"region"`
		Site        string `json:"site"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if msg := validateAliyunSite(body.Site); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	name := strings.TrimSpace(body.Name)
	ak := strings.TrimSpace(body.AccessKeyID)
	sk := strings.TrimSpace(body.Secret)
	region := strings.TrimSpace(body.Region)
	if name == "" || len(name) > 80 {
		writeError(w, http.StatusBadRequest, "帳號名稱必須為 1 至 80 個字元。")
		return
	}
	if ak == "" || sk == "" {
		writeError(w, http.StatusBadRequest, "AccessKey ID 與 Secret 為必填。")
		return
	}
	ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(sk), appcrypto.AliyunAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Secret 加密失敗")
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	account, err := store.CreateAliyunAccount(s.deps.DB, name, ak, ciphertext, iv, lastRunes(sk, 4), region, body.Site, enabled)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "阿里雲帳號名稱已存在。")
			return
		}
		writeError(w, http.StatusInternalServerError, "建立阿里雲帳號失敗")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "account": publicAliyunAccount(*account)})
}

func (s *Server) handleAliyunAccountUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	existing, err := store.GetAliyunAccount(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "找不到指定的阿里雲帳號。")
		return
	}
	var body struct {
		Name        string `json:"name"`
		AccessKeyID string `json:"accessKeyId"`
		Secret      string `json:"secret"`
		Region      string `json:"region"`
		Site        string `json:"site"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if msg := validateAliyunSite(body.Site); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = existing.Name
	}
	site := strings.TrimSpace(body.Site)
	if site == "" {
		site = existing.Site
	}
	ak := strings.TrimSpace(body.AccessKeyID)
	if ak == "" {
		ak = existing.AccessKeyID
	}
	region := strings.TrimSpace(body.Region)
	if region == "" {
		region = existing.Region
	}
	enabled := existing.Enabled
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	ciphertext, iv, hint := existing.SecretCiphertext, existing.SecretIV, existing.SecretHint
	decryptedSecret := ""
	if strings.TrimSpace(body.Secret) != "" {
		decryptedSecret = strings.TrimSpace(body.Secret)
		ciphertext, iv, err = appcrypto.Encrypt(s.deps.Key, []byte(decryptedSecret), appcrypto.AliyunAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Secret 加密失敗")
			return
		}
		hint = lastRunes(decryptedSecret, 4)
	} else if plain, decErr := appcrypto.Decrypt(s.deps.Key, existing.SecretCiphertext, existing.SecretIV, appcrypto.AliyunAAD); decErr == nil {
		decryptedSecret = string(plain)
	}
	if err := store.UpdateAliyunAccount(s.deps.DB, id, name, ak, ciphertext, iv, hint, region, site, enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "更新阿里雲帳號失敗")
		return
	}
	// 同步守護設定中引用此帳號的實例，避免 AK/SK 過期。
	if decryptedSecret != "" {
		s.syncGuardAliyunCredentials(id, ak, decryptedSecret)
	}
	account, _ := store.GetAliyunAccount(s.deps.DB, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": publicAliyunAccount(*account)})
}

func (s *Server) syncGuardAliyunCredentials(accountID int64, ak, sk string) {
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return
	}
	users, _ := cfg["users"].([]any)
	changed := false
	for _, raw := range users {
		user, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if int64(guardconfig.GetFloat(user, "account_id", 0)) != accountID {
			continue
		}
		user["ak"] = ak
		user["sk"] = sk
		changed = true
	}
	if changed {
		_ = guardconfig.Save(s.deps.GuardPaths.Config, cfg)
	}
}

func (s *Server) handleAliyunAccountDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err == nil {
		users, _ := cfg["users"].([]any)
		for _, raw := range users {
			if user, ok := raw.(map[string]any); ok && int64(guardconfig.GetFloat(user, "account_id", 0)) == id {
				writeError(w, http.StatusConflict, "此帳號仍被守護實例引用，請先移除或改用其他帳號。")
				return
			}
		}
	}
	deleted, err := store.DeleteAliyunAccount(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "刪除阿里雲帳號失敗")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "找不到指定的阿里雲帳號。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
