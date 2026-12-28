// OCI SDK client 建構：統一掛上帳號指定的出口代理。
package oci

import (
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/computeinstanceagent"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/oracle/oci-go-sdk/v65/identitydomains"
	"github.com/oracle/oci-go-sdk/v65/limits"
	"github.com/oracle/oci-go-sdk/v65/monitoring"
	"github.com/oracle/oci-go-sdk/v65/ospgateway"
	"github.com/oracle/oci-go-sdk/v65/usageapi"
)

// proxyTransportCache 依代理 URL 字串共用 Transport，避免每次 New() 建立新連線池。
var (
	proxyTransportMu    sync.Mutex
	proxyTransportCache = map[string]*http.Transport{}
)

func newProxyHTTPClient(rawURL string) (*http.Client, error) {
	if rawURL == "" {
		return nil, nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	key := parsed.String()
	proxyTransportMu.Lock()
	transport, ok := proxyTransportCache[key]
	if !ok {
		transport = &http.Transport{
			Proxy:                 http.ProxyURL(parsed),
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
	return &http.Client{Transport: transport}, nil
}

func (p *Provider) applyHTTPClient(client *common.BaseClient) {
	if p.httpClient != nil {
		client.HTTPClient = p.httpClient
	}
}

func (p *Provider) identityClient(region string) (identity.IdentityClient, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) computeClient(region string) (core.ComputeClient, error) {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

// newVCNClient 為套件級工廠鉤子，測試可覆寫以導向假伺服器。
var newVCNClient = func(p *Provider, region string) (core.VirtualNetworkClient, error) {
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) vcnClient(region string) (core.VirtualNetworkClient, error) {
	return newVCNClient(p, region)
}

func (p *Provider) blockstorageClient(region string) (core.BlockstorageClient, error) {
	client, err := core.NewBlockstorageClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) monitoringClient(region string) (monitoring.MonitoringClient, error) {
	client, err := monitoring.NewMonitoringClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) usageClient(region string) (usageapi.UsageapiClient, error) {
	client, err := usageapi.NewUsageapiClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) limitsClient(region string) (limits.LimitsClient, error) {
	client, err := limits.NewLimitsClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) ospClient(region string) (ospgateway.SubscriptionServiceClient, error) {
	client, err := ospgateway.NewSubscriptionServiceClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) agentClient(region string) (computeinstanceagent.ComputeInstanceAgentClient, error) {
	client, err := computeinstanceagent.NewComputeInstanceAgentClientWithConfigurationProvider(p.configProvider(region))
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}

func (p *Provider) identityDomainsSDKClient(region, endpoint string) (identitydomains.IdentityDomainsClient, error) {
	client, err := identitydomains.NewIdentityDomainsClientWithConfigurationProvider(p.configProvider(region), endpoint)
	if err == nil {
		p.applyHTTPClient(&client.BaseClient)
	}
	return client, err
}
