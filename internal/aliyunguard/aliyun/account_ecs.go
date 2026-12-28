// ECS API 擴充：完整實例屬性（計費/停機模式/頻寬/IPv6）、重開、指定停機模式關機、
// 調整公網頻寬、系統事件預警與可用地域清單。
package aliyun

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Instance 是實例的完整屬性；InternetChargeType 已含 EIP 覆蓋
// （實例綁定獨立 EIP 時，計費方式以 EIP 的為準）。
type Instance struct {
	Region             string   `json:"region"`
	InstanceID         string   `json:"instanceId"`
	Name               string   `json:"name"`
	Status             string   `json:"status"`
	StoppedMode        string   `json:"stoppedMode"`
	InstanceChargeType string   `json:"instanceChargeType"`
	InternetChargeType string   `json:"internetChargeType"`
	BandwidthMbps      int      `json:"bandwidthMbps"`
	PublicIP           string   `json:"publicIp"`
	IPv6               []string `json:"ipv6,omitempty"`
	EIPAllocationID    string   `json:"eipAllocationId,omitempty"`
	ZoneID             string   `json:"zoneId"`
	InstanceType       string   `json:"instanceType"`
	SpotStrategy       string   `json:"spotStrategy,omitempty"`
}

// ErrStopModeUnsupported 表示 API 拒絕了指定的停機模式（例如該實例類型不支援省錢停機）。
var ErrStopModeUnsupported = errors.New("aliyun: 停機模式不被支援")

// StopModeError 攜帶 API 拒絕停機模式時的錯誤碼與訊息；Unsupported 為 true 時
// 可視為「此實例不支援該模式」，呼叫端不應靜默退回另一種模式。
type StopModeError struct {
	Mode        string
	Code        string
	Message     string
	Unsupported bool
}

func (e *StopModeError) Error() string {
	return e.Code + ": " + e.Message
}

// Unwrap 僅在 API 明確回絕該模式時回 ErrStopModeUnsupported，供 errors.Is 判別。
func (e *StopModeError) Unwrap() error {
	if e.Unsupported {
		return ErrStopModeUnsupported
	}
	return nil
}

// stopModeUnsupportedMarkers 是 API 拒絕 StopCharging 時的錯誤特徵（小寫比對）。
var stopModeUnsupportedMarkers = []string{
	"nostock", "chargetypeviolation", "unsupportedfeature", "stopcharging", "economical",
	"stoppedmode", "operationdenied", "instancechargetype.notsupport", "instancewithlocaldisknotsupported",
}

