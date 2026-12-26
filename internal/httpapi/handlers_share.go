package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/auth"
	"github.com/gakiyukr/cloud-console/internal/store"
)

const (
	maxShareCooldown = 1440
	maxShareDaily    = 10000
	maxShareMachines = 50
)

type shareLinkInput struct {
	Name            string                  `json:"name"`
	CooldownMinutes *int                    `json:"cooldownMinutes"`
	DailyLimit      *int                    `json:"dailyLimit"`
	Enabled         *bool                   `json:"enabled"`
	MachineIDs      *[]int64                `json:"machineIds"`
	OCITargets      *[]store.ShareOCITarget `json:"ociTargets"`
}

type shareJob struct {
	ID         string  `json:"id"`
	Token      string  `json:"-"`
	MachineKey string  `json:"machineKey"`
	Status     string  `json:"status"`
	Message    string  `json:"message"`
	Before     string  `json:"before"`
	After      string  `json:"after"`
	PublicIP   string  `json:"publicIp"`
	Error      string  `json:"error,omitempty"`
	StartedAt  string  `json:"startedAt"`
	FinishedAt *string `json:"finishedAt"`
}

func randomShareToken() string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func randomShareJobID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func (s *Server) handleShareLinksList(w http.ResponseWriter, r *http.Request) {
	links, err := store.ListShareLinks(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取分享連結失敗")
		return
	}
	if links == nil {
		links = []store.ShareLink{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (s *Server) handleShareLinkCreate(w http.ResponseWriter, r *http.Request) {
	var in shareLinkInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		writeError(w, http.StatusBadRequest, "連結名稱必須為 1 至 80 個字元")
		return
	}
	cooldown := 5
	if in.CooldownMinutes != nil {
		cooldown = *in.CooldownMinutes
	}
	if cooldown < 0 || cooldown > maxShareCooldown {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("冷卻分鐘數須為 0–%d 的整數", maxShareCooldown))
		return
	}
	daily := 0
	if in.DailyLimit != nil {
		daily = *in.DailyLimit
	}
	if daily < 0 || daily > maxShareDaily {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("每日上限須為 0–%d 的整數（0 表示不限）", maxShareDaily))
		return
	}
	var machineIDs []int64
	if in.MachineIDs != nil {
		machineIDs = *in.MachineIDs
	}
	var ociTargets []store.ShareOCITarget
	if in.OCITargets != nil {
		ociTargets = *in.OCITargets
	}
	if len(machineIDs) == 0 && len(ociTargets) == 0 {
		writeError(w, http.StatusBadRequest, "請至少選擇一台機器。")
		return
	}
	for _, target := range ociTargets {
		account, err := store.GetOCIAccount(s.deps.DB, target.AccountID)
		if err != nil || account == nil || !account.Enabled || !ocidOK(target.InstanceID) || strings.TrimSpace(target.Region) == "" {
			writeError(w, http.StatusBadRequest, "OCI 目標帳號或執行個體無效。")
			return
		}
	}
	if len(machineIDs) > maxShareMachines {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("一條連結最多綁定 %d 台機器", maxShareMachines))
		return
	}
	if missing, err := store.ValidateMachineIDs(s.deps.DB, machineIDs); err != nil {
		writeError(w, http.StatusInternalServerError, "檢查機器清單失敗")
		return
	} else if len(missing) > 0 {
		writeError(w, http.StatusBadRequest, "機器選擇無效。")
		return
	}
	id, err := store.CreateShareLink(s.deps.DB, name, randomShareToken(), cooldown, daily, machineIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "建立分享連結失敗: "+err.Error())
		return
	}
	for _, target := range ociTargets {
		_ = store.AddShareOCITarget(s.deps.DB, id, target)
	}
	link, _ := store.GetShareLink(s.deps.DB, id)
	detail := fmt.Sprintf(`{"shareLinkId":%d}`, id)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{Action: "share-create", Status: "success", Detail: &detail})
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "link": link})
}

