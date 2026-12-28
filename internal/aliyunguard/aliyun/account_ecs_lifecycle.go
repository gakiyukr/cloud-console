// ECS 生命週期 API：建機選項／建機／實例變配與刪除／SSH 金鑰對／
// 自訂映像／雲碟與快照。全部經 Account 門面，便於 httptest 覆蓋。
package aliyun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 阿里雲 ECS 資源 ID 與 ClientToken 的輸入防呆。
var (
	aliyunRegionStrictPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	aliyunNamePattern         = regexp.MustCompile(`^[\w\- .]+$`)
	aliyunTokenPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// ValidateRegion 檢查地域代碼格式，避免路徑注入與大寫端點。
func ValidateRegion(region string) error {
	region = strings.TrimSpace(region)
	if len(region) < 1 || len(region) > 48 || !aliyunRegionStrictPattern.MatchString(region) {
		return fmt.Errorf("地域代碼格式無效")
	}
	return nil
}

// sanitizeClientToken 正規化冪等權杖：仅 ASCII 字母/數字/-/_，空值時亂數產生，最長 64 字元。
// 若傳入已帶前綴的權杖則原樣保留，確保重試時 ClientToken 不變。
func sanitizeClientToken(prefix, token string) string {
	token = strings.TrimSpace(token)
	if !aliyunTokenPattern.MatchString(token) {
		raw := make([]byte, 12)
		_, _ = rand.Read(raw)
		token = hex.EncodeToString(raw)
	}
	if prefix != "" && !strings.HasPrefix(token, prefix) {
		token = prefix + token
	}
	if len(token) > 64 {
		token = token[:64]
	}
	return token
}

// validateName 檢查 ECS 資源名稱（2–128 字元，禁 http:// / https:// 前綴）。
func validateName(name string) error {
	n := strings.TrimSpace(name)
	if len([]rune(n)) < 2 || len([]rune(n)) > 128 || strings.HasPrefix(strings.ToLower(n), "http://") || strings.HasPrefix(strings.ToLower(n), "https://") {
		return fmt.Errorf("名稱須為 2–128 字元，且不可使用 http:// 或 https:// 開頭")
	}
	return nil
}

// --- 建機選項 ---

type ECSZone struct {
	ZoneID    string `json:"zoneId"`
	LocalName string `json:"localName,omitempty"`
	Status    string `json:"status,omitempty"`
}

type ECSInstanceType struct {
	InstanceTypeID  string  `json:"instanceTypeId"`
	CPU             int     `json:"cpu"`
	MemoryGB        float64 `json:"memoryGb"`
	CpuArchitecture string  `json:"cpuArchitecture,omitempty"`
}

type ECSImage struct {
	ImageID      string `json:"imageId"`
	ImageName    string `json:"imageName"`
	OSName       string `json:"osName"`
	OSNameEn     string `json:"osNameEn,omitempty"`
	OSType       string `json:"osType,omitempty"`
	Architecture string `json:"architecture,omitempty"`
	Status       string `json:"status,omitempty"`
	SizeGB       int    `json:"sizeGb,omitempty"`
	CreationTime string `json:"creationTime,omitempty"`
}

type ECSKeyPair struct {
	KeyPairName        string `json:"keyPairName"`
	KeyPairFingerPrint string `json:"keyPairFingerPrint,omitempty"`
	ResourceGroupID    string `json:"resourceGroupId,omitempty"`
	CreationTime       string `json:"creationTime,omitempty"`
}

type ECSPrice struct {
	Currency      string  `json:"currency,omitempty"`
	OriginalPrice float64 `json:"originalPrice"`
	DiscountPrice float64 `json:"discountPrice"`
	TradePrice    float64 `json:"tradePrice"`
}

type ECSCreateOptions struct {
	Zones         []ECSZone         `json:"zones"`
	InstanceTypes []ECSInstanceType `json:"instanceTypes"`
	SystemImages  []ECSImage        `json:"systemImages"`
	SelfImages    []ECSImage        `json:"selfImages"`
	KeyPairs      []ECSKeyPair      `json:"keyPairs"`
}

// ListECSZones 回傳地域可用 Zone。
func (a *Account) ListECSZones(region string) ([]ECSZone, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	data, err := a.call(a.ecs(region), "DescribeZones", map[string]string{"RegionId": region})
	if err != nil {
		return nil, err
	}
	rows := toMaps(listField(data, "Zones", "Zone"))
	out := make([]ECSZone, 0, len(rows))
	for _, m := range rows {
		out = append(out, ECSZone{
			ZoneID: strAny(m["ZoneId"]), LocalName: strAny(m["LocalName"]), Status: strAny(m["Status"]),
		})
	}
	return out, nil
}

// ListECSInstanceTypes 回傳指定規格的 CPU/架構資訊；DescribeInstanceTypes 不帶 RegionId。
func (a *Account) ListECSInstanceTypes(types []string) ([]ECSInstanceType, error) {
	if len(types) == 0 {
		return nil, nil
	}
	params := map[string]string{}
	for i, t := range types {
		params[fmt.Sprintf("InstanceTypes.%d", i+1)] = strings.TrimSpace(t)
	}
	data, err := a.call(a.ecsCentral(), "DescribeInstanceTypes", params)
	if err != nil {
		return nil, err
	}
	rows := toMaps(listField(data, "InstanceTypes", "InstanceType"))
	out := make([]ECSInstanceType, 0, len(rows))
	for _, m := range rows {
		out = append(out, ECSInstanceType{
			InstanceTypeID:  strAny(m["InstanceTypeId"]),
			CPU:             intAny(m["CpuCountCore"]),
			MemoryGB:        floatAny(m["MemorySizeGiB"]),
			CpuArchitecture: strAny(m["CpuArchitecture"]),
		})
	}
	return out, nil
}

// ListECSAvailableZones 查指定規格在地域內有庫存的 Zone。
func (a *Account) ListECSAvailableZones(region, instanceType, spotStrategy, diskCategory string) ([]ECSZone, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	params := map[string]string{
		"RegionId": region, "DestinationResource": "Zone", "InstanceType": instanceType,
		"InstanceChargeType": "PostPaid", "NetworkCategory": "vpc", "IoOptimized": "optimized",
	}
	if spotStrategy != "" {
		params["SpotStrategy"] = spotStrategy
	}
	if diskCategory != "" {
		params["SystemDiskCategory"] = diskCategory
	}
	data, err := a.call(a.ecs(region), "DescribeAvailableResource", params)
	if err != nil {
		return nil, err
	}
	rows := toMaps(listField(data, "AvailableZones", "AvailableZone"))
	if len(rows) == 0 {
		rows = toMaps(listField(data, "Zones", "Zone"))
	}
	out := make([]ECSZone, 0, len(rows))
	for _, m := range rows {
		if !availableResourceStatus(m["Status"]) || excludedStockCategory(strAny(m["StatusCategory"])) {
			continue
		}
		out = append(out, ECSZone{ZoneID: strAny(m["ZoneId"]), Status: strAny(m["Status"])})
	}
	return out, nil
}

func availableResourceStatus(value any) bool {
	status := strings.ToLower(strings.TrimSpace(strAny(value)))
	return status == "" || status == "available" || status == "stock"
}

func excludedStockCategory(category string) bool {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "withoutstock", "soldout", "closedwithstock", "closedwithoutstock":
		return true
	}
	return false
}

