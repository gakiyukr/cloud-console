// Package integrations 實作第四輪外部整合：DNS 聯動（Cloudflare／AliDNS／DNSPod／華為 DNS）
// ＋ DoH 核验、通知通道（Bark／Webhook／SMTP／Telegram＋免打擾時段）、RAM AK 帳齡審計。
package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DNSRecordTarget 描述要更新的 DNS 記錄。
type DNSRecordTarget struct {
	Provider   string `json:"provider"` // cloudflare / alidns / dnspod / huawei
	Zone       string `json:"zone"`
	RecordName string `json:"recordName"`
	RecordType string `json:"recordType"` // A / AAAA / BOTH
	IP         string `json:"ip"`         // 單一位址；BOTH 時以 IPv4/IPv6 欄位補充
	IPv4       string `json:"ipv4,omitempty"`
	IPv6       string `json:"ipv6,omitempty"`
	TTL        int    `json:"ttl,omitempty"`

	// 憑證（由面板以 AES 加密存 DB，使用時解密傳入）
	APIKey    string `json:"apiKey,omitempty"`
	APISecret string `json:"apiSecret,omitempty"`
	ZoneID    string `json:"zoneId,omitempty"`
	RecordID  string `json:"recordId,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"` // 自訂 API 端點（測試／自建）
}

// DNSResult 是單筆更新結果。
type DNSResult struct {
	Provider    string `json:"provider"`
	RecordName  string `json:"recordName"`
	RecordType  string `json:"recordType"`
	Value       string `json:"value"`
	DoHVerified bool   `json:"dohVerified"`
	DoHDetail   string `json:"dohDetail,omitempty"`
}

type apiClient struct {
	HTTP *http.Client
}

