// 阿里雲 ECS 生命週期端點：建機選項／建機（SSE）／實例運維／金鑰對／映像／雲碟快照。
// 所有操作寫入 operation_log，Password／PrivateKeyBody／PublicKeyBody 絕不進日誌。
package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
	guardconfig "github.com/gakiyukr/cloud-console/internal/aliyunguard/config"
	guardcore "github.com/gakiyukr/cloud-console/internal/aliyunguard/guard"
)

const (
	aliyunECSOptionsTTL   = 10 * time.Minute
	aliyunInstanceTimeout = 5 * time.Minute
)

// aliyunECSOptionsCache 是按帳號+地域快取的建機選項，由 Server.aliyunMu 保護。
var aliyunECSOptionsCache = map[string]aliyunCacheEntry{}

func (s *Server) aliyunECSOptionsLookup(key string, refresh bool) (map[string]any, bool) {
	if refresh {
		return nil, false
	}
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	entry, ok := aliyunECSOptionsCache[key]
	if !ok || s.now().Sub(entry.at) > aliyunECSOptionsTTL {
		return nil, false
	}
	return entry.payload, !entry.hadError
}

func (s *Server) aliyunECSOptionsSave(key string, payload map[string]any, hadError bool) {
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	aliyunECSOptionsCache[key] = aliyunCacheEntry{at: s.now(), payload: payload, hadError: hadError}
}

func (s *Server) aliyunECSOptionsDrop(accountID int64) {
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	prefix := fmt.Sprintf("%d:", accountID)
	for k := range aliyunECSOptionsCache {
		if strings.HasPrefix(k, prefix) {
			delete(aliyunECSOptionsCache, k)
		}
	}
}

// --- 建機選項 ---

func (s *Server) handleAliyunECSOptions(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	key := fmt.Sprintf("%d:%s", id, region)
	if payload, ok := s.aliyunECSOptionsLookup(key, refresh); ok {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	zones, err := client.ListECSZones(region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢可用區失敗: "+err.Error())
		return
	}
	systemImages, err := client.ListECSImages(region, "system")
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢系統映像失敗: "+err.Error())
		return
	}
	selfImages, err := client.ListECSImages(region, "self")
	if err != nil {
		selfImages = nil
	}
	keyPairs, err := client.ListECSKeyPairs(region)
	if err != nil {
		keyPairs = nil
	}
	// 常見 ECS 規格清單；實際庫存由 DescribeAvailableResource 依 Zone/規格過濾。
	types := []string{
		"ecs.t6-c1m1.large", "ecs.t6-c1m2.large", "ecs.t6-c1m4.large",
		"ecs.c6.large", "ecs.c6.xlarge", "ecs.c7.large",
		"ecs.g6.large", "ecs.g6.xlarge", "ecs.g7.large",
		"ecs.t4g.nano", "ecs.c6e.large", "ecs.g6e.large",
	}
	instanceTypes, err := client.ListECSInstanceTypes(types)
	if err != nil {
		instanceTypes = nil
	}
	payload := map[string]any{
		"region": region, "zones": zones, "instanceTypes": instanceTypes,
		"systemImages": systemImages, "selfImages": selfImages, "keyPairs": keyPairs,
	}
	s.aliyunECSOptionsSave(key, payload, selfImages == nil || keyPairs == nil || instanceTypes == nil)
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleAliyunECSAvailableZones(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	instanceType := strings.TrimSpace(r.URL.Query().Get("instanceType"))
	if err := aliyun.ValidateRegion(region); err != nil || instanceType == "" {
		writeError(w, http.StatusBadRequest, "region 與 instanceType 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	zones, err := client.ListECSAvailableZones(region, instanceType,
		strings.TrimSpace(r.URL.Query().Get("spotStrategy")),
		strings.TrimSpace(r.URL.Query().Get("diskCategory")))
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢庫存失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"zones": zones})
}