// ListRegions 回傳帳號可用的 ECS 地域代碼。
func (a *Account) ListRegions() ([]string, error) {
	data, err := a.call(a.ecsCentral(), "DescribeRegions", nil)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	for _, m := range toMaps(nestedSlice(data, "Regions", "Region")) {
		id := strAny(m["RegionId"])
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// ListInstances 列出地域內所有實例（含計費與網路屬性）。
func (a *Account) ListInstances(region string) ([]Instance, error) {
	rows, err := a.paged(a.ecs(region), "DescribeInstances",
		map[string]string{"RegionId": region, "AdditionalAttributes.1": "NETWORK_PRIMARY_ENI_IP"},
		"Instances", "Instance")
	if err != nil {
		return nil, err
	}
	out := make([]Instance, 0, len(rows))
	for _, m := range rows {
		out = append(out, instanceFromMap(region, m))
	}
	return out, nil
}

func instanceFromMap(region string, m map[string]any) Instance {
	inst := Instance{
		Region:             region,
		InstanceID:         strAny(m["InstanceId"]),
		Name:               strAny(m["InstanceName"]),
		Status:             strAny(m["Status"]),
		StoppedMode:        strAny(m["StoppedMode"]),
		InstanceChargeType: strAny(m["InstanceChargeType"]),
		InternetChargeType: strAny(m["InternetChargeType"]),
		BandwidthMbps:      intAny(m["InternetMaxBandwidthOut"]),
		ZoneID:             strAny(m["ZoneId"]),
		InstanceType:       strAny(m["InstanceType"]),
		SpotStrategy:       strAny(m["SpotStrategy"]),
	}
	if inst.InstanceType == "" {
		inst.InstanceType = strAny(m["InstanceTypeId"])
	}
	if inst.InternetChargeType == "" {
		inst.InternetChargeType = strAny(m["Charge"])
	}
	inst.PublicIP = publicIPValue(m["PublicIpAddress"])
	if eip := nestedMap(m, "EipAddress"); eip != nil {
		inst.EIPAllocationID = strAny(eip["AllocationId"])
		if ip := strAny(eip["IpAddress"]); ip != "" {
			inst.PublicIP = ip
		}
		// 綁定獨立 EIP 時，公網計費方式以 EIP 的為準。
		if inst.EIPAllocationID != "" {
			if charge := strAny(eip["InternetChargeType"]); charge != "" {
				inst.InternetChargeType = charge
			}
		}
	}
	inst.IPv6 = primaryENIIPv6(m)
	return inst
}

// publicIPValue 自 PublicIpAddress 取第一個 IP；
// 形式可能是 {"IpAddress":[…]}、陣列或 JSON 字串。
func publicIPValue(value any) string {
	if typed, ok := value.(map[string]any); ok {
		return firstString(sliceOrJSONString(typed["IpAddress"]))
	}
	return firstString(value)
}

// firstString 自 JSON 值取第一個字串（接受陣列或字串）。
func firstString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		if len(typed) > 0 {
			return strAny(typed[0])
		}
	}
	return ""
}

// primaryENIIPv6 取主網卡的 IPv6 位址（需 DescribeInstances 帶
// AdditionalAttributes.1=NETWORK_PRIMARY_ENI_IP 才會回傳）。
func primaryENIIPv6(m map[string]any) []string {
	for _, item := range nestedSlice(m, "NetworkInterfaces", "NetworkInterface") {
		eni, ok := item.(map[string]any)
		if !ok || strAny(eni["Type"]) != "Primary" {
			continue
		}
		out := []string{}
		if sets, ok := eni["Ipv6Sets"].(map[string]any); ok {
			for _, addr := range sliceOrJSONString(sets["Ipv6Set"]) {
				switch typed := addr.(type) {
				case string:
					out = append(out, typed)
				case map[string]any:
					if ip := strAny(typed["Ipv6Address"]); ip != "" {
						out = append(out, ip)
					}
				}
			}
		}
		return out
	}
	return nil
}

// RebootInstance 重啟實例；forceStop 時以強制關機方式重啟（雲端不保證資料一致）。
func (a *Account) RebootInstance(region, instanceID string, forceStop bool) error {
	params := map[string]string{"RegionId": region, "InstanceId": instanceID}
	if forceStop {
		params["ForceStop"] = "true"
	}
	_, err := a.call(a.ecs(region), "RebootInstance", params)
	return err
}

// StartInstance 啟動 ECS 實例。
func (a *Account) StartInstance(region, instanceID string) error {
	_, err := a.call(a.ecs(region), "StartInstance", map[string]string{
		"RegionId": region, "InstanceId": instanceID,
	})
	return err
}

// DescribeInstance 查詢單一 ECS 實例的完整屬性。
func (a *Account) DescribeInstance(region, instanceID string) (Instance, error) {
	if err := ValidateRegion(region); err != nil {
		return Instance{}, err
	}
	data, err := a.call(a.ecs(region), "DescribeInstances", map[string]string{
		"RegionId": region, "InstanceId.1": instanceID,
	})
	if err != nil {
		return Instance{}, err
	}
	rows := toMaps(listField(data, "Instances", "Instance"))
	if len(rows) == 0 {
		return Instance{}, fmt.Errorf("找不到實例 %s", instanceID)
	}
	return instanceFromMap(region, rows[0]), nil
}