func (s *Server) handleShareLinkUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := store.GetShareLink(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "分享連結不存在")
		return
	}
	var in shareLinkInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = existing.Name
	}
	if len(name) > 80 {
		writeError(w, http.StatusBadRequest, "連結名稱必須為 1 至 80 個字元")
		return
	}
	cooldown := existing.CooldownMinutes
	if in.CooldownMinutes != nil {
		cooldown = *in.CooldownMinutes
	}
	if cooldown < 0 || cooldown > maxShareCooldown {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("冷卻分鐘數須為 0–%d 的整數", maxShareCooldown))
		return
	}
	daily := existing.DailyLimit
	if in.DailyLimit != nil {
		daily = *in.DailyLimit
	}
	if daily < 0 || daily > maxShareDaily {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("每日上限須為 0–%d 的整數（0 表示不限）", maxShareDaily))
		return
	}
	enabled := existing.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	var machineIDs []int64
	if in.MachineIDs != nil {
		machineIDs = *in.MachineIDs
		if len(machineIDs) == 0 && in.OCITargets == nil && len(existing.OCITargets) == 0 {
			writeError(w, http.StatusBadRequest, "請至少選擇一台機器。")
			return
		}
		if len(machineIDs) > maxShareMachines {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("一條連結最多綁定 %d 台機器", maxShareMachines))
			return
		}
		if missing, err := store.ValidateMachineIDs(s.deps.DB, machineIDs); err != nil || len(missing) > 0 {
			writeError(w, http.StatusBadRequest, "機器選擇無效。")
			return
		}
	}
	if err := store.UpdateShareLink(s.deps.DB, id, name, cooldown, daily, enabled, machineIDs); err != nil {
		writeError(w, http.StatusInternalServerError, "更新分享連結失敗: "+err.Error())
		return
	}
	if in.OCITargets != nil {
		for _, target := range *in.OCITargets {
			account, err := store.GetOCIAccount(s.deps.DB, target.AccountID)
			if err != nil || account == nil || !account.Enabled || !ocidOK(target.InstanceID) || strings.TrimSpace(target.Region) == "" {
				writeError(w, http.StatusBadRequest, "OCI 目標帳號或執行個體無效。")
				return
			}
		}
		if err := store.ReplaceShareOCITargets(s.deps.DB, id, *in.OCITargets); err != nil {
			writeError(w, http.StatusInternalServerError, "更新 OCI 目標失敗")
			return
		}
	}
	link, _ := store.GetShareLink(s.deps.DB, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "link": link})
}