// ListECSImages 列出系統與自訂映像（self 分頁最多 20 頁）。
func (a *Account) ListECSImages(region, owner string) ([]ECSImage, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	params := map[string]string{"RegionId": region, "PageSize": "100"}
	if owner == "self" {
		params["ImageOwnerAlias"] = "self"
		params["Status"] = "Available,Creating,Waiting,CreateFailed"
	} else {
		params["ImageOwnerAlias"] = "system"
		params["Status"] = "Available"
	}
	rows, err := a.paged(a.ecs(region), "DescribeImages", params, "Images", "Image")
	if err != nil {
		return nil, err
	}
	if owner != "self" && len(rows) > 500 {
		rows = rows[:500]
	}
	out := make([]ECSImage, 0, len(rows))
	for _, m := range rows {
		image := ECSImage{
			ImageID: strAny(m["ImageId"]), ImageName: strAny(m["ImageName"]),
			OSName: strAny(m["OSName"]), OSNameEn: strAny(m["OSNameEn"]),
			OSType: strAny(m["OSType"]), Architecture: strAny(m["Architecture"]),
			Status: strAny(m["Status"]), SizeGB: intAny(m["Size"]), CreationTime: strAny(m["CreationTime"]),
		}
		if image.OSName == "" {
			image.OSName = image.ImageName
		}
		out = append(out, image)
	}
	return out, nil
}

