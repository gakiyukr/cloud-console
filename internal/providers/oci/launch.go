// OCI 建機選項與 LaunchInstance。
package oci

import (
	"context"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
)

type ShapeOption struct {
	Shape       string  `json:"shape"`
	OCPUs       float32 `json:"defaultOcpus"`
	MemoryInGBs float32 `json:"defaultMemoryInGBs"`
	IsFlex      bool    `json:"isFlex"`
}

type SubnetOption struct {
	ID                       string `json:"id"`
	DisplayName              string `json:"displayName"`
	CIDRBlock                string `json:"cidrBlock"`
	ProhibitPublicIPOnLaunch bool   `json:"prohibitPublicIpOnLaunch"`
}

type NetworkOption struct {
	VcnID     string         `json:"vcnId"`
	VcnName   string         `json:"vcnName"`
	CIDRBlock string         `json:"cidrBlock"`
	Subnets   []SubnetOption `json:"subnets"`
}

type CreateOptions struct {
	AvailabilityDomains []string        `json:"availabilityDomains"`
	Shapes              []ShapeOption   `json:"shapes"`
	Networks            []NetworkOption `json:"networks"`
}

func (p *Provider) ListCreateOptions(ctx context.Context, region, compartment string) (*CreateOptions, error) {
	identityClient, err := p.identityClient(region)
	if err != nil {
		return nil, err
	}
	domains, err := identityClient.ListAvailabilityDomains(ctx, identity.ListAvailabilityDomainsRequest{
		CompartmentId: common.String(compartment),
	})
	if err != nil {
		return nil, err
	}
	options := &CreateOptions{}
	firstAD := ""
	for _, domain := range domains.Items {
		if name := strValue(domain.Name); name != "" {
			options.AvailabilityDomains = append(options.AvailabilityDomains, name)
			if firstAD == "" {
				firstAD = name
			}
		}
	}
	compute, err := p.computeClient(region)
	if err != nil {
		return nil, err
	}
	shapesRequest := core.ListShapesRequest{CompartmentId: common.String(compartment)}
	if firstAD != "" {
		shapesRequest.AvailabilityDomain = common.String(firstAD)
	}
	shapes, err := listAll(ctx, func(page *string) ([]core.Shape, *string, error) {
		shapesRequest.Page = page
		resp, err := compute.ListShapes(ctx, shapesRequest)
		if err != nil {
			return nil, nil, err
		}
		return resp.Items, resp.OpcNextPage, nil
	})
	if err != nil {
		return nil, err
	}
	for _, shape := range shapes {
		name := strValue(shape.Shape)
		if name == "" {
			continue
		}
		options.Shapes = append(options.Shapes, ShapeOption{
			Shape: name, OCPUs: floatValue(shape.Ocpus), MemoryInGBs: floatValue(shape.MemoryInGBs),
			IsFlex: len(name) > 5 && name[len(name)-5:] == ".Flex",
		})
	}
	vcnClient, err := p.vcnClient(region)
	if err != nil {
		return nil, err
	}
	vcns, err := listAll(ctx, func(page *string) ([]core.Vcn, *string, error) {
		resp, err := vcnClient.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(compartment), Page: page})
		if err != nil {
			return nil, nil, err
		}
		return resp.Items, resp.OpcNextPage, nil
	})
	if err != nil {
		return nil, err
	}
	count := 0
	for _, vcn := range vcns {
		if vcn.LifecycleState != core.VcnLifecycleStateAvailable || strValue(vcn.Id) == "" {
			continue
		}
		if count >= 10 {
			break
		}
		count++
		subnets, err := listAll(ctx, func(page *string) ([]core.Subnet, *string, error) {
			resp, err := vcnClient.ListSubnets(ctx, core.ListSubnetsRequest{
				CompartmentId: common.String(compartment), VcnId: vcn.Id, Page: page,
			})
			if err != nil {
				return nil, nil, err
			}
			return resp.Items, resp.OpcNextPage, nil
		})
		if err != nil {
			return nil, err
		}
		network := NetworkOption{VcnID: strValue(vcn.Id), VcnName: strValue(vcn.DisplayName), CIDRBlock: strValue(vcn.CidrBlock)}
		if network.VcnName == "" {
			network.VcnName = network.VcnID
		}
		for _, subnet := range subnets {
			if subnet.LifecycleState != core.SubnetLifecycleStateAvailable || strValue(subnet.Id) == "" {
				continue
			}
			name := strValue(subnet.DisplayName)
			if name == "" {
				name = strValue(subnet.Id)
			}
			network.Subnets = append(network.Subnets, SubnetOption{
				ID: strValue(subnet.Id), DisplayName: name, CIDRBlock: strValue(subnet.CidrBlock),
				ProhibitPublicIPOnLaunch: boolValue(subnet.ProhibitPublicIpOnVnic),
			})
		}
		options.Networks = append(options.Networks, network)
	}
	return options, nil
}

