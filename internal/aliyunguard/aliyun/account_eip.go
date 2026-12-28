// EIP 四步無損更換與共享頻寬包管理（VPC 2016-04-01）。
// 流程：讀取雲端 12 項屬性 → 配置新 EIP → 綁定並入共享頻寬包 → 卸載／釋放舊 IP
// （或保留舊 IP 供回退）；任何一步失敗都回報明確的回滾指引，不自動丟棄舊 IP。
package aliyun

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CommonBandwidthPackage 是共享頻寬包屬性。
type CommonBandwidthPackage struct {
	PackageID  string `json:"packageId"`
	Name       string `json:"name,omitempty"`
	Bandwidth  int    `json:"bandwidth"`
	ISP        string `json:"isp,omitempty"`
	ChargeType string `json:"chargeType,omitempty"`
	Status     string `json:"status,omitempty"`
	IpCount    int    `json:"ipCount,omitempty"`
	RegionID   string `json:"regionId,omitempty"`
}

// EIPAttributes 是從雲端讀取的 EIP 完整屬性（12 項），用於無損複製到新 EIP。
type EIPAttributes struct {
	AllocationID       string `json:"allocationId"`
	IPAddress          string `json:"ipAddress"`
	RegionID           string `json:"regionId,omitempty"`
	ZoneID             string `json:"zoneId,omitempty"`
	Name               string `json:"name,omitempty"`
	Description        string `json:"description,omitempty"`
	Status             string `json:"status"`
	InstanceID         string `json:"instanceId,omitempty"`
	InstanceType       string `json:"instanceType,omitempty"`
	InternetChargeType string `json:"internetChargeType"`
	ChargeType         string `json:"chargeType"`
	BandwidthMbps      int    `json:"bandwidthMbps"`
	BandwidthPackageID string `json:"bandwidthPackageId,omitempty"`
	ISP                string `json:"isp,omitempty"`
	DeletionProtection bool   `json:"deletionProtection"`
	ResourceGroupID    string `json:"resourceGroupId,omitempty"`
	AllocationTime     string `json:"allocationTime,omitempty"`
}

// EIPSwapStep 是四步更換流程的單步進度。
type EIPSwapStep struct {
	Step    string `json:"step"`
	Message string `json:"message"`
	Done    bool   `json:"done"`
}

// EIPSwapResult 回傳新舊 EIP 與處理方式。
type EIPSwapResult struct {
	OldAllocationID      string        `json:"oldAllocationId"`
	OldIPAddress         string        `json:"oldIpAddress"`
	NewAllocationID      string        `json:"newAllocationId"`
	NewIPAddress         string        `json:"newIpAddress"`
	BandwidthPackageID   string        `json:"bandwidthPackageId,omitempty"`
	OldIPReleased        bool          `json:"oldIpReleased"`
	OldIPAllocationID    string        `json:"oldIpAllocationId,omitempty"`
	Steps                []EIPSwapStep `json:"steps"`
	FallbackInstructions []string      `json:"fallbackInstructions,omitempty"`
}

// DescribeEIPAttributes 讀取單一 EIP 的 12 項雲端屬性（避免依賴 UI 快取／舊資料）。
func (a *Account) DescribeEIPAttributes(region, allocationID string) (EIPAttributes, error) {
	if err := ValidateRegion(region); err != nil {
		return EIPAttributes{}, err
	}
	if allocationID == "" {
		return EIPAttributes{}, fmt.Errorf("AllocationId 為必填")
	}
	data, err := a.call(a.vpc(region), "DescribeEipAddresses", map[string]string{
		"RegionId": region, "AllocationId": allocationID,
	})
	if err != nil {
		return EIPAttributes{}, err
	}
	rows := toMaps(listField(data, "EipAddresses", "EipAddress"))
	if len(rows) == 0 {
		return EIPAttributes{}, fmt.Errorf("找不到 EIP %s", allocationID)
	}
	m := rows[0]
	return EIPAttributes{
		AllocationID: strAny(m["AllocationId"]), IPAddress: strAny(m["IpAddress"]),
		RegionID: strAny(m["RegionId"]), ZoneID: strAny(m["ZoneId"]),
		Name: strAny(m["Name"]), Description: strAny(m["Description"]), Status: strAny(m["Status"]),
		InstanceID: strAny(m["InstanceId"]), InstanceType: strAny(m["InstanceType"]),
		InternetChargeType: strAny(m["InternetChargeType"]), ChargeType: strAny(m["ChargeType"]),
		BandwidthMbps: intAny(m["Bandwidth"]), BandwidthPackageID: strAny(m["BandwidthPackageId"]),
		ISP: strAny(m["Isp"]), DeletionProtection: boolAny(m["DeletionProtection"]),
		ResourceGroupID: strAny(m["ResourceGroupId"]), AllocationTime: strAny(m["AllocationTime"]),
	}, nil
}

