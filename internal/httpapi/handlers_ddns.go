// DDNS 域名／綁定與 Cloudflare 同步。
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/cloudflare"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

var ddnsPrefixPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,198}[a-z0-9])?$`)

func publicDDNSDomain(domain store.DDNSDomain) map[string]any {
	return map[string]any{
		"id": domain.ID, "zoneName": domain.ZoneName, "zoneId": domain.ZoneID,
		"tokenHint": "····" + domain.TokenHint, "createdAt": domain.CreatedAt,
	}
}

func (s *Server) handleDDNSDomainsList(w http.ResponseWriter, r *http.Request) {
	domains, err := store.ListDDNSDomains(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 DDNS 域名失敗")
		return
	}
	out := make([]map[string]any, 0, len(domains))
	for _, domain := range domains {
		out = append(out, publicDDNSDomain(domain))
	}
	writeJSON(w, http.StatusOK, map[string]any{"domains": out})
}

func (s *Server) handleDDNSDomainCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ZoneName string `json:"zoneName"`
		Token    string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	zoneName := strings.ToLower(strings.TrimSpace(body.ZoneName))
	token := strings.TrimSpace(body.Token)
	if token == "" || zoneName == "" || !strings.Contains(zoneName, ".") {
		writeError(w, http.StatusBadRequest, "請填寫 API Token 與 Zone 名稱。")
		return
	}
	client := cloudflare.New(token)
	zoneID, err := client.ResolveZone(r.Context(), zoneName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Cloudflare API 錯誤："+err.Error())
		return
	}
	if zoneID == "" {
		writeError(w, http.StatusBadRequest, "驗證失敗：Token 無效、缺少 Zone.DNS Edit 權限，或此帳號下沒有該 Zone。")
		return
	}
	ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(token), appcrypto.DDNSTokenAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Token 加密失敗")
		return
	}
	hint := lastRunes(token, 4)
	domain, err := store.CreateDDNSDomain(s.deps.DB, zoneName, zoneID, ciphertext, iv, hint)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "此域名已存在。")
			return
		}
		writeError(w, http.StatusInternalServerError, "建立 DDNS 域名失敗")
		return
	}
	s.logDDNS("ddns-domain-add", nil, "success", map[string]any{"zoneName": zoneName})
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "domain": publicDDNSDomain(*domain), "message": "域名已新增（Zone：" + zoneName + "）。",
	})
}

func (s *Server) handleDDNSDomainUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "域名 ID 無效。")
		return
	}
	existing, err := store.GetDDNSDomain(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "找不到指定的域名。")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		writeError(w, http.StatusBadRequest, "請填寫新的 API Token。")
		return
	}
	zoneID, err := cloudflare.New(token).ResolveZone(r.Context(), existing.ZoneName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Cloudflare API 錯誤："+err.Error())
		return
	}
	if zoneID == "" {
		writeError(w, http.StatusBadRequest, "驗證失敗：Token 無效、缺少 Zone.DNS Edit 權限，或此帳號下沒有該 Zone。")
		return
	}
	ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(token), appcrypto.DDNSTokenAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Token 加密失敗")
		return
	}
	if err := store.UpdateDDNSDomainToken(s.deps.DB, id, zoneID, ciphertext, iv, lastRunes(token, 4)); err != nil {
		writeError(w, http.StatusInternalServerError, "更新 DDNS 域名失敗")
		return
	}
	s.logDDNS("ddns-domain-update", nil, "success", map[string]any{"zoneName": existing.ZoneName})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "域名 " + existing.ZoneName + " 的 Token 已更新。"})
}

func (s *Server) handleDDNSDomainDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "域名 ID 無效。")
		return
	}
	existing, err := store.GetDDNSDomain(s.deps.DB, id)
	if err != nil || existing == nil {
		writeError(w, http.StatusNotFound, "找不到指定的域名。")
		return
	}
	deleted, err := store.DeleteDDNSDomain(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "刪除域名失敗")
		return
	}
	s.logDDNS("ddns-domain-remove", nil, "success", map[string]any{"zoneName": existing.ZoneName})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "deleted": deleted,
		"message": "域名 " + existing.ZoneName + " 已移除，其前綴綁定一併清除（Cloudflare 記錄保留）。",
	})
}

func (s *Server) handleDDNSDomainTest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "域名 ID 無效。")
		return
	}
	domain, err := store.GetDDNSDomain(s.deps.DB, id)
	if err != nil || domain == nil {
		writeError(w, http.StatusNotFound, "找不到指定的域名。")
		return
	}
	token, err := appcrypto.Decrypt(s.deps.Key, domain.TokenCiphertext, domain.TokenIV, appcrypto.DDNSTokenAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Token 解密失敗")
		return
	}
	zoneID, err := cloudflare.New(string(token)).ResolveZone(r.Context(), domain.ZoneName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Cloudflare API 錯誤："+err.Error())
		return
	}
	if zoneID == "" {
		writeError(w, http.StatusBadRequest, "驗證失敗：Token 無權存取此 Zone。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "zoneName": domain.ZoneName, "zoneId": zoneID})
}

func (s *Server) handleDDNSBindingsList(w http.ResponseWriter, r *http.Request) {
	bindings, err := store.ListDDNSBindings(s.deps.DB, 0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 DDNS 綁定失敗")
		return
	}
	domains, err := store.ListDDNSDomains(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 DDNS 域名失敗")
		return
	}
	publicDomains := make([]map[string]any, 0, len(domains))
	for _, domain := range domains {
		publicDomains = append(publicDomains, publicDDNSDomain(domain))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings, "domains": publicDomains})
}

func (s *Server) handleDDNSBindingCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DomainID  int64  `json:"domainId"`
		MachineID int64  `json:"machineId"`
		Prefix    string `json:"prefix"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	prefix := strings.ToLower(strings.TrimSpace(body.Prefix))
	if prefix == "" || len(prefix) > 200 || !ddnsPrefixPattern.MatchString(prefix) {
		writeError(w, http.StatusBadRequest, "前綴格式無效（僅小寫英數字、連字號與點，最多 200 字元）。")
		return
	}
	domain, err := store.GetDDNSDomain(s.deps.DB, body.DomainID)
	if err != nil || domain == nil {
		writeError(w, http.StatusBadRequest, "指定的域名不存在，請先新增。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, body.MachineID)
	if err != nil || machine == nil {
		writeError(w, http.StatusBadRequest, "指定的機器不在清單內。")
		return
	}
	if machine.IsWavelength {
		writeError(w, http.StatusBadRequest, "Wavelength 機器沒有常規公網 IP，不支援 DDNS。")
		return
	}
	if !strings.EqualFold(machine.Platform, "ec2") {
		writeError(w, http.StatusBadRequest, "目前僅支援 EC2 機器的 DDNS。")
		return
	}
	binding, err := store.CreateDDNSBinding(s.deps.DB, domain.ID, machine.ID, prefix)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "此前綴已綁定其他機器，請更換前綴或先移除舊綁定。")
			return
		}
		writeError(w, http.StatusInternalServerError, "建立 DDNS 綁定失敗")
		return
	}
	synced, syncErr := s.syncMachineDDNS(r.Context(), machine, "")
	message := "已綁定 " + binding.FQDN
	ddnsWarning := ""
	if syncErr != nil {
		ddnsWarning = syncErr.Error()
		message += "，但同步失敗：" + ddnsWarning
	} else {
		message += "，DDNS 已同步。"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true, "binding": binding, "synced": syncErr == nil,
		"results": synced, "ddnsWarning": nilIfEmpty(ddnsWarning), "message": message,
	})
}

