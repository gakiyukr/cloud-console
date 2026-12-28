// ECS 儲存 API：雲碟與快照清單（用於未掛載雲碟、孤兒快照的隱形扣費體檢）。
package aliyun

// Disk 是雲碟屬性。Status=Available（未掛載）的雲碟仍持續計費。
type Disk struct {
	Region         string `json:"region"`
	DiskID         string `json:"diskId"`
	DiskName       string `json:"diskName"`
	Status         string `json:"status"`
	Type           string `json:"type"`
	Category       string `json:"category"`
	DiskChargeType string `json:"diskChargeType"`
	InstanceID     string `json:"instanceId,omitempty"`
	CreationTime   string `json:"creationTime"`
	DetachedTime   string `json:"detachedTime,omitempty"`
	SizeGB         int    `json:"sizeGb"`
	// Portable 為可卸載式雲碟；系統碟不可單獨釋放。
	Portable bool `json:"portable"`
}

// Snapshot 是快照屬性。Usage 為 image/image_disk/image_and_disk 代表仍被映像引用，不視為孤兒。
type Snapshot struct {
	Region        string `json:"region"`
	SnapshotID    string `json:"snapshotId"`
	SnapshotName  string `json:"snapshotName"`
	Status        string `json:"status"`
	Usage         string `json:"usage"`
	Category      string `json:"category"`
	SourceDiskID  string `json:"sourceDiskId"`
	CreationTime  string `json:"creationTime"`
	SizeGB        int    `json:"sizeGb"`
	RetentionDays int    `json:"retentionDays"`
}

// ListDisks 列出地域內的雲碟；status 非空時只回該狀態（例如 Available）。
func (a *Account) ListDisks(region, status string) ([]Disk, error) {
	params := map[string]string{"RegionId": region}
	if status != "" {
		params["Status"] = status
	}
	rows, err := a.paged(a.ecs(region), "DescribeDisks", params, "Disks", "Disk")
	if err != nil {
		return nil, err
	}
	out := make([]Disk, 0, len(rows))
	for _, m := range rows {
		// Portable 欄位不存在時視為可卸載（阿里雲對多數雲碟的預設值）。
		portable := true
		if raw, exists := m["Portable"]; exists {
			portable = boolAny(raw)
		}
		out = append(out, Disk{
			Region:         region,
			DiskID:         strAny(m["DiskId"]),
			DiskName:       strAny(m["DiskName"]),
			Status:         strAny(m["Status"]),
			Type:           strAny(m["Type"]),
			Category:       strAny(m["Category"]),
			DiskChargeType: strAny(m["DiskChargeType"]),
			InstanceID:     strAny(m["InstanceId"]),
			CreationTime:   strAny(m["CreationTime"]),
			DetachedTime:   strAny(m["DetachedTime"]),
			SizeGB:         intAny(m["Size"]),
			Portable:       portable,
		})
	}
	return out, nil
}

// IsUnattached 判斷雲碟是否未掛載。
func (d Disk) IsUnattached() bool { return d.DiskID != "" && d.InstanceID == "" }

// ListSnapshots 列出地域內的快照；status 非空時只回該狀態（例如 accomplished）。
func (a *Account) ListSnapshots(region, status string) ([]Snapshot, error) {
	params := map[string]string{"RegionId": region}
	if status != "" {
		params["Status"] = status
	}
	rows, err := a.paged(a.ecs(region), "DescribeSnapshots", params, "Snapshots", "Snapshot")
	if err != nil {
		return nil, err
	}
	out := make([]Snapshot, 0, len(rows))
	for _, m := range rows {
		out = append(out, Snapshot{
			Region:        region,
			SnapshotID:    strAny(m["SnapshotId"]),
			SnapshotName:  strAny(m["SnapshotName"]),
			Status:        strAny(m["Status"]),
			Usage:         strAny(m["Usage"]),
			Category:      strAny(m["Category"]),
			SourceDiskID:  strAny(m["SourceDiskId"]),
			CreationTime:  strAny(m["CreationTime"]),
			SizeGB:        intAny(m["SourceDiskSize"]),
			RetentionDays: intAny(m["RetentionDays"]),
		})
	}
	return out, nil
}

// IsOrphan 判斷快照是否不被任何自訂映像引用（可安全刪除的候選）。
func (s Snapshot) IsOrphan() bool {
	switch s.Usage {
	case "image", "image_disk", "image_and_disk":
		return false
	}
	return s.SnapshotID != ""
}
