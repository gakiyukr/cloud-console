package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

var ociActionSpecs = map[string]struct {
	Label     string
	OCIAction string
	Targets   []string
}{
	"start":        {"啟動執行個體", "START", []string{"RUNNING"}},
	"stop":         {"關機（優雅）", "SOFTSTOP", []string{"STOPPED"}},
	"force-stop":   {"關機（強制）", "STOP", []string{"STOPPED"}},
	"reboot":       {"重啟（優雅）", "SOFTRESET", []string{"RUNNING"}},
	"force-reboot": {"重啟（強制）", "RESET", []string{"RUNNING"}},
}

func (s *Server) handleInstancesList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	accountPtr, err := parseOptionalID(query.Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "account_id 參數無效")
		return
	}
	account, client, err := s.ociFor(accountPtr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	region := strings.TrimSpace(query.Get("region"))
	force := query.Get("refresh") == "1"
	if !force {
		cached, cachedAt, err := store.ListOCICache(s.deps.DB, account.ID, region)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "讀取 OCI 快取失敗")
			return
		}
		needsNetworkSync := false
		if cachedAt != "" && len(cached) > 0 {
			needsNetworkSync = true
			for _, item := range cached {
				if item.PublicIP != nil {
					needsNetworkSync = false
					break
				}
			}
		}
		if cachedAt != "" && !needsNetworkSync {
			writeJSON(w, http.StatusOK, map[string]any{
				"instances": s.withOCIAliases(attachOCIEmptyAliases(cached)), "nextPage": nil,
				"region": regionOr(region, account.Region), "cached": true, "cachedAt": cachedAt,
			})
			return
		}
	}
	instances, cachedAt, err := s.syncOCIInstances(r.Context(), account, client, region)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instances": s.withOCIAliases(attachOCIEmptyAliases(instances)), "nextPage": nil,
		"region": regionOr(region, account.Region), "cached": false, "cachedAt": cachedAt,
	})
}

func (s *Server) syncOCIInstances(ctx context.Context, account *store.OCIAccount, client OCIClient, regionFilter string) ([]store.OCIInstance, string, error) {
	var regions []oci.Region
	if regionFilter != "" {
		regions = []oci.Region{{Name: regionFilter, Status: "READY"}}
	} else {
		listed, err := client.ListRegions(ctx)
		if err == nil {
			regions = listed
			_ = store.ReplaceOCIRegions(s.deps.DB, account.ID, toStoreRegions(listed))
		} else {
			regions = []oci.Region{{Name: account.Region, Status: "READY"}}
		}
	}
	compartment := account.CompartmentOCID
	if compartment == "" {
		// OCI 的 root compartment OCID 等於 tenancy OCID；舊資料常見空值。
		compartment = account.TenancyOCID
	}
	var out []store.OCIInstance
	var firstErr error
	for _, region := range regions {
		if region.Status != "" && !strings.EqualFold(region.Status, "READY") {
			continue
		}
		instances, err := client.ListInstances(ctx, region.Name, compartment)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("區域 %s 查詢失敗: %w", region.Name, err)
			}
			continue
		}
		cached := make([]store.OCIInstance, 0, len(instances))
		networks, _ := client.ListInstanceNetworks(ctx, region.Name, compartment)
		for _, inst := range instances {
			item := store.OCIInstance{
				ID: inst.ID, AccountID: account.ID, Region: region.Name, DisplayName: inst.DisplayName,
				LifecycleState: inst.LifecycleState, Shape: inst.Shape, AvailabilityDomain: inst.AvailabilityDomain,
				TimeCreated: strPtrOrNil(inst.TimeCreated),
			}
			if network, ok := networks[inst.ID]; ok {
				if network.PublicIP != "" {
					item.PublicIP = strPtrOrNil(network.PublicIP)
				}
				if network.IPv6 != "" {
					item.IPv6Address = strPtrOrNil(network.IPv6)
				}
			}
			cached = append(cached, item)
		}
		if err := store.ReplaceOCICache(s.deps.DB, account.ID, region.Name, cached); err != nil {
			return nil, "", err
		}
		out = append(out, cached...)
	}
	if len(out) == 0 && firstErr != nil {
		return nil, "", firstErr
	}
	_, cachedAt, _ := store.ListOCICache(s.deps.DB, account.ID, "")
	return out, cachedAt, nil
}

func (s *Server) handleInstanceGet(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	query := r.URL.Query()
	accountPtr, err := parseOptionalID(query.Get("account_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "account_id 參數無效")
		return
	}
	region := strings.TrimSpace(query.Get("region"))
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, region)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = account
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 OCI 實例失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance": map[string]any{
			"id": instance.ID, "displayName": instance.DisplayName, "lifecycleState": instance.LifecycleState,
			"shape": instance.Shape, "availabilityDomain": instance.AvailabilityDomain,
		},
		"region": region,
	})
}

