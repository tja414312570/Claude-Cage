package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyimport"
)

type fakeProxies struct {
	deleted, core []string
	routes        [][]managedproxy.RouteHop
	policy        exitpolicy.Policy
	via           string
}

func (f *fakeProxies) Status(context.Context) (proxyhub.Status, error) {
	return proxyhub.Status{Running: true, Proxies: []proxyhub.ProxyView{{ID: "0000000a", Name: "Tokyo", Port: 18100, UsedBy: []string{"work"}}}}, nil
}
func (f *fakeProxies) Nodes() ([]proxyhub.NodeView, error) {
	return []proxyhub.NodeView{{ID: "n1", Name: "tokyo"}}, nil
}
func (f *fakeProxies) CreateRoute(_ context.Context, name string, hops []managedproxy.RouteHop) (proxyhub.ProxyView, error) {
	f.routes = append(f.routes, hops)
	return proxyhub.ProxyView{ID: "0000000b", Name: name, Node: hops[len(hops)-1].NodeID, Port: 18101}, nil
}
func (f *fakeProxies) SetRoute(_ context.Context, sel string, hops []managedproxy.RouteHop) (proxyhub.ProxyView, error) {
	f.routes = append(f.routes, hops)
	return proxyhub.ProxyView{ID: sel}, nil
}
func (f *fakeProxies) SetNode(_ context.Context, sel, node string) (proxyhub.ProxyView, error) {
	return proxyhub.ProxyView{ID: sel, Node: node}, nil
}
func (f *fakeProxies) Rename(sel, name string) (proxyhub.ProxyView, error) {
	return proxyhub.ProxyView{ID: sel, Name: name}, nil
}
func (f *fakeProxies) SetExitPolicy(sel string, p exitpolicy.Policy) (proxyhub.ProxyView, error) {
	f.policy = p
	return proxyhub.ProxyView{ID: sel, ExitPolicy: p}, nil
}
func (f *fakeProxies) VerifyExit(context.Context, string) (proxyhub.Verification, error) {
	return proxyhub.Verification{IP: "203.0.113.9", CountryCode: "JP", CountryState: "passed"}, nil
}
func (f *fakeProxies) Exits(context.Context) ([]proxyhub.ExitInfo, error) {
	v := proxyhub.Verification{IP: "203.0.113.9", CountryCode: "JP"}
	return []proxyhub.ExitInfo{{ID: "0000000a", Name: "Tokyo", Port: 18100, State: "fresh", Verification: &v}}, nil
}
func (f *fakeProxies) Delete(_ context.Context, sel string) error {
	f.deleted = append(f.deleted, sel)
	return nil
}
func (f *fakeProxies) Delay(context.Context, string) (int, error)      { return 120, nil }
func (f *fakeProxies) DelayProxy(context.Context, string) (int, error) { return 240, nil }
func (f *fakeProxies) Connections(context.Context, string) (proxyhub.Connections, error) {
	return proxyhub.Connections{Running: true, Connections: []proxyhub.Connection{}}, nil
}
func (f *fakeProxies) Diagnostics(context.Context) (proxyhub.Diagnostics, error) {
	return proxyhub.Diagnostics{Lines: []string{"ok"}}, nil
}
func (f *fakeProxies) AddSource(_ context.Context, in proxyhub.SourceInput) (proxyhub.SourceView, error) {
	if in.URL == "" && len(in.Content) == 0 {
		return proxyhub.SourceView{}, errors.New("no source")
	}
	f.via = in.Via
	return proxyhub.SourceView{ID: "s1", Name: in.Name, NodeCount: 2}, nil
}
func (f *fakeProxies) RefreshSource(context.Context, string, []byte, string) (proxyhub.SourceView, error) {
	return proxyhub.SourceView{}, nil
}
func (f *fakeProxies) EditSource(id, name, _ string, _ int) (proxyhub.SourceView, error) {
	return proxyhub.SourceView{ID: id, Name: name}, nil
}
func (f *fakeProxies) RemoveSource(string) error { return nil }
func (f *fakeProxies) EditNode(context.Context, string, string, string, int) (proxyhub.NodeView, error) {
	return proxyhub.NodeView{}, nil
}
func (f *fakeProxies) LocalConfigs() ([]proxyimport.Config, error) {
	return []proxyimport.Config{}, nil
}
func (f *fakeProxies) ImportLocal(context.Context, string) (proxyhub.SourceView, error) {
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
	for _, name := range []string{"proxy_status", "proxy_nodes", "proxy_create", "proxy_set_node", "proxy_set_route", "proxy_rename", "proxy_delete", "proxy_delay",
		"proxy_exit_policy", "proxy_verify", "proxy_connections", "proxy_diagnostics", "proxy_source_add", "proxy_source_refresh",
		"proxy_source_edit", "proxy_source_remove", "proxy_node_edit", "proxy_local_configs", "proxy_import_local", "proxy_core", "instance_set_proxy"} {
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

func TestProxyCreateTakesAChain(t *testing.T) {
	s, proxies := connectProxies(t)
	r, err := run(t, s, "proxy_create", map[string]any{"name": "chain", "hops": []map[string]any{
		{"relay_nodes": []string{"a", "b"}, "relay_strategy": "url-test"}, {"node": "exit"},
	}})
	if err != nil || r.IsError {
		t.Fatalf("create: %v %+v", err, r)
	}
	got := proxies.routes[0]
	if len(got) != 2 || got[0].Relay == nil || got[0].Relay.Strategy != "url-test" || len(got[0].Relay.NodeIDs) != 2 || got[1].NodeID != "exit" {
		t.Errorf("route %+v", got)
	}
	if r, err := run(t, s, "proxy_create", map[string]any{"name": "x", "node": "a", "hops": []map[string]any{{"node": "b"}}}); err == nil && !r.IsError {
		t.Error("node and hops together were accepted")
	}
	if r, err := run(t, s, "proxy_create", map[string]any{"name": "x", "hops": []map[string]any{{"node": "a", "relay_source": "s"}}}); err == nil && !r.IsError {
		t.Error("a hop with a node and a relay was accepted")
	}
}

func TestProxyExitPolicyAndVerify(t *testing.T) {
	s, proxies := connectProxies(t)
	if r, err := run(t, s, "proxy_exit_policy", map[string]any{"proxy": "Tokyo", "mode": "dynamic", "scope": "country", "country_code": "JP"}); err != nil || r.IsError {
		t.Fatalf("policy: %v %+v", err, r)
	}
	if proxies.policy.CountryCode != "JP" || proxies.policy.Scope != "country" {
		t.Errorf("policy %+v", proxies.policy)
	}
	r, err := run(t, s, "proxy_verify", map[string]any{"proxy": "Tokyo"})
	if err != nil || r.IsError || !strings.Contains(firstText(t, r), "203.0.113.9") {
		t.Fatalf("verify: %v %+v", err, r)
	}
	if r, err := run(t, s, "proxy_delay", map[string]any{"proxy": "Tokyo"}); err != nil || r.IsError || !strings.Contains(firstText(t, r), "240") {
		t.Errorf("delay of a proxy: %v %+v", err, r)
	}
	if r, err := run(t, s, "proxy_source_add", map[string]any{"name": "sub", "url": "https://example.com/s", "via": "Tokyo"}); err != nil || r.IsError || proxies.via != "Tokyo" {
		t.Errorf("source through a proxy: %v %+v via=%q", err, r, proxies.via)
	}
}
