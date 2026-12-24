// OCI 臨時公網 IP 更換。
package oci

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type RotateIPResult struct {
	PreviousIP string `json:"previousIp"`
	NewIP      string `json:"newIp"`
	Deleted    bool   `json:"deleted"`
	Attempts   int    `json:"attempts"`
}

// RotateEphemeralPublicIP 刪除執行個體主要 VNIC 的臨時公網 IP 並重建。
// Reserved IP 一律不動（刪除即真釋放）；cidrs 非空時要求新位址落在任一 CIDR。
func (p *Provider) RotateEphemeralPublicIP(ctx context.Context, region, compartment, instanceID string, cidrs []string) (*RotateIPResult, error) {
	vnics, err := p.ListInstanceVNICs(ctx, region, compartment, instanceID)
	if err != nil {
		return nil, err
	}
	privateIPID := ""
	for _, vnic := range vnics {
		if vnic.PrivateIPID != "" {
			privateIPID = vnic.PrivateIPID
			break
		}
	}
	if privateIPID == "" {
		return nil, fmt.Errorf("找不到主要 private IP（VNIC 尚未就緒）")
	}
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	existing, err := client.GetPublicIpByPrivateIpId(ctx, core.GetPublicIpByPrivateIpIdRequest{
		GetPublicIpByPrivateIpIdDetails: core.GetPublicIpByPrivateIpIdDetails{PrivateIpId: common.String(privateIPID)},
	})
	if err != nil {
		if serviceError, ok := common.IsServiceError(err); !ok || serviceError.GetHTTPStatusCode() != 404 {
			return nil, err
		}
	} else {
		previousIP := strValue(existing.IpAddress)
		if existing.Lifetime == core.PublicIpLifetimeReserved {
			return nil, fmt.Errorf("此執行個體使用 Reserved Public IP（%s）；保留 IP 刪除即真釋放，本操作一律不動作。如需更換請至 OCI 主控台處理", previousIP)
		}
		if _, err := client.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: existing.Id}); err != nil {
			return nil, err
		}
		result := &RotateIPResult{PreviousIP: previousIP, Deleted: true}
		return p.createEphemeralIP(ctx, client, compartment, privateIPID, cidrs, result)
	}
	return p.createEphemeralIP(ctx, client, compartment, privateIPID, cidrs, &RotateIPResult{})
}

func (p *Provider) createEphemeralIP(ctx context.Context, client core.VirtualNetworkClient, compartment, privateIPID string, cidrs []string, result *RotateIPResult) (*RotateIPResult, error) {
	targets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil {
			targets = append(targets, network)
		}
		if len(targets) >= 10 {
			break
		}
	}
	maxAttempts := 1
	if len(targets) > 0 {
		maxAttempts = 8
	}
	lastIP := ""
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		created, err := client.CreatePublicIp(ctx, core.CreatePublicIpRequest{
			CreatePublicIpDetails: core.CreatePublicIpDetails{
				CompartmentId: common.String(compartment),
				Lifetime:      core.CreatePublicIpDetailsLifetimeEphemeral,
				PrivateIpId:   common.String(privateIPID),
			},
		})
		if err != nil {
			return nil, err
		}
		newIP := strValue(created.IpAddress)
		if newIP == "" {
			return nil, fmt.Errorf("OCI 未回傳新的公網 IP 位址")
		}
		lastIP = newIP
		result.NewIP = newIP
		result.Attempts = attempt
		if ipInNetworks(newIP, targets) {
			return result, nil
		}
		if _, err := client.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: created.Id}); err != nil {
			return nil, err
		}
		// 等待 OCI 釋放位址後再建立，避免 getByPrivateIpId 仍讀到舊資源。
		time.Sleep(1200 * time.Millisecond)
	}
	return nil, fmt.Errorf("重試 %d 次仍未分配到指定網段（最後一次：%s）。可放寬網段或稍後再試", maxAttempts, lastIP)
}

func ipInNetworks(ip string, networks []*net.IPNet) bool {
	if len(networks) == 0 {
		return true
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, network := range networks {
		if network.Contains(parsed) {
			return true
		}
	}
	return false
}