// ListECSKeyPairs 列出地域的金鑰對。
func (a *Account) ListECSKeyPairs(region string) ([]ECSKeyPair, error) {
	if err := ValidateRegion(region); err != nil {
		return nil, err
	}
	rows, err := a.paged(a.ecs(region), "DescribeKeyPairs", map[string]string{"RegionId": region}, "KeyPairs", "KeyPair")
	if err != nil {
		return nil, err
	}
	out := make([]ECSKeyPair, 0, len(rows))
	for _, m := range rows {
		out = append(out, ECSKeyPair{
			KeyPairName: strAny(m["KeyPairName"]), KeyPairFingerPrint: strAny(m["KeyPairFingerPrint"]),
			ResourceGroupID: strAny(m["ResourceGroupId"]), CreationTime: strAny(m["CreationTime"]),
		})
	}
	return out, nil
}

// DescribeECSPrice 查詢按量每小時價格。
func (a *Account) DescribeECSPrice(region, instanceType, zoneID, imageID, diskCategory string, diskSize, bandwidth int, spotStrategy string) (ECSPrice, error) {
	if err := ValidateRegion(region); err != nil {
		return ECSPrice{}, err
	}
	if instanceType == "" {
		return ECSPrice{}, fmt.Errorf("InstanceType 為必填")
	}
	params := map[string]string{
		"RegionId": region, "ResourceType": "instance", "InstanceType": instanceType,
		"InstanceNetworkType": "vpc", "IoOptimized": "optimized", "PriceUnit": "Hour",
		"Period": "1", "Amount": "1", "InternetChargeType": "PayByTraffic",
		"InternetMaxBandwidthOut": strconv.Itoa(bandwidth),
	}
	if zoneID != "" {
		params["ZoneId"] = zoneID
	}
	if imageID != "" {
		params["ImageId"] = imageID
	}
	if diskCategory != "" {
		params["SystemDisk.Category"] = diskCategory
		if diskCategory == "cloud_essd" {
			params["SystemDisk.PerformanceLevel"] = "PL0"
		}
	}
	if diskSize > 0 {
		params["SystemDisk.Size"] = strconv.Itoa(diskSize)
	}
	if spotStrategy != "" {
		params["SpotStrategy"] = spotStrategy
		params["SpotDuration"] = "1"
	}
	data, err := a.call(a.ecs(region), "DescribePrice", params)
	if err != nil {
		return ECSPrice{}, err
	}
	price := nestedMap(data, "PriceInfo", "Price")
	if price == nil {
		return ECSPrice{}, nil
	}
	return ECSPrice{
		Currency: strAny(price["Currency"]), OriginalPrice: floatAny(price["OriginalPrice"]),
		DiscountPrice: floatAny(price["DiscountPrice"]), TradePrice: floatAny(price["TradePrice"]),
	}, nil
}

// --- 建機與實例生命週期 ---

// RunInstancesInput 是 ECS 建機的完整輸入。
type RunInstancesInput struct {
	Region                  string
	ZoneID                  string
	InstanceType            string
	ImageID                 string
	InstanceName            string
	VSwitchID               string
	SecurityGroupID         string
	InstanceChargeType      string // PostPaid / PrePaid；預設 PostPaid
	SpotStrategy            string // NoSpot / SpotAsPriceGo / SpotWithPriceLimit
	SpotPriceLimit          float64
	SpotDuration            int
	InternetChargeType      string // PayByTraffic / PayByBandwidth
	InternetMaxBandwidthOut int
	SystemDiskCategory      string
	SystemDiskSize          int
	KeyPairName             string
	Password                string
	ClientToken             string
	DryRun                  bool // 本地攔截，不送 RPC
}

// RunInstancesResult 是建機回應的精簡結果。
type RunInstancesResult struct {
	InstanceID string `json:"instanceId"`
	PublicIP   string `json:"publicIp,omitempty"`
	OrderID    string `json:"orderId,omitempty"`
}

