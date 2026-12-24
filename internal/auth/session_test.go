package auth

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gakiyukr/cloud-console/internal/db"
)

func TestSessionLifecycle(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	now := time.Unix(1_700_000_000, 0)
	token, csrf, err := CreateSession(conn, "sso", "sub-1", "owner@example.com", "owner", "127.0.0.1", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || csrf == "" {
		t.Fatal("token/csrf 不可為空")
	}
	session, err := LookupSession(conn, token, now.Add(time.Minute))
	if err != nil || session == nil {
		t.Fatalf("LookupSession: %v %v", session, err)
	}
	if session.Email != "owner@example.com" || session.CSRFToken != csrf {
		t.Fatalf("session 欄位不符: %+v", session)
	}
	if _, err := LookupSession(conn, token, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if session, _ := LookupSession(conn, token, now.Add(2*time.Hour)); session != nil {
		t.Fatal("過期 session 應回 nil")
	}
	if err := RevokeSession(conn, token, now); err != nil {
		t.Fatal(err)
	}
	if session, _ := LookupSession(conn, token, now.Add(time.Minute)); session != nil {
		t.Fatal("撤銷後應回 nil")
	}
}

func TestCSRFVerification(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "csrf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	now := time.Now()
	token, csrf, err := CreateSession(conn, "emergency", "cli-emergency", "owner@example.com", "CLI", "127.0.0.1", time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	session, _ := LookupSession(conn, token, now)
	req := httptest.NewRequest("POST", "http://127.0.0.1/api/machines", nil)
	req.Header.Set("Origin", "http://127.0.0.1")
	req.Header.Set("X-CSRF-Token", csrf)
	if err := VerifyCSRF(req, session, true); err != nil {
		t.Fatalf("CSRF 應通過: %v", err)
	}
	req.Header.Set("X-CSRF-Token", "wrong")
	if err := VerifyCSRF(req, session, true); err == nil {
		t.Fatal("錯誤 CSRF 應失敗")
	}
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Origin", "https://evil.example")
	if err := VerifyCSRF(req, session, true); err == nil {
		t.Fatal("跨來源應失敗")
	}
}

func TestEmergencyTokenSingleUse(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "emergency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	now := time.Now()
	token, meta, err := CreateEmergencyToken(conn, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID == "" {
		t.Fatal("token id 不可為空")
	}
	consumed, err := ConsumeEmergencyToken(conn, token, "127.0.0.1", now)
	if err != nil || consumed == nil {
		t.Fatalf("第一次消費應成功: %v", err)
	}
	if _, err := ConsumeEmergencyToken(conn, token, "127.0.0.1", now); err == nil {
		t.Fatal("第二次消費應失敗")
	}
}

func TestSanitizeNext(t *testing.T) {
	cases := map[string]string{
		"":                 "/",
		"/ec2":             "/ec2",
		"//evil.example":   "/",
		"https://evil.com": "/",
		"/ok?x=1":          "/ok?x=1",
	}
	for input, want := range cases {
		if got := sanitizeNext(input); got != want {
			t.Errorf("sanitizeNext(%q)=%q want %q", input, got, want)
		}
	}
}
