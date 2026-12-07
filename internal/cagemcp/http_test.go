package cagemcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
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
