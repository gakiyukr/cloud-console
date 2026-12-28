package aliyun

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordedRequest 記錄假伺服器收到的請求，供斷言端點/版本/參數。
type recordedRequest struct {
	Host    string
	Version string
	Action  string
	Params  map[string]string // query + body（供 RPC handler 檢查）
	Query   map[string]string // 僅 URL query
	Body    map[string]string // 僅 POST body
}

// fakeCloud 是依 Host 前綴分流的阿里雲假伺服器；handler 可依 action 動態回應。
type fakeCloud struct {
	mu       sync.Mutex
	requests []recordedRequest
	handler  func(req recordedRequest) (status int, body string)
}

func newFakeCloud(t *testing.T, handler func(req recordedRequest) (int, string)) *fakeCloud {
	t.Helper()
	cloud := &fakeCloud{handler: handler}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := recordedRequest{Host: r.Host, Version: r.URL.Query().Get("Version"), Action: r.URL.Query().Get("Action"), Params: map[string]string{}}
		req.Body = map[string]string{}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			values, _ := url.ParseQuery(string(raw))
			for key, vals := range values {
				if len(vals) > 0 {
					req.Body[key] = vals[0]
				}
			}
		}
		req.Params = map[string]string{}
		for key, values := range r.URL.Query() {
			if len(values) > 0 {
				req.Params[key] = values[0]
			}
		}
		for key, val := range req.Body {
			req.Params[key] = val
		}
		req.Query = map[string]string{}
		for key, values := range r.URL.Query() {
			if len(values) > 0 {
				req.Query[key] = values[0]
			}
		}
		cloud.mu.Lock()
		cloud.requests = append(cloud.requests, req)
		cloud.mu.Unlock()
		status, body := cloud.handler(req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	// 工廠鉤子：把請求導向假伺服器，並以 Host header 保留原服務網域供分流。
	oldFactory := newAccountClient
	newAccountClient = func(ak, sk, domain, version string) *Client {
		client := New(ak, sk, strings.TrimPrefix(server.URL, "http://"), version)
		client.Scheme = "http"
		client.HTTP = &http.Client{Transport: hostTransport{base: server.Client().Transport, host: domain}}
		return client
	}
	t.Cleanup(func() { newAccountClient = oldFactory })
	return cloud
}

// hostTransport 覆寫 Host header，讓假伺服器能依原網域（ecs.<region>.aliyuncs.com 等）分流。
type hostTransport struct {
	base http.RoundTripper
	host string
}

func (t hostTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	request.Host = t.host
	return t.base.RoundTrip(request)
}

func (f *fakeCloud) actions(prefix string) []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []recordedRequest{}
	for _, req := range f.requests {
		if strings.HasPrefix(req.Host, prefix) {
			out = append(out, req)
		}
	}
	return out
}

func noSleep(account *Account) { account.sleep = func(time.Duration) {} }

