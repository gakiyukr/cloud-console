package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/config"
	appcrypto "github.com/gakiyukr/cloud-console/internal/crypto"
	"github.com/gakiyukr/cloud-console/internal/db"
	"github.com/gakiyukr/cloud-console/internal/store"
)

func TestUnauthenticatedConsoleRedirectsToSSO(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "redirect.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	key := make([]byte, 32)
	ciphertext, iv, err := appcrypto.Encrypt(key, []byte("secret"), appcrypto.OIDCSecretAAD)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sso_config
		(id, issuer, client_id, client_secret_ciphertext, client_secret_iv, allowed_email, enabled, owner_email)
		VALUES (1, 'https://idp.example.com/', 'client', ?, ?, 'owner@example.com', 1, 'owner@example.com')`,
		ciphertext, iv); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	handler := New(Deps{
		DB: conn, Config: config.Config{BaseURL: "http://example.com"}, Key: key,
		Now:        func() time.Time { return now },
		AWSFactory: func(ctx context.Context, account store.AWSAccount) (AWSClient, error) { return &fakeAWS{}, nil },
		OCIFactory: func(account store.OCIAccount) (OCIClient, error) { return &fakeOCI{}, nil },
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	resp, err := client.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/api/auth/oidc/start?next=%2F" {
		t.Fatalf("未登入 / 應導向 SSO: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, err = client.Get(server.URL + "/api/session")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Location") != "" {
		t.Fatalf("API 不應被導向: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, err = client.Get(server.URL + "/share/public-token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusFound {
		t.Fatalf("公開分享頁不應導向 SSO: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}