func (s *Server) handleAliyunECSPrice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	instanceType := strings.TrimSpace(r.URL.Query().Get("instanceType"))
	if err := aliyun.ValidateRegion(region); err != nil || instanceType == "" {
		writeError(w, http.StatusBadRequest, "region 與 instanceType 為必填。")
		return
	}
	diskSize, _ := strconv.Atoi(r.URL.Query().Get("diskSize"))
	bandwidth, _ := strconv.Atoi(r.URL.Query().Get("bandwidth"))
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	price, err := client.DescribeECSPrice(region, instanceType,
		r.URL.Query().Get("zoneId"), r.URL.Query().Get("imageId"),
		r.URL.Query().Get("diskCategory"), diskSize, bandwidth,
		r.URL.Query().Get("spotStrategy"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢價格失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"price": price})
}

// --- 建機（SSE） ---

type aliyunECSDeployInput struct {
	Region                  string  `json:"region"`
	ZoneID                  string  `json:"zoneId"`
	InstanceType            string  `json:"instanceType"`
	ImageID                 string  `json:"imageId"`
	InstanceName            string  `json:"instanceName"`
	VSwitchID               string  `json:"vSwitchId"`
	SecurityGroupID         string  `json:"securityGroupId"`
	SpotStrategy            string  `json:"spotStrategy"`
	SpotPriceLimit          float64 `json:"spotPriceLimit"`
	SpotDuration            int     `json:"spotDuration"`
	InternetMaxBandwidthOut int     `json:"internetMaxBandwidthOut"`
	SystemDiskCategory      string  `json:"systemDiskCategory"`
	SystemDiskSize          int     `json:"systemDiskSize"`
	KeyPairName             string  `json:"keyPairName"`
	Password                string  `json:"password"`
	DryRun                  bool    `json:"dryRun"`
	AddToGuard              bool    `json:"addToGuard"`
	TrafficLimitGB          float64 `json:"trafficLimitGB"`
	ClientToken             string  `json:"clientToken"`
}

