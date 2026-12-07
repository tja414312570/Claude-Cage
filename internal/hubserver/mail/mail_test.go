package mail

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseOAuthCredentialsAcceptsDesktopClientJSON(t *testing.T) {
	client, err := ParseOAuthCredentials([]byte(`{"installed":{"client_id":"123.apps.googleusercontent.com","client_secret":"secret"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if client.ClientID != "123.apps.googleusercontent.com" || client.ClientSecret != "secret" {
		t.Fatalf("client = %+v", client)
	}
	if _, err := ParseOAuthCredentials([]byte(`{"web":{"client_id":"web","client_secret":"secret"}}`)); err == nil {
		t.Fatal("expected web OAuth client to be rejected")
	}
}

func TestGmailHTMLBodyBecomesPlainTextWithoutScripts(t *testing.T) {
	got := htmlText(`<html><head><style>body{color:red}</style></head><body><script>alert(1)</script><p>Hello &amp; welcome</p><p>Code: <b>123456</b></p></body></html>`)
	if strings.Contains(got, "alert") || strings.Contains(got, "color:red") {
		t.Fatalf("unexpected active content in %q", got)
	}
	if !strings.Contains(got, "Hello & welcome") || !strings.Contains(got, "Code: 123456") {
		t.Fatalf("got %q", got)
	}
}

func TestGmailMessageViewMapsUnreadAndDate(t *testing.T) {
	message := gmailMessage{
		ID:           "mail-id",
		InternalDate: "1735689600000",
		LabelIDs:     []string{"INBOX", "UNREAD"},
		Payload: &gmailPayload{Headers: []gmailHeader{
			{Name: "Subject", Value: "Subject"},
			{Name: "From", Value: "Sender <sender@example.test>"},
		}},
	}
	view := messageViewFromGmail(message, "account")
	if view.ID != "mail-id" || !view.Unread || view.Subject != "Subject" || view.Date.IsZero() {
		t.Fatalf("view = %+v", view)
	}
}

func TestSanitizeMailHTMLKeepsFormattingAndDropsActiveContent(t *testing.T) {
	clean := SanitizeHTML(`<html><head><style>p{color:red}</style></head><body>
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
	clean := SanitizeHTML(`<p><img src="` + png + `" alt="logo"><img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="></p>`)
	if !strings.Contains(clean, `src="`+png+`"`) || !strings.Contains(clean, `alt="logo"`) {
		t.Fatalf("inline image was dropped: %s", clean)
	}
	if strings.Contains(clean, "svg") || strings.Count(clean, "<img") != 1 {
		t.Fatalf("svg image survived sanitizing: %s", clean)
	}
}

func TestSanitizeMailHTMLClosesUnbalancedTags(t *testing.T) {
	clean := SanitizeHTML(`<div><p>text<b>bold`)
	if clean != "<div><p>text<b>bold</b></p></div>" {
		t.Fatalf("unbalanced HTML = %q", clean)
	}
}