func (s *Server) handleShareLinkDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := store.DeleteShareLink(s.deps.DB, id); err != nil {
		writeError(w, http.StatusInternalServerError, "刪除分享連結失敗")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleShareMachines(w http.ResponseWriter, r *http.Request) {
	if !s.shareRateAllow(auth.ClientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "請求過於頻繁，請稍後再試。")
		return
	}
	link, err := store.GetShareLinkByToken(s.deps.DB, r.PathValue("token"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取分享連結失敗")
		return
	}
	if link == nil || !link.Enabled {
		writeError(w, http.StatusNotFound, "找不到此分享連結，或連結已被停用。")
		return
	}
	now := s.now()
	cooldownMs := int64(link.CooldownMinutes) * 60_000
	machines := make([]map[string]any, 0, len(link.Machines))
	for _, bound := range link.Machines {
		machine, err := store.GetMachine(s.deps.DB, bound.ID)
		if err != nil || machine == nil {
			continue
		}
		state, ip := s.publicMachineStatus(r.Context(), machine)
		var cooldownUntil any
		if cooldownMs > 0 && bound.LastTriggeredAt != nil {
			cooldownUntil = *bound.LastTriggeredAt + cooldownMs
		}
		name := machine.Name
		if name == "" {
			name = machine.InstanceID
		}
		machines = append(machines, map[string]any{
			"key": fmt.Sprintf("aws:%d", machine.ID), "id": machine.ID, "name": name,
			"state": state, "publicIpAddress": ip, "cooldownUntil": cooldownUntil,
			"isWavelength": machine.IsWavelength,
		})
	}
	var dailyUsage any
	if link.DailyLimit > 0 {
		day := store.ShareQuotaDay(now)
		dailyUsage = map[string]any{"limit": link.DailyLimit, "used": store.GetShareDailyUsage(s.deps.DB, link.ID, day)}
	}
	for _, target := range link.OCITargets {
		state, ip := "UNKNOWN", ""
		if account, client, ociErr := s.ociFor(&target.AccountID); ociErr == nil {
			if instance, err := client.GetInstance(r.Context(), target.Region, target.InstanceID); err == nil && instance != nil {
				state = instance.LifecycleState
			}
			compartment := account.CompartmentOCID
			if compartment == "" {
				compartment = account.TenancyOCID
			}
			if vnics, err := client.ListInstanceVNICs(r.Context(), target.Region, compartment, target.InstanceID); err == nil && len(vnics) > 0 {
				ip = vnics[0].PublicIP
			}
		}
		name := target.DisplayName
		if name == "" {
			name = target.InstanceID
		}
		// 與 AWS 機器同一語意：cooldownUntil = 最後觸發時間＋冷卻毫秒（絕對到期時間）。
		var ociCooldownUntil any
		if cooldownMs > 0 && target.LastTriggeredAt != nil {
			ociCooldownUntil = *target.LastTriggeredAt + cooldownMs
		}
		machines = append(machines, map[string]any{
			"key": fmt.Sprintf("oci:%d", target.ID), "id": target.ID, "name": name,
			"state": state, "publicIpAddress": ip, "cooldownUntil": ociCooldownUntil,
			"ociTargetId": target.ID,
		})
	}
	providers, active := s.activeCaptchaProviders()
	var capConfig any
	for _, provider := range providers {
		if provider["provider"] == "cap" {
			capConfig = map[string]any{"endpoint": provider["endpoint"], "siteKey": provider["siteKey"]}
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"link":             map[string]any{"name": link.Name, "cooldownMinutes": link.CooldownMinutes},
		"dailyUsage":       dailyUsage,
		"captchaEnabled":   active,
		"captchaProviders": providers,
		"captcha":          capConfig,
		"machines":         machines,
	})
}

func (s *Server) handleShareRotate(w http.ResponseWriter, r *http.Request) {
	if !s.shareRateAllow(auth.ClientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "請求過於頻繁，請稍後再試。")
		return
	}
	link, err := store.GetShareLinkByToken(s.deps.DB, r.PathValue("token"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取分享連結失敗")
		return
	}
	if link == nil || !link.Enabled {
		writeError(w, http.StatusNotFound, "找不到此分享連結，或連結已被停用。")
		return
	}
	var body struct {
		MachineKey      string `json:"machineKey"`
		OCITargetID     int64  `json:"ociTargetId"`
		CaptchaToken    string `json:"captchaToken"`
		CaptchaProvider string `json:"captchaProvider"`
	}
	if err := readJSON(r, &body); err != nil || (body.MachineKey == "" && body.OCITargetID == 0) {
		writeError(w, http.StatusBadRequest, "請指定要更換 IP 的機器。")
		return
	}
	if enabled, _ := store.GetAppSetting(s.deps.DB, store.ShareCaptchaEnabledKey); enabled == "1" {
		provider := strings.ToLower(strings.TrimSpace(body.CaptchaProvider))
		if provider == "" {
			provider = "cap"
		}
		if strings.TrimSpace(body.CaptchaToken) == "" {
			writeError(w, http.StatusForbidden, "請先完成人機驗證。")
			return
		}
		if err := s.verifyCaptcha(r.Context(), provider, body.CaptchaToken); err != nil {
			writeError(w, http.StatusForbidden, "人機驗證未通過："+err.Error())
			return
		}
	}
	if body.OCITargetID > 0 {
		ociTarget, err := store.GetShareOCITarget(s.deps.DB, link.ID, body.OCITargetID)
		if err != nil || ociTarget == nil {
			writeError(w, http.StatusBadRequest, "此 OCI 執行個體未綁定到分享連結。")
			return
		}
		now := s.now()
		if link.CooldownMinutes > 0 {
			ok, err := store.ClaimShareOCITargetCooldown(s.deps.DB, ociTarget.ID,
				int64(time.Duration(link.CooldownMinutes)*time.Minute/time.Millisecond), now.UnixMilli())
			if err != nil || !ok {
				writeCooldownError(w, r, link, ociTarget.LastTriggeredAt)
				return
			}
		}
		if link.DailyLimit > 0 {
			ok, used, err := store.ClaimShareDailyQuota(s.deps.DB, link.ID, store.ShareQuotaDay(now), link.DailyLimit)
			if err != nil || !ok {
				writeError(w, http.StatusTooManyRequests, fmt.Sprintf("此連結今日更換次數已達上限（%d/%d）。", used, link.DailyLimit))
				return
			}
		}
		jobID := s.startShareOCIJob(link, ociTarget)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "jobId": jobID})
		return
	}
	var target *store.ShareMachine
	for i := range link.Machines {
		if fmt.Sprintf("aws:%d", link.Machines[i].ID) == body.MachineKey {
			target = &link.Machines[i]
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusBadRequest, "此機器未綁定到分享連結。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, target.ID)
	if err != nil || machine == nil {
		writeError(w, http.StatusNotFound, "機器不存在。")
		return
	}
	now := s.now()
	if link.CooldownMinutes > 0 {
		ok, err := store.ClaimShareCooldown(s.deps.DB, link.ID, machine.ID, time.Duration(link.CooldownMinutes)*time.Minute, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "冷卻檢查失敗")
			return
		}
		if !ok {
			writeCooldownError(w, r, link, target.LastTriggeredAt)
			return
		}
	}
	if link.DailyLimit > 0 {
		ok, used, err := store.ClaimShareDailyQuota(s.deps.DB, link.ID, store.ShareQuotaDay(now), link.DailyLimit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "每日額度檢查失敗")
			return
		}
		if !ok {
			writeError(w, http.StatusTooManyRequests, fmt.Sprintf("此連結今日更換次數已達上限（%d/%d）。", used, link.DailyLimit))
			return
		}
	}
	jobID := s.startShareJob(link, machine)
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "jobId": jobID})
}

