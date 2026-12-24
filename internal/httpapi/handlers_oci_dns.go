// OCI 執行個體 DNS 同步（沿用 DDNS 域名與 Token）。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/cloudflare"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleOCIInstanceDNS(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
		Record    string `json:"record"`
		Proxied   bool   `json:"proxied"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	record := strings.ToLower(strings.TrimSpace(body.Record))
	if record == "" {
		writeError(w, http.StatusBadRequest, "請填寫要同步的 DNS 記錄名稱（完整 FQDN）")
		return
	}
	accountPtr, err := optionalAccountID(body.AccountID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil || instance == nil {
		writeError(w, http.StatusBadGateway, "找不到執行個體")
		return
	}
	compartment := ociCompartment(account)
	vnics, err := client.ListInstanceVNICs(r.Context(), region, compartment, instanceID)
	if err != nil || len(vnics) == 0 || vnics[0].PublicIP == "" {
		writeError(w, http.StatusConflict, "執行個體沒有公網 IP，無法同步 DNS。")
		return
	}
	domains, err := store.ListDDNSDomains(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取 DDNS 域名失敗")
		return
	}
	var matched *store.DDNSDomain
	for index := range domains {
		zone := strings.ToLower(domains[index].ZoneName)
		if record == zone || strings.HasSuffix(record, "."+zone) {
			matched = &domains[index]
			break
		}
	}
	if matched == nil {
		writeError(w, http.StatusBadRequest, "找不到對應的 DDNS 域名，請先到 DDNS 頁新增。")
		return
	}
	token, err := appcrypto.Decrypt(s.deps.Key, matched.TokenCiphertext, matched.TokenIV, appcrypto.DDNSTokenAAD)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DDNS Token 解密失敗")
		return
	}
	cf := cloudflare.New(string(token))
	existing, err := cf.FindARecord(r.Context(), matched.ZoneID, record)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Cloudflare API 錯誤："+err.Error())
		return
	}
	action := "updated"
	if existing != nil && existing.Content == vnics[0].PublicIP {
		action = "match"
	} else if existing != nil {
		if err := cf.UpdateA(r.Context(), matched.ZoneID, existing.ID, vnics[0].PublicIP); err != nil {
			writeError(w, http.StatusBadGateway, "更新 DNS 失敗："+err.Error())
			return
		}
	} else {
		if _, err := cf.CreateA(r.Context(), matched.ZoneID, record, vnics[0].PublicIP, body.Proxied); err != nil {
			writeError(w, http.StatusBadGateway, "建立 DNS 失敗："+err.Error())
			return
		}
		action = "created"
	}
	raw, _ := json.Marshal(map[string]any{"record": record, "ip": vnics[0].PublicIP, "action": action, "proxied": body.Proxied})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "oci-dns-sync", OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: &instance.DisplayName, Region: &region, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "record": record, "ip": vnics[0].PublicIP, "action": action,
		"message": "DNS 已同步：" + record + " → " + vnics[0].PublicIP,
	})
}
