// 通知通道整合：Bark／Webhook／SMTP／Telegram，附免打擾時段（DND）。
package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gakiyukr/cloud-console/internal/aliyunguard/notify"
)

// NotifyConfig 描述多通道通知設定；DND 時段以時區 HH:MM–HH:MM 表示。
type NotifyConfig struct {
	Channels []NotifyChannel `json:"channels"`
	DND      DNDConfig       `json:"dnd"`
}

type NotifyChannel struct {
	Type           string         `json:"type"` // bark / webhook / smtp / telegram
	Enabled        bool           `json:"enabled"`
	Endpoint       string         `json:"endpoint,omitempty"` // Bark server / Webhook URL
	DeviceKey      string         `json:"deviceKey,omitempty"`
	Title          string         `json:"title,omitempty"`
	SMTPHost       string         `json:"smtpHost,omitempty"`
	SMTPPort       int            `json:"smtpPort,omitempty"`
	SMTPUser       string         `json:"smtpUser,omitempty"`
	SMTPPass       string         `json:"smtpPass,omitempty"`
	From           string         `json:"from,omitempty"`
	To             []string       `json:"to,omitempty"`
	TelegramCfg    map[string]any `json:"telegramConfig,omitempty"`
	AllowPrivateIP bool           `json:"-"` // 僅供本機測試；面板 JSON 不可設定
}

type DNDConfig struct {
	Enabled  bool   `json:"enabled"`
	Start    string `json:"start"` // HH:MM
	End      string `json:"end"`   // HH:MM
	Timezone string `json:"timezone,omitempty"`
	Override bool   `json:"override,omitempty"` // 高優先告警可覆蓋免打擾
}

// InDND 判斷現在是否落在免打擾時段（支援跨午夜）。
func InDND(dnd DNDConfig, now time.Time) bool {
	if !dnd.Enabled || !validHHMM(dnd.Start) || !validHHMM(dnd.End) {
		return false
	}
	loc := time.UTC
	if l, err := time.LoadLocation(dnd.Timezone); err == nil && dnd.Timezone != "" {
		loc = l
	}
	local := now.In(loc)
	cur := local.Hour()*60 + local.Minute()
	start := parseHHMM(dnd.Start)
	end := parseHHMM(dnd.End)
	if start == end {
		return false
	}
	if start < end {
		return cur >= start && cur < end
	}
	return cur >= start || cur < end
}

func validHHMM(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	h, e1 := strconv.Atoi(s[:2])
	m, e2 := strconv.Atoi(s[3:])
	return e1 == nil && e2 == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59
}

func parseHHMM(s string) int {
	return (int(s[0])-'0')*600 + (int(s[1])-'0')*60 + (int(s[3])-'0')*10 + (int(s[4]) - '0')
}

type NotifyResult struct {
	Channel string `json:"channel"`
	Sent    bool   `json:"sent"`
	Error   string `json:"error,omitempty"`
	Skipped bool   `json:"skipped,omitempty"`
}

// DispatchNotifications 依通道送出通知；DND 時段內跳過（urgent 且 Override 時例外）。
func DispatchNotifications(ctx context.Context, cfg NotifyConfig, title, body string, urgent bool, client *http.Client) []NotifyResult {
	if client == nil {
		client = newAPIClient().HTTP
	}
	results := make([]NotifyResult, 0, len(cfg.Channels))
	dnd := InDND(cfg.DND, time.Now())
	results = append(results, dispatchNotifications(ctx, cfg, title, body, urgent, dnd, client)...)
	return results
}

// dispatchNotifications 接受注入的 now/inDND 以便測試固定時間。
func dispatchNotifications(ctx context.Context, cfg NotifyConfig, title, body string, urgent, dnd bool, client *http.Client) []NotifyResult {
	results := make([]NotifyResult, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		if !ch.Enabled {
			continue
		}
		if dnd && !(urgent && cfg.DND.Override) {
			results = append(results, NotifyResult{Channel: ch.Type, Skipped: true, Error: "免打擾時段"})
			continue
		}
		var err error
		switch strings.ToLower(ch.Type) {
		case "bark":
			err = sendBark(ctx, ch, title, body, client, ch.AllowPrivateIP)
		case "webhook":
			err = sendWebhook(ctx, ch, title, body, client, ch.AllowPrivateIP)
		case "smtp":
			err = sendSMTP(ch, title, body)
		case "telegram":
			text := title
			if body != "" {
				text += "\n" + body
			}
			if ch.TelegramCfg != nil {
				err = notify.SendMessage(ch.TelegramCfg, text)
			} else {
				err = fmt.Errorf("缺少 Telegram 設定")
			}
		default:
			err = fmt.Errorf("未知通知通道: %s", ch.Type)
		}
		res := NotifyResult{Channel: ch.Type, Sent: err == nil}
		if err != nil {
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	return results
}

// validateWebhookURL 阻擋私網與 metadata 位址，避免 SSRF。
// allowPrivate 僅供本機測試；正式面板一律傳 false。
func validateWebhookURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("Webhook URL 無效")
	}
	if allowPrivate {
		return u, nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return nil, fmt.Errorf("禁止私網／本機 Webhook")
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("無法解析 Webhook 主機")
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return nil, fmt.Errorf("禁止私網／本機 Webhook")
		}
	}
	return u, nil
}

func sendBark(ctx context.Context, ch NotifyChannel, title, body string, client *http.Client, allowPrivate bool) error {
	base := strings.TrimSuffix(firstNonEmpty(ch.Endpoint, "https://api.day.app"), "/")
	if _, err := validateWebhookURL(base, allowPrivate); err != nil {
		return err
	}
	if ch.DeviceKey == "" {
		return fmt.Errorf("Bark DeviceKey 為必填")
	}
	payload := map[string]any{"title": title, "body": body, "device_key": ch.DeviceKey}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/push", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Bark HTTP %d", resp.StatusCode)
	}
	return nil
}

func sendWebhook(ctx context.Context, ch NotifyChannel, title, body string, client *http.Client, allowPrivate bool) error {
	if _, err := validateWebhookURL(ch.Endpoint, allowPrivate); err != nil {
		return err
	}
	payload := map[string]any{"title": title, "text": title + "\n" + body, "content": title + "\n" + body}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.Endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook HTTP %d", resp.StatusCode)
	}
	return nil
}

func sendSMTP(ch NotifyChannel, title, body string) error {
	if ch.SMTPHost == "" || len(ch.To) == 0 {
		return fmt.Errorf("SMTP 主機與收件者為必填")
	}
	port := ch.SMTPPort
	if port <= 0 {
		port = 587
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		firstNonEmpty(ch.From, ch.SMTPUser), strings.Join(ch.To, ", "), title, body)
	var auth smtp.Auth
	if ch.SMTPUser != "" {
		auth = smtp.PlainAuth("", ch.SMTPUser, ch.SMTPPass, ch.SMTPHost)
	}
	return smtp.SendMail(net.JoinHostPort(ch.SMTPHost, strconv.Itoa(port)), auth, firstNonEmpty(ch.From, ch.SMTPUser), ch.To, []byte(msg))
}
