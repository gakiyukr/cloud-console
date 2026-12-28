// OCI 執行個體主要 VNIC 的公網 IP／IPv6 查詢。
package oci

import (
	"context"
	"sync"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type InstanceNetwork struct {
	PublicIP string
	IPv6     string
}

// ListInstanceNetworks 批次查詢區域內所有執行個體主要 VNIC 的公網 IP 與 IPv6。
func (p *Provider) ListInstanceNetworks(ctx context.Context, region, compartment string) (map[string]InstanceNetwork, error) {
	compute, err := p.computeClient(region)
	if err != nil {
		return nil, err
	}
	network, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	attachments, err := listAll(ctx, func(page *string) ([]core.VnicAttachment, *string, error) {
		resp, err := compute.ListVnicAttachments(ctx, core.ListVnicAttachmentsRequest{
			CompartmentId: common.String(compartment), Page: page,
		})
		if err != nil {
			return nil, nil, err
		}
		return resp.Items, resp.OpcNextPage, nil
	})
	if err != nil {
		return nil, err
	}
	type target struct {
		instanceID string
		vnicID     string
	}
	targets := []target{}
	for _, attachment := range attachments {
		if attachment.LifecycleState != core.VnicAttachmentLifecycleStateAttached {
			continue
		}
		if id := strValue(attachment.InstanceId); id != "" && strValue(attachment.VnicId) != "" {
			targets = append(targets, target{instanceID: id, vnicID: strValue(attachment.VnicId)})
		}
	}
	out := map[string]InstanceNetwork{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, item := range targets {
		wg.Add(1)
		go func(item target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			vnic, err := network.GetVnic(ctx, core.GetVnicRequest{VnicId: common.String(item.vnicID)})
			if err != nil {
				return
			}
			info := InstanceNetwork{PublicIP: strValue(vnic.PublicIp)}
			if len(vnic.Ipv6Addresses) > 0 {
				info.IPv6 = vnic.Ipv6Addresses[0]
			}
			mu.Lock()
			out[item.instanceID] = info
			mu.Unlock()
		}(item)
	}
	wg.Wait()
	return out, nil
}
