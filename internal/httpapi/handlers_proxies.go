// 出口代理池 API。
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/store"
)

type proxyInput struct {
	Name     string
	Protocol string
	Host     string
	Port     int
	Username string
	Password string
}

func publicProxy(proxy *store.Proxy) map[string]any {
	out := map[string]any{
		"id": proxy.ID, "name": proxy.Name, "protocol": proxy.Protocol,
		"host": proxy.Host, "port": proxy.Port, "username": proxy.Username,
	}
	if proxy.PasswordHint != "" {
		out["passwordHint"] = "····" + proxy.PasswordHint
	} else {
		out["passwordHint"] = nil
	}
	return out
}

func parseProxyInput(body map[string]any, fallbackProtocol string) (proxyInput, error) {
	input := proxyInput{
		Name:     strings.TrimSpace(stringValue(body["name"])),
		Protocol: strings.ToLower(strings.TrimSpace(stringValue(body["protocol"]))),
		Host:     strings.TrimSpace(stringValue(body["host"])),
		Username: strings.TrimSpace(stringValue(body["username"])),
		Password: stringValue(body["password"]),
	}
	if input.Name == "" || len(input.Name) > 80 {
		return input, fmt.Errorf("代理名稱必須為 1 至 80 個字元。")
	}
	if input.Protocol == "" {
		input.Protocol = fallbackProtocol
	}
	if input.Protocol == "" {
		input.Protocol = "http"
	}
	if input.Protocol != "http" && input.Protocol != "https" && input.Protocol != "socks5" {
		return input, fmt.Errorf("協定須為 http、https 或 socks5。")
	}
	if !validProxyHost(input.Host) {
		return input, fmt.Errorf("代理伺服器地址（Host）格式無效。")
	}
	port, err := strconv.Atoi(stringValue(body["port"]))
	if err != nil || port < 1 || port > 65535 {
		return input, fmt.Errorf("代理端口必須介於 1 到 65535 之間。")
	}
	input.Port = port
	return input, nil
}

func validProxyHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.ContainsAny(host, " \t\r\n@/?#\\") {
		return false
	}
	for _, char := range host {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) handleProxiesList(w http.ResponseWriter, r *http.Request) {
	proxies, err := store.ListProxies(s.deps.DB)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取代理清單失敗")
		return
	}
	out := make([]map[string]any, 0, len(proxies))
	for index := range proxies {
		out = append(out, publicProxy(&proxies[index]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"proxies": out})
}

func (s *Server) handleProxyCreate(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	input, err := parseProxyInput(body, "http")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fields := store.ProxyInput{
		Name: input.Name, Protocol: input.Protocol, Host: input.Host, Port: input.Port, Username: input.Username,
	}
	if input.Password != "" {
		ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(input.Password), appcrypto.ProxyPasswordAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "代理密碼加密失敗")
			return
		}
		fields.PasswordCiphertext, fields.PasswordIV, fields.PasswordHint = ciphertext, iv, lastRunes(input.Password, 4)
	}
	proxy, err := store.CreateProxy(s.deps.DB, fields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "建立代理失敗")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "proxy": publicProxy(proxy)})
}