func (p *Provider) ListCreateImages(ctx context.Context, region, compartment, shape string) ([]map[string]any, error) {
	client, err := p.computeClient(region)
	if err != nil {
		return nil, err
	}
	request := core.ListImagesRequest{
		CompartmentId: common.String(compartment),
		SortBy:        core.ListImagesSortByTimecreated,
		SortOrder:     core.ListImagesSortOrderDesc,
	}
	if shape != "" {
		request.Shape = common.String(shape)
	}
	images, err := listAll(ctx, func(page *string) ([]core.Image, *string, error) {
		request.Page = page
		resp, err := client.ListImages(ctx, request)
		if err != nil {
			return nil, nil, err
		}
		return resp.Items, resp.OpcNextPage, nil
	})
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, image := range images {
		if strValue(image.Id) == "" {
			continue
		}
		out = append(out, map[string]any{
			"id": strValue(image.Id), "displayName": strValue(image.DisplayName),
			"os": strValue(image.OperatingSystem), "osVersion": strValue(image.OperatingSystemVersion),
			"sizeInGBs": int64Value(image.SizeInMBs) / 1024,
		})
	}
	return out, nil
}

type LaunchInput struct {
	AvailabilityDomain  string
	CompartmentID       string
	DisplayName         string
	Shape               string
	OCPUs               *float32
	MemoryInGBs         *float32
	ImageID             string
	SubnetID            string
	AssignPublicIP      bool
	SSHPublicKey        string
	BootVolumeSizeInGBs int64
}

func (p *Provider) LaunchInstance(ctx context.Context, region string, input LaunchInput) (*Instance, error) {
	client, err := p.computeClient(region)
	if err != nil {
		return nil, err
	}
	details := core.LaunchInstanceDetails{
		AvailabilityDomain: common.String(input.AvailabilityDomain),
		CompartmentId:      common.String(input.CompartmentID),
		DisplayName:        common.String(input.DisplayName),
		Shape:              common.String(input.Shape),
		SourceDetails: core.InstanceSourceViaImageDetails{
			ImageId:             common.String(input.ImageID),
			BootVolumeSizeInGBs: common.Int64(input.BootVolumeSizeInGBs),
		},
		CreateVnicDetails: &core.CreateVnicDetails{
			SubnetId:       common.String(input.SubnetID),
			AssignPublicIp: common.Bool(input.AssignPublicIP),
		},
		Metadata:     map[string]string{"ssh_authorized_keys": input.SSHPublicKey},
		FreeformTags: map[string]string{"managedBy": "cloud-console"},
	}
	if input.OCPUs != nil && input.MemoryInGBs != nil {
		details.ShapeConfig = &core.LaunchInstanceShapeConfigDetails{
			Ocpus: input.OCPUs, MemoryInGBs: input.MemoryInGBs,
		}
	}
	response, err := client.LaunchInstance(ctx, core.LaunchInstanceRequest{LaunchInstanceDetails: details})
	if err != nil {
		return nil, err
	}
	return &Instance{
		ID: strValue(response.Id), DisplayName: strValue(response.DisplayName),
		LifecycleState: string(response.LifecycleState), Shape: strValue(response.Shape),
		AvailabilityDomain: strValue(response.AvailabilityDomain), Region: region,
	}, nil
}

func floatValue(value *float32) float32 {
	if value == nil {
		return 0
	}
	return *value
}

func int64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

type CompartmentOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	IsRoot bool   `json:"isRoot"`
}

func (p *Provider) ListCompartments(ctx context.Context, region, tenancy string) ([]CompartmentOption, error) {
	client, err := p.identityClient(region)
	if err != nil {
		return nil, err
	}
	out := []CompartmentOption{}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.ListCompartments(ctx, identity.ListCompartmentsRequest{
			CompartmentId: common.String(tenancy), CompartmentIdInSubtree: common.Bool(true),
			AccessLevel: identity.ListCompartmentsAccessLevelAccessible, Limit: common.Int(100), Page: page,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range response.Items {
			if item.LifecycleState != identity.CompartmentLifecycleStateActive {
				continue
			}
			id := strValue(item.Id)
			if id == "" {
				continue
			}
			out = append(out, CompartmentOption{ID: id, Name: strValue(item.Name), IsRoot: id == tenancy})
		}
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	return out, nil
}