// CreateECSInstance 建立一台 ECS 執行個體；Password 以 POST body 傳送，絕不進日誌或錯誤訊息。
func (a *Account) CreateECSInstance(in RunInstancesInput) (RunInstancesResult, error) {
	if in.DryRun {
		return RunInstancesResult{}, fmt.Errorf("DRY_RUN: 已通過參數檢查，未送出建機請求")
	}
	if err := ValidateRegion(in.Region); err != nil {
		return RunInstancesResult{}, err
	}
	required := map[string]string{
		"ZoneId": in.ZoneID, "InstanceType": in.InstanceType, "ImageId": in.ImageID,
		"VSwitchId": in.VSwitchID, "SecurityGroupId": in.SecurityGroupID,
	}
	for k, v := range required {
		if strings.TrimSpace(v) == "" {
			return RunInstancesResult{}, fmt.Errorf("%s 為必填", k)
		}
	}
	if in.KeyPairName == "" && in.Password == "" {
		return RunInstancesResult{}, fmt.Errorf("須指定 SSH 金鑰對或密碼")
	}
	if in.Password != "" && (len(in.Password) < 8 || len(in.Password) > 30) {
		return RunInstancesResult{}, fmt.Errorf("密碼長度須為 8–30 字元")
	}
	if in.InternetMaxBandwidthOut < 0 || in.InternetMaxBandwidthOut > 100 {
		return RunInstancesResult{}, fmt.Errorf("公網頻寬須介於 0–100 Mbps")
	}
	if in.SpotStrategy == "SpotWithPriceLimit" && in.SpotPriceLimit <= 0 {
		return RunInstancesResult{}, fmt.Errorf("SpotWithPriceLimit 須指定大於 0 的價格上限")
	}
	chargeType := strings.TrimSpace(in.InstanceChargeType)
	if chargeType == "" {
		chargeType = "PostPaid"
	}
	internetCharge := strings.TrimSpace(in.InternetChargeType)
	if internetCharge == "" {
		internetCharge = "PayByTraffic"
	}
	spotStrategy := strings.TrimSpace(in.SpotStrategy)
	if spotStrategy == "" {
		spotStrategy = "NoSpot"
	}
	params := map[string]string{
		"RegionId": in.Region, "ZoneId": in.ZoneID, "InstanceType": in.InstanceType,
		"ImageId": in.ImageID, "VSwitchId": in.VSwitchID, "SecurityGroupId": in.SecurityGroupID,
		"InstanceChargeType": chargeType, "InternetChargeType": internetCharge,
		"InternetMaxBandwidthOut": strconv.Itoa(in.InternetMaxBandwidthOut),
		"Amount":                  "1", "IoOptimized": "optimized", "DeletionProtection": "false",
		"ClientToken":  sanitizeClientToken("ecs-", in.ClientToken),
		"SpotStrategy": spotStrategy,
	}
	if strings.TrimSpace(in.InstanceName) != "" {
		params["InstanceName"] = strings.TrimSpace(in.InstanceName)
	}
	if in.KeyPairName != "" {
		params["KeyPairName"] = in.KeyPairName
	}
	if in.Password != "" {
		params["Password"] = in.Password
	}
	if spotStrategy == "SpotWithPriceLimit" {
		params["SpotPriceLimit"] = fmt.Sprintf("%.3f", in.SpotPriceLimit)
	}
	if spotStrategy != "NoSpot" {
		if in.SpotDuration == 0 || in.SpotDuration == 1 {
			params["SpotDuration"] = strconv.Itoa(in.SpotDuration)
		}
	}
	if in.SystemDiskCategory != "" {
		params["SystemDisk.Category"] = in.SystemDiskCategory
		if in.SystemDiskCategory == "cloud_essd" {
			params["SystemDisk.PerformanceLevel"] = "PL0"
		}
	}
	if in.SystemDiskSize > 0 {
		params["SystemDisk.Size"] = strconv.Itoa(in.SystemDiskSize)
	}
	data, err := a.callSensitive(a.ecs(in.Region), "RunInstances", params)
	if err != nil {
		return RunInstancesResult{}, sanitizeSecretError(err, in.Password)
	}
	id := strAny(data["InstanceId"])
	if id == "" {
		ids := sliceOrJSONString(data["InstanceIdSets"])
		if len(ids) > 0 {
			id = strAny(ids[0])
		}
	}
	if id == "" {
		sets := toMaps(listField(data, "InstanceIdSet", "InstanceId"))
		if len(sets) > 0 {
			id = strAny(sets[0]["InstanceId"])
		}
	}
	if id == "" {
		return RunInstancesResult{}, fmt.Errorf("RunInstances 未回傳 InstanceId")
	}
	result := RunInstancesResult{InstanceID: id, OrderID: strAny(data["OrderId"])}
	ips := toMaps(listField(data, "PublicIpAddress"))
	if len(ips) > 0 {
		result.PublicIP = strAny(ips[0]["IpAddress"])
	} else if ip := strAny(data["PublicIpAddress"]); ip != "" && !strings.HasPrefix(ip, "{") && !strings.HasPrefix(ip, "[") {
		result.PublicIP = ip
	}
	return result, nil
}