// StopInstanceWithMode 以指定停機模式關機：
// StopCharging＝省錢停機（停止計費，計算資源可能被釋放）；KeepCharging＝保留停機（繼續計費、保留資源）。
func (a *Account) StopInstanceWithMode(region, instanceID, mode string, forceStop bool) error {
	// 停機模式大小寫不敏感，統一成正規拼法再送出。
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "stopcharging":
		mode = "StopCharging"
	case "keepcharging":
		mode = "KeepCharging"
	default:
		return errors.New("aliyun: 停機模式須為 StopCharging 或 KeepCharging")
	}
	params := map[string]string{"RegionId": region, "InstanceId": instanceID, "StoppedMode": mode}
	if forceStop {
		params["ForceStop"] = "true"
	}
	_, err := a.call(a.ecs(region), "StopInstance", params)
	if err == nil {
		return nil
	}
	msg := err.Error()
	code, message := splitRPCError(msg)
	if mode == "StopCharging" && containsAnyLower(msg, stopModeUnsupportedMarkers) {
		return &StopModeError{Mode: mode, Code: code, Message: message, Unsupported: true}
	}
	return &StopModeError{Mode: mode, Code: code, Message: message}
}

// ModifyBandwidth 調整實例公網出向頻寬（Mbps）。按量實例上限 100；
// 明確填 0 可能中斷網路，因此本函式拒絕 0。
func (a *Account) ModifyBandwidth(region, instanceID string, mbps int) error {
	if mbps < 1 || mbps > 100 {
		return errors.New("aliyun: 頻寬須介於 1–100 Mbps")
	}
	_, err := a.call(a.ecs(region), "ModifyInstanceNetworkSpec", map[string]string{
		"RegionId": region, "InstanceId": instanceID, "InternetMaxBandwidthOut": itoa(mbps),
	})
	return err
}

// InstanceEvent 是實例的系統事件（計畫性維運等）。
type InstanceEvent struct {
	InstanceID  string `json:"instanceId"`
	EventID     string `json:"eventId"`
	Type        string `json:"type"`
	CycleStatus string `json:"cycleStatus"`
	NotBefore   string `json:"notBefore"`
	PublishTime string `json:"publishTime"`
	ImpactLevel string `json:"impactLevel"`
	Reason      string `json:"reason"`
}

// ListInstanceHistoryEvents 列出地域內排程中／詢問中／執行中的實例系統事件。
func (a *Account) ListInstanceHistoryEvents(region string) ([]InstanceEvent, error) {
	rows, err := a.paged(a.ecs(region), "DescribeInstanceHistoryEvents", map[string]string{
		"RegionId":                   region,
		"ResourceType":               "instance",
		"InstanceEventCycleStatus.1": "Scheduled",
		"InstanceEventCycleStatus.2": "Inquiring",
		"InstanceEventCycleStatus.3": "Executing",
	}, "InstanceSystemEventSet", "InstanceSystemEventType")
	if err != nil {
		return nil, err
	}
	out := make([]InstanceEvent, 0, len(rows))
	for _, m := range rows {
		event := InstanceEvent{
			InstanceID:  strAny(m["InstanceId"]),
			EventID:     strAny(m["EventId"]),
			NotBefore:   strAny(m["NotBefore"]),
			PublishTime: strAny(m["EventPublishTime"]),
			ImpactLevel: strAny(m["ImpactLevel"]),
			Reason:      strAny(m["Reason"]),
		}
		event.Type = strAny(nestedMap(m, "EventType")["Name"])
		event.CycleStatus = strAny(nestedMap(m, "EventCycleStatus")["Name"])
		out = append(out, event)
	}
	return out, nil
}

// splitRPCError 拆解 Client.Call 的錯誤字串「HTTP <code>: <Code>: <Message>」。
func splitRPCError(msg string) (code, message string) {
	parts := strings.SplitN(msg, ": ", 3)
	switch len(parts) {
	case 3:
		return parts[1], parts[2]
	case 2:
		return parts[1], ""
	}
	return "", msg
}

func containsAnyLower(message string, markers []string) bool {
	lower := strings.ToLower(message)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func itoa(value int) string { return strconv.Itoa(value) }
