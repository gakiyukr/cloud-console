// OCI 換 IP 與官方網段清單。
package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gakiyukr/cloud-console/internal/store"
)

const ociPublicIPRangesURL = "https://docs.oracle.com/iaas/tools/public_ip_ranges.json"

var ociRegionPattern = regexp.MustCompile(`^[a-z]{2}(?:-[a-z0-9]+)*-\d+$`)

type cidrCacheEntry struct {
	cidrs     []string
	updatedAt string
	expiresAt time.Time
}

var ociCIDRCache = struct {
	sync.Mutex
	entries map[string]cidrCacheEntry
}{entries: map[string]cidrCacheEntry{}}

func ociCompartment(account *store.OCIAccount) string {
	if account.CompartmentOCID != "" {
		return account.CompartmentOCID
	}
	return account.TenancyOCID
}

func (s *Server) handleInstanceRebootIP(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !ocidOK(instanceID) {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any      `json:"accountId"`
		Region    string   `json:"region"`
		CIDRs     []string `json:"cidrs"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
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
	displayName := ""
	if instance, err := client.GetInstance(r.Context(), region, instanceID); err == nil && instance != nil {
		displayName = instance.DisplayName
	}
	result, err := client.RotateEphemeralPublicIP(r.Context(), region, ociCompartment(account), instanceID, body.CIDRs)
	if err != nil {
		s.logOCIFailure(account, instanceID, displayName, "reboot-ip", err)
		writeError(w, http.StatusBadGateway, "更換 IP 失敗: "+err.Error())
		return
	}
	detail, _ := json.Marshal(map[string]any{
		"previous_ip": result.PreviousIP, "new_ip": result.NewIP, "attempts": result.Attempts, "region": region,
	})
	text := string(detail)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "reboot-ip", OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: strPtrOrNil(displayName), Region: &region, Status: "success", Detail: &text,
	})
	message := "已配置公網 IP：" + result.NewIP
	if result.PreviousIP != "" {
		message = "已更換 IP：" + result.PreviousIP + " → " + result.NewIP
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"previousIp": result.PreviousIP, "newIp": result.NewIP, "deleted": result.Deleted,
		"attempts": result.Attempts, "message": message,
	})
}

func (s *Server) handleOCICIDRs(w http.ResponseWriter, r *http.Request) {
	region := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("region")))
	if !ociRegionPattern.MatchString(region) {
		writeError(w, http.StatusBadRequest, "region 參數格式無效")
		return
	}
	cidrs, updatedAt, err := fetchOCICIDRs(r, region)
	if err != nil {
		writeError(w, http.StatusBadGateway, "取得 OCI 網段清單失敗："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cidrs": cidrs, "updatedAt": updatedAt})
}

func fetchOCICIDRs(r *http.Request, region string) ([]string, string, error) {
	ociCIDRCache.Lock()
	cached, ok := ociCIDRCache.entries[region]
	ociCIDRCache.Unlock()
	if ok && time.Now().Before(cached.expiresAt) {
		return cached.cidrs, cached.updatedAt, nil
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, ociPublicIPRangesURL, nil)
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %d", response.StatusCode)
	}
	var payload struct {
		Regions []struct {
			Region string `json:"region"`
			CIDRs  []struct {
				CIDR string `json:"cidr"`
			} `json:"cidrs"`
		} `json:"regions"`
		UpdatedAt string `json:"last_updated_timestamp"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, "", err
	}
	cidrs := []string{}
	for _, item := range payload.Regions {
		if !strings.EqualFold(item.Region, region) {
			continue
		}
		for _, cidr := range item.CIDRs {
			if cidr.CIDR != "" {
				cidrs = append(cidrs, cidr.CIDR)
			}
		}
		break
	}
	ociCIDRCache.Lock()
	ociCIDRCache.entries[region] = cidrCacheEntry{cidrs: cidrs, updatedAt: payload.UpdatedAt, expiresAt: time.Now().Add(time.Hour)}
	ociCIDRCache.Unlock()
	return cidrs, payload.UpdatedAt, nil
}