// sanitizeSecretError 移除錯誤訊息中可能出現的密碼明文（阿里雲錯誤有時會回显參數）。
func sanitizeSecretError(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), secret, "***")
	return fmt.Errorf("%s", msg)
}

// WaitForInstanceRunning 輪詢實例狀態直到 Running；尊重 ctx 取消。
func (a *Account) WaitForInstanceRunning(ctx context.Context, region, instanceID string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		status, err := a.queryInstanceStatus(region, instanceID)
		if err == nil && status == "Running" {
			return nil
		}
		if err == nil && (status == "Stopped" || status == "Starting" || status == "Pending") {
			// 仍在啟動流程中，持續等待。
		} else if err != nil && !IsRetryable(err) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待實例 %s 進入 Running 逾時，請至控制台覆核雲端狀態", instanceID)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *Account) queryInstanceStatus(region, instanceID string) (string, error) {
	data, err := a.call(a.ecs(region), "DescribeInstances", map[string]string{
		"RegionId": region, "InstanceId.1": instanceID,
	})
	if err != nil {
		return "", err
	}
	rows := toMaps(listField(data, "Instances", "Instance"))
	if len(rows) == 0 {
		return "", fmt.Errorf("找不到實例 %s", instanceID)
	}
	return strAny(rows[0]["Status"]), nil
}

// DeleteECSInstance 刪除實例；Force 為 true 時強制釋放。
func (a *Account) DeleteECSInstance(region, instanceID string, force bool) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "DeleteInstance", map[string]string{
		"RegionId": region, "InstanceId": instanceID, "Force": strconv.FormatBool(force),
	})
	return err
}

// ModifyECSInstanceSpec 以 InstanceType 或 InternetMaxBandwidthOut 二選一變配。
func (a *Account) ModifyECSInstanceSpec(region, instanceID, instanceType string, bandwidth *int, clientToken string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if (instanceType == "") == (bandwidth == nil) {
		return fmt.Errorf("InstanceType 與 InternetMaxBandwidthOut 須二選一")
	}
	if bandwidth != nil && (*bandwidth < 0 || *bandwidth > 100) {
		return fmt.Errorf("公網頻寬須介於 0–100 Mbps")
	}
	params := map[string]string{
		"RegionId": region, "InstanceId": instanceID,
		"ClientToken": sanitizeClientToken("spec-", clientToken),
	}
	if instanceType != "" {
		params["InstanceType"] = instanceType
	}
	if bandwidth != nil {
		params["InternetMaxBandwidthOut"] = strconv.Itoa(*bandwidth)
	}
	_, err := a.call(a.ecs(region), "ModifyInstanceSpec", params)
	return err
}

// ModifyECSInstanceAttribute 修改名稱、說明與刪除保護（不帶 StoppedMode）。
func (a *Account) ModifyECSInstanceAttribute(region, instanceID, name, description string, deletionProtection *bool) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	params := map[string]string{"RegionId": region, "InstanceId": instanceID}
	if name != "" {
		params["InstanceName"] = name
	}
	if description != "" {
		params["Description"] = description
	}
	if deletionProtection != nil {
		params["DeletionProtection"] = strconv.FormatBool(*deletionProtection)
	}
	if len(params) == 2 {
		return fmt.Errorf("至少須提供一項修改欄位")
	}
	_, err := a.call(a.ecs(region), "ModifyInstanceAttribute", params)
	return err
}

// --- SSH 金鑰對 ---

