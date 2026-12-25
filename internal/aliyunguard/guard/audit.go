// 守護操作稽核：把實際執行的開關機事件交給 console 寫入 operation_log，
// 讓操作日誌頁能同時呈現阿里雲守護自動操作與 Telegram／網頁手動操作。
package guard

import (
	"encoding/json"

	"github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
)

// AuditEvent 是一筆要寫入 console operation_log 的守護操作。
type AuditEvent struct {
	AccountID   int64
	Action      string
	Region      string
	InstanceID  string
	DisplayName string
	Status      string
	Detail      string
}

// AuditHook 由 console 啟動時注入；nil 時（獨立 CLI／測試）不記錄。
var AuditHook func(AuditEvent)

// emitAudit 組裝事件並交給 hook；user 為 guard config 中的實例設定。
func emitAudit(user map[string]any, action, status string, detail map[string]any) {
	if AuditHook == nil || action == "" || action == "none" {
		return
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return
	}
	name := config.GetStr(user, "name")
	if name == "" {
		name = config.GetStr(user, "instance_id")
	}
	AuditHook(AuditEvent{
		AccountID:   int64(config.GetFloat(user, "account_id", 0)),
		Action:      action,
		Region:      config.GetStr(user, "region"),
		InstanceID:  config.GetStr(user, "instance_id"),
		DisplayName: name,
		Status:      status,
		Detail:      string(raw),
	})
}

// auditGuardResult 記錄週期檢測中真正送出或嘗試送出的開關機；
// 演練、自動操作停用與「本輪不操作」不寫入，避免日誌被每輪狀態洗版。
func auditGuardResult(user map[string]any, result *CheckResult) {
	if result == nil || result.Action == "none" {
		return
	}
	if !result.ActionPerformed && result.Level != "error" {
		return
	}
	status := "success"
	if !result.ActionPerformed {
		status = "failure"
	}
	emitAudit(user, result.Action, status, map[string]any{
		"source":        "guard",
		"trigger":       result.Action,
		"status_before": result.StatusBefore,
		"status_after":  result.StatusAfter,
		"message":       result.Message,
	})
}
