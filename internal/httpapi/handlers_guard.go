package httpapi

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
	guardstate "github.com/gakiyukr/cloud-console/internal/aliyunguard/state"
	guardxtime "github.com/gakiyukr/cloud-console/internal/aliyunguard/xtime"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type guardInstanceInput struct {
	AliyunAccountID *int64   `json:"aliyun_account_id"`
	Name            string   `json:"name"`
	AK              string   `json:"ak"`
	SK              string   `json:"sk"`
	Region          string   `json:"region"`
	InstanceID      string   `json:"instance_id"`
	TrafficLimitGB  *float64 `json:"traffic_limit_gb"`
	Paused          *bool    `json:"paused"`
	ActionsEnabled  *bool    `json:"actions_enabled"`
	ScheduleEnabled *bool    `json:"schedule_enabled"`
	ScheduleStart   string   `json:"schedule_start_time"`
	ScheduleStop    string   `json:"schedule_stop_time"`
	ScheduleZone    string   `json:"schedule_timezone"`
}

func guardIndex(r *http.Request) (int, error) {
	raw := r.PathValue("index")
	index, err := strconv.Atoi(raw)
	if err != nil || index < 0 {
		return 0, fmt.Errorf("實例序號無效")
	}
	return index, nil
}

func (s *Server) guardStatus() (map[string]any, error) {
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return nil, err
	}
	st, err := guardstate.Load(s.deps.GuardPaths.State)
	if err != nil {
		st = map[string]any{}
	}
	users := guardconfig.Users(cfg)
	states, _ := st["instances"].(map[string]any)
	now := s.now()
	instances := make([]map[string]any, 0, len(users))
	for index, user := range users {
		instanceID := guardconfig.GetStr(user, "instance_id")
		name := guardconfig.GetStr(user, "name")
		if name == "" {
			name = instanceID
		}
		schedule := guardcore.GetScheduleConfig(user)
		enabled, _ := schedule["enabled"].(bool)
		var target any
		var next any
		if enabled {
			target = guardcore.ScheduleTarget(user, now)
			if at, action, ok := guardcore.NextScheduleEvent(user, now); ok {
				next = map[string]any{"at": at.Format(guardxtime.ISOFormat), "action": action}
			}
		}
		prev, _ := states[instanceID].(map[string]any)
		item := map[string]any{
			"index": index, "name": name, "instance_id": instanceID,
			"region":              guardconfig.GetStr(user, "region"),
			"account_id":          int64(guardconfig.GetFloat(user, "account_id", 0)),
			"paused":              guardconfig.GetBool(user, "paused", false),
			"actions_enabled":     guardconfig.GetBool(user, "actions_enabled", true),
			"limit_gb":            guardconfig.GetFloat(user, "traffic_limit_gb", 0),
			"traffic_gb":          prev["traffic_gb"],
			"cdt_enabled":         prev["cdt_enabled"],
			"cdt_known":           prev["cdt_known"],
			"cdt_error":           prev["cdt_error"],
			"pool":                prev["pool"],
			"free_quota_gb":       prev["free_quota_gb"],
			"traffic_out_mbps":    prev["traffic_out_mbps"],
			"status":              prev["status_after"],
			"level":               prev["level"],
			"message":             prev["message"],
			"bill_amount":         prev["bill_amount"],
			"bill_currency":       prev["bill_currency"],
			"bill_error":          prev["bill_error"],
			"checked_at":          prev["checked_at"],
			"schedule_enabled":    enabled,
			"schedule_start_time": schedule["start_time"],
			"schedule_stop_time":  schedule["stop_time"],
			"schedule_timezone":   schedule["timezone"],
			"schedule_target":     target,
			"next_schedule":       next,
		}
		instances = append(instances, item)
	}
	telegram := guardconfig.GetMap(cfg, "telegram")
	return map[string]any{
		"instances":              instances,
		"last_cycle_finished_at": st["last_cycle_finished_at"],
		"last_cycle_ok":          st["last_cycle_ok"],
		"last_summary":           st["last_summary"],
		"cycle_count":            st["cycle_count"],
		"interval_seconds":       guardconfig.GetInt(cfg, "interval_seconds", 300),
		"notification_mode":      guardconfig.GetStr(cfg, "notification_mode"),
		"cdt_month_checked":      st["cdt_month_checked"],
		"telegram_configured":    guardconfig.GetStr(telegram, "bot_token") != "" && guardconfig.GetStr(telegram, "chat_id") != "",
		"guard_home":             filepath.Dir(s.deps.GuardPaths.Config),
	}, nil
}