// CreateECSKeyPairResult 含一次性 PrivateKeyBody；僅回傳給瀏覽器，禁止落盤或進日誌。
type CreateECSKeyPairResult struct {
	KeyPairName        string `json:"keyPairName"`
	KeyPairFingerPrint string `json:"keyPairFingerPrint,omitempty"`
	ResourceGroupID    string `json:"resourceGroupId,omitempty"`
	PrivateKeyBody     string `json:"privateKeyBody"`
}

// CreateECSKeyPair 建立金鑰對，回傳一次性私鑰。
func (a *Account) CreateECSKeyPair(region, name string) (CreateECSKeyPairResult, error) {
	if err := ValidateRegion(region); err != nil {
		return CreateECSKeyPairResult{}, err
	}
	if err := validateName(name); err != nil {
		return CreateECSKeyPairResult{}, err
	}
	data, err := a.call(a.ecs(region), "CreateKeyPair", map[string]string{
		"RegionId": region, "KeyPairName": strings.TrimSpace(name),
	})
	if err != nil {
		return CreateECSKeyPairResult{}, err
	}
	return CreateECSKeyPairResult{
		KeyPairName: strAny(data["KeyPairName"]), KeyPairFingerPrint: strAny(data["KeyPairFingerPrint"]),
		ResourceGroupID: strAny(data["ResourceGroupId"]), PrivateKeyBody: strAny(data["PrivateKeyBody"]),
	}, nil
}

// ImportECSKeyPair 匯入 SSH 公鑰；PublicKeyBody 走 POST body。
func (a *Account) ImportECSKeyPair(region, name, publicKey string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if err := validateName(name); err != nil {
		return err
	}
	if strings.TrimSpace(publicKey) == "" {
		return fmt.Errorf("PublicKeyBody 不可為空")
	}
	_, err := a.callSensitive(a.ecs(region), "ImportKeyPair", map[string]string{
		"RegionId": region, "KeyPairName": strings.TrimSpace(name), "PublicKeyBody": publicKey,
	})
	return sanitizeSecretError(err, publicKey)
}

// KeyPairBatchResult 是 Attach/DetachKeyPair 的批次結果。
type KeyPairBatchResult struct {
	FailCount int `json:"failCount"`
	Results   []struct {
		Success    bool   `json:"success"`
		Code       string `json:"code,omitempty"`
		InstanceID string `json:"instanceId"`
		Message    string `json:"message,omitempty"`
	} `json:"results,omitempty"`
}

func (a *Account) modifyKeyPairInstances(region, action, name string, instanceIDs []string) (KeyPairBatchResult, error) {
	if err := ValidateRegion(region); err != nil {
		return KeyPairBatchResult{}, err
	}
	if name == "" || len(instanceIDs) == 0 {
		return KeyPairBatchResult{}, fmt.Errorf("KeyPairName 與 InstanceIds 不可為空")
	}
	idsParam, err := jsonParam(instanceIDs)
	if err != nil {
		return KeyPairBatchResult{}, err
	}
	data, err := a.call(a.ecs(region), action, map[string]string{
		"RegionId": region, "KeyPairName": name, "InstanceIds": idsParam,
	})
	if err != nil {
		return KeyPairBatchResult{}, err
	}
	out := KeyPairBatchResult{FailCount: intAny(data["FailCount"])}
	items := toMaps(listField(data, "Results", "Result"))
	for _, m := range items {
		out.Results = append(out.Results, struct {
			Success    bool   `json:"success"`
			Code       string `json:"code,omitempty"`
			InstanceID string `json:"instanceId"`
			Message    string `json:"message,omitempty"`
		}{
			Success: boolAny(m["Success"]), Code: strAny(m["Code"]),
			InstanceID: strAny(m["InstanceId"]), Message: strAny(m["Message"]),
		})
	}
	if out.FailCount > 0 {
		return out, fmt.Errorf("%s 有 %d 台實例失敗", action, out.FailCount)
	}
	return out, nil
}

// AttachECSKeyPair 批次綁定金鑰對（≤100 台/批）。
func (a *Account) AttachECSKeyPair(region, name string, instanceIDs []string) (KeyPairBatchResult, error) {
	return a.modifyKeyPairInstances(region, "AttachKeyPair", name, instanceIDs)
}