func (s *Server) handleShareJob(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	jobID := r.PathValue("jobId")
	s.shareMu.Lock()
	job := s.shareJobs[jobID]
	s.shareMu.Unlock()
	if job == nil || job.Token != token {
		writeError(w, http.StatusNotFound, "找不到此更換 IP 任務。")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) startShareJob(link *store.ShareLink, machine *store.Machine) string {
	id := randomShareJobID()
	job := &shareJob{
		ID: id, Token: link.Token, MachineKey: fmt.Sprintf("aws:%d", machine.ID),
		Status: "running", Message: "正在更換公網 IP…", StartedAt: s.now().Format(time.RFC3339),
	}
	s.shareMu.Lock()
	if s.shareJobs == nil {
		s.shareJobs = map[string]*shareJob{}
	}
	s.pruneShareJobsLocked(s.now())
	s.shareJobs[id] = job
	s.shareMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), shareJobTimeout)
		defer cancel()
		before, after, ip, err := s.rotateMachineIP(ctx, machine)
		finished := s.now().Format(time.RFC3339)
		s.shareMu.Lock()
		job.Before = before
		job.After = after
		job.PublicIP = ip
		job.FinishedAt = &finished
		if err != nil {
			job.Status = "failure"
			job.Message = "更換 IP 失敗"
			job.Error = err.Error()
			// 失敗退還冷卻，讓訪客可立即重試（每日配額仍計一次）。
			_ = store.ClearShareCooldown(s.deps.DB, link.ID, machine.ID)
		} else {
			job.Status = "success"
			job.Message = "已更換公網 IP"
		}
		s.shareMu.Unlock()
		detail := fmt.Sprintf(`{"shareLinkId":%d,"machineId":%d,"before":%q,"after":%q,"publicIp":%q}`,
			link.ID, machine.ID, before, after, ip)
		status := "success"
		if err != nil {
			status = "failure"
			detail = fmt.Sprintf(`{"shareLinkId":%d,"machineId":%d,"error":%q}`, link.ID, machine.ID, err.Error())
		}
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "share-rotate", Region: &machine.Region, InstanceID: &machine.InstanceID,
			Status: status, Detail: &detail, AWSAccountID: machine.AWSAccountID,
		})
	}()
	return id
}

func (s *Server) pruneShareJobsLocked(now time.Time) {
	for id, job := range s.shareJobs {
		if job.FinishedAt != nil {
			if finished, err := time.Parse(time.RFC3339, *job.FinishedAt); err == nil && now.Sub(finished) > time.Hour {
				delete(s.shareJobs, id)
			}
		} else if started, err := time.Parse(time.RFC3339, job.StartedAt); err == nil && now.Sub(started) > 2*time.Hour {
			delete(s.shareJobs, id)
		}
	}
}

