package aws

import (
	"net/http"
	"net/url"
	"sync"
	"time"
)

// proxyTransportCache 依代理 URL 字串共用 http.Transport，避免每次请求建立新連線池，
// 同時補齊 TLS／回應標頭／空閒連線逾時，防止壞代理無限懸掛。
var (
	proxyTransportMu    sync.Mutex
	proxyTransportCache = map[string]*http.Transport{}
)

func proxyHTTPClient(proxy *url.URL) *http.Client {
	key := proxy.String()
	proxyTransportMu.Lock()
	transport, ok := proxyTransportCache[key]
	if !ok {
		transport = &http.Transport{
			Proxy:                 http.ProxyURL(proxy),
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   10,
			ForceAttemptHTTP2:     true,
		}
		proxyTransportCache[key] = transport
	}
	proxyTransportMu.Unlock()
	// http.Client 是輕量 handle，可安全共用底層 Transport。
	return &http.Client{Transport: transport}
}
