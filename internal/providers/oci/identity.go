// OCI IAM 與租戶管理：Identity API 與 Identity Domains（SCIM）。
package oci

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/oracle/oci-go-sdk/v65/identitydomains"
	"github.com/oracle/oci-go-sdk/v65/ospgateway"
)

type Tenancy struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	HomeRegionKey string `json:"homeRegionKey"`
}

type IAMUser struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Email          string `json:"email"`
	Description    string `json:"description"`
	State          string `json:"state"`
	IsMFAActivated bool   `json:"isMfaActivated"`
	TimeCreated    string `json:"timeCreated"`
	LastLogin      string `json:"lastLogin"`
	AdminGroupID   string `json:"adminGroupId,omitempty"`
}

type PlanType struct {
	PlanType    string `json:"planType"`
	AccountType string `json:"accountType"`
}

type IAMSettings struct {
	PasswordExpiresAfter *int     `json:"passwordExpiresAfter"`
	Recipients           []string `json:"recipients"`
	DomainURL            string   `json:"domainUrl"`
}

func (p *Provider) GetTenancy(ctx context.Context, region string) (*Tenancy, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	response, err := client.GetTenancy(ctx, identity.GetTenancyRequest{TenancyId: common.String(p.creds.TenancyOCID)})
	if err != nil {
		return nil, err
	}
	return &Tenancy{
		ID:            strValue(response.Id),
		Name:          strValue(response.Name),
		Description:   strValue(response.Description),
		HomeRegionKey: strValue(response.HomeRegionKey),
	}, nil
}

func (p *Provider) ListIAMUsers(ctx context.Context, region string) ([]IAMUser, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	users := []IAMUser{}
	var page *string
	for i := 0; i < 20; i++ {
		response, err := client.ListUsers(ctx, identity.ListUsersRequest{
			CompartmentId: common.String(p.creds.TenancyOCID),
			Limit:         common.Int(100),
			Page:          page,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range response.Items {
			users = append(users, IAMUser{
				ID:             strValue(item.Id),
				Name:           strValue(item.Name),
				Email:          strValue(item.Email),
				Description:    strValue(item.Description),
				State:          string(item.LifecycleState),
				IsMFAActivated: item.IsMfaActivated != nil && *item.IsMfaActivated,
				TimeCreated:    sdkTimeString(item.TimeCreated),
				LastLogin:      sdkTimeString(item.LastSuccessfulLoginTime),
			})
		}
		page = response.OpcNextPage
		if page == nil {
			break
		}
	}
	return users, nil
}

// CreateIAMUser 建立使用者；admin 為 true 時嘗試加入 Administrators 群組，失敗不影響建立。
func (p *Provider) CreateIAMUser(ctx context.Context, region, name, email, description string, admin bool) (*IAMUser, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	if description == "" {
		description = name
	}
	user, err := client.CreateUser(ctx, identity.CreateUserRequest{
		CreateUserDetails: identity.CreateUserDetails{
			CompartmentId: common.String(p.creds.TenancyOCID),
			Name:          common.String(name),
			Description:   common.String(description),
			Email:         common.String(email),
		},
	})
	if err != nil {
		return nil, err
	}
	out := &IAMUser{
		ID:             strValue(user.Id),
		Name:           strValue(user.Name),
		Email:          strValue(user.Email),
		Description:    strValue(user.Description),
		State:          string(user.LifecycleState),
		IsMFAActivated: user.IsMfaActivated != nil && *user.IsMfaActivated,
		TimeCreated:    sdkTimeString(user.TimeCreated),
	}
	if admin && out.ID != "" {
		groups, err := client.ListGroups(ctx, identity.ListGroupsRequest{
			CompartmentId: common.String(p.creds.TenancyOCID),
			Name:          common.String("Administrators"),
		})
		if err == nil {
			for _, group := range groups.Items {
				if strValue(group.Name) != "Administrators" || strValue(group.Id) == "" {
					continue
				}
				_, err = client.AddUserToGroup(ctx, identity.AddUserToGroupRequest{
					AddUserToGroupDetails: identity.AddUserToGroupDetails{
						UserId:  common.String(out.ID),
						GroupId: group.Id,
					},
				})
				if err == nil {
					out.AdminGroupID = strValue(group.Id)
				}
				break
			}
		}
	}
	return out, nil
}

func (p *Provider) UpdateIAMUser(ctx context.Context, region, userID string, email, description *string) error {
	if email == nil && description == nil {
		return fmt.Errorf("沒有要更新的欄位")
	}
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	details := identity.UpdateUserDetails{}
	if email != nil {
		details.Email = email
	}
	if description != nil {
		details.Description = description
	}
	_, err = client.UpdateUser(ctx, identity.UpdateUserRequest{
		UserId:            common.String(userID),
		UpdateUserDetails: details,
	})
	return err
}

func (p *Provider) DeleteIAMUser(ctx context.Context, region, userID string) error {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return err
	}
	_, err = client.DeleteUser(ctx, identity.DeleteUserRequest{UserId: common.String(userID)})
	return err
}

func (p *Provider) ResetIAMUserPassword(ctx context.Context, region, userID string) (string, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return "", err
	}
	response, err := client.CreateOrResetUIPassword(ctx, identity.CreateOrResetUIPasswordRequest{
		UserId: common.String(userID),
	})
	if err != nil {
		return "", err
	}
	password := strValue(response.UiPassword.Password)
	if password == "" {
		return "", fmt.Errorf("OCI 未回傳新的控制台密碼")
	}
	return password, nil
}