func (s *Server) handleAliyunECSDeploy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body aliyunECSDeployInput
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	if err := aliyun.ValidateRegion(body.Region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.DryRun {
		writeError(w, http.StatusConflict, "DRY_RUN：已通過參數檢查，未送出建機請求")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	stream := newSSEStream(w)
	stream.progress("submit", "正在提交 ECS 建機請求…")
	result, err := client.CreateECSInstance(aliyun.RunInstancesInput{
		Region: body.Region, ZoneID: body.ZoneID, InstanceType: body.InstanceType,
		ImageID: body.ImageID, InstanceName: body.InstanceName,
		VSwitchID: body.VSwitchID, SecurityGroupID: body.SecurityGroupID,
		SpotStrategy: body.SpotStrategy, SpotPriceLimit: body.SpotPriceLimit, SpotDuration: body.SpotDuration,
		InternetMaxBandwidthOut: body.InternetMaxBandwidthOut,
		SystemDiskCategory:      body.SystemDiskCategory, SystemDiskSize: body.SystemDiskSize,
		KeyPairName: body.KeyPairName, Password: body.Password, ClientToken: body.ClientToken,
	})
	if err != nil {
		s.logAliyunInstance(id, body.Region, "", "aliyun_ecs_deploy", "failure", map[string]any{"error": err.Error()})
		stream.failure("建機失敗：" + err.Error())
		return
	}
	stream.progress("wait", "已取得 InstanceId，等待實例進入 Running…")
	if err := client.WaitForInstanceRunning(r.Context(), body.Region, result.InstanceID, aliyunInstanceTimeout); err != nil {
		s.logAliyunInstance(id, body.Region, result.InstanceID, "aliyun_ecs_deploy", "failure", map[string]any{"error": err.Error()})
		stream.failure("等待實例啟動失敗：" + err.Error() + "；請至控制台覆核雲端狀態")
		return
	}
	guardAdded := false
	if body.AddToGuard {
		guardAdded = s.addAliyunInstanceToGuard(id, body.Region, result.InstanceID, body.InstanceName, body.TrafficLimitGB)
	}
	s.logAliyunInstance(id, body.Region, result.InstanceID, "aliyun_ecs_deploy", "success", map[string]any{
		"instanceType": body.InstanceType, "publicIp": result.PublicIP, "guardAdded": guardAdded,
	})
	s.dropAliyunInstanceCaches(id)
	s.aliyunECSOptionsDrop(id)
	stream.result(map[string]any{
		"ok": true, "instanceId": result.InstanceID, "publicIp": result.PublicIP,
		"orderId": result.OrderID, "guardAdded": guardAdded,
	})
}

func (s *Server) addAliyunInstanceToGuard(accountID int64, region, instanceID, name string, limitGB float64) bool {
	limit := guardInstanceInput{
		AliyunAccountID: &accountID, Name: name, Region: region, InstanceID: instanceID,
		TrafficLimitGB: &limitGB,
	}
	user, err := s.buildGuardUser(limit, nil)
	if err != nil {
		return false
	}
	guardcore.ConfigLock()
	defer guardcore.ConfigUnlock()
	cfg, err := guardconfig.Load(s.deps.GuardPaths.Config)
	if err != nil {
		return false
	}
	users, _ := cfg["users"].([]any)
	cfg["users"] = append(users, user)
	return guardconfig.Save(s.deps.GuardPaths.Config, cfg) == nil
}

// --- 實例運維 ---

func (s *Server) handleAliyunECSInstanceDelete(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	force := r.URL.Query().Get("force") == "1"
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteECSInstance(region, instanceID, force); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_delete", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "刪除實例失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_delete", "success", map[string]any{"force": force})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSInstanceSpec(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		InstanceType string `json:"instanceType"`
		Bandwidth    *int   `json:"bandwidth"`
		ClientToken  string `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil || (body.InstanceType == "" && body.Bandwidth == nil) || (body.InstanceType != "" && body.Bandwidth != nil) {
		writeError(w, http.StatusBadRequest, "instanceType 與 bandwidth 須二選一。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ModifyECSInstanceSpec(region, instanceID, body.InstanceType, body.Bandwidth, body.ClientToken); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_spec", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "變配失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_spec", "success", map[string]any{
		"instanceType": body.InstanceType, "bandwidth": body.Bandwidth,
	})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSInstanceName(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "name 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ModifyECSInstanceAttribute(region, instanceID, body.Name, body.Description, nil); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_rename", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "改名失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_rename", "success", map[string]any{"name": body.Name})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSInstanceProtection(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil || body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ModifyECSInstanceAttribute(region, instanceID, "", "", body.Enabled); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_protection", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "更新刪除保護失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_protection", "success", map[string]any{"enabled": *body.Enabled})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- SSH 金鑰對 ---

func aliyunKeyPairName(r *http.Request) (string, bool) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" || strings.ContainsAny(name, "/\\?&#") {
		return "", false
	}
	return name, true
}

func (s *Server) handleAliyunECSKeyPairsList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	pairs, err := client.ListECSKeyPairs(region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢金鑰對失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keyPairs": pairs})
}

// handleAliyunECSKeyPairCreate 建立金鑰對；PrivateKeyBody 只在此回應出現一次，不寫入操作日誌。
func (s *Server) handleAliyunECSKeyPairCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region string `json:"region"`
		Name   string `json:"name"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "region 與 name 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	result, err := client.CreateECSKeyPair(body.Region, body.Name)
	if err != nil {
		s.logAliyunOp(id, "aliyun_keypair_create", "failure", fmt.Sprintf(`{"name":%q,"error":%q}`, body.Name, err.Error()))
		writeError(w, http.StatusBadGateway, "建立金鑰對失敗: "+err.Error())
		return
	}
	// 日誌只記名稱與指紋，絕不記私鑰。
	s.logAliyunOp(id, "aliyun_keypair_create", "success", fmt.Sprintf(`{"name":%q,"fingerprint":%q}`, result.KeyPairName, result.KeyPairFingerPrint))
	s.aliyunECSOptionsDrop(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "keyPair": result})
}

