// 人機驗證 token 的伺服器端驗證（Cap／Turnstile／hCaptcha）。
package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Config struct {
	Provider string
	Endpoint string
	SiteKey  string
	Secret   string
}

func client() *http.Client { return &http.Client{Timeout: 15 * time.Second} }

func Verify(ctx context.Context, cfg Config, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("未提供驗證憑證 (token)")
	}
	switch strings.ToLower(cfg.Provider) {
	case "cap":
		return verifyCap(ctx, cfg, token)
	case "turnstile", "cloudflare":
		return verifyForm(ctx, "https://challenges.cloudflare.com/turnstile/v0/siteverify",
			url.Values{"secret": {cfg.Secret}, "response": {token}}, "Turnstile")
	case "hcaptcha":
		return verifyForm(ctx, "https://api.hcaptcha.com/siteverify",
			url.Values{"secret": {cfg.Secret}, "response": {token}, "sitekey": {cfg.SiteKey}}, "hCaptcha")
	default:
		return fmt.Errorf("未支援的人機驗證渠道：%s", cfg.Provider)
	}
}

func verifyCap(ctx context.Context, cfg Config, token string) error {
	base := strings.TrimRight(cfg.Endpoint, "/")
	if base == "" || cfg.SiteKey == "" || cfg.Secret == "" {
		return fmt.Errorf("Cap 人機驗證尚未完整配置")
	}
	payload, _ := json.Marshal(map[string]string{"secret": cfg.Secret, "response": token, "token": token})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+url.PathEscape(cfg.SiteKey)+"/siteverify", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := client().Do(request)
	if err != nil {
		return fmt.Errorf("無法連線至 Cap 驗證伺服器：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		payload, _ := json.Marshal(map[string]string{"secret": cfg.Secret, "response": token, "token": token, "sitekey": cfg.SiteKey})
		fallback, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/siteverify", bytes.NewReader(payload))
		if err != nil {
			return err
		}
		fallback.Header.Set("Content-Type", "application/json")
		response, err = client().Do(fallback)
		if err != nil {
			return fmt.Errorf("無法連線至 Cap 驗證伺服器：%w", err)
		}
		defer response.Body.Close()
	}
	return decodeResult(response, "Cap")
}

func verifyForm(ctx context.Context, endpoint string, form url.Values, label string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client().Do(request)
	if err != nil {
		return fmt.Errorf("無法連線至 %s 驗證伺服器：%w", label, err)
	}
	defer response.Body.Close()
	return decodeResult(response, label)
}

func decodeResult(response *http.Response, label string) error {
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("%s 伺服器驗證失敗 (HTTP %d)", label, response.StatusCode)
	}
	payload := struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}{}
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("%s 驗證回應格式無效", label)
	}
	if payload.Success {
		return nil
	}
	if len(payload.ErrorCodes) > 0 {
		return fmt.Errorf("%s 驗證未通過 (%s)", label, strings.Join(payload.ErrorCodes, ", "))
	}
	return fmt.Errorf("%s 驗證未通過或憑證已失效", label)
}
