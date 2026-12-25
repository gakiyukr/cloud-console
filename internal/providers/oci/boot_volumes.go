// OCI 引導卷查詢、擴容與刪除。
package oci

import (
	"context"
	"fmt"
	"sort"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type BootVolumeItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SizeInGBs  int64  `json:"sizeInGBs"`
	VpusPerGB  int64  `json:"vpusPerGB"`
	State      string `json:"state"`
	AttachedTo string `json:"attachedTo"`
	Region     string `json:"region"`
}

func (p *Provider) ListBootVolumes(ctx context.Context, region, compartment string) ([]BootVolumeItem, error) {
	client, err := p.blockstorageClient(region)
	if err != nil {
		return nil, err
	}
	response, err := client.ListBootVolumes(ctx, core.ListBootVolumesRequest{CompartmentId: common.String(compartment)})
	if err != nil {
		return nil, err
	}
	attached := map[string]string{}
	compute, err := p.computeClient(region)
	if err == nil {
		if attachments, err := compute.ListBootVolumeAttachments(ctx, core.ListBootVolumeAttachmentsRequest{
			CompartmentId: common.String(compartment),
		}); err == nil {
			for _, item := range attachments.Items {
				if strValue(item.BootVolumeId) != "" && strValue(item.InstanceId) != "" {
					attached[strValue(item.BootVolumeId)] = strValue(item.InstanceId)
				}
			}
		}
	}
	out := []BootVolumeItem{}
	for _, volume := range response.Items {
		id := strValue(volume.Id)
		if id == "" {
			continue
		}
		name := strValue(volume.DisplayName)
		if name == "" {
			name = id
		}
		item := BootVolumeItem{
			ID: id, Name: name, State: string(volume.LifecycleState), AttachedTo: attached[id], Region: region,
		}
		if volume.SizeInGBs != nil {
			item.SizeInGBs = *volume.SizeInGBs
		}
		if volume.VpusPerGB != nil {
			item.VpusPerGB = *volume.VpusPerGB
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (p *Provider) UpdateBootVolume(ctx context.Context, region, id string, sizeInGBs, vpusPerGB *int64) error {
	client, err := p.blockstorageClient(region)
	if err != nil {
		return err
	}
	details := core.UpdateBootVolumeDetails{}
	if sizeInGBs != nil {
		details.SizeInGBs = sizeInGBs
	}
	if vpusPerGB != nil {
		details.VpusPerGB = vpusPerGB
	}
	if details.SizeInGBs == nil && details.VpusPerGB == nil {
		return fmt.Errorf("請提供 sizeInGBs 或 vpusPerGB")
	}
	_, err = client.UpdateBootVolume(ctx, core.UpdateBootVolumeRequest{
		BootVolumeId: common.String(id), UpdateBootVolumeDetails: details,
	})
	return err
}

func (p *Provider) DeleteBootVolume(ctx context.Context, region, compartment, id string) error {
	client, err := p.blockstorageClient(region)
	if err != nil {
		return err
	}
	compute, err := p.computeClient(region)
	if err == nil {
		if attachments, err := compute.ListBootVolumeAttachments(ctx, core.ListBootVolumeAttachmentsRequest{
			CompartmentId: common.String(compartment), BootVolumeId: common.String(id),
		}); err == nil {
			for _, item := range attachments.Items {
				if item.LifecycleState == core.BootVolumeAttachmentLifecycleStateAttached {
					return fmt.Errorf("引導卷仍掛載於執行個體，請先終止或卸載後再刪除")
				}
			}
		}
	}
	_, err = client.DeleteBootVolume(ctx, core.DeleteBootVolumeRequest{BootVolumeId: common.String(id)})
	return err
}
