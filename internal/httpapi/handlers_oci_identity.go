package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

var emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func (s *Server) handleOCITenant(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	account, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenancy, tenancyErr := client.GetTenancy(r.Context(), region)
	if tenancyErr != nil || tenancy == nil {
		tenancy = &oci.Tenancy{ID: account.TenancyOCID}
	}
	users, _ := client.ListIAMUsers(r.Context(), region)
	if users == nil {
		users = []oci.IAMUser{}
	}
	regions, _ := client.ListRegions(r.Context())
	type regionRow struct {
		Region string `json:"region"`
		Key    string `json:"key"`
		Status string `json:"status"`
		IsHome bool   `json:"isHomeRegion"`
	}
	rows := make([]regionRow, 0, len(regions))
	for _, item := range regions {
		rows = append(rows, regionRow{Region: item.Name, Key: item.Key, Status: item.Status, IsHome: item.IsHome})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenancy": tenancy, "users": users, "regions": rows, "region": region,
	})
}

func (s *Server) handleOCIUsersList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	users, err := client.ListIAMUsers(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 IAM 使用者失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleOCIUsersCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Name        string `json:"name"`
		Email       string `json:"email"`
		Description string `json:"description"`
		Admin       *bool  `json:"admin"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	name := strings.TrimSpace(body.Name)
	email := strings.TrimSpace(body.Email)
	description := strings.TrimSpace(body.Description)
	if name == "" || len(name) > 100 {
		writeError(w, http.StatusBadRequest, "使用者名稱長度須為 1-100")
		return
	}
	if !emailPattern.MatchString(email) {
		writeError(w, http.StatusBadRequest, "Email 格式不正確")
		return
	}
	admin := true
	if body.Admin != nil {
		admin = *body.Admin
	}
	account, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := client.CreateIAMUser(r.Context(), region, name, email, description, admin)
	if err != nil {
		writeError(w, http.StatusBadGateway, "建立 IAM 使用者失敗: "+err.Error())
		return
	}
	detail, _ := json.Marshal(map[string]any{"name": name, "email": email, "admin": admin, "admin_group": user.AdminGroupID})
	text := string(detail)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "iam-user-create", OCIAccountID: &account.ID, InstanceID: &user.ID,
		DisplayName: &name, Region: &region, Status: "success", Detail: &text,
	})
	writeJSON(w, http.StatusOK, map[string]any{"item": user})
}

func (s *Server) handleOCIUserAction(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	userID := r.PathValue("uid")
	if userID == "" || len(userID) > 512 {
		writeError(w, http.StatusBadRequest, "使用者 ID 無效")
		return
	}
	var body struct {
		Action      string  `json:"action"`
		Email       *string `json:"email"`
		Description *string `json:"description"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	action := strings.TrimSpace(body.Action)
	account, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result := map[string]any{"ok": true}
	switch action {
	case "update":
		var emailPtr, descriptionPtr *string
		if body.Email != nil {
			email := strings.TrimSpace(*body.Email)
			if !emailPattern.MatchString(email) {
				writeError(w, http.StatusBadRequest, "Email 格式不正確")
				return
			}
			emailPtr = &email
		}
		if body.Description != nil {
			description := strings.TrimSpace(*body.Description)
			descriptionPtr = &description
		}
		if err := client.UpdateIAMUser(r.Context(), region, userID, emailPtr, descriptionPtr); err != nil {
			writeError(w, http.StatusBadGateway, "更新 IAM 使用者失敗: "+err.Error())
			return
		}
	case "delete":
		if err := client.DeleteIAMUser(r.Context(), region, userID); err != nil {
			writeError(w, http.StatusBadGateway, "刪除 IAM 使用者失敗: "+err.Error())
			return
		}
	case "resetPassword":
		password, err := client.ResetIAMUserPassword(r.Context(), region, userID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "重設密碼失敗: "+err.Error())
			return
		}
		result["password"] = password
	case "clearApiKeys":
		count, err := client.ClearIAMUserAPIKeys(r.Context(), region, userID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "清除 API Key 失敗: "+err.Error())
			return
		}
		result["count"] = count
	default:
		writeError(w, http.StatusBadRequest, "不支援的操作")
		return
	}
	detail := fmt.Sprintf(`{"action":%q}`, action)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "iam-user-" + action, OCIAccountID: &account.ID, InstanceID: &userID,
		Region: &region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleOCIAMSettings(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	settings, err := client.GetIAMSettings(r.Context(), region)
	if err != nil {
		writeError(w, http.StatusConflict, "讀取 Identity Domain 設定失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleOCIPasswordExpirySet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Days int `json:"days"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if body.Days < 0 || body.Days > 99999 {
		writeError(w, http.StatusBadRequest, "天數須為 0-99999（0 表示永不過期）")
		return
	}
	account, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	days, err := client.SetIAMPasswordExpiry(r.Context(), region, body.Days)
	if err != nil {
		writeError(w, http.StatusBadGateway, "設定密碼過期失敗: "+err.Error())
		return
	}
	detail := fmt.Sprintf(`{"days":%d}`, days)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "iam-password-expiry", OCIAccountID: &account.ID, Region: &region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "days": days})
}

func (s *Server) handleOCINotificationRecipientsSet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Recipients []string `json:"recipients"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if len(body.Recipients) > 10 {
		writeError(w, http.StatusBadRequest, "收件人最多 10 個")
		return
	}
	recipients := make([]string, 0, len(body.Recipients))
	for _, raw := range body.Recipients {
		email := strings.TrimSpace(raw)
		if email == "" {
			continue
		}
		if !emailPattern.MatchString(email) {
			writeError(w, http.StatusBadRequest, "Email 格式不正確："+email)
			return
		}
		recipients = append(recipients, email)
	}
	account, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := client.SetIAMNotificationRecipients(r.Context(), region, recipients)
	if err != nil {
		writeError(w, http.StatusBadGateway, "設定通知收件人失敗: "+err.Error())
		return
	}
	detail, _ := json.Marshal(map[string]any{"recipients": saved})
	text := string(detail)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "iam-notification-recipients", OCIAccountID: &account.ID, Region: &region, Status: "success", Detail: &text,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recipients": saved})
}

func (s *Server) handleOCIPlanType(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	_, client, region, _, err := s.ociNetworkContext(id, r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	plan, err := client.GetPlanType(r.Context(), region)
	if err != nil || plan == nil {
		message := "無法取得套餐類型：此 API Key 可能沒有 OSP Gateway（訂閱資訊）權限。"
		if err != nil {
			message += " " + err.Error()
		}
		writeError(w, http.StatusConflict, message)
		return
	}
	_ = store.UpdateOCIPlanType(s.deps.DB, id, plan.PlanType)
	writeJSON(w, http.StatusOK, plan)
}