func jsonBody(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestAccountCDT(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "GetCdtServiceStatus":
			return 200, `{"Enabled": true}`
		case "GetCdtCbServiceStatus":
			return 200, `{"Enabled": false}`
		case "ListCdtInternetTraffic":
			return 200, `{"TrafficDetails": [
				{"BusinessRegionId": "cn-shanghai", "Traffic": 1073741824,
				 "ProductTrafficDetails": "[{\"Product\":\"ecs\",\"Traffic\":536870912}]"},
				{"BusinessRegionId": "cn-shanghai", "Traffic": 1024},
				{"BusinessRegionId": "ap-southeast-1", "Traffic": 2147483648,
				 "ProductTrafficDetails": [{"Product": "eip", "Traffic": 2147483648}]}]}`
		case "OpenCdtService":
			return 200, `{"OrderId": 123456}`
		}
		return 400, `{"Code": "InvalidAction", "Message": "unexpected"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	status := account.GetCDTServiceStatus()
	if !status.Known || !status.Enabled || status.CrossBorder == nil || *status.CrossBorder {
		t.Fatalf("CDT 狀態解析錯誤: %+v", status)
	}
	if cdtCalls := cloud.actions("cdt."); len(cdtCalls) != 2 || cdtCalls[0].Version != cdtVersion {
		t.Fatalf("CDT 呼叫不符: %+v", cdtCalls)
	}

	breakdown, err := account.ListCDTTrafficBreakdown()
	if err != nil {
		t.Fatal(err)
	}
	if len(breakdown) != 2 {
		t.Fatalf("應有 2 個地域: %+v", breakdown)
	}
	shanghai := breakdown[0]
	if shanghai.Region != "cn-shanghai" || shanghai.Bytes != 1073742848 || len(shanghai.Products) != 1 || shanghai.Products[0].Bytes != 536870912 {
		t.Fatalf("上海拆解錯誤: %+v", shanghai)
	}
	if breakdown[1].Region != "ap-southeast-1" || len(breakdown[1].Products) != 1 {
		t.Fatalf("新加坡拆解錯誤: %+v", breakdown[1])
	}

	orderID, err := account.OpenCDTService()
	if err != nil || orderID != "123456" {
		t.Fatalf("開通 CDT 失敗: %q %v", orderID, err)
	}
}

func TestAccountCDTStatusUnknownShape(t *testing.T) {
	newFakeCloud(t, func(req recordedRequest) (int, string) {
		if req.Action == "GetCdtServiceStatus" {
			return 200, `{"Enabled": "yes"}`
		}
		return 500, `{"Code": "InternalError", "Message": "boom"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)
	status := account.GetCDTServiceStatus()
	// Enabled 非布林必須視為「待複核」，不可誤判成未開通；跨境查詢失敗應被忽略。
	if status.Known || status.Enabled || status.CrossBorder != nil {
		t.Fatalf("非預期形狀應為待複核: %+v", status)
	}
}

