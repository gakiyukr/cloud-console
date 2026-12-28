// OCI 保留公網 IP 與 VNIC 查詢（M3.4.3）。
package oci

import (
	"context"
	"fmt"
	"sort"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type ReservedIP struct {
	ID                 string `json:"id"`
	IPAddress          string `json:"ipAddress"`
	DisplayName        string `json:"displayName"`
	LifecycleState     string `json:"lifecycleState"`
	AssignedEntityID   string `json:"assignedEntityId"`
	AssignedEntityType string `json:"assignedEntityType"`
	PrivateIPID        string `json:"privateIpId"`
	TimeCreated        string `json:"timeCreated"`
	Region             string `json:"region"`
}

type VNICOption struct {
	VNICID      string `json:"vnicId"`
	DisplayName string `json:"displayName"`
	PublicIP    string `json:"publicIp"`
	Hostname    string `json:"hostname"`
	SubnetID    string `json:"subnetId"`
	PrivateIPID string `json:"privateIpId"`
	IsPrimary   bool   `json:"isPrimary"`
}

func (p *Provider) ListReservedPublicIPs(ctx context.Context, region, compartment string) ([]ReservedIP, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	request := core.ListPublicIpsRequest{
		CompartmentId: common.String(compartment),
		Scope:         core.ListPublicIpsScopeRegion,
		Lifetime:      core.ListPublicIpsLifetimeReserved,
	}
	var out []ReservedIP
	for {
		page, err := client.ListPublicIps(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, ip := range page.Items {
			out = append(out, mapReservedIP(ip, region))
		}
		if page.OpcNextPage == nil || *page.OpcNextPage == "" {
			break
		}
		request.Page = page.OpcNextPage
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TimeCreated > out[j].TimeCreated })
	return out, nil
}

func (p *Provider) CreateReservedPublicIP(ctx context.Context, region, compartment, displayName, privateIPID string) (*ReservedIP, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	details := core.CreatePublicIpDetails{
		CompartmentId: common.String(compartment),
		Lifetime:      core.CreatePublicIpDetailsLifetimeReserved,
	}
	if displayName != "" {
		details.DisplayName = common.String(displayName)
	}
	if privateIPID != "" {
		details.PrivateIpId = common.String(privateIPID)
	}
	created, err := client.CreatePublicIp(ctx, core.CreatePublicIpRequest{CreatePublicIpDetails: details})
	if err != nil {
		return nil, err
	}
	item := mapReservedIP(created.PublicIp, region)
	return &item, nil
}

func (p *Provider) UpdateReservedPublicIP(ctx context.Context, region, id, privateIPID, displayName string) (*ReservedIP, error) {
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	details := core.UpdatePublicIpDetails{PrivateIpId: common.String(privateIPID)}
	if displayName != "" {
		details.DisplayName = common.String(displayName)
	}
	updated, err := client.UpdatePublicIp(ctx, core.UpdatePublicIpRequest{
		PublicIpId: common.String(id), UpdatePublicIpDetails: details,
	})
	if err != nil {
		return nil, err
	}
	item := mapReservedIP(updated.PublicIp, region)
	return &item, nil
}

func (p *Provider) DeleteReservedPublicIP(ctx context.Context, region, id string) error {
	client, err := p.vcnClient(region)
	if err != nil {
		return err
	}
	_, err = client.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: common.String(id)})
	return err
}

// ReleaseEphemeralForPrivateIP 釋放目標 private IP 上的臨時公網 IP。
func (p *Provider) ReleaseEphemeralForPrivateIP(ctx context.Context, region, compartment, privateIPID, keepID string) error {
	if privateIPID == "" {
		return nil
	}
	client, err := p.vcnClient(region)
	if err != nil {
		return err
	}
	request := core.ListPublicIpsRequest{
		CompartmentId: common.String(compartment),
		Scope:         core.ListPublicIpsScopeRegion,
		Lifetime:      core.ListPublicIpsLifetimeEphemeral,
	}
	for {
		page, err := client.ListPublicIps(ctx, request)
		if err != nil {
			return err
		}
		for _, ip := range page.Items {
			if strValue(ip.PrivateIpId) != privateIPID || strValue(ip.Id) == keepID {
				continue
			}
			if _, err := client.DeletePublicIp(ctx, core.DeletePublicIpRequest{PublicIpId: ip.Id}); err != nil {
				return fmt.Errorf("釋放臨時公網 IP 失敗: %w", err)
			}
		}
		if page.OpcNextPage == nil || *page.OpcNextPage == "" {
			break
		}
		request.Page = page.OpcNextPage
	}
	return nil
}

func (p *Provider) ListInstanceVNICs(ctx context.Context, region, compartment, instanceID string) ([]VNICOption, error) {
	compute, err := p.computeClient(region)
	if err != nil {
		return nil, err
	}
	client, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	attachments, err := listAll(ctx, func(page *string) ([]core.VnicAttachment, *string, error) {
		resp, err := compute.ListVnicAttachments(ctx, core.ListVnicAttachmentsRequest{
			CompartmentId: common.String(compartment), InstanceId: common.String(instanceID), Page: page,
		})
		if err != nil {
			return nil, nil, err
		}
		return resp.Items, resp.OpcNextPage, nil
	})
	if err != nil {
		return nil, err
	}
	var out []VNICOption
	for _, attachment := range attachments {
		vnicID := strValue(attachment.VnicId)
		if vnicID == "" || attachment.LifecycleState != core.VnicAttachmentLifecycleStateAttached {
			continue
		}
		vnic, err := client.GetVnic(ctx, core.GetVnicRequest{VnicId: common.String(vnicID)})
		if err != nil {
			return nil, err
		}
		privateIPs, err := listAll(ctx, func(page *string) ([]core.PrivateIp, *string, error) {
			resp, err := client.ListPrivateIps(ctx, core.ListPrivateIpsRequest{VnicId: common.String(vnicID), Page: page})
			if err != nil {
				return nil, nil, err
			}
			return resp.Items, resp.OpcNextPage, nil
		})
		if err != nil {
			return nil, err
		}
		privateIPID := ""
		for _, privateIP := range privateIPs {
			if boolValue(privateIP.IsPrimary) {
				privateIPID = strValue(privateIP.Id)
				break
			}
		}
		out = append(out, VNICOption{
			VNICID: vnicID, DisplayName: strValue(vnic.DisplayName), PublicIP: strValue(vnic.PublicIp),
			Hostname: strValue(vnic.HostnameLabel), SubnetID: strValue(vnic.SubnetId), PrivateIPID: privateIPID,
			IsPrimary: boolValue(vnic.IsPrimary),
		})
	}
	return out, nil
}

func mapReservedIP(ip core.PublicIp, region string) ReservedIP {
	return ReservedIP{
		ID: strValue(ip.Id), IPAddress: strValue(ip.IpAddress), DisplayName: strValue(ip.DisplayName),
		LifecycleState: string(ip.LifecycleState), AssignedEntityID: strValue(ip.AssignedEntityId),
		AssignedEntityType: string(ip.AssignedEntityType), PrivateIPID: strValue(ip.PrivateIpId),
		TimeCreated: timeText(ip.TimeCreated), Region: region,
	}
}