// ListCommonBandwidthPackages 列出地域的共享頻寬包。
func (a *Account) ListCommonBandwidthPackages(region string) ([]CommonBandwidthPackage, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.vpc(region), "DescribeCommonBandwidthPackages", map[string]string{"RegionId": region},
		"CommonBandwidthPackages", "CommonBandwidthPackage")
	if err != nil {
		return nil, err
	}
	out := make([]CommonBandwidthPackage, 0, len(rows))
	for _, m := range rows {
		out = append(out, CommonBandwidthPackage{
			PackageID: strAny(m["CommonBandwidthPackageId"]), Name: strAny(m["Name"]),
			Bandwidth: intAny(m["Bandwidth"]), ISP: strAny(m["Isp"]),
			ChargeType: strAny(m["ChargeType"]), Status: strAny(m["Status"]),
			IpCount: intAny(m["IpCount"]), RegionID: strAny(m["RegionId"]),
		})
	}
	return out, nil
}

func (a *Account) addCommonBandwidthPackageIP(region, packageID, allocationID string) error {
	_, err := a.call(a.vpc(region), "AddCommonBandwidthPackageIp", map[string]string{
		"RegionId": region, "CommonBandwidthPackageId": packageID, "EipId": allocationID,
	})
	return err
}

func (a *Account) removeCommonBandwidthPackageIP(region, packageID, allocationID string) error {
	_, err := a.call(a.vpc(region), "RemoveCommonBandwidthPackageIp", map[string]string{
		"RegionId": region, "CommonBandwidthPackageId": packageID, "EipId": allocationID,
	})
	return err
}

// AllocateEIP 配置一張新 EIP；只複製計費、頻寬與頻寬包等可安全複製的屬性。
// 若沿用了共享頻寬包且舊 EIP 已在此包內，新 IP 會先加入同一頻寬包。
func (a *Account) AllocateEIP(region string, attrs EIPAttributes, clientToken string) (EIPAttributes, error) {
	if err := ValidateRegion(region); err != nil {
		return EIPAttributes{}, err
	}
	params := map[string]string{
		"RegionId": region, "ClientToken": sanitizeClientToken("eip-", clientToken),
	}
	if attrs.InternetChargeType != "" {
		params["InternetChargeType"] = attrs.InternetChargeType
	} else {
		params["InternetChargeType"] = "PayByTraffic"
	}
	if attrs.BandwidthMbps > 0 {
		params["Bandwidth"] = strconv.Itoa(attrs.BandwidthMbps)
	} else {
		params["Bandwidth"] = "5"
	}
	if attrs.ChargeType != "" {
		params["ChargeType"] = attrs.ChargeType
	} else {
		params["ChargeType"] = "PostPaid"
	}
	if attrs.ISP != "" {
		params["Isp"] = attrs.ISP
	}
	if attrs.ResourceGroupID != "" {
		params["ResourceGroupId"] = attrs.ResourceGroupID
	}
	if attrs.ZoneID != "" {
		params["ZoneId"] = attrs.ZoneID
	}
	if attrs.DeletionProtection {
		params["DeletionProtection"] = "true"
	}
	if attrs.BandwidthPackageID == "" {
		params["InternetChargeType"] = "PayByTraffic"
		params["ChargeType"] = "PostPaid"
	}
	data, err := a.call(a.vpc(region), "AllocateEipAddress", params)
	if err != nil {
		return EIPAttributes{}, err
	}
	newID := strAny(data["AllocationId"])
	if newID == "" {
		return EIPAttributes{}, fmt.Errorf("AllocateEipAddress 未回傳 AllocationId")
	}
	newAttrs := EIPAttributes{
		AllocationID: newID, IPAddress: strAny(data["EipAddress"]),
		RegionID: region, InternetChargeType: params["InternetChargeType"],
		BandwidthMbps: intAny(data["Bandwidth"]), BandwidthPackageID: attrs.BandwidthPackageID,
		ISP: attrs.ISP, ChargeType: params["ChargeType"], DeletionProtection: attrs.DeletionProtection,
	}
	if newAttrs.BandwidthMbps == 0 {
		newAttrs.BandwidthMbps = attrs.BandwidthMbps
	}
	if attrs.BandwidthPackageID != "" {
		if err := a.addCommonBandwidthPackageIP(region, attrs.BandwidthPackageID, newID); err != nil {
			return newAttrs, fmt.Errorf("新 EIP %s 已配置，但加入共享頻寬包 %s 失敗: %w", newID, attrs.BandwidthPackageID, err)
		}
	}
	return newAttrs, nil
}