func (p *Provider) ClearIAMUserAPIKeys(ctx context.Context, region, userID string) (int, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return 0, err
	}
	fingerprints := []string{}
	response, err := client.ListApiKeys(ctx, identity.ListApiKeysRequest{UserId: common.String(userID)})
	if err != nil {
		return 0, err
	}
	for _, key := range response.Items {
		if fingerprint := strValue(key.Fingerprint); fingerprint != "" {
			fingerprints = append(fingerprints, fingerprint)
		}
	}
	count := 0
	for _, fingerprint := range fingerprints {
		if _, err := client.DeleteApiKey(ctx, identity.DeleteApiKeyRequest{
			UserId:      common.String(userID),
			Fingerprint: common.String(fingerprint),
		}); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// GetPlanType 以 home region 查詢 OSP Gateway 訂閱；無權限時回錯誤由 handler 轉 409。
func (p *Provider) GetPlanType(ctx context.Context, region string) (*PlanType, error) {
	identityClient, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	subscriptions, err := identityClient.ListRegionSubscriptions(ctx, identity.ListRegionSubscriptionsRequest{
		TenancyId: common.String(p.creds.TenancyOCID),
	})
	if err != nil {
		return nil, err
	}
	home := ""
	for _, item := range subscriptions.Items {
		if item.IsHomeRegion != nil && *item.IsHomeRegion {
			home = strValue(item.RegionName)
			break
		}
	}
	if home == "" {
		return nil, fmt.Errorf("找不到 home region")
	}
	client, err := ospgateway.NewSubscriptionServiceClientWithConfigurationProvider(p.configProvider(home))
	if err != nil {
		return nil, err
	}
	response, err := client.ListSubscriptions(ctx, ospgateway.ListSubscriptionsRequest{
		OspHomeRegion: common.String(home),
		CompartmentId: common.String(p.creds.TenancyOCID),
	})
	if err != nil {
		return nil, err
	}
	if len(response.Items) == 0 {
		return nil, fmt.Errorf("找不到訂閱資料")
	}
	item := response.Items[0]
	return &PlanType{PlanType: string(item.PlanType), AccountType: string(item.AccountType)}, nil
}

// GetIAMSettings 讀取 default Identity Domain 的密碼策略與通知收件人。
func (p *Provider) GetIAMSettings(ctx context.Context, region string) (*IAMSettings, error) {
	client, domainURL, err := p.identityDomainsClient(ctx, region)
	if err != nil {
		return nil, err
	}
	settings := &IAMSettings{Recipients: []string{}, DomainURL: domainURL}

	policies, err := p.listPasswordPolicies(ctx, client)
	if err != nil {
		return nil, err
	}
	for _, policy := range policies {
		if policy.PasswordStrength == identitydomains.PasswordPolicyPasswordStrengthCustom {
			settings.PasswordExpiresAfter = policy.PasswordExpiresAfter
			break
		}
	}

	notifications, err := p.listNotificationSettings(ctx, client)
	if err != nil {
		return nil, err
	}
	if len(notifications) > 0 {
		settings.Recipients = append(settings.Recipients, notifications[0].TestRecipients...)
	}
	return settings, nil
}

// SetIAMPasswordExpiry 設定所有 Custom 強度密碼策略的過期天數（0 = 永不過期）。
func (p *Provider) SetIAMPasswordExpiry(ctx context.Context, region string, days int) (int, error) {
	if days < 0 {
		days = 0
	}
	if days > 99999 {
		days = 99999
	}
	client, _, err := p.identityDomainsClient(ctx, region)
	if err != nil {
		return 0, err
	}
	policies, err := p.listPasswordPolicies(ctx, client)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, policy := range policies {
		if policy.PasswordStrength != identitydomains.PasswordPolicyPasswordStrengthCustom || strValue(policy.Id) == "" {
			continue
		}
		policy.PasswordExpiresAfter = &days
		policy.ForcePasswordReset = common.Bool(false)
		policy.PasswordExpireWarning = common.Int(7)
		if _, err := client.PutPasswordPolicy(ctx, identitydomains.PutPasswordPolicyRequest{
			PasswordPolicyId: policy.Id,
			PasswordPolicy:   policy,
		}); err != nil {
			return updated, err
		}
		updated++
	}
	if updated == 0 {
		return 0, fmt.Errorf("沒有可修改的密碼策略（需要 Custom 強度）")
	}
	return days, nil
}

// SetIAMNotificationRecipients 設定 default Identity Domain 的測試通知收件人。
func (p *Provider) SetIAMNotificationRecipients(ctx context.Context, region string, recipients []string) ([]string, error) {
	client, _, err := p.identityDomainsClient(ctx, region)
	if err != nil {
		return nil, err
	}
	notifications, err := p.listNotificationSettings(ctx, client)
	if err != nil {
		return nil, err
	}
	if len(notifications) == 0 || strValue(notifications[0].Id) == "" {
		return nil, fmt.Errorf("沒有可修改的通知設定（需要域管理權限）")
	}
	setting := notifications[0]
	setting.TestRecipients = recipients
	setting.TestModeEnabled = common.Bool(true)
	if _, err := client.PutNotificationSetting(ctx, identitydomains.PutNotificationSettingRequest{
		NotificationSettingId: setting.Id,
		NotificationSetting:   setting,
	}); err != nil {
		return nil, err
	}
	return recipients, nil
}

func (p *Provider) identityDomainsClient(ctx context.Context, region string) (identitydomains.IdentityDomainsClient, string, error) {
	domainURL, err := p.defaultDomainURL(ctx, region)
	if err != nil {
		return identitydomains.IdentityDomainsClient{}, "", err
	}
	if parsed, err := url.Parse(domainURL); err == nil && parsed.Scheme == "https" && parsed.Port() == "443" {
		parsed.Host = parsed.Hostname()
		domainURL = strings.TrimRight(parsed.String(), "/")
	}
	client, err := identitydomains.NewIdentityDomainsClientWithConfigurationProvider(p.configProvider(region), domainURL)
	if err != nil {
		return identitydomains.IdentityDomainsClient{}, "", err
	}
	return client, domainURL, nil
}

func (p *Provider) listPasswordPolicies(ctx context.Context, client identitydomains.IdentityDomainsClient) ([]identitydomains.PasswordPolicy, error) {
	count := 100
	response, err := client.ListPasswordPolicies(ctx, identitydomains.ListPasswordPoliciesRequest{Count: &count})
	if err != nil {
		return nil, err
	}
	return response.Resources, nil
}

func (p *Provider) listNotificationSettings(ctx context.Context, client identitydomains.IdentityDomainsClient) ([]identitydomains.NotificationSetting, error) {
	response, err := client.ListNotificationSettings(ctx, identitydomains.ListNotificationSettingsRequest{})
	if err != nil {
		return nil, err
	}
	return response.Resources, nil
}

func (p *Provider) defaultDomainURL(ctx context.Context, region string) (string, error) {
	client, err := identity.NewIdentityClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return "", err
	}
	response, err := client.ListDomains(ctx, identity.ListDomainsRequest{
		CompartmentId: common.String(p.creds.TenancyOCID),
	})
	if err != nil {
		return "", err
	}
	domain := ""
	for _, item := range response.Items {
		if domain == "" {
			domain = strValue(item.Url)
		}
		if item.Type == identity.DomainTypeDefault {
			domain = strValue(item.Url)
			break
		}
	}
	domain = strings.TrimRight(domain, "/")
	if domain == "" {
		return "", fmt.Errorf("找不到 tenancy 的 Identity Domain 端點（需要域管理權限）")
	}
	return domain, nil
}

func sdkTimeString(value *common.SDKTime) string {
	if value == nil || value.Time.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
