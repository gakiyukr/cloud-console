// 阿里雲 SWAS 輕量應用伺服器端點：地域／實例／流量包／電源／防火牆規則。
// 查詢以帳號為單位做 10 分鐘快取；寫入後清快取並寫 operation_log。
package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	aliyun "github.com/gakiyukr/cloud-console/internal/aliyunguard/aliyun"
)

// swasSnapshot 是單一地域的 SWAS 實例與流量包快照。
type swasSnapshot struct {
	Region    string                      `json:"region"`
	Instances []aliyun.SWASInstance       `json:"instances"`
	Packages  []aliyun.SWASTrafficPackage `json:"packages"`
	Error     string                      `json:"error,omitempty"`
}

func (s *Server) handleAliyunSWASList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	key := fmt.Sprintf("swas:%d", id)
	s.aliyunMu.Lock()
	entry, cached := aliyunSWASCache[key]
	ttl := aliyunCacheTTL
	if entry.hadError {
		ttl = aliyunCacheErrorTTL
	}
	if cached && !refresh && s.now().Sub(entry.at) <= ttl {
		s.aliyunMu.Unlock()
		writeJSON(w, http.StatusOK, entry.payload)
		return
	}
	s.aliyunMu.Unlock()

	regions, err := client.ListSWASRegions()
	if err != nil || len(regions) == 0 {
		// RAM 未授予 swas-open:ListRegions 時退回 ECS 地域清單。
		regionIDs, regionErr := client.ListRegions()
		if regionErr != nil {
			writeError(w, http.StatusBadGateway, "查詢 SWAS 地域失敗: "+err.Error())
			return
		}
		regions = make([]aliyun.SWASRegion, 0, len(regionIDs))
		for _, regionID := range regionIDs {
			regions = append(regions, aliyun.SWASRegion{RegionID: regionID})
		}
	}
	snapshots := make([]swasSnapshot, 0, len(regions))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, aliyunScanWorkers)
	ctx, cancel := context.WithTimeout(r.Context(), aliyunAuditBudget)
	defer cancel()
	for _, region := range regions {
		regionID := region.RegionID
		if regionID == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			instances, err := client.ListSWASInstances(regionID)
			snap := swasSnapshot{Region: regionID, Instances: instances}
			if err != nil {
				snap.Error = err.Error()
			} else if len(instances) > 0 {
				ids := make([]string, 0, len(instances))
				for _, inst := range instances {
					ids = append(ids, inst.InstanceID)
				}
				packages, err := client.ListSWASTrafficPackages(regionID, ids)
				if err != nil {
					snap.Error = err.Error()
				} else {
					snap.Packages = packages
				}
			}
			mu.Lock()
			snapshots = append(snapshots, snap)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].Region < snapshots[j].Region })
	payload := map[string]any{"regions": regions, "snapshots": snapshots}
	hadError := false
	for _, snap := range snapshots {
		if snap.Error != "" {
			hadError = true
		}
	}
	s.aliyunMu.Lock()
	aliyunSWASCache[key] = aliyunCacheEntry{at: s.now(), payload: payload, hadError: hadError}
	s.aliyunMu.Unlock()
	writeJSON(w, http.StatusOK, payload)
}

var aliyunSWASCache = map[string]aliyunCacheEntry{}

func (s *Server) dropAliyunSWASCache(accountID int64) {
	key := fmt.Sprintf("swas:%d", accountID)
	s.aliyunMu.Lock()
	defer s.aliyunMu.Unlock()
	delete(aliyunSWASCache, key)
}

// swasTarget 解析 /api/aliyun-accounts/{id}/swas/{region}/{instanceId} 的路徑參數。
func swasTarget(w http.ResponseWriter, r *http.Request) (int64, string, string, bool) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "帳號 ID 無效。")
		return 0, "", "", false
	}
	region := strings.TrimSpace(r.PathValue("region"))
	instanceID := strings.TrimSpace(r.PathValue("instanceId"))
	if err := aliyun.ValidateRegion(region); err != nil || instanceID == "" || strings.ContainsAny(instanceID, "/\\") {
		writeError(w, http.StatusBadRequest, "地域或 SWAS 實例 ID 無效。")
		return 0, "", "", false
	}
	return id, region, instanceID, true
}

func (s *Server) handleAliyunSWASPower(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := swasTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	switch action {
	case "start", "stop", "reboot":
	default:
		writeError(w, http.StatusBadRequest, "action 必須是 start、stop 或 reboot。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.SWASPower(region, instanceID, action); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_swas_power", "failure", map[string]any{"action": action, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "SWAS 電源操作失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_swas_power", "success", map[string]any{"action": action})
	s.dropAliyunSWASCache(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAliyunSWASFirewallList(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := swasTarget(w, r)
	if !ok {
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	rules, err := client.ListSWASFirewallRules(region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "查詢 SWAS 防火牆失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleAliyunSWASFirewallCreate(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := swasTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Rules       []aliyun.SWASFirewallRule `json:"rules"`
		Rule        *aliyun.SWASFirewallRule  `json:"rule"`
		ClientToken string                    `json:"clientToken"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	rules := body.Rules
	if len(rules) == 0 && body.Rule != nil {
		rules = []aliyun.SWASFirewallRule{*body.Rule}
	}
	if len(rules) == 0 {
		writeError(w, http.StatusBadRequest, "至少須提供一條防火牆規則。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	ids, err := client.CreateSWASFirewallRules(region, instanceID, rules, body.ClientToken)
	if err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_swas_firewall_create", "failure", map[string]any{"count": len(rules), "error": err.Error()})
		writeError(w, http.StatusBadGateway, "新增 SWAS 防火牆規則失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_swas_firewall_create", "success", map[string]any{"count": len(rules), "ruleIds": ids})
	s.dropAliyunSWASCache(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleIds": ids})
}

func (s *Server) handleAliyunSWASFirewallDelete(w http.ResponseWriter, r *http.Request) {
	id, region, instanceID, ok := swasTarget(w, r)
	if !ok {
		return
	}
	ruleID := strings.TrimSpace(r.URL.Query().Get("ruleId"))
	if ruleID == "" || strings.ContainsAny(ruleID, "/\\") {
		writeError(w, http.StatusBadRequest, "ruleId 為必填。")
		return
	}
	_, client, ok := s.aliyunFor(w, id)
	if !ok {
		return
	}
	if err := client.DeleteSWASFirewallRule(region, instanceID, ruleID, ""); err != nil {
		s.logAliyunInstance(id, region, instanceID, "aliyun_swas_firewall_delete", "failure", map[string]any{"ruleId": ruleID, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "刪除 SWAS 防火牆規則失敗: "+err.Error())
		return
	}
	s.logAliyunInstance(id, region, instanceID, "aliyun_swas_firewall_delete", "success", map[string]any{"ruleId": ruleID})
	s.dropAliyunSWASCache(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