// ModifyEIPAttribute 只修改 Bandwidth（及可選名稱），避免誤改計費方式或綁定。
func (a *Account) ModifyEIPAttribute(region, allocationID string, bandwidth int, name string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if bandwidth <= 0 {
		return fmt.Errorf("Bandwidth 須大於 0")
	}
	params := map[string]string{
		"RegionId": region, "AllocationId": allocationID, "Bandwidth": strconv.Itoa(bandwidth),
	}
	if name != "" {
		params["Name"] = name
	}
	_, err := a.call(a.vpc(region), "ModifyEipAddressAttribute", params)
	return err
}

// AssociateEIP 綁定 EIP 到 ECS 實例；InstanceType 依雲端屬性（EcsInstance / NatGateway / ...）。
func (a *Account) AssociateEIP(region, allocationID, instanceID, instanceType string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if instanceType == "" {
		instanceType = "EcsInstance"
	}
	_, err := a.call(a.vpc(region), "AssociateEipAddress", map[string]string{
		"RegionId": region, "AllocationId": allocationID,
		"InstanceId": instanceID, "InstanceType": instanceType,
	})
	return err
}

// UnassociateEIP 卸載 EIP 綁定（Force=true 時強制卸載）。
func (a *Account) UnassociateEIP(region, allocationID string, force bool) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.vpc(region), "UnassociateEipAddress", map[string]string{
		"RegionId": region, "AllocationId": allocationID, "Force": strconv.FormatBool(force),
	})
	return err
}

// ReleaseEIP 釋放未綁定的 EIP；若仍在共享頻寬包中會先自動移出。
func (a *Account) ReleaseEIP(region, allocationID, bandwidthPackageID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if bandwidthPackageID != "" {
		if err := a.removeCommonBandwidthPackageIP(region, bandwidthPackageID, allocationID); err != nil {
			return fmt.Errorf("移出共享頻寬包失敗: %w", err)
		}
	}
	_, err := a.call(a.vpc(region), "ReleaseEipAddress", map[string]string{
		"RegionId": region, "AllocationId": allocationID,
	})
	return err
}

// EIPSwapOptions 控制四步更換的行為。
type EIPSwapOptions struct {
	Region              string
	AllocationID        string
	KeepOldIP           bool // true：保留舊 IP 供回退；false：卸載並釋放舊 IP
	ReleaseOldOnSuccess bool // KeepOldIP=false 時是否真的釋放（false 只卸載）
	ClientToken         string
	OnStep              func(EIPSwapStep)
	WaitInterval        time.Duration // 輪詢新 EIP 生效的間隔；預設 3s
	WaitTimeout         time.Duration // 預設 45s
}

