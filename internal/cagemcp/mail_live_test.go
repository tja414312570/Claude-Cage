package cagemcp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestLiveProtonMail is an opt-in diagnostic against the Gmail account already
// connected in the local Cage data directory. Normal tests never call Google.
func TestLiveProtonMail(t *testing.T) {
	if os.Getenv("CAGE_LIVE_MAIL") != "1" {
		t.Skip("set CAGE_LIVE_MAIL=1 to search the connected Gmail account")
	}
	root := os.Getenv("CLAUDE_CAGE_INSTANCES")
	if root == "" {
		t.Fatal("CLAUDE_CAGE_INSTANCES is required")
	}
	query := os.Getenv("CAGE_LIVE_MAIL_QUERY")
	if query == "" {
		query = "from:(proton.me OR protonmail.com OR pm.me)"
	}
	session := connectServer(t, &Server{Root: root})
	accounts, err := run(t, session, "mail_accounts", map[string]any{})
	if err != nil || accounts.IsError {
		t.Fatalf("mail_accounts: %v %+v", err, accounts)
	}
	t.Logf("accounts: %s", firstText(t, accounts))
	found, err := run(t, session, "mail_search", map[string]any{"query": query, "limit": 200})
	if err != nil || found.IsError {
		t.Fatalf("mail_search: %v %+v", err, found)
	}
	text := firstText(t, found)
	t.Logf("search: %s", text)
	var reply struct {
		Messages []struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
			From    string `json:"from"`
			Date    string `json:"date"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(text), &reply) != nil {
		t.Fatalf("invalid mail_search JSON")
	}
	if os.Getenv("CAGE_LIVE_MAIL_READ") == "0" {
		return
	}
	for _, message := range reply.Messages {
		detail, detailErr := run(t, session, "mail_read", map[string]any{"id": message.ID})
		if detailErr != nil || detail.IsError {
			t.Logf("read %s failed: %v", message.ID, detailErr)
			continue
		}
		body := firstText(t, detail)
		if len(body) > 1200 {
			body = body[:1200] + "…"
		}
		t.Logf("message %s\n%s", message.ID, strings.TrimSpace(body))
	}
}
