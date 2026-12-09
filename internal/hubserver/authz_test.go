package hubserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

func TestAuthzCatalogPendingDecideAuditAndMCPUpdate(t *testing.T) {
	s, _ := testServer(t)
	s.MCPCurrent = func(context.Context, string) (mcpservice.Record, bool) {
		return mcpservice.Record{AuthVersion: 1, URL: "http://127.0.0.1:3001/mcp"}, true
	}

	// 1. Catalog
	w := do(s, "GET", "/api/authz/catalog", "", true)
	if w.Code != 200 {
		t.Fatalf("catalog: %d %s", w.Code, w.Body.String())
	}
	var cat authz.CatalogData
	if json.Unmarshal(w.Body.Bytes(), &cat) != nil || len(cat.Groups) != 8 || len(cat.Permissions) != 25 {
		t.Fatalf("unexpected catalog: %s", w.Body.String())
	}

	// 2. Issue MCP client with fine-grained policies + update permissions dynamically
	w = do(s, "POST", "/api/mcp/clients", `{"action":"issue","name":"Cursor","permissions":{"instances.read":"allow","mail.read":"ask"},"trust":{"mode":"none"}}`, true)
	if w.Code != 200 {
		t.Fatalf("issue client: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Client mcpservice.Client `json:"client"`
	}
	if json.Unmarshal(w.Body.Bytes(), &issued) != nil || issued.Client.ID == "" {
		t.Fatalf("decode issued: %s", w.Body.String())
	}
	if issued.Client.Permissions["mail.read"] != "ask" {
		t.Fatalf("expected mail.read=ask, got %+v", issued.Client.Permissions)
	}

	w = do(s, "POST", "/api/mcp/clients", `{"action":"update","id":"`+issued.Client.ID+`","permissions":{"instances.read":"allow","mail.read":"allow"},"trust":{"mode":"24h"}}`, true)
	if w.Code != 200 {
		t.Fatalf("update client: %d %s", w.Code, w.Body.String())
	}
	var updated struct {
		Client mcpservice.Client `json:"client"`
	}
	if json.Unmarshal(w.Body.Bytes(), &updated) != nil || updated.Client.Permissions["mail.read"] != "allow" || updated.Client.Trust.Mode != "24h" {
		t.Fatalf("unexpected updated client: %s", w.Body.String())
	}

	// 3. Pending + Decide
	broker := authz.NewBroker(s.Root)
	decCh := make(chan authz.Decision, 1)
	go func() {
		dec, err := broker.RequestApproval(context.Background(), authz.PendingRequest{
			PrincipalType: "mcp",
			PrincipalID:   issued.Client.ID,
			PrincipalName: "Cursor",
			Permission:    "vault.read",
			Tool:          "vault_browser",
			Summary:       "测试审批",
		}, 5*time.Second)
		if err == nil {
			decCh <- dec
		}
	}()

	var pendingID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pw := do(s, "GET", "/api/authz/pending", "", true)
		var resp struct {
			Pending []authz.PendingRequest `json:"pending"`
		}
		if pw.Code == 200 && json.Unmarshal(pw.Body.Bytes(), &resp) == nil && len(resp.Pending) == 1 {
			pendingID = resp.Pending[0].ID
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatal("pending approval never appeared")
	}

	// App-page referer or missing X-Cage-Hub-Control must be rejected with 403.
	appW := do(s, "POST", "/api/authz/decide", `{"id":"`+pendingID+`","action":"always"}`, true, "Referer", origin+"/api/apps/pages/demo/index.html", "X-Cage-Hub-Control", "1")
	if appW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for app-page referer, got %d %s", appW.Code, appW.Body.String())
	}
	noHdrW := do(s, "POST", "/api/authz/decide", `{"id":"`+pendingID+`","action":"always"}`, true)
	if noHdrW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Cage-Hub-Control, got %d %s", noHdrW.Code, noHdrW.Body.String())
	}

	dw := do(s, "POST", "/api/authz/decide", `{"id":"`+pendingID+`","action":"always"}`, true, "X-Cage-Hub-Control", "1")
	if dw.Code != 200 {
		t.Fatalf("decide: %d %s", dw.Code, dw.Body.String())
	}
	select {
	case dec := <-decCh:
		if dec.Action != authz.DecisionAlways {
			t.Fatalf("expected always, got %+v", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for decision")
	}

	// Eager persistence in decide should immediately show vault.read=allow on GET /api/mcp/clients
	cw := do(s, "GET", "/api/mcp/clients", "", true)
	var list struct {
		Clients []mcpservice.Client `json:"clients"`
	}
	if cw.Code != 200 || json.Unmarshal(cw.Body.Bytes(), &list) != nil || len(list.Clients) != 1 || list.Clients[0].Permissions["vault.read"] != "allow" {
		t.Fatalf("expected eager vault.read=allow, got %d %s", cw.Code, cw.Body.String())
	}

	// 4. Audit query
	if err := authz.AppendAudit(s.Root, authz.AuditEntry{
		PrincipalType: "mcp", PrincipalID: issued.Client.ID, PrincipalName: "Cursor",
		Permission: "vault.read", Tool: "vault_browser", Decision: "always",
	}); err != nil {
		t.Fatal(err)
	}
	aw := do(s, "GET", "/api/authz/audit?principal_type=mcp", "", true)
	if aw.Code != 200 {
		t.Fatalf("audit: %d %s", aw.Code, aw.Body.String())
	}
	var auditResp struct {
		Entries []authz.AuditEntry `json:"entries"`
	}
	if json.Unmarshal(aw.Body.Bytes(), &auditResp) != nil || len(auditResp.Entries) != 1 || auditResp.Entries[0].Decision != "always" {
		t.Fatalf("unexpected audit response: %s", aw.Body.String())
	}
}
