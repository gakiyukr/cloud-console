// RAM AK 帳齡審計：呼叫 ram:ListAccessKeys，標記 >180 天未輪換的金鑰。
package integrations

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const ramKeyWarnDays = 180

type RAMAccessKey struct {
	AccessKeyID string `json:"accessKeyId"`
	Status      string `json:"status"`
	CreateDate  string `json:"createDate"`
	AgeDays     int    `json:"ageDays"`
	Stale       bool   `json:"stale"`
}

type RAMAuditResult struct {
	Keys       []RAMAccessKey `json:"keys"`
	StaleCount int            `json:"staleCount"`
	Error      string         `json:"error,omitempty"`
}

// AuditRAMAccessKeys 以 AK/SK 呼叫 RAM ListAccessKeys，回傳金鑰帳齡與預警。
// 使用 POST body 傳參，避免 AK 出現在 URL；format=JSON 且 SignedParams 由阿里雲 RPC 簽名。
func AuditRAMAccessKeys(ak, sk, endpoint string, now time.Time, client *http.Client) RAMAuditResult {
	if ak == "" || sk == "" {
		return RAMAuditResult{Error: "RAM 審計需要 AK/SK"}
	}
	if endpoint == "" {
		endpoint = "ram.aliyuncs.com"
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	if client == nil {
		client = newAPIClient().HTTP
	}
	form := url.Values{
		"Action": {"ListAccessKeys"}, "Version": {"2015-05-01"}, "Format": {"JSON"},
		"AccessKeyId": {ak}, "SignatureMethod": {"HMAC-SHA1"}, "SignatureVersion": {"1.0"},
		"SignatureNonce": {fmt.Sprintf("%d", now.UnixNano())}, "Timestamp": {now.UTC().Format("2006-01-02T15:04:05Z")},
	}
	form.Set("Signature", ramSignature(form, sk))
	req, err := http.NewRequest(http.MethodPost, endpoint+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return RAMAuditResult{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return RAMAuditResult{Error: "RAM 查詢失敗"}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return RAMAuditResult{Error: err.Error()}
	}
	var data struct {
		AccessKeys struct {
			AccessKey []struct {
				AccessKeyID string `json:"AccessKeyId"`
				Status      string `json:"Status"`
				CreateDate  string `json:"CreateDate"`
			} `json:"AccessKey"`
		} `json:"AccessKeys"`
		Code    string `json:"Code"`
		Message string `json:"Message"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return RAMAuditResult{Error: "RAM 回應解析失敗"}
	}
	if data.Code != "" {
		return RAMAuditResult{Error: fmt.Sprintf("RAM: %s %s", data.Code, data.Message)}
	}
	out := RAMAuditResult{Keys: []RAMAccessKey{}}
	for _, k := range data.AccessKeys.AccessKey {
		age := 0
		stale := false
		if t, err := time.Parse(time.RFC3339, k.CreateDate); err == nil {
			age = int(now.Sub(t).Hours() / 24)
			stale = age > ramKeyWarnDays
		}
		out.Keys = append(out.Keys, RAMAccessKey{
			AccessKeyID: k.AccessKeyID, Status: k.Status, CreateDate: k.CreateDate,
			AgeDays: age, Stale: stale,
		})
		if stale {
			out.StaleCount++
		}
	}
	return out
}

// ramSignature 實作 RPC HMAC-SHA1 簽名（與 aliyun/client.go 相同編碼規則）。
func ramSignature(form url.Values, sk string) string {
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, percentEncode(k)+"="+percentEncode(form.Get(k)))
	}
	stringToSign := "POST&" + percentEncode("/") + "&" + percentEncode(strings.Join(pairs, "&"))
	mac := hmac.New(sha1.New, []byte(sk+"&"))
	mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func percentEncode(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}
