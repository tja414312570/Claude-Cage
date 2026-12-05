package cagemcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeHub struct {
	mu    sync.Mutex
	calls []string
	polls int
}

func (h *fakeHub) Do(_ context.Context, method, path string, body, reply any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	data, _ := json.Marshal(body)
	h.calls = append(h.calls, method+" "+path+" "+string(data))
	var out string
	switch {
	case path == "/api/apps" && method == "GET":
		out = `{"apps":[{"name":"mcp-test","permissions":["mcp"],"network":[]}],"catalog":[]}`
	case path == "/api/apps":
		out = `{"name":"mcp-test","granted":true}`
	case path == "/api/apps/run":
		out = `{"id":"r1","state":"running"}`
	case strings.HasPrefix(path, "/api/apps/runs/r1?"):
		h.polls++
		state := "running"
		if h.polls > 1 {
			state = "succeeded"
		}
		out = `{"id":"r1","state":"` + state + `","log_lines":[]}`
	default:
		out = `{}`
	}
	if reply != nil {
		return json.Unmarshal([]byte(out), reply)
	}
	return nil
}

func connectHub(t *testing.T, hub *fakeHub) *mcp.ClientSession {
	t.Helper()
	server := &Server{Instances: &fakeInstances{}, Hub: func(context.Context) (HubAPI, error) { return hub, nil },
		Call: func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) { return nil, nil }}
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestHubAppToolsDriveTheAppCenter(t *testing.T) {
	hub := &fakeHub{}
	s := connectHub(t, hub)
	if r, err := run(t, s, "hub_app_grant", map[string]any{"name": "mcp-test", "confirm_permissions": []string{"ai"}}); err == nil && !r.IsError {
		t.Fatal("grant accepted the wrong permissions")
	}
	for _, c := range hub.calls {
		if strings.Contains(c, `"grant"`) {
			t.Fatal("granted despite the wrong confirmation")
		}
	}
	if r, err := run(t, s, "hub_app_grant", map[string]any{"name": "mcp-test", "confirm_permissions": []string{"mcp"}}); err != nil || r.IsError {
		t.Fatalf("grant: %v %+v", err, r)
	}
	if r, err := run(t, s, "hub_app_remove", map[string]any{"name": "mcp-test", "confirm_name": "other"}); err == nil && !r.IsError {
		t.Fatal("remove accepted the wrong name")
	}
	r, err := run(t, s, "hub_app_run", map[string]any{"name": "mcp-test", "inputs": map[string]any{"window": false}, "wait_seconds": 10})
	if err != nil || r.IsError || !strings.Contains(firstText(t, r), `"succeeded"`) {
		t.Fatalf("run: %v %+v", err, r)
	}
	var sawRun bool
	for _, c := range hub.calls {
		if strings.HasPrefix(c, "POST /api/apps/run ") && strings.Contains(c, `"window":false`) {
			sawRun = true
		}
	}
	if !sawRun {
		t.Fatalf("calls %v", hub.calls)
	}
	if r, err := run(t, s, "hub_app_menus", map[string]any{}); err != nil || r.IsError {
		t.Fatalf("menus: %v %+v", err, r)
	}
	if r, err := run(t, s, "hub_app_menu_data", map[string]any{"app": "mcp-test", "menu": "accounts"}); err != nil || r.IsError {
		t.Fatalf("menu data: %v %+v", err, r)
	}
	for _, c := range hub.calls {
		if strings.HasPrefix(c, "GET /api/apps/menus/mcp-test/accounts ") {
			return
		}
	}
	t.Fatalf("menu data call missing: %v", hub.calls)
}
