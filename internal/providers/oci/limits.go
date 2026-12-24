// OCI 配額查詢（Limits）。
package oci

import (
	"context"
	"sort"
	"sync"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/limits"
)

type LimitRow struct {
	ServiceName        string `json:"serviceName"`
	Name               string `json:"name"`
	Description        string `json:"description"`
	ScopeType          string `json:"scopeType"`
	AvailabilityDomain string `json:"availabilityDomain"`
	Value              int64  `json:"value"`
	Used               *int64 `json:"used"`
	Available          *int64 `json:"available"`
}

type LimitsReport struct {
	Rows     []LimitRow `json:"rows"`
	Services []string   `json:"services"`
	Warnings []string   `json:"warnings"`
}

// QueryLimits 彙整 Limits 的定義、上限與使用量；未指定 service 時掃描 compute 與前幾個服務。
// 各服務無權限屬常態，逐服務記 warnings 而不中斷。
func (p *Provider) QueryLimits(ctx context.Context, region, compartment, service string) (*LimitsReport, error) {
	client, err := limits.NewLimitsClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	report := &LimitsReport{Rows: []LimitRow{}, Services: []string{}, Warnings: []string{}}
	report.Services = p.listLimitServices(ctx, client, compartment)

	targets := report.Services
	if service != "" {
		targets = []string{service}
	} else {
		ordered := []string{"compute"}
		for _, name := range report.Services {
			if name != "compute" {
				ordered = append(ordered, name)
			}
		}
		if len(ordered) > 6 {
			ordered = ordered[:6]
		}
		targets = ordered
	}

	var mu sync.Mutex
	collected := []LimitRow{}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, name := range targets {
		wg.Add(1)
		go func(serviceName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows, err := p.fetchLimitRows(ctx, client, compartment, serviceName)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				report.Warnings = append(report.Warnings, serviceName+"："+err.Error())
				return
			}
			collected = append(collected, rows...)
		}(name)
	}
	wg.Wait()

	// 使用量查詢成本較高：只補前 30 條，其餘維持 null（UI 顯示 —）。
	usageTargets := collected
	if len(usageTargets) > 30 {
		usageTargets = usageTargets[:30]
	}
	sem = make(chan struct{}, 8)
	for i := range usageTargets {
		wg.Add(1)
		go func(row *LimitRow) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			request := limits.GetResourceAvailabilityRequest{
				ServiceName:   common.String(row.ServiceName),
				LimitName:     common.String(row.Name),
				CompartmentId: common.String(p.creds.TenancyOCID),
			}
			if row.AvailabilityDomain != "" {
				request.AvailabilityDomain = common.String(row.AvailabilityDomain)
			}
			response, err := client.GetResourceAvailability(ctx, request)
			if err != nil {
				return
			}
			row.Used = response.ResourceAvailability.Used
			row.Available = response.ResourceAvailability.Available
		}(&usageTargets[i])
	}
	wg.Wait()
	report.Rows = collected

	sort.Slice(report.Rows, func(i, j int) bool {
		a, b := report.Rows[i], report.Rows[j]
		if a.ServiceName != b.ServiceName {
			return a.ServiceName < b.ServiceName
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.AvailabilityDomain < b.AvailabilityDomain
	})
	return report, nil
}

func (p *Provider) listLimitServices(ctx context.Context, client limits.LimitsClient, compartment string) []string {
	seen := map[string]struct{}{}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.ListServices(ctx, limits.ListServicesRequest{
			CompartmentId: common.String(compartment),
			Limit:         common.Int(100),
			Page:          page,
		})
		if err != nil {
			break
		}
		for _, item := range response.Items {
			if name := strValue(item.Name); name != "" {
				seen[name] = struct{}{}
			}
		}
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (p *Provider) fetchLimitRows(ctx context.Context, client limits.LimitsClient, compartment, serviceName string) ([]LimitRow, error) {
	definitions, err := p.listAllLimitDefinitions(ctx, client, compartment, serviceName)
	if err != nil {
		return nil, err
	}
	values, err := p.listAllLimitValues(ctx, client, compartment, serviceName)
	if err != nil {
		return nil, err
	}
	defs := map[string]limits.LimitDefinitionSummary{}
	for _, def := range definitions {
		if name := strValue(def.Name); name != "" {
			defs[name] = def
		}
	}
	rows := []LimitRow{}
	seen := map[string]struct{}{}
	for _, value := range values {
		name := strValue(value.Name)
		if name == "" {
			continue
		}
		ad := strValue(value.AvailabilityDomain)
		key := name + "::" + ad
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		def := defs[name]
		row := LimitRow{
			ServiceName:        serviceName,
			Name:               name,
			Description:        strValue(def.Description),
			ScopeType:          string(def.ScopeType),
			AvailabilityDomain: ad,
		}
		if row.ScopeType == "" {
			row.ScopeType = string(value.ScopeType)
		}
		if value.Value != nil {
			row.Value = *value.Value
		}
		rows = append(rows, row)
	}
	for name, def := range defs {
		found := false
		for _, row := range rows {
			if row.Name == name {
				found = true
				break
			}
		}
		if found {
			continue
		}
		rows = append(rows, LimitRow{
			ServiceName: serviceName,
			Name:        name,
			Description: strValue(def.Description),
			ScopeType:   string(def.ScopeType),
		})
	}
	return rows, nil
}

func (p *Provider) listAllLimitDefinitions(ctx context.Context, client limits.LimitsClient, compartment, serviceName string) ([]limits.LimitDefinitionSummary, error) {
	items := []limits.LimitDefinitionSummary{}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.ListLimitDefinitions(ctx, limits.ListLimitDefinitionsRequest{
			CompartmentId: common.String(compartment),
			ServiceName:   common.String(serviceName),
			Limit:         common.Int(100),
			Page:          page,
		})
		if err != nil {
			return nil, err
		}
		items = append(items, response.Items...)
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	return items, nil
}

func (p *Provider) listAllLimitValues(ctx context.Context, client limits.LimitsClient, compartment, serviceName string) ([]limits.LimitValueSummary, error) {
	items := []limits.LimitValueSummary{}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.ListLimitValues(ctx, limits.ListLimitValuesRequest{
			CompartmentId: common.String(compartment),
			ServiceName:   common.String(serviceName),
			Limit:         common.Int(100),
			Page:          page,
		})
		if err != nil {
			return nil, err
		}
		items = append(items, response.Items...)
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	return items, nil
}