func TestAccountListInstances(t *testing.T) {
	newFakeCloud(t, func(req recordedRequest) (int, string) {
		if req.Action != "DescribeInstances" || req.Params["AdditionalAttributes.1"] != "NETWORK_PRIMARY_ENI_IP" {
			return 400, `{"Code": "InvalidParameter"}`
		}
		if req.Params["PageNumber"] != "1" || req.Params["PageSize"] != "100" {
			return 400, `{"Code": "InvalidParameter", "Message": "unexpected page"}`
		}
		// 不足一頁即結束，不應再翻第二頁。
		return 200, jsonBody(map[string]any{"TotalCount": 4, "Instances": map[string]any{"Instance": []any{
			map[string]any{"InstanceId": "i-plain", "Status": "Running", "InstanceChargeType": "PostPaid",
				"InternetChargeType": "PayByTraffic", "InternetMaxBandwidthOut": 100,
				"PublicIpAddress": map[string]any{"IpAddress": []any{"203.0.113.7"}}},
			map[string]any{"InstanceId": "i-eip", "Status": "Stopped", "StoppedMode": "KeepCharging",
				"InternetChargeType": "PayByBandwidth", "InternetMaxBandwidthOut": 5,
				"EipAddress": map[string]any{"AllocationId": "eip-1", "IpAddress": "198.51.100.9", "InternetChargeType": "PayByTraffic"},
				"NetworkInterfaces": map[string]any{"NetworkInterface": []any{map[string]any{
					"Type": "Primary", "Ipv6Sets": map[string]any{"Ipv6Set": []any{map[string]any{"Ipv6Address": "2001:db8::1"}}}}}}},
			map[string]any{"InstanceId": "i-spot", "Status": "Stopped", "SpotStrategy": "SpotAsPriceGo"},
			map[string]any{"InstanceId": "i-array-ip", "PublicIpAddress": []any{"192.0.2.4"}},
		}}})
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)
	instances, err := account.ListInstances("cn-hangzhou")
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 4 || instances[0].Region != "cn-hangzhou" {
		t.Fatalf("實例清單不符: %+v", instances)
	}
	if instances[0].PublicIP != "203.0.113.7" || instances[0].BandwidthMbps != 100 {
		t.Fatalf("一般實例解析錯誤: %+v", instances[0])
	}
	eip := instances[1]
	// 綁定獨立 EIP 時，計費方式與公網 IP 都以 EIP 的為準。
	if eip.InternetChargeType != "PayByTraffic" || eip.PublicIP != "198.51.100.9" || eip.EIPAllocationID != "eip-1" || eip.StoppedMode != "KeepCharging" {
		t.Fatalf("EIP 覆蓋解析錯誤: %+v", eip)
	}
	if len(eip.IPv6) != 1 || eip.IPv6[0] != "2001:db8::1" {
		t.Fatalf("主網卡 IPv6 解析錯誤: %+v", eip.IPv6)
	}
	if instances[2].SpotStrategy != "SpotAsPriceGo" {
		t.Fatalf("Spot 解析錯誤: %+v", instances[2])
	}
	// PublicIpAddress 也可能是純陣列形式。
	if instances[3].PublicIP != "192.0.2.4" {
		t.Fatalf("陣列形式公網 IP 解析錯誤: %+v", instances[3])
	}
}

func TestAccountOrphanResources(t *testing.T) {
	newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "DescribeEipAddresses":
			return 200, jsonBody(map[string]any{"TotalCount": 2, "EipAddresses": map[string]any{"EipAddress": []any{
				map[string]any{"AllocationId": "eip-idle", "IpAddress": "203.0.113.1", "Status": "Available", "DeletionProtection": false},
				map[string]any{"AllocationId": "eip-bound", "IpAddress": "203.0.113.2", "Status": "InUse", "AssociatedInstanceId": "i-1"},
			}}})
		case "DescribeDisks":
			if req.Params["Status"] != "Available" {
				return 400, `{"Code": "InvalidParameter"}`
			}
			return 200, jsonBody(map[string]any{"Disks": map[string]any{"Disk": []any{
				map[string]any{"DiskId": "d-loose", "Status": "Available", "Size": 40, "Portable": true},
				map[string]any{"DiskId": "d-sys", "Status": "InUse", "InstanceId": "i-1", "Type": "system", "Size": 20},
			}}})
		case "DescribeSnapshots":
			return 200, jsonBody(map[string]any{"Snapshots": map[string]any{"Snapshot": []any{
				map[string]any{"SnapshotId": "s-orphan", "Status": "accomplished", "Usage": "none", "SourceDiskSize": 40},
				map[string]any{"SnapshotId": "s-image", "Status": "accomplished", "Usage": "image_disk", "SourceDiskSize": 20},
			}}})
		}
		return 400, `{"Code": "InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	eips, err := account.ListEIPs("cn-hangzhou", "Available")
	if err != nil || len(eips) != 2 || !eips[0].IsIdle() || eips[1].IsIdle() {
		t.Fatalf("閒置 EIP 判定錯誤: %+v %v", eips, err)
	}
	disks, err := account.ListDisks("cn-hangzhou", "Available")
	if err != nil || len(disks) != 2 || !disks[0].IsUnattached() || disks[1].IsUnattached() || disks[0].SizeGB != 40 {
		t.Fatalf("未掛載雲碟判定錯誤: %+v %v", disks, err)
	}
	snapshots, err := account.ListSnapshots("cn-hangzhou", "accomplished")
	if err != nil || len(snapshots) != 2 || !snapshots[0].IsOrphan() || snapshots[1].IsOrphan() {
		t.Fatalf("孤兒快照判定錯誤: %+v %v", snapshots, err)
	}
}

func TestAccountCMSOutbound(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		if !strings.HasPrefix(req.Host, "metrics.") || req.Params["Namespace"] != "acs_ecs_dashboard" {
			return 400, `{"Code": "InvalidParameter"}`
		}
		points := `[{"instanceId":"i-1","timestamp":1700000000000,"Average":5000000},{"instanceId":"i-1","timestamp":1700000060000,"Average":8000000}]`
		return 200, jsonBody(map[string]any{"Datapoints": points})
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)
	now := time.Unix(1_700_000_100, 0)
	rates, err := account.InstancesOutboundMbps("cn-hangzhou", []CMSTarget{{InstanceID: "i-1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	// 取最新時間點；bit/s → Mbps。
	if rates["i-1"] != 8 {
		t.Fatalf("出向速率解析錯誤: %+v", rates)
	}
	calls := cloud.actions("metrics.")
	if len(calls) != 1 || calls[0].Action != "DescribeMetricLast" || calls[0].Version != cmsVersion {
		t.Fatalf("CMS 呼叫不符: %+v", calls)
	}
}

func TestAccountCMSVersionFallback(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		if req.Version != "2019-01-01" {
			return 400, `{"Code": "InvalidVersion", "Message": "Specified parameter Version is not valid."}`
		}
		return 200, `{"Datapoints": "[{\"instanceId\":\"i-1\",\"timestamp\":1,\"Average\":1000000}]"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)
	rates, err := account.InstancesOutboundMbps("cn-hangzhou", []CMSTarget{{InstanceID: "i-1"}}, time.Now())
	if err != nil || rates["i-1"] != 1 {
		t.Fatalf("版本退備失敗: %+v %v", rates, err)
	}
	calls := cloud.actions("metrics.")
	if len(calls) != 2 {
		t.Fatalf("應先試官方版本再退備援版本: %+v", calls)
	}
}

