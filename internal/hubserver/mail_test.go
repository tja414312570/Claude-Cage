package hubserver

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hubserver/mail"
)

func TestMailStatusNeverReturnsOAuthTokens(t *testing.T) {
	s, _ := testServer(t)
	store := mail.Store{Version: 2, Accounts: []mail.Account{{
		ID: "abc123", Provider: "gmail", Email: "person@gmail.com", Auth: "oauth",
		RefreshToken: "refresh-secret", AccessToken: "access-secret",
		Created: time.Now().UTC(),
	}}}
	if err := s.mailService().SaveStore(store); err != nil {
		t.Fatal(err)
	}
	w := do(s, "GET", "/api/mail", "", true)
	if w.Code != 200 {
		t.Fatalf("mail status: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "refresh-secret") || strings.Contains(w.Body.String(), "access-secret") {
		t.Fatalf("mail status exposed OAuth tokens: %s", w.Body.String())
	}
	var reply struct {
		Accounts []mail.AccountView `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Accounts) != 1 || !reply.Accounts[0].Authorized || reply.Accounts[0].Email != "person@gmail.com" {
		t.Fatalf("accounts = %+v", reply.Accounts)
	}
}

func TestGoogleOAuthStartUsesLoopbackPKCEAndGmailReadScope(t *testing.T) {
	s, _ := testServer(t)
	s.OpenBrowser = func(string) error { return nil }
	credentials := `{"installed":{"client_id":"client.apps.googleusercontent.com","client_secret":"secret"}}`
	body, _ := json.Marshal(map[string]any{"action": "save", "credentials": credentials})
	if w := do(s, "POST", "/api/mail/oauth/config", string(body), true); w.Code != 200 {
		t.Fatalf("save config: %d %s", w.Code, w.Body.String())
	}
	w := do(s, "POST", "/api/mail/oauth/start", `{}`, true)
	if w.Code != 200 {
		t.Fatalf("start OAuth: %d %s", w.Code, w.Body.String())
	}
	var reply struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.ID == "" || reply.URL == "" {
		t.Fatalf("OAuth reply = %s", w.Body.String())
	}
	authURL, err := url.Parse(reply.URL)
	if err != nil || authURL.Hostname() != "accounts.google.com" {
		t.Fatalf("authorization URL = %q, %v", reply.URL, err)
	}
	query := authURL.Query()
	if !strings.HasPrefix(query.Get("redirect_uri"), "http://127.0.0.1:") ||
		query.Get("scope") != mail.GmailReadScope ||
		query.Get("code_challenge") == "" ||
		query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization query = %+v", query)
	}
	cancel, _ := json.Marshal(map[string]string{"flow": reply.ID})
	if w := do(s, "POST", "/api/mail/oauth/cancel", string(cancel), true); w.Code != 200 {
		t.Fatalf("cancel OAuth: %d %s", w.Code, w.Body.String())
	}
}

func TestGoogleCloudConsoleButtonsUseTheSystemBrowser(t *testing.T) {
	s, _ := testServer(t)
	var opened string
	s.OpenBrowser = func(address string) error {
		opened = address
		return nil
	}
	if w := do(s, "POST", "/api/mail/oauth/open-console", `{"page":"gmail"}`, true); w.Code != 200 {
		t.Fatalf("open console: %d %s", w.Code, w.Body.String())
	}
	if opened != "https://console.cloud.google.com/apis/library/gmail.googleapis.com" {
		t.Fatalf("opened %q", opened)
	}
}

func TestMailStoreAndOAuthCredentialsAreSealedAndMigrateLegacyPlaintext(t *testing.T) {
	s, _ := testServer(t)
	svc := s.mailService()
	store := mail.Store{Version: 2, Accounts: []mail.Account{{
		ID: "acct-1", Provider: "gmail", Email: "secret@gmail.com", Auth: "oauth",
		RefreshToken: "refresh-token-plain", AccessToken: "access-token-plain",
		Created: time.Now().UTC(),
	}}}
	if err := svc.SaveStore(store); err != nil {
		t.Fatal(err)
	}
	rawMail, err := os.ReadFile(svc.StorePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"refresh-token-plain", "access-token-plain", "secret@gmail.com"} {
		if strings.Contains(string(rawMail), secret) {
			t.Fatalf("mail.json leaked plaintext %q: %s", secret, string(rawMail))
		}
	}
	loadedStore, err := svc.LoadStore()
	if err != nil || len(loadedStore.Accounts) != 1 || loadedStore.Accounts[0].RefreshToken != "refresh-token-plain" {
		t.Fatalf("LoadStore failed: %+v, err=%v", loadedStore, err)
	}

	creds := `{"installed":{"client_id":"cid-plain.apps.googleusercontent.com","client_secret":"csec-plain"}}`
	body, _ := json.Marshal(map[string]any{"action": "save", "credentials": creds})
	if w := do(s, "POST", "/api/mail/oauth/config", string(body), true); w.Code != 200 {
		t.Fatalf("save oauth: %d %s", w.Code, w.Body.String())
	}
	rawOAuth, err := os.ReadFile(svc.OAuthPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"cid-plain.apps.googleusercontent.com", "csec-plain"} {
		if strings.Contains(string(rawOAuth), secret) {
			t.Fatalf("google-oauth.json leaked plaintext %q: %s", secret, string(rawOAuth))
		}
	}
	loadedOAuth, err := svc.LoadOAuthClient()
	if err != nil || loadedOAuth.ClientID != "cid-plain.apps.googleusercontent.com" || loadedOAuth.ClientSecret != "csec-plain" {
		t.Fatalf("LoadOAuthClient failed: %+v, err=%v", loadedOAuth, err)
	}

	// Legacy plaintext files should migrate transparently on load.
	legacyMail, _ := json.Marshal(store)
	if err := os.WriteFile(svc.StorePath(), legacyMail, 0o600); err != nil {
		t.Fatal(err)
	}
	legacyOAuth := []byte(`{"installed":{"client_id":"legacy-cid","client_secret":"legacy-csec"}}`)
	if err := os.WriteFile(svc.OAuthPath(), legacyOAuth, 0o600); err != nil {
		t.Fatal(err)
	}
	migratedStore, err := svc.LoadStore()
	if err != nil || len(migratedStore.Accounts) != 1 || migratedStore.Accounts[0].AccessToken != "access-token-plain" {
		t.Fatalf("legacy mail migrate failed: %+v, err=%v", migratedStore, err)
	}
	migratedOAuth, err := svc.LoadOAuthClient()
	if err != nil || migratedOAuth.ClientID != "legacy-cid" || migratedOAuth.ClientSecret != "legacy-csec" {
		t.Fatalf("legacy oauth migrate failed: %+v, err=%v", migratedOAuth, err)
	}
	if data, _ := os.ReadFile(svc.StorePath()); strings.Contains(string(data), "access-token-plain") {
		t.Fatalf("legacy mail.json was not re-sealed on disk: %s", string(data))
	}
	if data, _ := os.ReadFile(svc.OAuthPath()); strings.Contains(string(data), "legacy-csec") {
		t.Fatalf("legacy google-oauth.json was not re-sealed on disk: %s", string(data))
	}
}
