package cagemcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

func TestStreamableHTTPListsTheSameTools(t *testing.T) {
	server := &Server{
		Instances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}},
	}
	httpServer := httptest.NewServer(server.HTTPHandler())
	defer httpServer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "streamable-http-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	found := map[string]bool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		found[tool.Name] = true
	}
	for _, name := range []string{"instance_list", "mail_search", "guest_exec", "desktop_screenshot"} {
		if !found[name] {
			t.Errorf("Streamable HTTP did not expose %s", name)
		}
	}
}

func TestScopedHTTPHidesAndRejectsUnauthorizedTools(t *testing.T) {
	server := &Server{Instances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}}}
	httpServer := httptest.NewServer(server.ScopedHTTPHandler([]string{"read"}))
	defer httpServer.Close()
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "scope-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var listHasInstances bool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "instance_list" {
			listHasInstances = true
		}
		if tool.Name == "guest_exec" || tool.Name == "cage_request" || tool.Name == "mail_read" {
			t.Fatalf("read only unexpectedly advertised %s", tool.Name)
		}
	}
	if !listHasInstances {
		t.Fatal("missing permitted tool")
	}
	if result, err := run(t, session, "instance_list", map[string]any{}); failedCall(result, err) {
		t.Fatalf("read denied: %v", err)
	}
	if result, err := run(t, session, "cage_request", map[string]any{"instance": "work", "method": "GET", "path": "/api/status"}); !failedCall(result, err) || err == nil || !strings.Contains(err.Error(), "没有执行此工具") {
		t.Fatalf("read-only client's raw request was not rejected by policy: %v %+v", err, result)
	}
}

func TestAuthorizedHTTPJITApprovalAndTrustMode(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	clientRec, _, err := mcpservice.IssueClientWithPolicy(ctx, root, "Cursor", nil, map[string]string{
		"instances.read":   authz.PolicyAllow,
		"instances.delete": authz.PolicyAsk,
		"vault.write":      authz.PolicyDeny,
	}, authz.TrustConfig{})
	if err != nil {
		t.Fatal(err)
	}

	server := &Server{
		Root:      root,
		Instances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}},
	}
	handler := server.AuthorizedHTTPHandler(root, func() (mcpservice.Client, bool) {
		return mcpservice.GetClient(root, clientRec.ID)
	})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "authz-test", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// Ask tools are advertised; deny tools are hidden.
	found := map[string]bool{}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		found[tool.Name] = true
	}
	if !found["instance_list"] || !found["instance_delete"] || found["vault_change"] {
		t.Fatalf("unexpected tools visibility: list=%v delete=%v vault=%v", found["instance_list"], found["instance_delete"], found["vault_change"])
	}

	// Ask tool triggers JIT broker; approve with "once" via goroutine.
	broker := authz.NewBroker(root)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			list, _ := broker.ListPending()
			if len(list) == 1 {
				_, _ = broker.SubmitDecision(list[0].ID, authz.DecisionOnce)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()
	if result, err := run(t, session, "instance_delete", map[string]any{"instance": "work", "confirm_name": "work"}); failedCall(result, err) {
		t.Fatalf("approved instance_delete failed: %v %+v", err, result)
	}

	// Verify audit entry was recorded.
	entries, err := authz.QueryAudit(root, authz.AuditFilter{PrincipalID: clientRec.ID})
	if err != nil || len(entries) == 0 || entries[0].Decision != "once" {
		t.Fatalf("unexpected audit entries: %+v %v", entries, err)
	}

	// Also verify dynamic update to trust_24h allows calls without prompt.
	trust := authz.TrustConfig{Mode: authz.Trust24h}
	if _, err := mcpservice.UpdateClientPermissions(ctx, root, clientRec.ID, nil, &trust); err != nil {
		t.Fatal(err)
	}
	if result, err := run(t, session, "instance_list", map[string]any{}); failedCall(result, err) {
		t.Fatalf("trusted instance_list failed: %v %+v", err, result)
	}
	entries, err = authz.QueryAudit(root, authz.AuditFilter{PrincipalID: clientRec.ID, Limit: 1})
	if err != nil || len(entries) != 1 || entries[0].Decision != "trusted" {
		t.Fatalf("expected latest audit entry trusted, got %+v %v", entries, err)
	}
}

func TestSessionApprovalDoesNotOverrideLiveDenyPolicy(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	clientRec, _, err := mcpservice.IssueClientWithPolicy(ctx, root, "Cursor", nil, map[string]string{
		"instances.delete": authz.PolicyAsk,
	}, authz.TrustConfig{})
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{
		Root:      root,
		Instances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}},
	}
	handler := server.AuthorizedHTTPHandler(root, func() (mcpservice.Client, bool) {
		return mcpservice.GetClient(root, clientRec.ID)
	})
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "authz-session-test", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	broker := authz.NewBroker(root)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			list, _ := broker.ListPending()
			if len(list) == 1 {
				_, _ = broker.SubmitDecision(list[0].ID, authz.DecisionSession)
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()
	if result, err := run(t, session, "instance_delete", map[string]any{"instance": "work", "confirm_name": "work"}); failedCall(result, err) {
		t.Fatalf("session-approved call failed: %v %+v", err, result)
	}

	// Revoke live policy to deny: same session must now be rejected immediately.
	if err := mcpservice.SetClientPermission(ctx, root, clientRec.ID, "instances.delete", authz.PolicyDeny); err != nil {
		t.Fatal(err)
	}
	if result, err := run(t, session, "instance_delete", map[string]any{"instance": "work", "confirm_name": "work"}); !failedCall(result, err) || err == nil || !strings.Contains(err.Error(), "没有执行此工具的权限") {
		t.Fatalf("live deny policy did not override session approval: err=%v result=%+v", err, result)
	}
}