func TestAccountBilling(t *testing.T) {
	newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "QueryAccountBalance":
			return 200, `{"Success": true, "Data": {"AvailableAmount": "12.5", "Currency": "USD"}}`
		case "QueryBillOverview":
			if req.Params["BillingCycle"] != "2026-12" {
				return 400, `{"Code": "InvalidParameter"}`
			}
			return 200, `{"Success": true, "Data": {"Currency": "USD", "Items": {"Item": [
				{"ProductCode": "ecs", "ProductName": "Elastic Compute Service", "PretaxAmount": 0.4321, "Currency": "USD", "RoundDownDiscount": 0.01},
				{"ProductCode": "cdt", "ProductName": "Cloud Data Transfer", "PretaxAmount": 0, "Currency": "USD"}]}}}`
		case "QueryCashCoupons":
			return 200, `{"Success": true, "Data": {"CashCoupon": [{"CashCouponId": "c1", "NominalValue": 100, "Balance": 30, "ExpiryTime": "2027-01-01T00:00:00Z"}]}}`
		case "QueryResourcePackageInstances":
			return 200, `{"Success": true, "Data": {"Total": 1, "Instances": {"Instance": [{"InstanceId": "p1", "PackageType": "Flow", "TotalAmount": 1024, "RemainingAmount": 512, "ExpiryTime": "2027-02-01T00:00:00Z"}]}}}`
		}
		return 400, `{"Code": "InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteInternational)
	noSleep(account)

	balance, err := account.QueryAccountBalance()
	if err != nil || balance.Amount != 12.5 || balance.Currency != "USD" {
		t.Fatalf("餘額解析錯誤: %+v %v", balance, err)
	}
	overview, err := account.QueryBillOverview("2026-12")
	if err != nil || overview.Total != 0.4321 || len(overview.Items) != 2 || overview.RoundDownDiscount != 0.01 {
		t.Fatalf("帳單總覽解析錯誤: %+v %v", overview, err)
	}
	coupons, err := account.QueryCashCoupons()
	if err != nil || len(coupons) != 1 || coupons[0].Balance != 30 {
		t.Fatalf("代金券解析錯誤: %+v %v", coupons, err)
	}
	packages, err := account.QueryResourcePackageInstances()
	if err != nil || len(packages) != 1 || packages[0].Remaining != 512 {
		t.Fatalf("資源包解析錯誤: %+v %v", packages, err)
	}
	// 國際站必須打國際站費用中心端點。
	bss := account.bss()
	if bss.domain != "business.ap-southeast-1.aliyuncs.com" || bss.version != bssVersion {
		t.Fatalf("國際站 BSS 端點錯誤: %+v", bss)
	}
}

func TestAccountBillOverviewRejectsMixedCurrency(t *testing.T) {
	newFakeCloud(t, func(req recordedRequest) (int, string) {
		return 200, `{"Success": true, "Data": {"Items": {"Item": [
			{"ProductCode": "ecs", "PretaxAmount": 1, "Currency": "USD"},
			{"ProductCode": "oss", "PretaxAmount": 2, "Currency": "CNY"}]}}}`
	})
	account := NewAccount("ak", "sk", SiteInternational)
	noSleep(account)
	if _, err := account.QueryBillOverview("2026-12"); err == nil || !strings.Contains(err.Error(), "多種幣別") {
		t.Fatalf("多幣別應報錯而非直接合計: %v", err)
	}
}

func TestAccountRetryPolicy(t *testing.T) {
	describeCalls := 0
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "DescribeRegions":
			describeCalls++
			if describeCalls == 1 {
				return 500, `{"Code": "ServiceUnavailable", "Message": "throttling"}`
			}
			return 200, `{"Regions": {"Region": [{"RegionId": "cn-hangzhou"}]}}`
		case "RebootInstance":
			return 500, `{"Code": "InternalError", "Message": "boom"}`
		}
		return 400, `{"Code": "InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	regions, err := account.ListRegions()
	if err != nil || len(regions) != 1 || describeCalls != 2 {
		t.Fatalf("唯讀 action 遇 5xx 應重試: regions=%v err=%v calls=%d", regions, err, describeCalls)
	}
	// 寫入 action 不重試：避免重複下單。
	if err := account.RebootInstance("cn-hangzhou", "i-1", false); err == nil {
		t.Fatal("重開失敗應回報錯誤")
	}
	var reboots int
	for _, req := range cloud.requests {
		if req.Action == "RebootInstance" {
			reboots++
		}
	}
	if reboots != 1 {
		t.Fatalf("寫入 action 不應重試，實際呼叫 %d 次", reboots)
	}
}