// writeCooldownError 回 429 並附帶冷卻到期時間，讓前端能即時停用按鈕。
func writeCooldownError(w http.ResponseWriter, r *http.Request, link *store.ShareLink, lastTriggered *int64) {
	body := map[string]any{"error": "此機器仍在冷卻中，請稍後再試。"}
	if link.CooldownMinutes > 0 && lastTriggered != nil {
		body["cooldownUntil"] = *lastTriggered + int64(link.CooldownMinutes)*60_000
	}
	writeJSON(w, http.StatusTooManyRequests, body)
}

// 公開分享頁的每 IP 速率限制：shareRateLimit 次／分鐘（測試可調低）。
var (
	shareRateLimit      = 60
	shareRateWindowLen  = time.Minute
	shareRecoveryBudget = 2 * time.Minute
	shareJobTimeout     = 10 * time.Minute
)

// shareRateAllow 以滑動分鐘視窗計數；同時順手清理過期視窗避免 map 無限成長。
func (s *Server) shareRateAllow(ip string) bool {
	now := s.now()
	s.shareRateMu.Lock()
	defer s.shareRateMu.Unlock()
	for key, window := range s.shareRateMap {
		if now.Sub(window.start) > 2*shareRateWindowLen {
			delete(s.shareRateMap, key)
		}
	}
	window, ok := s.shareRateMap[ip]
	if !ok || now.Sub(window.start) >= shareRateWindowLen {
		s.shareRateMap[ip] = shareRateWindow{start: now, count: 1}
		return true
	}
	window.count++
	s.shareRateMap[ip] = window
	return window.count <= shareRateLimit
}

func (s *Server) publicMachineStatus(ctx context.Context, machine *store.Machine) (string, string) {
	_, client, err := s.awsFor(ctx, machine.AWSAccountID)
	if err != nil {
		return "查詢失敗", ""
	}
	state, ip, err := machineStatus(ctx, client, machine)
	if err != nil {
		return "查詢失敗", ""
	}
	return state, ip
}

func machineStatus(ctx context.Context, client AWSClient, machine *store.Machine) (string, string, error) {
	if machine.Platform == "lightsail" {
		instances, err := client.ListLightsail(ctx, machine.Region)
		if err != nil {
			return "", "", err
		}
		for _, inst := range instances {
			if inst.Name == machine.InstanceID {
				return inst.State, inst.PublicIP, nil
			}
		}
		return "", "", fmt.Errorf("找不到 Lightsail 執行個體")
	}
	found, err := client.DescribeEC2(ctx, machine.Region, []string{machine.InstanceID})
	if err != nil {
		return "", "", err
	}
	inst, ok := found[machine.InstanceID]
	if !ok {
		return "", "", fmt.Errorf("找不到 EC2 執行個體")
	}
	return inst.State, inst.PublicIP, nil
}

func (s *Server) rotateMachineIP(ctx context.Context, machine *store.Machine) (string, string, string, error) {
	_, client, err := s.awsFor(ctx, machine.AWSAccountID)
	if err == nil && machine.Platform == "lightsail" {
		outcome, rotateErr := client.RotateLightsailPublicIP(ctx, machine.Region, machine.InstanceID, false)
		if rotateErr != nil {
			return "", "", "", rotateErr
		}
		return outcome.PreviousIP, "", outcome.NewIP, nil
	}
	if err != nil {
		return "", "", "", err
	}
	before, _, err := machineStatus(ctx, client, machine)
	if err != nil {
		return "", "", "", err
	}
	if before != "stopped" {
		if machine.Platform == "lightsail" {
			err = client.LightsailAction(ctx, machine.Region, machine.InstanceID, "stop")
		} else {
			err = client.EC2Action(ctx, machine.Region, machine.InstanceID, "stop")
		}
		if err != nil {
			return before, "", "", err
		}
	}
	if err := waitForMachineState(ctx, client, machine, "stopped"); err != nil {
		// 停止等待逾時時機器可能停在 stopping／stopped：盡力拉回 running，
		// 避免分享頁的換 IP 失敗把訪客的機器留在關機狀態。
		s.recoverMachineStart(client, machine)
		return before, "", "", err
	}
	if machine.Platform == "lightsail" {
		err = client.LightsailAction(ctx, machine.Region, machine.InstanceID, "start")
	} else {
		err = client.EC2Action(ctx, machine.Region, machine.InstanceID, "start")
	}
	if err != nil {
		s.recoverMachineStart(client, machine)
		return before, "stopped", "", err
	}
	if err := waitForMachineState(ctx, client, machine, "running"); err != nil {
		s.recoverMachineStart(client, machine)
		return before, "", "", err
	}
	after, ip, err := machineStatus(ctx, client, machine)
	if err != nil {
		return before, after, "", err
	}
	return before, after, ip, nil
}

