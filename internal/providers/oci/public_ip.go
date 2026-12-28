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
// Reserved IP 一律不動（刪除即真釋放）；cidrs 非空時要求新位址落在任一 CIDR，
// 所有輪次都不符時保留最後一個位址——寧可網段不符，不可讓實例沒有公網 IP。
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
	client, err := p.vcnClient(region)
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
		// 刪除後的傳播期內立刻建立容易撞 409/404；與重試迴圈同樣先 settle。
		if err := pauseContext(ctx, 1200*time.Millisecond); err != nil {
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
	// 建立失敗時重試最多 3 次（限流／刪除傳播期衝突常見），每次間隔 1.2 秒。
	createWithRetry := func() (core.PublicIp, error) {
		var lastErr error
		for try := 0; try < 3; try++ {
			if try > 0 {
				if err := pauseContext(ctx, 1200*time.Millisecond); err != nil {
					return core.PublicIp{}, err
				}
			}
			created, err := client.CreatePublicIp(ctx, core.CreatePublicIpRequest{
				CreatePublicIpDetails: core.CreatePublicIpDetails{
					CompartmentId: common.String(compartment),
					Lifetime:      core.CreatePublicIpDetailsLifetimeEphemeral,
					PrivateIpId:   common.String(privateIPID),
				},
			})
			if err == nil {
				// CreatePublicIpResponse 內嵌 PublicIp；取其值供後續比對網段。
				return created.PublicIp, nil
			}
			lastErr = err
		}
		return core.PublicIp{}, lastErr
	}
	deletedOld := result.Deleted
	lastIP := ""
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		created, err := createWithRetry()
		if err != nil {
			// 若舊 IP 已刪且重建失敗，必須明講實例目前沒有公網 IP。
			if deletedOld {
				return nil, fmt.Errorf("建立新公網 IP 失敗：%w；注意：舊 IP 已刪除，實例目前沒有公網 IP", err)
			}
			return nil, fmt.Errorf("建立新公網 IP 失敗：%w", err)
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
		// 最後一個不符網段的位址選擇保留：換一個「非指定網段」的公網 IP，
		// 遠比把實例弄成完全沒有公網 IP（無法 SSH 自救）來得安全。
		if attempt == maxAttempts {
			return result, nil
		}
		if _, err := client.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: created.Id}); err != nil {
			return nil, err
		}
		// 等待 OCI 釋放位址後再建立，避免 getByPrivateIpId 仍讀到舊資源。
		if err := pauseContext(ctx, 1200*time.Millisecond); err != nil {
			return nil, err
		}
	}
	if deletedOld && lastIP == "" {
		return nil, fmt.Errorf("未能建立新的公網 IP；注意：舊 IP 已刪除，實例目前沒有公網 IP")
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