func (s *Server) handleAliyunECSKeyPairImport(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region    string `json:"region"`
		Name      string `json:"name"`
		PublicKey string `json:"publicKey"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || strings.TrimSpace(body.Name) == "" || strings.TrimSpace(body.PublicKey) == "" {
		writeError(w, http.StatusBadRequest, "region、name 與 publicKey 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ImportECSKeyPair(body.Region, body.Name, body.PublicKey); err != nil {
		s.logAliyunOp(id, "aliyun_keypair_import", "failure", fmt.Sprintf(`{"name":%q,"error":%q}`, body.Name, err.Error()))
		writeError(w, http.StatusBadGateway, "匯入金鑰對失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_keypair_import", "success", fmt.Sprintf(`{"name":%q}`, body.Name))
	s.aliyunECSOptionsDrop(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSKeyPairDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	name, ok := aliyunKeyPairName(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "金鑰對名稱無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteECSKeyPairs(region, []string{name}); err != nil {
		s.logAliyunOp(id, "aliyun_keypair_delete", "failure", fmt.Sprintf(`{"name":%q,"error":%q}`, name, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除金鑰對失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_keypair_delete", "success", fmt.Sprintf(`{"name":%q}`, name))
	s.aliyunECSOptionsDrop(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSKeyPairInstances(w http.ResponseWriter, r *http.Request, attach bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	name, ok := aliyunKeyPairName(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "金鑰對名稱無效。")
		return
	}
	var body struct {
		Region      string   `json:"region"`
		InstanceIDs []string `json:"instanceIds"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || len(body.InstanceIDs) == 0 || len(body.InstanceIDs) > 100 {
		writeError(w, http.StatusBadRequest, "region 與 instanceIds（1–100 筆）為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	action := "aliyun_keypair_detach"
	var res aliyun.KeyPairBatchResult
	if attach {
		action = "aliyun_keypair_attach"
		res, err = client.AttachECSKeyPair(body.Region, name, body.InstanceIDs)
	} else {
		res, err = client.DetachECSKeyPair(body.Region, name, body.InstanceIDs)
	}
	if err != nil {
		s.logAliyunOp(id, action, "failure", fmt.Sprintf(`{"name":%q,"error":%q,"failCount":%d}`, name, err.Error(), res.FailCount))
		writeError(w, http.StatusBadGateway, "更新金鑰對綁定失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, action, "success", fmt.Sprintf(`{"name":%q,"count":%d}`, name, len(body.InstanceIDs)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// --- 自訂映像 ---

func (s *Server) handleAliyunECSImagesList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	images, err := client.ListECSImages(region, "self")
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢自訂映像失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": images})
}

func (s *Server) handleAliyunECSImageCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region      string `json:"region"`
		InstanceID  string `json:"instanceId"`
		SnapshotID  string `json:"snapshotId"`
		Name        string `json:"name"`
		Description string `json:"description"`
		ClientToken string `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil {
		writeError(w, http.StatusBadRequest, "region 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	res, err := client.CreateECSImage(body.Region, body.InstanceID, body.SnapshotID, body.Name, body.Description, body.ClientToken)
	if err != nil {
		s.logAliyunOp(id, "aliyun_image_create", "failure", fmt.Sprintf(`{"error":%q}`, err.Error()))
		writeError(w, http.StatusBadGateway, "建立映像失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_image_create", "success", fmt.Sprintf(`{"imageId":%q}`, res.ImageID))
	s.aliyunECSOptionsDrop(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imageId": res.ImageID})
}

func (s *Server) handleAliyunECSImageCopy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region            string `json:"region"`
		ImageID           string `json:"imageId"`
		DestinationRegion string `json:"destinationRegion"`
		Name              string `json:"name"`
		ClientToken       string `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || aliyun.ValidateRegion(body.DestinationRegion) != nil || body.ImageID == "" {
		writeError(w, http.StatusBadRequest, "region、destinationRegion 與 imageId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	res, err := client.CopyECSImage(body.Region, body.ImageID, body.DestinationRegion, body.Name, body.ClientToken)
	if err != nil {
		s.logAliyunOp(id, "aliyun_image_copy", "failure", fmt.Sprintf(`{"error":%q}`, err.Error()))
		writeError(w, http.StatusBadGateway, "複製映像失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_image_copy", "success", fmt.Sprintf(`{"imageId":%q,"destinationRegion":%q}`, res.ImageID, body.DestinationRegion))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imageId": res.ImageID})
}

func (s *Server) handleAliyunECSImageDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	imageID := strings.TrimSpace(r.PathValue("id"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if imageID == "" || aliyun.ValidateRegion(region) != nil {
		writeError(w, http.StatusBadRequest, "region 與 imageId 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteECSImage(region, imageID, r.URL.Query().Get("force") == "1"); err != nil {
		s.logAliyunOp(id, "aliyun_image_delete", "failure", fmt.Sprintf(`{"imageId":%q,"error":%q}`, imageID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除映像失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_image_delete", "success", fmt.Sprintf(`{"imageId":%q}`, imageID))
	s.aliyunECSOptionsDrop(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- 雲碟與快照 ---

func (s *Server) handleAliyunECSSnapshotsList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if err := aliyun.ValidateRegion(region); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	snapshots, err := client.ListSnapshots(region, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢快照失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snapshots})
}

func (s *Server) handleAliyunECSSnapshotCreate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	var body struct {
		Region        string `json:"region"`
		DiskID        string `json:"diskId"`
		Name          string `json:"name"`
		Description   string `json:"description"`
		RetentionDays int    `json:"retentionDays"`
		ClientToken   string `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.DiskID == "" {
		writeError(w, http.StatusBadRequest, "region 與 diskId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	snapshotID, err := client.CreateECSSnapshot(body.Region, body.DiskID, body.Name, body.Description, body.ClientToken, body.RetentionDays)
	if err != nil {
		s.logAliyunOp(id, "aliyun_snapshot_create", "failure", fmt.Sprintf(`{"diskId":%q,"error":%q}`, body.DiskID, err.Error()))
		writeError(w, http.StatusBadGateway, "建立快照失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_snapshot_create", "success", fmt.Sprintf(`{"diskId":%q,"snapshotId":%q}`, body.DiskID, snapshotID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshotId": snapshotID})
}

func (s *Server) handleAliyunECSSnapshotDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	snapshotID := strings.TrimSpace(r.PathValue("id"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if snapshotID == "" || aliyun.ValidateRegion(region) != nil {
		writeError(w, http.StatusBadRequest, "region 與 snapshotId 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteECSSnapshot(region, snapshotID); err != nil {
		s.logAliyunOp(id, "aliyun_snapshot_delete", "failure", fmt.Sprintf(`{"snapshotId":%q,"error":%q}`, snapshotID, err.Error()))
		writeError(w, http.StatusBadGateway, "刪除快照失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_snapshot_delete", "success", fmt.Sprintf(`{"snapshotId":%q}`, snapshotID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSDiskDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	diskID := strings.TrimSpace(r.PathValue("id"))
	region := strings.TrimSpace(r.URL.Query().Get("region"))
	if diskID == "" || aliyun.ValidateRegion(region) != nil {
		writeError(w, http.StatusBadRequest, "region 與 diskId 無效。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteECSDisk(region, diskID); err != nil {
		s.logAliyunOp(id, "aliyun_disk_delete", "failure", fmt.Sprintf(`{"diskId":%q,"error":%q}`, diskID, err.Error()))
		writeError(w, http.StatusBadGateway, "釋放雲碟失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_disk_delete", "success", fmt.Sprintf(`{"diskId":%q}`, diskID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSDiskResize(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	diskID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Region       string `json:"region"`
		NewSize      int    `json:"newSize"`
		Type         string `json:"type"`
		ClientToken  string `json:"clientToken"`
		ConfirmLarge bool   `json:"confirmLarge"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.NewSize < 1 || body.NewSize > 65536 {
		writeError(w, http.StatusBadRequest, "region 與 newSize（1–65536）為必填。")
		return
	}
	if body.NewSize > 2048 && !body.ConfirmLarge {
		writeError(w, http.StatusConflict, "擴容至 2048 GiB 以上須先確認分區與檔案系統相容（confirmLarge=true）")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	orderID, err := client.ResizeECSDisk(body.Region, diskID, body.NewSize, body.Type, body.ClientToken)
	if err != nil {
		s.logAliyunOp(id, "aliyun_disk_resize", "failure", fmt.Sprintf(`{"diskId":%q,"newSize":%d,"error":%q}`, diskID, body.NewSize, err.Error()))
		writeError(w, http.StatusBadGateway, "擴容雲碟失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_disk_resize", "success", fmt.Sprintf(`{"diskId":%q,"newSize":%d,"orderId":%q}`, diskID, body.NewSize, orderID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "orderId": orderID})
}

func (s *Server) handleAliyunECSDiskReset(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	diskID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Region     string `json:"region"`
		SnapshotID string `json:"snapshotId"`
	}
	if err := readJSON(r, &body); err != nil || aliyun.ValidateRegion(body.Region) != nil || body.SnapshotID == "" {
		writeError(w, http.StatusBadRequest, "region 與 snapshotId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.ResetECSDisk(body.Region, diskID, body.SnapshotID); err != nil {
		s.logAliyunOp(id, "aliyun_disk_reset", "failure", fmt.Sprintf(`{"diskId":%q,"error":%q}`, diskID, err.Error()))
		writeError(w, http.StatusBadGateway, "回滾雲碟失敗: "+err.Error())
		return
	}
	s.logAliyunOp(id, "aliyun_disk_reset", "success", fmt.Sprintf(`{"diskId":%q,"snapshotId":%q}`, diskID, body.SnapshotID))
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunECSReplaceSystemDisk(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := aliyunInstanceTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		ImageID         string `json:"imageId"`
		SystemDiskSize  int    `json:"systemDiskSize"`
		Password        string `json:"password"`
		KeyPairName     string `json:"keyPairName"`
		PasswordInherit bool   `json:"passwordInherit"`
		ClientToken     string `json:"clientToken"`
		DryRun          bool   `json:"dryRun"`
	}
	if err := readJSON(r, &body); err != nil || body.ImageID == "" {
		writeError(w, http.StatusBadRequest, "imageId 為必填。")
		return
	}
	if body.DryRun {
		writeError(w, http.StatusConflict, "DRY_RUN：已通過參數檢查，未送出更換系統碟請求")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	diskID, err := client.ReplaceECSSystemDisk(aliyun.ReplaceECSSystemDiskInput{
		Region: region, InstanceID: instanceID, ImageID: body.ImageID,
		SystemDiskSize: body.SystemDiskSize, Password: body.Password,
		KeyPairName: body.KeyPairName, PasswordInherit: body.PasswordInherit,
		ClientToken: body.ClientToken,
	})
	if err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_replace_system_disk", "failure", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, "更換系統碟失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_ecs_replace_system_disk", "success", map[string]any{"diskId": diskID})
	s.dropAliyunInstanceCaches(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "diskId": diskID})
}
