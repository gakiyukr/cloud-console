// 人機驗證渠道設定與分享頁驗證。
package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/captcha"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type captchaProviderDef struct {
	ID               string
	Name             string
	RequiresEndpoint bool
}

var captchaProviders = []captchaProviderDef{
	{ID: "cap", Name: "Cap", RequiresEndpoint: true},
	{ID: "turnstile", Name: "Cloudflare Turnstile"},
	{ID: "hcaptcha", Name: "hCaptcha"},
}

func (s *Server) captchaProviderPublic(def captchaProviderDef, item *store.CaptchaProvider) map[string]any {
	public := map[string]any{
		"provider": def.ID, "name": def.Name, "enabled": false, "configured": false,
		"endpoint": "", "siteKey": "", "secretHint": nil,
	}
	if item == nil {
		return public
	}
	public["enabled"] = item.Enabled
	public["endpoint"] = item.Endpoint
	public["siteKey"] = item.SiteKey
	public["configured"] = item.SecretCiphertext != "" && item.SiteKey != "" &&
		(!def.RequiresEndpoint || item.Endpoint != "")
	if item.SecretHint != "" {
		public["secretHint"] = "····" + item.SecretHint
	}
	return public
}

func (s *Server) handleCaptchaSettingsGet(w http.ResponseWriter, r *http.Request) {
	stored, err := store.ListCaptchaProviders(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取人機驗證設定失敗")
		return
	}
	providers := make([]map[string]any, 0, len(captchaProviders))
	for _, def := range captchaProviders {
		item := stored[def.ID]
		providers = append(providers, s.captchaProviderPublic(def, &item))
	}
	global, _ := store.GetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": global == "1",
		"configured": func() bool {
			for _, def := range captchaProviders {
				item := stored[def.ID]
				if item.Enabled && item.SecretCiphertext != "" && item.SiteKey != "" && (!def.RequiresEndpoint || item.Endpoint != "") {
					return true
				}
			}
			return false
		}(),
		"providers": providers,
	})
}

func (s *Server) handleCaptchaSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	if global, ok := body["captchaEnabled"].(bool); ok {
		if err := store.SetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey, map[bool]string{true: "1", false: "0"}[global]); err != nil {
			writeError(w, http.StatusInternalServerError, "儲存人機驗證開關失敗")
			return
		}
		if stringValue(body["provider"]) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": global})
			return
		}
	}
	provider := strings.ToLower(strings.TrimSpace(stringValue(body["provider"])))
	var def *captchaProviderDef
	for index := range captchaProviders {
		if captchaProviders[index].ID == provider {
			def = &captchaProviders[index]
			break
		}
	}
	if def == nil {
		writeError(w, http.StatusBadRequest, "不支援的人機驗證渠道。")
		return
	}
	endpoint := strings.TrimRight(strings.TrimSpace(stringValue(body["endpoint"])), "/")
	siteKey := strings.TrimSpace(stringValue(body["siteKey"]))
	secret := strings.TrimSpace(stringValue(body["secret"]))
	enabled := true
	if value, ok := body["enabled"].(bool); ok {
		enabled = value
	}
	if def.RequiresEndpoint {
		if endpoint == "" {
			writeError(w, http.StatusBadRequest, "請輸入 Cap 實例地址（例如：https://cap.example.com）。")
			return
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			writeError(w, http.StatusBadRequest, "Cap 實例地址必須以 http:// 或 https:// 開頭。")
			return
		}
	}
	if siteKey == "" {
		writeError(w, http.StatusBadRequest, "請輸入站點公鑰（Site Key）。")
		return
	}
	existing, err := store.GetCaptchaProvider(s.deps.DB, provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取人機驗證設定失敗")
		return
	}
	ciphertext, iv, hint := "", "", ""
	if existing != nil {
		ciphertext, iv, hint = existing.SecretCiphertext, existing.SecretIV, existing.SecretHint
	}
	if secret != "" {
		ciphertext, iv, err = appcrypto.Encrypt(s.deps.Key, []byte(secret), appcrypto.CaptchaSecretAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "密鑰加密失敗")
			return
		}
		hint = lastRunes(secret, 4)
	}
	if ciphertext == "" {
		writeError(w, http.StatusBadRequest, "請輸入驗證私鑰（Secret Key）。")
		return
	}
	if err := store.SaveCaptchaProvider(s.deps.DB, store.CaptchaProvider{
		Provider: provider, Enabled: enabled, Endpoint: endpoint, SiteKey: siteKey,
	}, ciphertext, iv, hint); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存人機驗證設定失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "provider": provider})
}

func (s *Server) handleCaptchaSettingsDelete(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	if provider == "" {
		writeError(w, http.StatusBadRequest, "請指定渠道。")
		return
	}
	if err := store.DeleteCaptchaProvider(s.deps.DB, provider); err != nil {
		writeError(w, http.StatusInternalServerError, "移除人機驗證設定失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// activeCaptchaProviders 回傳已啟用且配置完成、可給訪客使用的渠道。
func (s *Server) activeCaptchaProviders() ([]map[string]any, bool) {
	global, _ := store.GetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey)
	if global != "1" {
		return []map[string]any{}, false
	}
	stored, err := store.ListCaptchaProviders(s.deps.DB)
	if err != nil {
		return []map[string]any{}, false
	}
	out := []map[string]any{}
	for _, def := range captchaProviders {
		item := stored[def.ID]
		if !item.Enabled || item.SecretCiphertext == "" || item.SiteKey == "" || (def.RequiresEndpoint && item.Endpoint == "") {
			continue
		}
		row := map[string]any{"provider": def.ID, "name": def.Name, "siteKey": item.SiteKey}
		if item.Endpoint != "" {
			row["endpoint"] = item.Endpoint
		}
		out = append(out, row)
	}
	return out, len(out) > 0
}

func (s *Server) verifyCaptcha(ctx context.Context, provider, token string) error {
	item, err := store.GetCaptchaProvider(s.deps.DB, strings.ToLower(provider))
	if err != nil {
		return err
	}
	if item == nil || !item.Enabled || item.SecretCiphertext == "" || item.SecretIV == "" {
		return errCaptchaNotConfigured
	}
	secret, err := appcrypto.Decrypt(s.deps.Key, item.SecretCiphertext, item.SecretIV, appcrypto.CaptchaSecretAAD)
	if err != nil {
		return err
	}
	return captcha.Verify(ctx, captcha.Config{
		Provider: provider, Endpoint: item.Endpoint, SiteKey: item.SiteKey, Secret: string(secret),
	}, token)
}

var errCaptchaNotConfigured = &captchaError{"人機驗證渠道未啟用或尚未配置"}

type captchaError struct{ message string }

func (e *captchaError) Error() string { return e.message }