// recoverMachineStart 是換 IP 失敗路徑的補救：以獨立於原請求的 2 分鐘
// 期限，確認狀態後盡力把機器開回 running；任何錯誤都吞掉（僅盡力而為）。
func (s *Server) recoverMachineStart(client AWSClient, machine *store.Machine) {
	ctx, cancel := context.WithTimeout(context.Background(), shareRecoveryBudget)
	defer cancel()
	state, _, err := machineStatus(ctx, client, machine)
	if err != nil || state == "running" {
		return
	}
	if machine.Platform == "lightsail" {
		_ = client.LightsailAction(ctx, machine.Region, machine.InstanceID, "start")
	} else {
		_ = client.EC2Action(ctx, machine.Region, machine.InstanceID, "start")
	}
	_ = waitForMachineState(ctx, client, machine, "running")
}

func waitForMachineState(ctx context.Context, client AWSClient, machine *store.Machine, target string) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var lastErr error
	for {
		state, _, err := machineStatus(ctx, client, machine)
		if err != nil {
			lastErr = err
		} else if state == target {
			return nil
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("等待實例狀態 %s 逾時", target)
		case <-ticker.C:
		}
	}
}

func (s *Server) startShareOCIJob(link *store.ShareLink, target *store.ShareOCITarget) string {
	id := randomShareJobID()
	job := &shareJob{
		ID: id, Token: link.Token, MachineKey: fmt.Sprintf("oci:%d", target.ID),
		Status: "running", Message: "正在更換公網 IP…", StartedAt: s.now().Format(time.RFC3339),
	}
	s.shareMu.Lock()
	if s.shareJobs == nil {
		s.shareJobs = map[string]*shareJob{}
	}
	s.pruneShareJobsLocked(s.now())
	s.shareJobs[id] = job
	s.shareMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), shareJobTimeout)
		defer cancel()
		before, after, ip, err := s.rotateOCITargetIP(ctx, target)
		finished := s.now().Format(time.RFC3339)
		s.shareMu.Lock()
		job.Before, job.After, job.PublicIP, job.FinishedAt = before, after, ip, &finished
		if err != nil {
			job.Status, job.Message, job.Error = "failure", "更換 IP 失敗", err.Error()
			// 失敗退還冷卻，讓訪客可立即重試（每日配額仍計一次）。
			_ = store.ClearShareOCITargetCooldown(s.deps.DB, target.ID)
		} else {
			job.Status, job.Message = "success", "已更換公網 IP"
		}
		s.shareMu.Unlock()
		status := "success"
		detail := fmt.Sprintf(`{"shareLinkId":%d,"ociTargetId":%d,"publicIp":%q}`, link.ID, target.ID, ip)
		if err != nil {
			status = "failure"
			detail = fmt.Sprintf(`{"shareLinkId":%d,"ociTargetId":%d,"error":%q}`, link.ID, target.ID, err.Error())
		}
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "share-rotate", Region: &target.Region, InstanceID: &target.InstanceID,
			Status: status, Detail: &detail, OCIAccountID: &target.AccountID,
		})
	}()
	return id
}

func (s *Server) rotateOCITargetIP(ctx context.Context, target *store.ShareOCITarget) (string, string, string, error) {
	account, client, err := s.ociFor(&target.AccountID)
	if err != nil {
		return "", "", "", err
	}
	before := ""
	if instance, err := client.GetInstance(ctx, target.Region, target.InstanceID); err == nil && instance != nil {
		before = instance.LifecycleState
	}
	compartment := account.CompartmentOCID
	if compartment == "" {
		compartment = account.TenancyOCID
	}
	result, err := client.RotateEphemeralPublicIP(ctx, target.Region, compartment, target.InstanceID, nil)
	if err != nil {
		return before, "", "", err
	}
	after := before
	if instance, err := client.GetInstance(ctx, target.Region, target.InstanceID); err == nil && instance != nil {
		after = instance.LifecycleState
	}
	return before, after, result.NewIP, nil
}
