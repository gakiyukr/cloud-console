// OCI 建機選項與 LaunchInstance。
package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gakiyukr/cloud-console/internal/providers/oci"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func (s *Server) handleOCICreateOptions(w http.ResponseWriter, r *http.Request) {
	account, client, region, compartment, err := s.ociNetworkContext(r.URL.Query().Get("account_id"), r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	options, err := client.ListCreateOptions(r.Context(), region, compartment)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取建機選項失敗: "+err.Error())
		return
	}
	domains := make([]map[string]string, 0, len(options.AvailabilityDomains))
	for _, name := range options.AvailabilityDomains {
		domains = append(domains, map[string]string{"name": name})
	}
	compartments, _ := client.ListCompartments(r.Context(), region, account.TenancyOCID)
	if compartments == nil {
		compartments = []oci.CompartmentOption{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"availabilityDomains": domains, "shapes": options.Shapes,
		"networks": options.Networks, "compartments": compartments,
		"compartmentOcid": compartment, "region": region, "accountId": account.ID,
	})
}

func (s *Server) handleOCICreateImages(w http.ResponseWriter, r *http.Request) {
	shape := strings.TrimSpace(r.URL.Query().Get("shape"))
	if shape == "" {
		writeError(w, http.StatusBadRequest, "請提供 shape")
		return
	}
	_, client, region, compartment, err := s.ociNetworkContext(r.URL.Query().Get("account_id"), r.URL.Query().Get("region"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	images, err := client.ListCreateImages(r.Context(), region, compartment, shape)
	if err != nil {
		writeError(w, http.StatusBadGateway, "讀取映像失敗: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": images})
}

func (s *Server) handleOCICreateInstance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID          int64   `json:"accountId"`
		Region             string  `json:"region"`
		DisplayName        string  `json:"displayName"`
		AvailabilityDomain string  `json:"availabilityDomain"`
		CompartmentID      string  `json:"compartmentId"`
		Shape              string  `json:"shape"`
		ImageOcid          string  `json:"imageOcid"`
		SubnetOcid         string  `json:"subnetOcid"`
		SSHPublicKey       string  `json:"sshPublicKey"`
		SSHKeyID           int64   `json:"sshKeyId"`
		BootVolumeSizeGB   int     `json:"bootVolumeSizeInGBs"`
		AssignPublicIP     *bool   `json:"assignPublicIp"`
		IPv6               bool    `json:"ipv6"`
		OCPUs              float32 `json:"ocpus"`
		MemoryInGBs        float32 `json:"memoryInGBs"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "請求內容無效。")
		return
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" || len(displayName) > 255 {
		writeError(w, http.StatusBadRequest, "名稱必須為 1 至 255 個字元")
		return
	}
	if strings.TrimSpace(body.AvailabilityDomain) == "" || !ocidOK(body.ImageOcid) || !ocidOK(body.SubnetOcid) || strings.TrimSpace(body.Shape) == "" {
		writeError(w, http.StatusBadRequest, "AD／Shape／映像／子網為必填且格式需正確")
		return
	}
	bootSize := body.BootVolumeSizeGB
	if bootSize == 0 {
		bootSize = 50
	}
	if bootSize < 50 || bootSize > 200 {
		writeError(w, http.StatusBadRequest, "開機磁碟大小須為 50–200 GB")
		return
	}
	sshKey := strings.TrimSpace(body.SSHPublicKey)
	if sshKey == "" && body.SSHKeyID > 0 {
		key, err := store.GetSSHPublicKey(s.deps.DB, body.SSHKeyID)
		if err != nil || key == nil {
			writeError(w, http.StatusBadRequest, "找不到指定的 SSH 公鑰。")
			return
		}
		sshKey = key.PublicKey
	}
	if !validSSHPublicKey(sshKey) {
		writeError(w, http.StatusBadRequest, "SSH 公鑰格式無效（需為 OpenSSH 格式）。")
		return
	}
	accountPtr := body.AccountID
	account, client, region, err := s.resolveOCIContext(&accountPtr, "", strings.TrimSpace(body.Region))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	compartment := strings.TrimSpace(body.CompartmentID)
	if compartment == "" {
		compartment = ociCompartment(account)
	}
	input := oci.LaunchInput{
		AvailabilityDomain: strings.TrimSpace(body.AvailabilityDomain), CompartmentID: compartment,
		DisplayName: displayName, Shape: strings.TrimSpace(body.Shape), ImageID: body.ImageOcid,
		SubnetID: body.SubnetOcid, SSHPublicKey: sshKey, BootVolumeSizeInGBs: int64(bootSize),
		AssignPublicIP: body.AssignPublicIP == nil || *body.AssignPublicIP,
	}
	if strings.HasSuffix(input.Shape, ".Flex") {
		ocpus, memory := body.OCPUs, body.MemoryInGBs
		if ocpus == 0 {
			ocpus = 1
		}
		if memory == 0 {
			memory = 6
		}
		input.OCPUs, input.MemoryInGBs = &ocpus, &memory
	}
	instance, err := client.LaunchInstance(r.Context(), region, input)
	if err != nil {
		detail := err.Error()
		_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
			Action: "create-instance", OCIAccountID: &account.ID, Region: &region, Status: "failure", Detail: &detail,
		})
		writeError(w, http.StatusBadGateway, "建立執行個體失敗: "+err.Error())
		return
	}
	ipv6Warning := ""
	if body.IPv6 {
		if _, err := client.EnableInstanceIPv6(r.Context(), region, compartment, instance.ID); err != nil {
			ipv6Warning = "執行個體已建立，但 IPv6 開通失敗：" + err.Error()
		}
	}
	raw, _ := json.Marshal(map[string]any{"instance_id": instance.ID, "shape": instance.Shape, "region": region})
	detail := string(raw)
	_ = store.InsertOperationLog(s.deps.DB, store.OperationLog{
		Action: "create-instance", OCIAccountID: &account.ID, Region: &region,
		InstanceID: &instance.ID, DisplayName: &displayName, Status: "success", Detail: &detail,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "instance": instance, "instanceId": instance.ID,
		"lifecycleState": instance.LifecycleState, "region": region,
		"ipv6Warning": nilIfEmpty(ipv6Warning),
		"message":     "執行個體建立中（PROVISIONING），請稍後重新整理確認。",
	})
}