func (s *Server) handleInstanceAction(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		Action    string `json:"action"`
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效")
		return
	}
	spec, ok := ociActionSpecs[body.Action]
	if !ok {
		writeError(w, http.StatusBadRequest, "action 參數無效")
		return
	}
	accountPtr, err := parseOptionalID(fmt.Sprint(body.AccountID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "account_id 參數無效")
		return
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	instance, err := client.GetInstance(r.Context(), region, instanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取 OCI 實例失敗: "+err.Error())
		return
	}
	if instance.LifecycleState == "TERMINATED" || instance.LifecycleState == "TERMINATING" {
		writeError(w, http.StatusConflict, "此執行個體已終止，無法執行電源操作。")
		return
	}
	if err := client.Action(r.Context(), region, instanceID, body.Action); err != nil {
		s.logOCIFailure(account, instanceID, instance.DisplayName, body.Action, err)
		writeError(w, http.StatusBadGateway, "OCI 電源操作失敗: "+err.Error())
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: body.Action, OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: strPtrOrNil(instance.DisplayName), Status: "success",
		Detail: strPtr(fmt.Sprintf(`{"oci_action":%q,"previous_state":%q,"region":%q}`, spec.OCIAction, instance.LifecycleState, region)),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "message": spec.Label + "已送出，等待狀態更新。",
		"ociAction": spec.OCIAction, "targetStates": spec.Targets, "displayName": instance.DisplayName,
	})
}

func (s *Server) handleInstanceDelete(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("id")
	if !strings.HasPrefix(instanceID, "ocid1.") {
		writeError(w, http.StatusBadRequest, "執行個體 OCID 格式無效")
		return
	}
	var body struct {
		AccountID any    `json:"accountId"`
		Region    string `json:"region"`
	}
	_ = readJSON(r, &body)
	accountPtr, err := parseOptionalID(fmt.Sprint(body.AccountID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "account_id 參數無效")
		return
	}
	account, client, region, err := s.resolveOCIContext(accountPtr, instanceID, strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.Terminate(r.Context(), region, instanceID); err != nil {
		s.logOCIFailure(account, instanceID, "", "terminate", err)
		writeError(w, http.StatusBadGateway, "終止 OCI 實例失敗: "+err.Error())
		return
	}
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "terminate", OCIAccountID: &account.ID, InstanceID: &instanceID, Status: "success",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// resolveOCIContext 決定帳號與區域：優先使用呼叫端指定，否則用快取反查，最後回退帳號 home region。
func (s *Server) resolveOCIContext(accountPtr *int64, instanceID, region string) (*store.OCIAccount, OCIClient, string, error) {
	var cached *store.OCIInstance
	if accountPtr == nil || *accountPtr == 0 || region == "" {
		cached, _ = store.FindOCIInstance(s.deps.DB, instanceID)
	}
	accountID := int64(0)
	if accountPtr != nil {
		accountID = *accountPtr
	}
	if accountID == 0 && cached != nil {
		accountID = cached.AccountID
	}
	account, client, err := s.ociFor(&accountID)
	if err != nil {
		return nil, nil, "", err
	}
	if region == "" && cached != nil {
		region = cached.Region
	}
	if region == "" {
		region = account.Region
	}
	return account, client, region, nil
}

func (s *Server) logOCIFailure(account *store.OCIAccount, instanceID, displayName, action string, cause error) {
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: action, OCIAccountID: &account.ID, InstanceID: &instanceID,
		DisplayName: strPtrOrNil(displayName), Status: "failure", Detail: strPtr(cause.Error()),
	})
}

func parseOptionalID(raw string) (*int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "<nil>" || raw == "0" {
		return nil, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("ID 無效")
	}
	return &id, nil
}

func attachOCIEmptyAliases(instances []store.OCIInstance) []map[string]any {
	out := make([]map[string]any, 0, len(instances))
	for _, item := range instances {
		out = append(out, map[string]any{
			"id": item.ID, "displayName": item.DisplayName, "lifecycleState": item.LifecycleState,
			"shape": item.Shape, "region": item.Region, "availabilityDomain": item.AvailabilityDomain,
			"timeCreated": item.TimeCreated, "publicIp": item.PublicIP, "ipv6Address": item.IPv6Address,
			"cachedAt": item.CachedAt, "alias": nil, "notes": nil,
		})
	}
	return out
}

func regionOr(region, fallback string) string {
	if region != "" {
		return region
	}
	return fallback
}

func strPtrOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// withOCIAliases 把 instance_aliases 的別名/備註併入列表列。
func (s *Server) withOCIAliases(rows []map[string]any) []map[string]any {
	aliases, err := store.ListInstanceAliases(s.deps.DB)
	if err != nil {
		return rows
	}
	for _, row := range rows {
		id, _ := row["id"].(string)
		if item, ok := aliases[id]; ok {
			row["alias"] = item.Alias
			row["notes"] = item.Notes
		}
	}
	return rows
}
