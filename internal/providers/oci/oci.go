// Package oci 封裝 OCI Identity 與 Compute 的最小操作集。
package oci

import (
	"context"
	"fmt"
	"sort"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
)

// Credentials 是解密後的 OCI API 簽章憑證。
type Credentials struct {
	TenancyOCID   string
	UserOCID      string
	Fingerprint   string
	Region        string
	PrivateKeyPEM string
}

// Region 是訂閱區域。
type Region struct {
	Name   string
	Key    string
	Status string
	IsHome bool
}

// Instance 是 OCI 實例摘要。
type Instance struct {
	ID                 string
	DisplayName        string
	LifecycleState     string
	Shape              string
	AvailabilityDomain string
	Region             string
	TimeCreated        string
	OCPUs              *float32
	MemoryInGBs        *float32
}

// Provider 以固定憑證建立各區域的客戶端。
type Provider struct {
	creds Credentials
}

// New 建立 Provider。
func New(creds Credentials) (*Provider, error) {
	if creds.TenancyOCID == "" || creds.UserOCID == "" || creds.Fingerprint == "" || creds.PrivateKeyPEM == "" {
		return nil, fmt.Errorf("OCI 憑證不完整")
	}
	return &Provider{creds: creds}, nil
}

func (p *Provider) configProvider(region string) common.ConfigurationProvider {
	if region == "" {
		region = p.creds.Region
	}
	return common.NewRawConfigurationProvider(
		p.creds.TenancyOCID, p.creds.UserOCID, region, p.creds.Fingerprint, p.creds.PrivateKeyPEM, nil,
	)
}

// ListRegions 取得 tenancy 已訂閱區域（以 home region 呼叫）。
func (p *Provider) ListRegions(ctx context.Context) ([]Region, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(p.creds.Region))
	if err != nil {
		return nil, err
	}
	result, err := client.ListRegionSubscriptions(ctx, identity.ListRegionSubscriptionsRequest{
		TenancyId: common.String(p.creds.TenancyOCID),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Region, 0, len(result.Items))
	for _, item := range result.Items {
		region := Region{
			Name:   strValue(item.RegionName),
			Key:    strValue(item.RegionKey),
			Status: string(item.Status),
			IsHome: item.IsHomeRegion != nil && *item.IsHomeRegion,
		}
		if region.Name != "" {
			out = append(out, region)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ListInstances 列出指定區域／compartment 的實例。
func (p *Provider) ListInstances(ctx context.Context, region, compartment string) ([]Instance, error) {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	request := core.ListInstancesRequest{CompartmentId: common.String(compartment)}
	var out []Instance
	for {
		result, err := client.ListInstances(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, item := range result.Items {
			out = append(out, Instance{
				ID:                 strValue(item.Id),
				DisplayName:        strValue(item.DisplayName),
				LifecycleState:     string(item.LifecycleState),
				Shape:              strValue(item.Shape),
				AvailabilityDomain: strValue(item.AvailabilityDomain),
				Region:             region,
				TimeCreated:        timeText(item.TimeCreated),
			})
		}
		if result.OpcNextPage == nil || *result.OpcNextPage == "" {
			break
		}
		request.Page = result.OpcNextPage
	}
	return out, nil
}

// GetInstance 取得單台實例。
func (p *Provider) GetInstance(ctx context.Context, region, id string) (*Instance, error) {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	result, err := client.GetInstance(ctx, core.GetInstanceRequest{InstanceId: common.String(id)})
	if err != nil {
		return nil, err
	}
	return &Instance{
		ID:                 strValue(result.Id),
		DisplayName:        strValue(result.DisplayName),
		LifecycleState:     string(result.LifecycleState),
		Shape:              strValue(result.Shape),
		AvailabilityDomain: strValue(result.AvailabilityDomain),
		Region:             region,
		TimeCreated:        timeText(result.TimeCreated),
	}, nil
}

// Action 執行 start/stop/force-stop/reboot/force-reboot。
func (p *Provider) Action(ctx context.Context, region, id, action string) error {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	var mapped core.InstanceActionActionEnum
	switch action {
	case "start":
		mapped = core.InstanceActionActionStart
	case "stop":
		mapped = core.InstanceActionActionSoftstop
	case "force-stop":
		mapped = core.InstanceActionActionStop
	case "reboot":
		mapped = core.InstanceActionActionSoftreset
	case "force-reboot":
		mapped = core.InstanceActionActionReset
	default:
		return fmt.Errorf("不支援的 OCI 動作: %s", action)
	}
	_, err = client.InstanceAction(ctx, core.InstanceActionRequest{
		InstanceId: common.String(id),
		Action:     mapped,
	})
	return err
}

// Terminate 終止（刪除）實例。
func (p *Provider) Terminate(ctx context.Context, region, id string) error {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.TerminateInstance(ctx, core.TerminateInstanceRequest{InstanceId: common.String(id)})
	return err
}

func timeText(value *common.SDKTime) string {
	if value == nil {
		return ""
	}
	return value.Format("2006-01-02T15:04:05Z07:00")
}

func strValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// UpdateInstanceName 修改 OCI 顯示名稱。
func (p *Provider) UpdateInstanceName(ctx context.Context, region, id, name string) error {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.UpdateInstance(ctx, core.UpdateInstanceRequest{
		InstanceId: common.String(id),
		UpdateInstanceDetails: core.UpdateInstanceDetails{
			DisplayName: common.String(name),
		},
	})
	return err
}

// UpdateInstanceShape 調整 Flex shape 的 OCPU／記憶體；未提供的欄位保持 nil。
func (p *Provider) UpdateInstanceShape(ctx context.Context, region, id string, ocpus, memoryInGBs *float32) error {
	client, err := core.NewComputeClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.UpdateInstance(ctx, core.UpdateInstanceRequest{
		InstanceId: common.String(id),
		UpdateInstanceDetails: core.UpdateInstanceDetails{
			ShapeConfig: &core.UpdateInstanceShapeConfigDetails{
				Ocpus: ocpus, MemoryInGBs: memoryInGBs,
			},
		},
	})
	return err
}
