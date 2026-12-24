// 分享頁全域設定（目前為人機驗證總開關）。
package httpapi

import (
	"net/http"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleShareSettingsGet(w http.ResponseWriter, r *http.Request) {
	value, err := store.GetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取分享設定失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"captchaEnabled": value == "1"})
}

func (s *Server) handleShareSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CaptchaEnabled *bool `json:"captchaEnabled"`
	}
	if err := readJSON(r, &body); err != nil || body.CaptchaEnabled == nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	value := "0"
	if *body.CaptchaEnabled {
		value = "1"
	}
	if err := store.SetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey, value); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存分享設定失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "captchaEnabled": *body.CaptchaEnabled})
}
