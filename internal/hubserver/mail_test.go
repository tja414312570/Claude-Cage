package hubserver

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMailStatusNeverReturnsOAuthTokens(t *testing.T) {
	s, _ := testServer(t)
	store := mailStore{Version: 2, Accounts: []mailAccount{{
		ID: "abc123", Provider: "gmail", Email: "person@gmail.com", Auth: "oauth",
		RefreshToken: "refresh-secret", AccessToken: "access-secret",
		Created: time.Now().UTC(),
	}}}
	if err := s.saveMailStore(store); err != nil {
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
		Accounts []mailAccountView `json:"accounts"`
	}
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Accounts) != 1 || !reply.Accounts[0].Authorized {
		t.Fatalf("mail status = %s", w.Body.String())
	}
}

func TestGoogleOAuthCredentialsAcceptsDesktopClientJSON(t *testing.T) {
	client, err := parseGoogleOAuthCredentials([]byte(`{
		"installed": {
			"client_id": "client.apps.googleusercontent.com",
			"client_secret": "desktop-secret",
			"redirect_uris": ["http://localhost"]
		}
	}`))
	if err != nil || client.ClientID != "client.apps.googleusercontent.com" || client.ClientSecret != "desktop-secret" {
		t.Fatalf("client = %+v, %v", client, err)
	}
	if _, err := parseGoogleOAuthCredentials([]byte(`{"web":{"client_id":"x"}}`)); err == nil {
		t.Fatal("web client without desktop credentials was accepted")
	}
}

func TestGmailHTMLBodyBecomesPlainTextWithoutScripts(t *testing.T) {
	encoded := base64.RawURLEncoding.EncodeToString([]byte("<h1>Hello</h1><p>Visible text</p><script>alert('hidden')</script>"))
	payload := &gmailPayload{
		MIMEType: "text/html",
		Body:     gmailBody{Data: encoded},
	}
	var plain, rich strings.Builder
	var attachments []string
	if collectGmailBody(payload, &plain, &rich, &attachments) {
		t.Fatal("short body was marked truncated")
	}
	body := htmlText(rich.String())
	if !strings.Contains(body, "Visible text") || strings.Contains(body, "hidden") {
		t.Fatalf("body = %q", body)
	}
}

func TestGmailMessageViewMapsUnreadAndDate(t *testing.T) {
	message := gmailMessage{
		ID: "mail-id", InternalDate: "1764890400000", LabelIDs: []string{"INBOX", "UNREAD"},
		Payload: &gmailPayload{Headers: []gmailHeader{
			{Name: "Subject", Value: "Subject"},
			{Name: "From", Value: "Sender <sender@example.test>"},
		}},
	}
	view := gmailMessageView(message, "account")
	if view.ID != "mail-id" || !view.Unread || view.Subject != "Subject" || view.Date.IsZero() {
		t.Fatalf("view = %+v", view)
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
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.ID == "" {
		t.Fatalf("OAuth reply = %s", w.Body.String())
	}
	authURL, err := url.Parse(reply.URL)
	if err != nil || authURL.Hostname() != "accounts.google.com" {
		t.Fatalf("authorization URL = %q, %v", reply.URL, err)
	}
	query := authURL.Query()
	if !strings.HasPrefix(query.Get("redirect_uri"), "http://127.0.0.1:") ||
		query.Get("scope") != gmailReadScope ||
		query.Get("code_challenge") == "" ||
		query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization query = %+v", query)
	}
	cancel, _ := json.Marshal(map[string]string{"flow": reply.ID})
	if w := do(s, "POST", "/api/mail/oauth/cancel", string(cancel), true); w.Code != 200 {
		t.Fatalf("cancel OAuth: %d %s", w.Code, w.Body.String())
	}
}

func TestSanitizeMailHTMLKeepsFormattingAndDropsActiveContent(t *testing.T) {
	clean := sanitizeMailHTML(`<html><head><style>p{color:red}</style></head><body>
		<p onclick="steal()">Hello <strong>world</strong></p>
		<script>alert('hidden')</script>
		<a href="javascript:alert(1)">bad</a>
		<a href="https://example.test/x?a=1" style="color:red">good</a>
		<img src="https://tracker.test/pixel.gif" alt="pixel">
		<iframe src="https://evil.test"></iframe>
		<blockquote>quoted</blockquote>
	</body></html>`)
	for _, want := range []string{"<p>Hello <strong>world</strong></p>", `href="https://example.test/x?a=1"`, `target="_blank"`, `rel="noreferrer noopener"`, "<blockquote>quoted</blockquote>"} {
		if !strings.Contains(clean, want) {
			t.Fatalf("sanitized HTML lost %q: %s", want, clean)
		}
	}
	for _, unwanted := range []string{"script", "style", "onclick", "javascript:", "tracker.test", "evil.test", "alert", "color:red", "<img"} {
		if strings.Contains(clean, unwanted) {
			t.Fatalf("sanitized HTML kept %q: %s", unwanted, clean)
		}
	}
}

func TestSanitizeMailHTMLKeepsOnlyInlineImages(t *testing.T) {
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n"))
	clean := sanitizeMailHTML(`<p><img src="` + png + `" alt="logo"><img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="></p>`)
	if !strings.Contains(clean, `src="`+png+`"`) || !strings.Contains(clean, `alt="logo"`) {
		t.Fatalf("inline image was dropped: %s", clean)
	}
	if strings.Contains(clean, "svg") || strings.Count(clean, "<img") != 1 {
		t.Fatalf("svg image survived sanitizing: %s", clean)
	}
}

func TestSanitizeMailHTMLClosesUnbalancedTags(t *testing.T) {
	clean := sanitizeMailHTML(`<div><p>text<b>bold`)
	if clean != "<div><p>text<b>bold</b></p></div>" {
		t.Fatalf("unbalanced HTML = %q", clean)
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