// DetachECSKeyPair 批次解綁金鑰對（≤100 台/批）。
func (a *Account) DetachECSKeyPair(region, name string, instanceIDs []string) (KeyPairBatchResult, error) {
	return a.modifyKeyPairInstances(region, "DetachKeyPair", name, instanceIDs)
}

// DeleteECSKeyPairs 刪除一或多個金鑰對。
func (a *Account) DeleteECSKeyPairs(region string, names []string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("KeyPairNames 不可為空")
	}
	params := map[string]string{"RegionId": region}
	for i, name := range names {
		params[fmt.Sprintf("KeyPairNames.KeyPairName.%d", i+1)] = name
	}
	_, err := a.call(a.ecs(region), "DeleteKeyPairs", params)
	return err
}

// --- 自訂映像 ---

// CreateECSImageResult 是建立／複製映像的回傳結果。
type CreateECSImageResult struct {
	ImageID string `json:"imageId"`
}

// CreateECSImage 由實例或快照建立自訂映像（二選一）。
func (a *Account) CreateECSImage(region, instanceID, snapshotID, name, description, clientToken string) (CreateECSImageResult, error) {
	if err := ValidateRegion(region); err != nil {
		return CreateECSImageResult{}, err
	}
	if (instanceID == "") == (snapshotID == "") {
		return CreateECSImageResult{}, fmt.Errorf("InstanceId 與 SnapshotId 須二選一")
	}
	params := map[string]string{
		"RegionId": region, "ClientToken": sanitizeClientToken("img-", clientToken),
	}
	if instanceID != "" {
		params["InstanceId"] = instanceID
	} else {
		params["SnapshotId"] = snapshotID
	}
	if name != "" {
		if err := validateName(name); err != nil {
			return CreateECSImageResult{}, err
		}
		params["ImageName"] = name
	}
	if description != "" {
		params["Description"] = description
	}
	data, err := a.call(a.ecs(region), "CreateImage", params)
	if err != nil {
		return CreateECSImageResult{}, err
	}
	return CreateECSImageResult{ImageID: strAny(data["ImageId"])}, nil
}

// CopyECSImage 跨地域複製映像。
func (a *Account) CopyECSImage(region, imageID, destRegion, destName, clientToken string) (CreateECSImageResult, error) {
	if err := ValidateRegion(region); err != nil {
		return CreateECSImageResult{}, err
	}
	if err := ValidateRegion(destRegion); err != nil {
		return CreateECSImageResult{}, err
	}
	if imageID == "" {
		return CreateECSImageResult{}, fmt.Errorf("ImageId 為必填")
	}
	params := map[string]string{
		"RegionId": region, "ImageId": imageID, "DestinationRegionId": destRegion,
		"ClientToken": sanitizeClientToken("cimg-", clientToken),
	}
	if destName != "" {
		if err := validateName(destName); err != nil {
			return CreateECSImageResult{}, err
		}
		params["DestinationImageName"] = destName
	}
	data, err := a.call(a.ecs(region), "CopyImage", params)
	if err != nil {
		return CreateECSImageResult{}, err
	}
	return CreateECSImageResult{ImageID: strAny(data["ImageId"])}, nil
}

// DeleteECSImage 刪除自訂映像。
func (a *Account) DeleteECSImage(region, imageID string, force bool) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "DeleteImage", map[string]string{
		"RegionId": region, "ImageId": imageID, "Force": strconv.FormatBool(force),
	})
	return err
}

// --- 雲碟與快照 ---

// CreateECSSnapshot 建立雲碟快照。
func (a *Account) CreateECSSnapshot(region, diskID, name, description, clientToken string, retentionDays int) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	if diskID == "" {
		return "", fmt.Errorf("DiskId 為必填")
	}
	if retentionDays != 0 && (retentionDays < 1 || retentionDays > 65536) {
		return "", fmt.Errorf("RetentionDays 須介於 1–65536")
	}
	params := map[string]string{
		"RegionId": region, "DiskId": diskID, "Category": "Standard",
		"ClientToken": sanitizeClientToken("snap-", clientToken),
	}
	if name != "" {
		if err := validateName(name); err != nil {
			return "", err
		}
		params["SnapshotName"] = name
	}
	if description != "" {
		params["Description"] = description
	}
	if retentionDays > 0 {
		params["RetentionDays"] = strconv.Itoa(retentionDays)
	}
	data, err := a.call(a.ecs(region), "CreateSnapshot", params)
	if err != nil {
		return "", err
	}
	return strAny(data["SnapshotId"]), nil
}

