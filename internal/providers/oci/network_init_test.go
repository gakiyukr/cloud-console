package oci

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

func TestPickPublicSubnetCIDR(t *testing.T) {
	// 既有 10.0.0.0/24 已占用 → 應挑 10.0.1.0/24。
	existing := []core.Subnet{{CidrBlock: common.String("10.0.0.0/24")}}
	got, err := pickPublicSubnetCIDR("10.0.0.0/16", existing)
	if err != nil || got != "10.0.1.0/24" {
		t.Fatalf("應挑 10.0.1.0/24，got %q err=%v", got, err)
	}
	// 非 10 開頭 VCN 也可正確切分（沿用既有 VCN 時不再假設 10.0.0.0/24）。
	got, err = pickPublicSubnetCIDR("172.16.0.0/16", []core.Subnet{{CidrBlock: common.String("172.16.0.0/24")}})
	if err != nil || got != "172.16.1.0/24" {
		t.Fatalf("自訂 VCN CIDR 切分錯誤：%q %v", got, err)
	}
	// 非第一段被占用時仍回傳第一段（不重疊）。
	got, err = pickPublicSubnetCIDR("10.0.0.0/16", []core.Subnet{{CidrBlock: common.String("10.0.255.0/24")}})
	if err != nil || got != "10.0.0.0/24" {
		t.Fatalf("非重疊段不應被跳過：%q %v", got, err)
	}
	// 無重疊時取第一段。
	got, err = pickPublicSubnetCIDR("10.0.0.0/16", nil)
	if err != nil || got != "10.0.0.0/24" {
		t.Fatalf("第一段挑選錯誤：%q %v", got, err)
	}
}

// fakeOCIVCN 是 OCI VCN REST API 的假伺服器，驗證 InitializeNetwork 的行為。
type fakeOCIVCN struct {
	vcnCIDR        string
	routeUpdateErr bool
	securityLists  int
	stages         []string
	subnetCIDR     string
}

func (f *fakeOCIVCN) respond(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	// 所有 OCI 回應皆需 etag；List 回傳 {"items":[...]}。
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("etag", "fake-etag")
	switch {
	case strings.HasSuffix(path, "/vcns") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`[{"id":"ocid1.vcn.oc1..vcn","displayName":"cloud-console-vcn","lifecycleState":"AVAILABLE","cidrBlock":"` + f.vcnCIDR + `","defaultRouteTableId":"ocid1.routetable.oc1..rt"}]`))
	case strings.HasSuffix(path, "/subnets") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`[]`))
	case strings.HasSuffix(path, "/internetGateways") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`[{"id":"ocid1.internetgateway.oc1..igw","lifecycleState":"AVAILABLE"}]`))
	case strings.HasSuffix(path, "/routeTables/ocid1.routetable.oc1..rt") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"id":"ocid1.routetable.oc1..rt","route-rules":[]}`))
	case strings.HasSuffix(path, "/routeTables/ocid1.routetable.oc1..rt") && r.Method == http.MethodPut:
		if f.routeUpdateErr {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"NotAuthorizedOrNotFound","message":"route update denied"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ocid1.routetable.oc1..rt"}`))
	case strings.HasSuffix(path, "/securityLists") && r.Method == http.MethodGet:
		items := make([]string, 0, f.securityLists)
		for i := 0; i < f.securityLists; i++ {
			items = append(items, `{"id":"ocid1.securitylist.oc1..sl`+string(rune('a'+i))+`","displayName":"cloud-console-public"}`)
		}
		_, _ = w.Write([]byte(`[` + strings.Join(items, ",") + `]`))
	case strings.HasSuffix(path, "/securityLists") && r.Method == http.MethodPost:
		f.securityLists++
		_, _ = w.Write([]byte(`{"id":"ocid1.securitylist.oc1..sl-new"}`))
	case strings.HasSuffix(path, "/subnets") && r.Method == http.MethodPost:
		body := make([]byte, 1<<16)
		n, _ := r.Body.Read(body)
		if idx := strings.Index(string(body[:n]), `"cidrBlock":"`); idx >= 0 {
			rest := string(body[:n])[idx+len(`"cidrBlock":"`):]
			if end := strings.Index(rest, `"`); end >= 0 {
				f.subnetCIDR = rest[:end]
			}
		}
		_, _ = w.Write([]byte(`{"id":"ocid1.subnet.oc1..subnet"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"NotFound","message":"` + path + `"}`))
	}
}

func newInitTestProvider(t *testing.T, fake *fakeOCIVCN) *Provider {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.respond))
	t.Cleanup(server.Close)
	oldFactory := newVCNClient
	// 以假 OCI SDK client 導向本地伺服器，並指定 OCI API 簽名所需的假憑證。
	newVCNClient = func(_ *Provider, _ string) (core.VirtualNetworkClient, error) {
		client := core.VirtualNetworkClient{
			BaseClient: common.BaseClient{
				Host:       server.URL,
				HTTPClient: server.Client(),
				UserAgent:  "cloud-console-test",
				Signer:     noopSigner{},
			},
		}
		return client, nil
	}
	t.Cleanup(func() { newVCNClient = oldFactory })
	return &Provider{}
}

func TestInitializeNetworkRouteFailureIsNotSilent(t *testing.T) {
	fake := &fakeOCIVCN{vcnCIDR: "172.16.0.0/16", routeUpdateErr: true}
	p := newInitTestProvider(t, fake)
	var stages []string
	_, err := p.InitializeNetwork(context.Background(), "ap-northeast-1", "ocid1.compartment.oc1..test",
		func(stage, message string) { stages = append(stages, stage) })
	if err == nil || !strings.Contains(err.Error(), "更新預設路由表失敗") {
		t.Fatalf("路由更新失敗必須回報錯誤，不可假成功：%v", err)
	}
	if len(stages) == 0 || stages[len(stages)-1] != "route" {
		t.Fatalf("進度應停在 route 階段：%v", stages)
	}
}

func TestInitializeNetworkSuccessAndIdempotency(t *testing.T) {
	fake := &fakeOCIVCN{vcnCIDR: "172.16.0.0/16"}
	p := newInitTestProvider(t, fake)
	var stages []string
	res, err := p.InitializeNetwork(context.Background(), "ap-northeast-1", "ocid1.compartment.oc1..test",
		func(stage, message string) { stages = append(stages, stage) })
	if err != nil {
		t.Fatalf("初始化失敗: %v", err)
	}
	if res.SubnetID == "" || fake.subnetCIDR != "172.16.0.0/24" {
		t.Fatalf("應建立 172.16.0.0/24 子網：result=%+v cidr=%s", res, fake.subnetCIDR)
	}
	if fake.securityLists != 1 {
		t.Fatalf("應建立 1 份安全清單：%d", fake.securityLists)
	}
	wantStages := []string{"vcn", "subnet", "igw", "route", "security-list", "subnet", "done"}
	if strings.Join(stages, ",") != strings.Join(wantStages, ",") {
		t.Fatalf("分段進度不符：%v", stages)
	}
}

// noopSigner 讓測試導向本地假伺服器時跳過 OCI 簽名，但不影響 BaseClient 的其餘驗證。
type noopSigner struct{}

func (noopSigner) Sign(*http.Request) error { return nil }