func (s *Server) handleDDNSBindingDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "綁定 ID 無效。")
		return
	}
	deleted, err := store.DeleteDDNSBinding(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "刪除 DDNS 綁定失敗")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "找不到指定的綁定。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "綁定已移除（Cloudflare 記錄保留）。"})
}

func (s *Server) handleDDNSBindingSync(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "綁定 ID 無效。")
		return
	}
	bindings, err := store.ListDDNSBindings(s.deps.DB, 0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取綁定失敗")
		return
	}
	var target *store.DDNSBinding
	for index := range bindings {
		if bindings[index].ID == id {
			target = &bindings[index]
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "找不到指定的綁定。")
		return
	}
	machine, err := store.GetMachine(s.deps.DB, target.MachineID)
	if err != nil || machine == nil {
		writeError(w, http.StatusBadRequest, "綁定的機器不存在。")
		return
	}
	results, syncErr := s.syncMachineDDNS(r.Context(), machine, "")
	if syncErr != nil {
		writeError(w, http.StatusBadGateway, "DDNS 同步失敗："+syncErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": results, "message": "DDNS 已同步。"})
}

// syncMachineDDNS 將機器的全部綁定同步到目前公網 IP，回傳每個 FQDN 的結果。
func (s *Server) syncMachineDDNS(ctx context.Context, machine *store.Machine, knownIP string) ([]map[string]any, error) {
	if !strings.EqualFold(machine.Platform, "ec2") || machine.IsWavelength {
		return nil, fmt.Errorf("Wavelength／Lightsail 機器不支援 DDNS")
	}
	bindings, err := store.ListDDNSBindings(s.deps.DB, machine.ID)
	if err != nil {
		return nil, err
	}
	if len(bindings) == 0 {
		return []map[string]any{}, nil
	}
	ip := knownIP
	if ip == "" {
		_, client, err := s.awsFor(ctx, machine.AWSAccountID)
		if err != nil {
			return nil, err
		}
		instances, err := client.DescribeEC2(ctx, machine.Region, []string{machine.InstanceID})
		if err != nil {
			return nil, err
		}
		instance, ok := instances[machine.InstanceID]
		if !ok {
			return nil, fmt.Errorf("找不到執行個體")
		}
		ip = instance.PublicIP
	}
	if ip == "" {
		return nil, fmt.Errorf("執行個體目前沒有公網 IPv4")
	}
	results := []map[string]any{}
	for _, binding := range bindings {
		domain, err := store.GetDDNSDomain(s.deps.DB, binding.DomainID)
		if err != nil || domain == nil {
			results = append(results, map[string]any{"fqdn": binding.FQDN, "status": "skipped", "reason": "域名設定遺失"})
			continue
		}
		token, err := appcrypto.Decrypt(s.deps.Key, domain.TokenCiphertext, domain.TokenIV, appcrypto.DDNSTokenAAD)
		if err != nil {
			return nil, fmt.Errorf("域名 %s 的 Token 解密失敗", domain.ZoneName)
		}
		client := cloudflare.New(string(token))
		fqdn := binding.Prefix + "." + domain.ZoneName
		record, err := client.FindARecord(ctx, domain.ZoneID, fqdn)
		if err != nil {
			return nil, err
		}
		if record != nil && record.Content == ip {
			_ = store.SetDDNSBindingRecord(s.deps.DB, binding.ID, record.ID)
			results = append(results, map[string]any{"fqdn": fqdn, "status": "match", "ip": ip})
			continue
		}
		if record != nil {
			if err := client.UpdateA(ctx, domain.ZoneID, record.ID, ip); err != nil {
				return nil, err
			}
			_ = store.SetDDNSBindingRecord(s.deps.DB, binding.ID, record.ID)
			results = append(results, map[string]any{"fqdn": fqdn, "status": "updated", "ip": ip})
			continue
		}
		created, err := client.CreateA(ctx, domain.ZoneID, fqdn, ip, false)
		if err != nil {
			return nil, err
		}
		_ = store.SetDDNSBindingRecord(s.deps.DB, binding.ID, created.ID)
		results = append(results, map[string]any{"fqdn": fqdn, "status": "created", "ip": ip})
	}
	return results, nil
}

func (s *Server) logDDNS(action string, machine *store.Machine, status string, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	text := string(raw)
	entry := store.OperationLog{Action: action, Status: status, Detail: &text}
	if machine != nil {
		entry.AWSAccountID = machine.AWSAccountID
		entry.InstanceID = &machine.InstanceID
		entry.Region = &machine.Region
	}
	_ = store.InsertOperationLog(s.deps.DB, entry)
}
