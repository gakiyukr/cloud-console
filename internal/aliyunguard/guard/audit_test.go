package guard

import (
	"encoding/json"
	"testing"
)

func TestAuditGuardResult(t *testing.T) {
	var events []AuditEvent
	previous := AuditHook
	AuditHook = func(event AuditEvent) { events = append(events, event) }
	t.Cleanup(func() { AuditHook = previous })

	user := map[string]any{
		"name": "HK-CDT", "instance_id": "i-1", "region": "cn-hongkong", "account_id": float64(7),
	}
	auditGuardResult(user, &CheckResult{
		Action: "stop", ActionPerformed: true, Level: "action",
		StatusBefore: "Running", StatusAfter: "Stopped", Message: "已停止",
	})
	if len(events) != 1 {
		t.Fatalf("應寫入 1 筆，got %d", len(events))
	}
	event := events[0]
	if event.AccountID != 7 || event.Action != "stop" || event.Status != "success" ||
		event.Region != "cn-hongkong" || event.InstanceID != "i-1" || event.DisplayName != "HK-CDT" {
		t.Fatalf("事件欄位不符: %+v", event)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(event.Detail), &detail); err != nil {
		t.Fatalf("detail 非 JSON: %v", err)
	}
	if detail["source"] != "guard" || detail["status_after"] != "Stopped" {
		t.Fatalf("detail 不符: %v", detail)
	}

	// 演練／自動操作停用等未執行且非錯誤的情況不記錄。
	auditGuardResult(user, &CheckResult{Action: "start", Level: "warning"})
	if len(events) != 1 {
		t.Fatalf("未執行的警告不應記錄，got %d", len(events))
	}

	// 嘗試送出但失敗要記錄 failure。
	auditGuardResult(user, &CheckResult{Action: "start", Level: "error", Message: "啟動失敗"})
	if len(events) != 2 || events[1].Status != "failure" {
		t.Fatalf("失敗事件不符: %+v", events)
	}
}