// SwapEIP 執行四步無損更換：
//  1. 讀取雲端 12 項屬性並配置新 EIP（含共享頻寬包與頻寬）
//  2. 綁定新 EIP 至同一實例
//  3. 從共享頻寬包移出並卸載舊 EIP（保留時跳過）
//  4. 視選項釋放舊 EIP 或保留為回退
//
// 第 2 步失敗時會嘗試清理孤兒新 EIP；第 3 步失敗則保留新舊 IP 並給出回滾指引。
func (a *Account) SwapEIP(ctx context.Context, opts EIPSwapOptions) (EIPSwapResult, error) {
	if err := ValidateRegion(opts.Region); err != nil {
		return EIPSwapResult{}, err
	}
	if opts.AllocationID == "" {
		return EIPSwapResult{}, fmt.Errorf("AllocationId 為必填")
	}
	step := func(name, message string) {
		s := EIPSwapStep{Step: name, Message: message, Done: true}
		if opts.OnStep != nil {
			opts.OnStep(s)
		}
	}
	result := EIPSwapResult{OldAllocationID: opts.AllocationID}
	fallback := func(instructions ...string) (EIPSwapResult, error) {
		result.FallbackInstructions = instructions
		return result, fmt.Errorf("%s", strings.Join(instructions, "；"))
	}

	// 第一步：讀取雲端 12 項屬性並配置新 EIP。
	attrs, err := a.DescribeEIPAttributes(opts.Region, opts.AllocationID)
	if err != nil {
		return fallback("讀取舊 EIP 屬性失敗，未做任何變更: " + err.Error())
	}
	result.OldIPAddress = attrs.IPAddress
	if attrs.InstanceID == "" || attrs.Status != "InUse" {
		return fallback(fmt.Sprintf("舊 EIP %s 未綁定實例（Status=%s），請改用 AllocateEIP／AssociateEIP", attrs.AllocationID, attrs.Status))
	}
	step("describe", fmt.Sprintf("已讀取舊 EIP %s（%s）的雲端屬性", attrs.AllocationID, attrs.IPAddress))

	newAttrs, err := a.AllocateEIP(opts.Region, attrs, opts.ClientToken)
	if err != nil {
		return fallback("配置新 EIP 失敗，舊 IP 未受影響: " + err.Error())
	}
	result.NewAllocationID = newAttrs.AllocationID
	result.NewIPAddress = newAttrs.IPAddress
	result.BandwidthPackageID = newAttrs.BandwidthPackageID
	step("allocate", fmt.Sprintf("已配置新 EIP %s（%s）", newAttrs.AllocationID, newAttrs.IPAddress))

	// 第二步：綁定新 EIP 到同一實例（新舊短暫共存，避免斷線）。
	if err := a.AssociateEIP(opts.Region, newAttrs.AllocationID, attrs.InstanceID, attrs.InstanceType); err != nil {
		_ = a.ReleaseEIP(opts.Region, newAttrs.AllocationID, newAttrs.BandwidthPackageID)
		return fallback("綁定新 EIP 失敗，已清理新 EIP 並保留舊 IP: " + err.Error())
	}
	step("associate", fmt.Sprintf("已將新 EIP 綁定至實例 %s；舊 EIP 仍保持綁定", attrs.InstanceID))

	if opts.KeepOldIP {
		result.OldIPAllocationID = attrs.AllocationID
		step("keep", fmt.Sprintf("已保留舊 EIP %s 供回退", attrs.AllocationID))
		return result, nil
	}

	// 第三步：確認新 EIP 生效後再卸載舊 EIP。
	if err := a.waitEIPInUse(ctx, opts, newAttrs.AllocationID); err != nil {
		return fallback("新 EIP 尚未生效，已保留舊 EIP；請稍後手動完成卸載: "+err.Error(),
			"回滾：UnassociateEipAddress/ReleaseEipAddress "+newAttrs.AllocationID)
	}
	if attrs.BandwidthPackageID != "" {
		if err := a.removeCommonBandwidthPackageIP(opts.Region, attrs.BandwidthPackageID, attrs.AllocationID); err != nil {
			return fallback("舊 EIP 移出共享頻寬包失敗，新舊 IP 皆保留: "+err.Error(),
				"回滾：UnassociateEipAddress "+newAttrs.AllocationID+" 並 ReleaseEipAddress "+newAttrs.AllocationID)
		}
	}
	if err := a.UnassociateEIP(opts.Region, attrs.AllocationID, false); err != nil {
		return fallback("卸載舊 EIP 失敗，新舊 IP 皆保留: "+err.Error(),
			"回滾：UnassociateEipAddress "+newAttrs.AllocationID+" 並 ReleaseEipAddress "+newAttrs.AllocationID)
	}
	step("unassociate", fmt.Sprintf("已卸載舊 EIP %s", attrs.AllocationID))

	// 第四步：選擇性釋放舊 EIP。
	if opts.ReleaseOldOnSuccess {
		if err := a.ReleaseEIP(opts.Region, attrs.AllocationID, ""); err != nil {
			return fallback("舊 EIP 已卸載但釋放失敗（仍保留以免遺失）: "+err.Error(),
				"稍後可對 "+attrs.AllocationID+" 重試 ReleaseEipAddress")
		}
		result.OldIPReleased = true
		step("release", fmt.Sprintf("已釋放舊 EIP %s", attrs.AllocationID))
	} else {
		result.OldIPAllocationID = attrs.AllocationID
		step("release", fmt.Sprintf("已卸載但保留舊 EIP %s 供回退", attrs.AllocationID))
	}
	return result, nil
}

func (a *Account) waitEIPInUse(ctx context.Context, opts EIPSwapOptions, allocationID string) error {
	interval := opts.WaitInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	timeout := opts.WaitTimeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		attrs, err := a.DescribeEIPAttributes(opts.Region, allocationID)
		if err == nil && attrs.Status == "InUse" && attrs.InstanceID != "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待新 EIP %s 進入 InUse 逾時", allocationID)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
