package cagemcp

import (
	"context"
	"net/http/httptest"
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