func (s *Server) handleProxyUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "代理 ID 無效。")
		return
	}
	existing, err := store.GetProxy(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取代理失敗")
		return
	}
	if existing == nil {
		writeError(w, http.StatusNotFound, "找不到指定的代理。")
		return
	}
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	input, err := parseProxyInput(body, existing.Protocol)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fields := store.ProxyInput{
		Name: input.Name, Protocol: input.Protocol, Host: input.Host, Port: input.Port, Username: input.Username,
		PasswordCiphertext: existing.PasswordCiphertext, PasswordIV: existing.PasswordIV, PasswordHint: existing.PasswordHint,
	}
	if input.Password != "" {
		ciphertext, iv, err := appcrypto.Encrypt(s.deps.Key, []byte(input.Password), appcrypto.ProxyPasswordAAD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "代理密碼加密失敗")
			return
		}
		fields.PasswordCiphertext, fields.PasswordIV, fields.PasswordHint = ciphertext, iv, lastRunes(input.Password, 4)
	}
	updated, err := store.UpdateProxy(s.deps.DB, id, fields)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新代理失敗")
		return
	}
	if updated == nil {
		writeError(w, http.StatusNotFound, "找不到指定的代理。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "proxy": publicProxy(updated)})
}

func (s *Server) handleProxyDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "代理 ID 無效。")
		return
	}
	deleted, err := store.DeleteProxy(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "刪除代理失敗")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "找不到指定的代理。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleProxyTest(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	protocol := strings.ToLower(strings.TrimSpace(stringValue(body["protocol"])))
	if protocol == "" {
		protocol = "http"
	}
	host := strings.TrimSpace(stringValue(body["host"]))
	port, portErr := strconv.Atoi(stringValue(body["port"]))
	if protocol != "http" && protocol != "https" && protocol != "socks5" {
		writeError(w, http.StatusBadRequest, "協定須為 http、https 或 socks5。")
		return
	}
	if !validProxyHost(host) {
		writeError(w, http.StatusBadRequest, "代理伺服器地址（Host）格式無效。")
		return
	}
	if portErr != nil || port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "代理端口必須介於 1 到 65535 之間。")
		return
	}
	result := testProxyConnection(r.Context(), protocol, host, port,
		strings.TrimSpace(stringValue(body["username"])), stringValue(body["password"]))
	status := http.StatusOK
	if ok, _ := result["ok"].(bool); !ok {
		status = http.StatusBadGateway
	}
	writeJSON(w, status, result)
}

func (s *Server) handleProxyTestSaved(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "代理 ID 無效。")
		return
	}
	proxy, err := store.GetProxy(s.deps.DB, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "讀取代理失敗")
		return
	}
	if proxy == nil {
		writeError(w, http.StatusNotFound, "找不到指定的代理。")
		return
	}
	protocol, host, port := proxy.Protocol, proxy.Host, proxy.Port
	username := proxy.Username
	var body map[string]any
	if err := readJSON(r, &body); err == nil {
		if value := strings.ToLower(strings.TrimSpace(stringValue(body["protocol"]))); value != "" {
			protocol = value
		}
		if value := strings.TrimSpace(stringValue(body["host"])); value != "" {
			host = value
		}
		if value, convErr := strconv.Atoi(stringValue(body["port"])); convErr == nil && value > 0 {
			port = value
		}
		if value, ok := body["username"].(string); ok {
			username = strings.TrimSpace(value)
		}
	}
	password := ""
	if proxy.PasswordCiphertext != "" && proxy.PasswordIV != "" {
		if plain, err := appcrypto.Decrypt(s.deps.Key, proxy.PasswordCiphertext, proxy.PasswordIV, appcrypto.ProxyPasswordAAD); err == nil {
			password = string(plain)
		} else {
			writeError(w, http.StatusInternalServerError, "代理密碼解密失敗："+err.Error())
			return
		}
	}
	result := testProxyConnection(r.Context(), protocol, host, port, username, password)
	status := http.StatusOK
	if ok, _ := result["ok"].(bool); !ok {
		status = http.StatusBadGateway
	}
	writeJSON(w, status, result)
}

func testProxyConnection(ctx context.Context, protocol, host string, port int, username, password string) map[string]any {
	proxyURL := &url.URL{Scheme: protocol, Host: fmt.Sprintf("%s:%d", host, port)}
	if username != "" {
		proxyURL.User = url.UserPassword(username, password)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	start := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ipify.org?format=json", nil)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return map[string]any{"ok": false, "error": "連線測試失敗：" + err.Error()}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return map[string]any{"ok": false, "error": fmt.Sprintf("代理伺服器回應 HTTP %d", response.StatusCode)}
	}
	payload := map[string]any{}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return map[string]any{"ok": false, "error": "代理回應格式無效"}
	}
	exitIP := stringValue(payload["ip"])
	if exitIP == "" {
		exitIP = "已連通"
	}
	return map[string]any{"ok": true, "latencyMs": time.Since(start).Milliseconds(), "exitIp": exitIP}
}

func lastRunes(value string, count int) string {
	runes := []rune(value)
	if len(runes) <= count {
		return value
	}
	return string(runes[len(runes)-count:])
}
