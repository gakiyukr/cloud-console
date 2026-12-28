// VPC API：EIP 清單（用於閒置 EIP 體檢與實例綁定查詢）。
package aliyun

// EIP 是彈性公網 IP 的屬性。Status=Available 且未綁定任何執行個體即為閒置
// （閒置 EIP 持續收取保有費，是常見的隱形扣費來源）。
type EIP struct {
	Region               string `json:"region"`
	AllocationID         string `json:"allocationId"`
	IPAddress            string `json:"ipAddress"`
	Name                 string `json:"name"`
	Status               string `json:"status"`
	InstanceID           string `json:"instanceId,omitempty"`
	AssociatedInstanceID string `json:"associatedInstanceId,omitempty"`
	InstanceType         string `json:"instanceType,omitempty"`
	InternetChargeType   string `json:"internetChargeType"`
	ChargeType           string `json:"chargeType"`
	BandwidthMbps        int    `json:"bandwidthMbps"`
	BandwidthPackageID   string `json:"bandwidthPackageId,omitempty"`
	DeletionProtection   bool   `json:"deletionProtection"`
	AllocationTime       string `json:"allocationTime"`
}

// ListEIPs 列出地域內的 EIP；status 非空時只回該狀態（例如 Available）。
func (a *Account) ListEIPs(region, status string) ([]EIP, error) {
	params := map[string]string{"RegionId": region}
	if status != "" {
		params["Status"] = status
	}
	rows, err := a.paged(a.vpc(region), "DescribeEipAddresses", params, "EipAddresses", "EipAddress")
	if err != nil {
		return nil, err
	}
	out := make([]EIP, 0, len(rows))
	for _, m := range rows {
		out = append(out, EIP{
			Region:               region,
			AllocationID:         strAny(m["AllocationId"]),
			IPAddress:            strAny(m["IpAddress"]),
			Name:                 strAny(m["Name"]),
			Status:               strAny(m["Status"]),
			InstanceID:           strAny(m["InstanceId"]),
			AssociatedInstanceID: strAny(m["AssociatedInstanceId"]),
			InstanceType:         strAny(m["InstanceType"]),
			InternetChargeType:   strAny(m["InternetChargeType"]),
			ChargeType:           strAny(m["ChargeType"]),
			BandwidthMbps:        intAny(m["Bandwidth"]),
			BandwidthPackageID:   strAny(m["BandwidthPackageId"]),
			DeletionProtection:   boolAny(m["DeletionProtection"]),
			AllocationTime:       strAny(m["AllocationTime"]),
		})
	}
	return out, nil
}

// IsIdle 判斷 EIP 是否閒置：未綁定執行個體（InstanceId 與 AssociatedInstanceId 皆空）。
func (e EIP) IsIdle() bool {
	return e.AllocationID != "" && e.InstanceID == "" && e.AssociatedInstanceID == ""
}