func TestAccountInstanceOperations(t *testing.T) {
	cloud := newFakeCloud(t, func(req recordedRequest) (int, string) {
		switch req.Action {
		case "StopInstance":
			if req.Params["StoppedMode"] == "StopCharging" {
				return 400, `{"Code": "OperationDenied", "Message": "the InstanceChargeType not support StopCharging"}`
			}
			return 200, `{"RequestId": "r-1"}`
		case "ModifyInstanceNetworkSpec":
			return 200, `{"RequestId": "r-2"}`
		case "DescribeInstanceHistoryEvents":
			return 200, jsonBody(map[string]any{"InstanceSystemEventSet": map[string]any{"InstanceSystemEventType": []any{
				map[string]any{"InstanceId": "i-1", "EventId": "e-1", "EventType": map[string]any{"Name": "SystemMaintenance.Reboot"},
					"EventCycleStatus": map[string]any{"Name": "Scheduled"}, "NotBefore": "2026-12-30T02:00:00Z"},
			}}})
		}
		return 400, `{"Code": "InvalidAction"}`
	})
	account := NewAccount("ak", "sk", SiteChina)
	noSleep(account)

	err := account.StopInstanceWithMode("cn-hangzhou", "i-1", "stopcharging", false)
	var modeErr *StopModeError
	if !errors.As(err, &modeErr) || !modeErr.Unsupported || !errors.Is(err, ErrStopModeUnsupported) {
		t.Fatalf("StopCharging 被拒應回不支援錯誤: %v", err)
	}
	if err := account.StopInstanceWithMode("cn-hangzhou", "i-1", "KeepCharging", true); err != nil {
		t.Fatalf("KeepCharging 關機應成功: %v", err)
	}
	for _, req := range cloud.actions("ecs.") {
		if req.Action == "StopInstance" && req.Params["StoppedMode"] == "KeepCharging" && req.Params["ForceStop"] != "true" {
			t.Fatalf("ForceStop 應隨參數送出: %+v", req)
		}
	}
	if err := account.StopInstanceWithMode("cn-hangzhou", "i-1", "", false); err == nil {
		t.Fatal("空停機模式應被拒絕")
	}
	if err := account.ModifyBandwidth("cn-hangzhou", "i-1", 0); err == nil {
		t.Fatal("頻寬 0 會中斷網路，應被拒絕")
	}
	if err := account.ModifyBandwidth("cn-hangzhou", "i-1", 200); err == nil {
		t.Fatal("按量實例頻寬上限 100")
	}
	if err := account.ModifyBandwidth("cn-hangzhou", "i-1", 10); err != nil {
		t.Fatalf("調整頻寬失敗: %v", err)
	}
	events, err := account.ListInstanceHistoryEvents("cn-hangzhou")
	if err != nil || len(events) != 1 || events[0].Type != "SystemMaintenance.Reboot" || events[0].CycleStatus != "Scheduled" {
		t.Fatalf("系統事件解析錯誤: %+v %v", events, err)
	}
}

func TestIsSiteMismatch(t *testing.T) {
	if !IsSiteMismatch(errors.New("HTTP 400: authSiteFail: not in this site")) {
		t.Fatal("authSiteFail 應判定為站點不符")
	}
	if IsSiteMismatch(errors.New("HTTP 400: InvalidAccessKeyId: bad key")) {
		t.Fatal("一般錯誤不應判定為站點不符")
	}
}