// DeleteECSSnapshot 刪除快照。
func (a *Account) DeleteECSSnapshot(region, snapshotID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "DeleteSnapshot", map[string]string{
		"RegionId": region, "SnapshotId": snapshotID,
	})
	return err
}

// DeleteECSDisk 釋放雲碟。
func (a *Account) DeleteECSDisk(region, diskID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	_, err := a.call(a.ecs(region), "DeleteDisk", map[string]string{
		"RegionId": region, "DiskId": diskID,
	})
	return err
}

// ResizeECSDisk 擴容雲碟（Type=online/offline，NewSize 1–65536）。
func (a *Account) ResizeECSDisk(region, diskID string, newSize int, diskType, clientToken string) (string, error) {
	if err := ValidateRegion(region); err != nil {
		return "", err
	}
	if diskID == "" || newSize < 1 || newSize > 65536 {
		return "", fmt.Errorf("DiskId 必填且 NewSize 須介於 1–65536 GiB")
	}
	if diskType == "" {
		diskType = "online"
	}
	if diskType != "online" && diskType != "offline" {
		return "", fmt.Errorf("Type 必須是 online 或 offline")
	}
	data, err := a.call(a.ecs(region), "ResizeDisk", map[string]string{
		"RegionId": region, "DiskId": diskID, "NewSize": strconv.Itoa(newSize),
		"Type": diskType, "ClientToken": sanitizeClientToken("rdisk-", clientToken),
	})
	if err != nil {
		return "", err
	}
	return strAny(data["OrderId"]), nil
}

// ResetECSDisk 以快照回滾雲碟（實例須 Stopped、快照來源Disk 相符）。
func (a *Account) ResetECSDisk(region, diskID, snapshotID string) error {
	if err := ValidateRegion(region); err != nil {
		return err
	}
	if diskID == "" || snapshotID == "" {
		return fmt.Errorf("DiskId 與 SnapshotId 為必填")
	}
	_, err := a.call(a.ecs(region), "ResetDisk", map[string]string{
		"RegionId": region, "DiskId": diskID, "SnapshotId": snapshotID,
	})
	return err
}

// ReplaceECSSystemDiskInput 是更換系統碟的輸入。
type ReplaceECSSystemDiskInput struct {
	Region          string
	InstanceID      string
	ImageID         string
	SystemDiskSize  int
	Password        string
	KeyPairName     string
	PasswordInherit bool
	ClientToken     string
	DryRun          bool
}

// ReplaceECSSystemDisk 更換實例系統碟，回傳新 DiskId。
func (a *Account) ReplaceECSSystemDisk(in ReplaceECSSystemDiskInput) (string, error) {
	if in.DryRun {
		return "", fmt.Errorf("DRY_RUN: 已通過參數檢查，未送出更換系統碟請求")
	}
	if err := ValidateRegion(in.Region); err != nil {
		return "", err
	}
	if in.InstanceID == "" || in.ImageID == "" {
		return "", fmt.Errorf("InstanceId 與 ImageId 為必填")
	}
	if in.Password != "" && (len(in.Password) < 8 || len(in.Password) > 30) {
		return "", fmt.Errorf("密碼長度須為 8–30 字元")
	}
	params := map[string]string{
		"RegionId": in.Region, "InstanceId": in.InstanceID, "ImageId": in.ImageID,
		"ClientToken": sanitizeClientToken("rsd-", in.ClientToken),
	}
	if in.SystemDiskSize > 0 {
		params["SystemDisk.Size"] = strconv.Itoa(in.SystemDiskSize)
	}
	if in.KeyPairName != "" {
		params["KeyPairName"] = in.KeyPairName
	}
	if in.Password != "" {
		params["Password"] = in.Password
	} else if in.PasswordInherit {
		params["PasswordInherit"] = "true"
	}
	data, err := a.callSensitive(a.ecs(in.Region), "ReplaceSystemDisk", params)
	if err != nil {
		return "", sanitizeSecretError(err, in.Password)
	}
	return strAny(data["DiskId"]), nil
}
