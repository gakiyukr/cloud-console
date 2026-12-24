// SSH 公鑰庫 API。
package httpapi

import (
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/store"
)

func validSSHPublicKey(value string) bool {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) < 2 {
		return false
	}
	switch fields[0] {
	case "ssh-rsa", "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		return len(value) <= 16*1024
	}
	return false
}

func (s *Server) handleSSHKeysList(w http.ResponseWriter, r *http.Request) {
	keys, err := store.ListSSHPublicKeys(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 SSH 公鑰失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) handleSSHKeyCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label     string `json:"label"`
		PublicKey string `json:"publicKey"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	label := strings.TrimSpace(body.Label)
	publicKey := strings.TrimSpace(body.PublicKey)
	if label == "" || len(label) > 80 {
		writeError(w, http.StatusBadRequest, "公鑰名稱必須為 1 至 80 個字元。")
		return
	}
	if !validSSHPublicKey(publicKey) {
		writeError(w, http.StatusBadRequest, "SSH 公鑰格式無效（需為 ssh-rsa／ssh-ed25519／ecdsa）。")
		return
	}
	existing, err := store.ListSSHPublicKeys(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 SSH 公鑰失敗")
		return
	}
	if len(existing) >= 50 {
		writeError(w, http.StatusBadRequest, "公鑰庫已達 50 筆上限。")
		return
	}
	key, err := store.CreateSSHPublicKey(s.deps.DB, label, publicKey)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "此公鑰已存在。")
			return
		}
		writeError(w, http.StatusInternalServerError, "新增 SSH 公鑰失敗")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "key": key})
}

func (s *Server) handleSSHKeyDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "公鑰 ID 無效。")
		return
	}
	deleted, err := store.DeleteSSHPublicKey(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "刪除 SSH 公鑰失敗")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "找不到指定的公鑰。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
