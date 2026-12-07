package authz

import (
	"context"
	"testing"
	"time"
)

func TestCatalogAndTrustConfig(t *testing.T) {
	cat := Catalog()
	if len(cat.Groups) != 8 {
		t.Fatalf("groups = %d, want 8", len(cat.Groups))
	}
	if len(cat.Permissions) != 25 {
		t.Fatalf("permissions = %d, want 25", len(cat.Permissions))
	}
	if len(cat.Presets) != 4 {
		t.Fatalf("presets = %d, want 4", len(cat.Presets))
	}
	if got := ToolPermission("instance_delete"); got != "instances.delete" {
		t.Fatalf("instance_delete -> %s", got)
	}
	if got := ToolPermission("mail_read"); got != "mail.read" {
		t.Fatalf("mail_read -> %s", got)
	}
	if got := ToolPermission("unknown_future_tool"); got != "apps.admin" {
		t.Fatalf("unknown tool fallback -> %s", got)
	}

	now := time.Now().UTC()
	always, err := NormalizeTrust(TrustConfig{Mode: TrustAlways}, now)
	if err != nil || !always.IsTrusted(now.Add(1000*time.Hour)) {
		t.Fatalf("always trust unexpected: %+v %v", always, err)
	}
	temp, err := NormalizeTrust(TrustConfig{Mode: Trust24h}, now)
	if err != nil || !temp.IsTrusted(now.Add(23*time.Hour)) || temp.IsTrusted(now.Add(25*time.Hour)) {
		t.Fatalf("24h trust unexpected: %+v %v", temp, err)
	}
	none, err := NormalizeTrust(TrustConfig{Mode: TrustNone}, now)
	if err != nil || none.IsTrusted(now) || none.Mode != "" {
		t.Fatalf("none trust unexpected: %+v %v", none, err)
	}
	if _, err := NormalizeTrust(TrustConfig{Mode: "invalid"}, now); err == nil {
		t.Fatal("expected invalid trust error")
	}
}

func TestBrokerApprovalRoundTripAndTimeout(t *testing.T) {
	root := t.TempDir()
	broker := NewBroker(root)
	ctx := context.Background()

	done := make(chan Decision, 1)
	errCh := make(chan error, 1)
	go func() {
		dec, err := broker.RequestApproval(ctx, PendingRequest{
			PrincipalType: "mcp",
			PrincipalID:   "c1",
			PrincipalName: "Cursor",
			Permission:    "mail.read",
			Tool:          "mail_read",
			Summary:       "读取邮件 Verification Code",
		}, 5*time.Second)
		if err != nil {
			errCh <- err
			return
		}
		done <- dec
	}()

	var pending []PendingRequest
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		list, err := broker.ListPending()
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 1 {
			pending = list
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(pending) != 1 || pending[0].Tier != TierL3 {
		t.Fatalf("pending = %+v", pending)
	}
	resolved, err := broker.SubmitDecision(pending[0].ID, DecisionSession)
	if err != nil || resolved.ID != pending[0].ID {
		t.Fatalf("SubmitDecision failed: %+v %v", resolved, err)
	}

	select {
	case err := <-errCh:
		t.Fatal(err)
	case dec := <-done:
		if dec.Action != DecisionSession {
			t.Fatalf("decision = %+v", dec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for decision")
	}

	if _, err := broker.RequestApproval(ctx, PendingRequest{
		PrincipalType: "app", PrincipalID: "demo", PrincipalName: "Demo", Permission: "ai.invoke",
	}, 120*time.Millisecond); err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestAuditAppendAndQuery(t *testing.T) {
	root := t.TempDir()
	if err := AppendAudit(root, AuditEntry{
		PrincipalType: "mcp", PrincipalID: "c1", PrincipalName: "Claude",
		Permission: "instances.read", Tool: "instance_list", Decision: "policy_allow",
	}); err != nil {
		t.Fatal(err)
	}
	if err := AppendAudit(root, AuditEntry{
		PrincipalType: "app", PrincipalID: "mcp-test", PrincipalName: "一键自动化",
		Permission: "vault.read", Tool: "vault.get", Decision: "once",
	}); err != nil {
		t.Fatal(err)
	}

	all, err := QueryAudit(root, AuditFilter{})
	if err != nil || len(all) != 2 || all[0].PrincipalID != "mcp-test" || all[0].Tier != TierL3 {
		t.Fatalf("QueryAudit all = %+v %v", all, err)
	}
	onlyMCP, err := QueryAudit(root, AuditFilter{PrincipalType: "mcp", Decision: "policy_allow"})
	if err != nil || len(onlyMCP) != 1 || onlyMCP[0].PrincipalID != "c1" {
		t.Fatalf("QueryAudit filtered = %+v %v", onlyMCP, err)
	}
}