func newAPIClient() *apiClient {
	return &apiClient{HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// ValidateTarget 檢查 DNS 更新目標，拒絕非法 IP／協定與不支援的類型。
func ValidateTarget(t DNSRecordTarget) error {
	switch strings.ToLower(strings.TrimSpace(t.Provider)) {
	case "cloudflare", "alidns", "dnspod", "huawei":
	default:
		return fmt.Errorf("不支援的 DNS 供應商: %s", t.Provider)
	}
	switch strings.ToUpper(strings.TrimSpace(t.RecordType)) {
	case "A", "AAAA", "BOTH":
	default:
		return fmt.Errorf("DNS 記錄類型必須是 A、AAAA 或 BOTH")
	}
	if strings.TrimSpace(t.Zone) == "" || strings.TrimSpace(t.RecordName) == "" {
		return fmt.Errorf("Zone 與 RecordName 為必填")
	}
	if t.APIKey == "" {
		return fmt.Errorf("API 憑證為必填")
	}
	targets := []string{t.IP, t.IPv4, t.IPv6}
	for _, s := range targets {
		if s == "" {
			continue
		}
		ip := net.ParseIP(s)
		if ip == nil {
			return fmt.Errorf("IP 格式無效: %s", s)
		}
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return fmt.Errorf("拒絕更新為私網／回環 IP: %s", s)
		}
	}
	return nil
}

func (t DNSRecordTarget) values() []struct{ Type, Value string } {
	recordType := strings.ToUpper(strings.TrimSpace(t.RecordType))
	switch recordType {
	case "A":
		return []struct{ Type, Value string }{{"A", firstNonEmpty(t.IP, t.IPv4)}}
	case "AAAA":
		return []struct{ Type, Value string }{{"AAAA", firstNonEmpty(t.IP, t.IPv6)}}
	default:
		out := []struct{ Type, Value string }{}
		if v := firstNonEmpty(t.IPv4, t.IP); net.ParseIP(v) != nil && net.ParseIP(v).To4() != nil {
			out = append(out, struct{ Type, Value string }{"A", v})
		}
		if v := firstNonEmpty(t.IPv6, t.IP); net.ParseIP(v) != nil && net.ParseIP(v).To4() == nil {
			out = append(out, struct{ Type, Value string }{"AAAA", v})
		}
		return out
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// UpdateDNS 更新 DNS 記錄並以 DoH 核验；Verify=false 時回報未驗證（不假裝成功）。
func UpdateDNS(ctx context.Context, t DNSRecordTarget, dohURL string, verify bool, client *http.Client) ([]DNSResult, error) {
	if err := ValidateTarget(t); err != nil {
		return nil, err
	}
	if client == nil {
		client = newAPIClient().HTTP
	}
	values := t.values()
	if len(values) == 0 {
		return nil, fmt.Errorf("BOTH 模式須提供有效 IPv4 與 IPv6 位址")
	}
	results := make([]DNSResult, 0, len(values))
	for _, v := range values {
		if err := callDNSProvider(ctx, t, v.Type, v.Value, client); err != nil {
			return results, fmt.Errorf("%s 更新 %s %s 失敗: %w", t.Provider, v.Type, v.Value, err)
		}
		res := DNSResult{Provider: t.Provider, RecordName: t.RecordName, RecordType: v.Type, Value: v.Value}
		if verify {
			res.DoHVerified, res.DoHDetail = VerifyDoH(ctx, dohURL, t.RecordName+"."+strings.TrimSuffix(t.Zone, "."), v.Type, v.Value, client)
		}
		results = append(results, res)
	}
	return results, nil
}

func callDNSProvider(ctx context.Context, t DNSRecordTarget, recordType, value string, client *http.Client) error {
	provider := strings.ToLower(strings.TrimSpace(t.Provider))
	switch provider {
	case "cloudflare":
		return updateCloudflare(ctx, t, recordType, value, client)
	case "alidns":
		return updateAliDNS(ctx, t, recordType, value, client)
	case "dnspod":
		return updateDNSPod(ctx, t, recordType, value, client)
	case "huawei":
		return updateHuaweiDNS(ctx, t, recordType, value, client)
	}
	return fmt.Errorf("未知供應商")
}

func doJSON(ctx context.Context, client *http.Client, method, endpoint string, headers map[string]string, body any, dst any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, string(raw))
	}
	if dst != nil {
		return json.Unmarshal(raw, dst)
	}
	return nil
}

// Cloudflare：PUT /zones/{zone_id}/dns_records/{record_id}（無 record_id 時先查）。
func updateCloudflare(ctx context.Context, t DNSRecordTarget, recordType, value string, client *http.Client) error {
	base := firstNonEmpty(t.Endpoint, "https://api.cloudflare.com/client/v4")
	headers := map[string]string{"Authorization": "Bearer " + t.APIKey, "Content-Type": "application/json"}
	zoneID := t.ZoneID
	if zoneID == "" {
		var z struct {
			Result []struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		if err := doJSON(ctx, client, http.MethodGet, base+"/zones?name="+url.QueryEscape(t.Zone), headers, nil, &z); err != nil {
			return err
		}
		if len(z.Result) == 0 {
			return fmt.Errorf("找不到 Cloudflare Zone %s", t.Zone)
		}
		zoneID = z.Result[0].ID
	}
	recordID := t.RecordID
	if recordID == "" {
		var r struct {
			Result []struct {
				ID string `json:"id"`
			} `json:"result"`
		}
		q := url.Values{"name": {t.RecordName + "." + t.Zone}, "type": {recordType}}
		if err := doJSON(ctx, client, http.MethodGet, base+"/zones/"+zoneID+"/dns_records?"+q.Encode(), headers, nil, &r); err != nil {
			return err
		}
		if len(r.Result) == 0 {
			return fmt.Errorf("找不到 Cloudflare 記錄 %s.%s (%s)", t.RecordName, t.Zone, recordType)
		}
		recordID = r.Result[0].ID
	}
	ttl := t.TTL
	if ttl <= 0 {
		ttl = 120
	}
	var out struct {
		Success bool `json:"success"`
	}
	payload := map[string]any{"type": recordType, "name": t.RecordName + "." + t.Zone, "content": value, "ttl": ttl, "proxied": false}
	return doJSON(ctx, client, http.MethodPut, base+"/zones/"+zoneID+"/dns_records/"+recordID, headers, payload, &out)
}

// AliDNS：AddDomainRecord 或 UpdateDomainRecord（2015-06-16）。
func updateAliDNS(ctx context.Context, t DNSRecordTarget, recordType, value string, client *http.Client) error {
	base := firstNonEmpty(t.Endpoint, "https://alidns.aliyuncs.com")
	action := "UpdateDomainRecord"
	if t.RecordID == "" {
		action = "AddDomainRecord"
	}
	q := url.Values{
		"Action": {action}, "Format": {"JSON"}, "Version": {"2015-06-16"},
		"AccessKeyId": {t.APIKey}, "RR": {t.RecordName}, "Type": {recordType}, "Value": {value},
		"DomainName": {t.Zone},
	}
	if t.TTL > 0 {
		q.Set("TTL", strconv.Itoa(t.TTL))
	}
	if t.RecordID != "" {
		q.Set("RecordId", t.RecordID)
	}
	var out map[string]any
	// 阿里雲 DNS RPC 無签到要求，密鑰不進 URL（由呼叫端以 POST body 傳遞）。
	body := q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, string(raw))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if code := fmt.Sprintf("%v", out["Code"]); code != "" && code != "<nil>" {
		return fmt.Errorf("AliDNS: %s %v", code, out["Message"])
	}
	return nil
}

// DNSPod：Record.Update 或 Record.Create（2021-03-23）。
func updateDNSPod(ctx context.Context, t DNSRecordTarget, recordType, value string, client *http.Client) error {
	base := firstNonEmpty(t.Endpoint, "https://dnsapi.cn")
	action := "Record.Update"
	if t.RecordID == "" {
		action = "Record.Create"
	}
	form := url.Values{
		"login_token": {t.APIKey}, "format": {"json"}, "domain": {t.Zone},
		"sub_domain": {t.RecordName}, "record_type": {recordType}, "record_line": {"默认"}, "value": {value},
	}
	if t.TTL > 0 {
		form.Set("ttl", strconv.Itoa(t.TTL))
	}
	if t.RecordID != "" {
		form.Set("record_id", t.RecordID)
	}
	var out struct {
		Status struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"status"`
	}
	if err := doJSON(ctx, client, http.MethodPost, base+"/"+action, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, form.Encode(), &out); err != nil {
		return err
	}
	if out.Status.Code != "1" {
		return fmt.Errorf("DNSPod: %s %s", out.Status.Code, out.Status.Message)
	}
	return nil
}

// 華為雲 DNS：PUT /v2/zones/{zone_id}/recordsets/{name}（無 zone_id 時先查）。
func updateHuaweiDNS(ctx context.Context, t DNSRecordTarget, recordType, value string, client *http.Client) error {
	base := firstNonEmpty(t.Endpoint, "https://dns.myhuaweicloud.com/v2")
	headers := map[string]string{"X-Auth-Token": t.APIKey, "Content-Type": "application/json"}
	zoneID := t.ZoneID
	if zoneID == "" {
		var z struct {
			Zones []struct {
				ID string `json:"id"`
			} `json:"zones"`
		}
		if err := doJSON(ctx, client, http.MethodGet, base+"/zones?name="+url.QueryEscape(t.Zone+"."), headers, nil, &z); err != nil {
			return err
		}
		if len(z.Zones) == 0 {
			return fmt.Errorf("找不到華為 DNS Zone %s", t.Zone)
		}
		zoneID = z.Zones[0].ID
	}
	ttl := t.TTL
	if ttl <= 0 {
		ttl = 120
	}
	name := t.RecordName + "." + t.Zone + "."
	payload := map[string]any{"name": name, "type": recordType, "ttl": ttl, "records": []string{value}}
	return doJSON(ctx, client, http.MethodPut, base+"/zones/"+zoneID+"/recordsets/"+name, headers, payload, nil)
}

// VerifyDoH 以 DNS-over-HTTPS 核验記錄是否已生效（Cloudflare DoH 預設）。
func VerifyDoH(ctx context.Context, dohURL, fqdn, recordType, expected string, client *http.Client) (bool, string) {
	if dohURL == "" {
		dohURL = "https://cloudflare-dns.com/dns-query"
	}
	u, err := url.Parse(dohURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false, "DoH 端點無效"
	}
	q := u.Query()
	q.Set("name", strings.TrimSuffix(fqdn, "."))
	q.Set("type", recordType)
	u.RawQuery = q.Encode()
	if client == nil {
		client = newAPIClient().HTTP
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := client.Do(req)
	if err != nil {
		return false, "DoH 查詢失敗"
	}
	defer resp.Body.Close()
	var data struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return false, "DoH 回應解析失敗"
	}
	for _, a := range data.Answer {
		if strings.EqualFold(a.Data, expected) || strings.EqualFold(strings.TrimSuffix(a.Data, "."), expected) {
			return true, "DoH 已生效"
		}
	}
	return false, fmt.Sprintf("DoH 尚未生效（Status=%d，預期 %s）", data.Status, expected)
}