func (s *Server) handleGuardStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.guardStatus()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取阿里雲守護狀態失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleGuardInstances(w http.ResponseWriter, r *http.Request) {
	status, err := s.guardStatus()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取阿里雲實例失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": status["instances"]})
}

func (s *Server) handleGuardInstanceCreate(w http.ResponseWriter, r *http.Request) {
	var in guardInstanceInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := s.buildGuardUser(in, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	users, _ := cfg["users"].([]any)
	cfg["users"] = append(users, user)
	if err := guardconfig.Save(s.deps.GuardPaths.Config, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存設定失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true})
}

func (s *Server) handleGuardInstanceUpdate(w http.ResponseWriter, r *http.Request) {
	index, err := guardIndex(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in guardInstanceInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	users, _ := cfg["users"].([]any)
	if index >= len(users) {
		writeError(w, http.StatusNotFound, "實例不存在")
		return
	}
	existing, _ := users[index].(map[string]any)
	user, err := s.buildGuardUser(in, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	users[index] = user
	cfg["users"] = users
	if err := guardconfig.Save(s.deps.GuardPaths.Config, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存設定失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGuardInstanceDelete(w http.ResponseWriter, r *http.Request) {
	index, err := guardIndex(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	users, _ := cfg["users"].([]any)
	if index >= len(users) {
		writeError(w, http.StatusNotFound, "實例不存在")
		return
	}
	removed, _ := users[index].(map[string]any)
	cfg["users"] = append(users[:index], users[index+1:]...)
	if err := guardconfig.Save(s.deps.GuardPaths.Config, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存設定失敗: "+err.Error())
		return
	}
	if instanceID := guardconfig.GetStr(removed, "instance_id"); instanceID != "" {
		if st, err := guardstate.Load(s.deps.GuardPaths.State); err == nil {
			if instances, ok := st["instances"].(map[string]any); ok {
				delete(instances, instanceID)
				_ = guardstate.Save(s.deps.GuardPaths.State, st)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGuardInstancePause(w http.ResponseWriter, r *http.Request) {
	index, err := guardIndex(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Paused *bool `json:"paused"`
	}
	if err := readJSON(r, &body); err != nil || body.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused 參數為必填")
		return
	}
	if err := s.updateGuardUser(index, func(user map[string]any) error {
		user["paused"] = *body.Paused
		return nil
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "paused": *body.Paused})
}

func (s *Server) handleGuardInstanceSchedule(w http.ResponseWriter, r *http.Request) {
	index, err := guardIndex(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Enabled   *bool  `json:"enabled"`
		StartTime string `json:"start_time"`
		StopTime  string `json:"stop_time"`
		Timezone  string `json:"timezone"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var schedule map[string]any
	if err := s.updateGuardUser(index, func(user map[string]any) error {
		current := guardcore.GetScheduleConfig(user)
		enabled := guardconfig.GetBool(current, "enabled", false)
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		start := strings.TrimSpace(body.StartTime)
		if start == "" {
			start = fmt.Sprintf("%v", current["start_time"])
		}
		stop := strings.TrimSpace(body.StopTime)
		if stop == "" {
			stop = fmt.Sprintf("%v", current["stop_time"])
		}
		start, err := guardcore.NormalizeScheduleTime(start, "开机时间")
		if err != nil {
			return err
		}
		stop, err = guardcore.NormalizeScheduleTime(stop, "关机时间")
		if err != nil {
			return err
		}
		zone := guardcore.NormalizeScheduleTimezone(body.Timezone)
		if _, err := guardxtime.LoadScheduleLocation(zone); err != nil {
			return err
		}
		schedule = map[string]any{"enabled": enabled, "start_time": start, "stop_time": stop, "timezone": zone}
		user["schedule"] = schedule
		return nil
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": schedule})
}

func (s *Server) handleGuardInstancePower(w http.ResponseWriter, r *http.Request) {
	index, err := guardIndex(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Action != "start" && body.Action != "stop" {
		writeError(w, http.StatusBadRequest, "不支援的操作")
		return
	}
	result, err := guardcore.ControlInstance(s.deps.GuardPaths, index, body.Action, "网页控制台", true, false, false)
	if err != nil {
		status := http.StatusBadGateway
		if _, ok := err.(*guardcore.ManualError); ok {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "before": result.Before, "after": result.After, "message": result.Message,
		"threshold_overridden": result.ThresholdOverridden,
		"monitor_paused":       result.MonitorPaused,
		"monitor_resumed":      result.MonitorResumed,
	})
}

func (s *Server) handleGuardRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DryRun bool `json:"dry_run"`
	}
	_ = readJSON(r, &body)
	release, ok := guardcore.AcquireCycleLockPublic(s.deps.GuardPaths)
	if !ok {
		writeError(w, http.StatusConflict, "已有檢測正在執行")
		return
	}
	defer release()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	st, err := guardstate.Load(s.deps.GuardPaths.State)
	if err != nil {
		st = map[string]any{}
	}
	results := guardcore.RunCycle(s.deps.GuardPaths, cfg, st, body.DryRun, false)
	out := make([]map[string]any, 0, len(results))
	for _, item := range results {
		out = append(out, map[string]any{
			"name": item.Name, "instance_id": item.InstanceID,
			"traffic_gb": item.TrafficGB, "limit_gb": item.LimitGB,
			"status_before": item.StatusBefore, "status_after": item.StatusAfter,
			"action": item.Action, "action_performed": item.ActionPerformed,
			"level": item.Level, "message": item.Message,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dry_run": body.DryRun, "results": out})
}

func (s *Server) handleGuardLogs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 2000 {
		limit = 2000
	}
	path := filepath.Join(filepath.Dir(s.deps.GuardPaths.Config), "logs", "guard.log")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"logs": []string{}})
			return
		}
		writeError(w, http.StatusInternalServerError, "讀取守護日誌失敗")
		return
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": lines})
}

func (s *Server) handleGuardSettingsGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	telegram := guardconfig.GetMap(cfg, "telegram")
	writeJSON(w, http.StatusOK, map[string]any{
		"interval_seconds":      guardconfig.GetInt(cfg, "interval_seconds", 300),
		"billing_cache_seconds": guardconfig.GetInt(cfg, "billing_cache_seconds", 3600),
		"notification_mode":     guardconfig.GetStr(cfg, "notification_mode"),
		"telegram_configured":   guardconfig.GetStr(telegram, "bot_token") != "" && guardconfig.GetStr(telegram, "chat_id") != "",
		"guard_home":            filepath.Dir(s.deps.GuardPaths.Config),
	})
}

func (s *Server) handleGuardSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IntervalSeconds     *int    `json:"interval_seconds"`
		BillingCacheSeconds *int    `json:"billing_cache_seconds"`
		NotificationMode    *string `json:"notification_mode"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取設定失敗")
		return
	}
	if body.IntervalSeconds != nil {
		if *body.IntervalSeconds < 30 || *body.IntervalSeconds > 86400 {
			writeError(w, http.StatusBadRequest, "檢測間隔必須介於 30 與 86400 秒")
			return
		}
		cfg["interval_seconds"] = *body.IntervalSeconds
	}
	if body.BillingCacheSeconds != nil {
		if *body.BillingCacheSeconds < 60 {
			writeError(w, http.StatusBadRequest, "帳單快取至少 60 秒")
			return
		}
		cfg["billing_cache_seconds"] = *body.BillingCacheSeconds
	}
	if body.NotificationMode != nil {
		mode := *body.NotificationMode
		if mode != "always" && mode != "events" && mode != "errors" {
			writeError(w, http.StatusBadRequest, "notification_mode 無效")
			return
		}
		cfg["notification_mode"] = mode
	}
	if err := guardconfig.Save(s.deps.GuardPaths.Config, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "儲存設定失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// updateGuardUser 在 config lock 內載入、修改並儲存單一 user。
func (s *Server) updateGuardUser(index int, mutate func(map[string]any) error) error {
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return err
	}
	users, _ := cfg["users"].([]any)
	if index >= len(users) {
		return fmt.Errorf("實例不存在")
	}
	user, _ := users[index].(map[string]any)
	if user == nil {
		return fmt.Errorf("實例資料無效")
	}
	if err := mutate(user); err != nil {
		return err
	}
	users[index] = user
	cfg["users"] = users
	return guardconfig.Save(s.deps.GuardPaths.Config, cfg)
}

func (s *Server) buildGuardUser(in guardInstanceInput, existing map[string]any) (map[string]any, error) {
	user := map[string]any{}
	for k, v := range existing {
		user[k] = v
	}
	instanceID := strings.TrimSpace(in.InstanceID)
	if instanceID == "" {
		instanceID = guardconfig.GetStr(existing, "instance_id")
	}
	if instanceID == "" {
		return nil, fmt.Errorf("Instance ID 不可為空")
	}
	accountID := int64(0)
	if in.AliyunAccountID != nil {
		accountID = *in.AliyunAccountID
	} else {
		accountID = int64(guardconfig.GetFloat(existing, "account_id", 0))
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = guardconfig.GetStr(existing, "name")
	}
	region := strings.TrimSpace(in.Region)
	if region == "" {
		region = guardconfig.GetStr(existing, "region")
	}
	ak := strings.TrimSpace(in.AK)
	sk := strings.TrimSpace(in.SK)
	if accountID > 0 {
		account, err := store.GetAliyunAccount(s.deps.DB, accountID)
		if err != nil || account == nil {
			return nil, fmt.Errorf("找不到指定的阿里雲帳號")
		}
		if !account.Enabled {
			return nil, fmt.Errorf("指定的阿里雲帳號已停用")
		}
		secret, err := appcrypto.Decrypt(s.deps.Key, account.SecretCiphertext, account.SecretIV, appcrypto.AliyunAAD)
		if err != nil {
			return nil, fmt.Errorf("阿里雲 Secret 解密失敗")
		}
		ak = account.AccessKeyID
		sk = string(secret)
		user["account_id"] = accountID
	} else {
		if ak == "" {
			ak = guardconfig.GetStr(existing, "ak")
		}
		if sk == "" {
			sk = guardconfig.GetStr(existing, "sk")
		}
		delete(user, "account_id")
	}
	if name == "" {
		name = instanceID
	}
	if region == "" {
		return nil, fmt.Errorf("Region 不可為空")
	}
	if ak == "" || sk == "" {
		return nil, fmt.Errorf("AccessKey ID 與 Secret 為必填（或選擇阿里雲帳號）")
	}
	limit := guardconfig.GetFloat(existing, "traffic_limit_gb", 0)
	if in.TrafficLimitGB != nil {
		limit = *in.TrafficLimitGB
	}
	if limit < 0 {
		return nil, fmt.Errorf("流量閾值不可為負")
	}
	paused := guardconfig.GetBool(existing, "paused", false)
	if in.Paused != nil {
		paused = *in.Paused
	}
	actions := guardconfig.GetBool(existing, "actions_enabled", true)
	if in.ActionsEnabled != nil {
		actions = *in.ActionsEnabled
	}
	user["name"] = name
	user["instance_id"] = instanceID
	user["region"] = region
	user["ak"] = ak
	user["sk"] = sk
	user["traffic_limit_gb"] = limit
	user["paused"] = paused
	user["actions_enabled"] = actions

	schedule := guardcore.GetScheduleConfig(user)
	if in.ScheduleEnabled != nil {
		schedule["enabled"] = *in.ScheduleEnabled
	}
	if strings.TrimSpace(in.ScheduleStart) != "" {
		start, err := guardcore.NormalizeScheduleTime(in.ScheduleStart, "开机时间")
		if err != nil {
			return nil, err
		}
		schedule["start_time"] = start
	}
	if strings.TrimSpace(in.ScheduleStop) != "" {
		stop, err := guardcore.NormalizeScheduleTime(in.ScheduleStop, "关机时间")
		if err != nil {
			return nil, err
		}
		schedule["stop_time"] = stop
	}
	if strings.TrimSpace(in.ScheduleZone) != "" {
		zone := guardcore.NormalizeScheduleTimezone(in.ScheduleZone)
		if _, err := guardxtime.LoadScheduleLocation(zone); err != nil {
			return nil, err
		}
		schedule["timezone"] = zone
	}
	user["schedule"] = schedule
	return user, nil
}
