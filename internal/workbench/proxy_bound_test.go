package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// boundServer is a test server whose profile is bound to one proxy of a
// shared store. The proxy core start is recorded, never run.
func boundServer(t *testing.T) (*Server, managedproxy.Listener, *[]managedproxy.Store) {
	t.Helper()
	s := testServer(t)
	hub := filepath.Join(t.TempDir(), "hub")
	store := managedproxy.NewHubStore()
	if err := store.Import("lib", "", []byte("proxies:\n- {name: tokyo, type: socks5, server: 192.0.2.1, port: 1080}\n"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
	proxy := managedproxy.Listener{ID: "0000000a", Name: "Tokyo", Node: store.Sources[0].Nodes[0].ID, Port: 18120, Password: strings.Repeat("ef", 24)}
	store.Listeners = []managedproxy.Listener{proxy}
	if err := os.MkdirAll(managedproxy.Dir(hub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(hub); err != nil {
		t.Fatal(err)
	}
	// The instance has no store of its own.
	if err := os.Remove(filepath.Join(managedproxy.Dir(s.profile), "sources.json")); err != nil {
		t.Fatal(err)
	}
	if err := managedproxy.WriteBinding(s.profile, managedproxy.Binding{Hub: hub, Proxy: proxy.ID}); err != nil {
		t.Fatal(err)
	}
	var started []managedproxy.Store
	previous := startProxyCore
	startProxyCore = func(_ context.Context, _ string, p managedproxy.Store) error {
		started = append(started, p)
		return nil
	}
	t.Cleanup(func() { startProxyCore = previous })
	return s, proxy, &started
}

func TestBoundInstanceAppliesItsSharedProxy(t *testing.T) {
	s, proxy, started := boundServer(t)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	s.op.Lock()
	err = s.activateProxy(p, cfg)
	s.op.Unlock()
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	cfg, _ = loadConfig(s.configPath)
	if cfg.ProxyURL != proxy.Endpoint() || cfg.ProxyRevision != managedproxy.BoundRevision(proxy) {
		t.Errorf("config points at %q revision %q", cfg.ProxyURL, cfg.ProxyRevision)
	}
	if err := cfg.RequireManagedProxy(s.profile); err != nil {
		t.Errorf("the applied shared proxy does not pass the gate's check: %v", err)
	}
	if len(*started) != 1 {
		t.Fatalf("core start calls: %d", len(*started))
	}
	if _, bound := (*started)[0].Bound(); !bound {
		t.Error("the instance started a core of its own instead of using the shared one")
	}
	if _, err := os.Stat(filepath.Join(managedproxy.Dir(s.profile), "sources.json")); !os.IsNotExist(err) {
		t.Error("applying wrote a store into the bound instance")
	}
}

func TestBoundInstanceRefusesProxyChanges(t *testing.T) {
	s, _, started := boundServer(t)
	for _, action := range []string{"select", "route", "import", "delete", "stop", "edit"} {
		if err := s.changeProxy(action, proxyInput{NodeID: "x", ID: "x", Name: "x", Content: "x"}, nil); !errors.Is(err, managedproxy.ErrBound) {
			t.Errorf("%s: %v", action, err)
		}
	}
	if err := s.changeProxy("restart", proxyInput{Port: 18999}, nil); !errors.Is(err, managedproxy.ErrBound) {
		t.Errorf("a bound instance changed its proxy port: %v", err)
	}
	if len(*started) != 0 {
		t.Error("a refused change started a core")
	}
}

func TestBoundInstanceDoesNotRefreshSubscriptions(t *testing.T) {
	s, _, _ := boundServer(t)
	s.refreshProxySubscriptions()
	if job := s.jobs.snapshot(); job.Running || job.Kind == "proxy-update" {
		t.Errorf("a bound instance queued a subscription refresh: %+v", job)
	}
}

func TestProxyStatusReportsTheBinding(t *testing.T) {
	s, proxy, _ := boundServer(t)
	w := request(s, "GET", "/api/proxy", "", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"bound":{"id":"`+proxy.ID+`","name":"Tokyo"`) {
		t.Errorf("status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), proxy.Password) {
		t.Error("the status leaks the proxy's password")
	}
}

func TestBoundInstanceSavesItsExitRuleOnTheExit(t *testing.T) {
	s, proxy, _ := boundServer(t)
	p, _ := managedproxy.Load(s.profile)
	cfg, _ := loadConfig(s.configPath)
	s.op.Lock()
	err := s.activateProxy(p, cfg)
	s.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ = loadConfig(s.configPath)
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "static", IP: "8.8.8.8"}
	if err := s.saveExitPolicyConfig(cfg); err != nil {
		t.Fatalf("a bound instance could not save its exit rule: %v", err)
	}
	got, ok, err := managedproxy.BoundExitPolicy(s.profile)
	if err != nil || !ok || got.IP != "8.8.8.8" {
		t.Fatalf("the exit does not have the rule: %+v %v %v", got, ok, err)
	}
	if saved, _ := loadConfig(s.configPath); saved.ExitPolicy.IP != "8.8.8.8" {
		t.Errorf("the instance's own configuration: %+v", saved.ExitPolicy)
	}
	// Proxy management changes the rule; the instance takes it at its next start.
	b, _, _ := managedproxy.ReadBinding(s.profile)
	shared, _ := managedproxy.Load(b.Hub)
	shared.Listeners[0].ExitPolicies[proxy.Node] = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "JP"}
	if err := shared.Save(b.Hub); err != nil {
		t.Fatal(err)
	}
	if err := s.syncBoundExitPolicy(); err != nil {
		t.Fatal(err)
	}
	if saved, _ := loadConfig(s.configPath); saved.ExitPolicy.CountryCode != "JP" || saved.ExitPolicy.Mode != "dynamic" {
		t.Errorf("the instance did not take the exit's rule: %+v", saved.ExitPolicy)
	}
}
