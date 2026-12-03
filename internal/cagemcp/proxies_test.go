package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

type fakeProxies struct {
	deleted, core []string
}

func (f *fakeProxies) Status(context.Context) (proxyhub.Status, error) {
	return proxyhub.Status{Running: true, Proxies: []proxyhub.ProxyView{{ID: "0000000a", Name: "Tokyo", Port: 18100, UsedBy: []string{"work"}}}}, nil
}
func (f *fakeProxies) Nodes() ([]proxyhub.NodeView, error) {
	return []proxyhub.NodeView{{ID: "n1", Name: "tokyo"}}, nil
}
func (f *fakeProxies) Create(_ context.Context, name, node string) (proxyhub.ProxyView, error) {
	return proxyhub.ProxyView{ID: "0000000b", Name: name, Node: node, Port: 18101}, nil
}
func (f *fakeProxies) SetNode(_ context.Context, sel, node string) (proxyhub.ProxyView, error) {
	return proxyhub.ProxyView{ID: sel, Node: node}, nil
}
func (f *fakeProxies) Delete(_ context.Context, sel string) error {
	f.deleted = append(f.deleted, sel)
	return nil
}
func (f *fakeProxies) Delay(context.Context, string) (int, error) { return 120, nil }
func (f *fakeProxies) AddSource(_ context.Context, name, url string, content []byte, _ int) (proxyhub.SourceView, error) {
	if url == "" && len(content) == 0 {
		return proxyhub.SourceView{}, errors.New("no source")
	}
	return proxyhub.SourceView{ID: "s1", Name: name, Nodes: 2}, nil
}
func (f *fakeProxies) RefreshSource(context.Context, string) (proxyhub.SourceView, error) {
	return proxyhub.SourceView{}, nil
}
func (f *fakeProxies) Start(context.Context) error   { f.core = append(f.core, "start"); return nil }
func (f *fakeProxies) Stop() error                   { f.core = append(f.core, "stop"); return nil }
func (f *fakeProxies) Restart(context.Context) error { f.core = append(f.core, "restart"); return nil }

func connectProxies(t *testing.T) (*mcp.ClientSession, *fakeProxies) {
	t.Helper()
	proxies := &fakeProxies{}
	server := &Server{Instances: &fakeInstances{}, Proxies: proxies, Call: func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return nil, nil
	}}
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session, proxies
}

func TestProxyToolsAreListedOnlyWithProxyManagement(t *testing.T) {
	s, _ := connectProxies(t)
	got := map[string]bool{}
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[tool.Name] = true
	}
	for _, name := range []string{"proxy_status", "proxy_nodes", "proxy_create", "proxy_set_node", "proxy_delete", "proxy_delay", "proxy_source_add", "proxy_source_refresh", "proxy_core", "instance_set_proxy"} {
		if !got[name] {
			t.Errorf("%s missing", name)
		}
	}
	without, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	for tool, err := range without.Tools(context.Background(), nil) {
		if err == nil && strings.HasPrefix(tool.Name, "proxy_") {
			t.Errorf("%s offered without proxy management", tool.Name)
		}
	}
}

func TestProxyDeleteNeedsTheExactName(t *testing.T) {
	s, proxies := connectProxies(t)
	if r, err := run(t, s, "proxy_delete", map[string]any{"proxy": "Tokyo", "confirm_name": "tokyo"}); err == nil && !r.IsError {
		t.Error("deleted with a wrong confirmation")
	}
	if len(proxies.deleted) != 0 {
		t.Fatal("deleted anyway")
	}
	if r, err := run(t, s, "proxy_delete", map[string]any{"proxy": "0000000a", "confirm_name": "Tokyo"}); err != nil || r.IsError {
		t.Fatalf("delete: %v %+v", err, r)
	}
	if len(proxies.deleted) != 1 || proxies.deleted[0] != "0000000a" {
		t.Errorf("deleted %v", proxies.deleted)
	}
}

func TestProxyCoreActions(t *testing.T) {
	s, proxies := connectProxies(t)
	for _, action := range []string{"start", "restart", "stop"} {
		if r, err := run(t, s, "proxy_core", map[string]any{"action": action}); err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", action, err, r)
		}
	}
	if r, err := run(t, s, "proxy_core", map[string]any{"action": "explode"}); err == nil && !r.IsError {
		t.Error("an unknown action ran")
	}
	if strings.Join(proxies.core, ",") != "start,restart,stop" {
		t.Errorf("core calls %v", proxies.core)
	}
}

func TestProxyStatusCarriesNoPassword(t *testing.T) {
	s, _ := connectProxies(t)
	r, err := run(t, s, "proxy_status", nil)
	if err != nil || r.IsError {
		t.Fatal(err, r)
	}
	text := firstText(t, r)
	if !strings.Contains(text, `"Tokyo"`) || !strings.Contains(text, `"work"`) || strings.Contains(text, "password") {
		t.Errorf("status: %s", text)
	}
}
