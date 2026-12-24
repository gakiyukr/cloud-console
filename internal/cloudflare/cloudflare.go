// Cloudflare DNS API 的最小封裝（DDNS 用）。
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const apiBase = "https://api.cloudflare.com/client/v4"

type Client struct {
	Token string
	HTTP  *http.Client
}

type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type DNSRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

type envelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func New(token string) *Client {
	return &Client{Token: token, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

func (c *Client) do(ctx context.Context, method, path string, body any, target any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, apiBase+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return err
	}
	var payload envelope
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("Cloudflare 回應格式無效（HTTP %d）", response.StatusCode)
	}
	if !payload.Success {
		message := "未知錯誤"
		if len(payload.Errors) > 0 && payload.Errors[0].Message != "" {
			message = payload.Errors[0].Message
		}
		return fmt.Errorf("Cloudflare API 錯誤：%s", message)
	}
	if target != nil && len(payload.Result) > 0 {
		if err := json.Unmarshal(payload.Result, target); err != nil {
			return err
		}
	}
	return nil
}

// ResolveZone 驗證 Token 並回傳指定 zone 的 ID。
func (c *Client) ResolveZone(ctx context.Context, zoneName string) (string, error) {
	zones := []Zone{}
	if err := c.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(zoneName), nil, &zones); err != nil {
		return "", err
	}
	for _, zone := range zones {
		if zone.Name == zoneName {
			return zone.ID, nil
		}
	}
	return "", nil
}

// FindARecord 查詢指定 FQDN 的 A 記錄；不存在回 nil。
func (c *Client) FindARecord(ctx context.Context, zoneID, fqdn string) (*DNSRecord, error) {
	records := []DNSRecord{}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records?type=A&name=" + url.QueryEscape(fqdn)
	if err := c.do(ctx, http.MethodGet, path, nil, &records); err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	return &records[0], nil
}

func (c *Client) CreateA(ctx context.Context, zoneID, fqdn, ip string, proxied bool) (*DNSRecord, error) {
	record := DNSRecord{}
	err := c.do(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", map[string]any{
		"type": "A", "name": fqdn, "content": ip, "ttl": 120, "proxied": proxied,
	}, &record)
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (c *Client) UpdateA(ctx context.Context, zoneID, recordID, ip string) error {
	return c.do(ctx, http.MethodPatch, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(recordID), map[string]any{
		"content": ip,
	}, nil)
}
