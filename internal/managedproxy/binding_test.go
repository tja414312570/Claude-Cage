package managedproxy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// boundFixture saves a shared store with one proxy on "tokyo" and an
// instance bound to it.
func boundFixture(t *testing.T) (hubProfile, instance string, proxy Listener) {
	t.Helper()
	root := t.TempDir()
	hubProfile, instance = filepath.Join(root, "hub"), filepath.Join(root, "inst", "aaaaaa")
	s := hubFixture(t)
	proxy = listener("00000001", nodeID(t, s, "tokyo"), 18101)
	s.Listeners = []Listener{proxy}
	// A listener read from a store carries the digest of its node; the
	// revision an instance applies includes it.
	proxy.Digest = s.NodeDigest(proxy)
	for _, dir := range []string{Dir(hubProfile), Dir(instance)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Save(hubProfile); err != nil {
		t.Fatal(err)
	}
	if err := WriteBinding(instance, Binding{Hub: hubProfile, Proxy: proxy.ID}); err != nil {
		t.Fatal(err)
	}
	return hubProfile, instance, proxy
}

func TestBoundViewKeepsTheInstanceChecksValid(t *testing.T) {
	_, instance, proxy := boundFixture(t)
	view, err := Load(instance)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := view.Bound()
	if !ok || p.ID != proxy.ID || p.Port != proxy.Port {
		t.Fatalf("not a bound view: %+v %v", p, ok)
	}
	if view.Endpoint() != proxy.Endpoint() {
		t.Errorf("endpoint %q, want the listener's %q", view.Endpoint(), proxy.Endpoint())
	}
	if view.Selected != proxy.Node || view.Revision != BoundRevision(proxy) {
		t.Errorf("selection %q revision %q", view.Selected, view.Revision)
	}
	if _, err := Applied(instance, proxy.Endpoint(), BoundRevision(proxy)); err != nil {
		t.Errorf("the applied proxy is refused: %v", err)
	}
	var reader StoreReader
	if err := reader.Applied(instance, proxy.Endpoint(), BoundRevision(proxy)); err != nil {
		t.Errorf("the gate's reader refused it: %v", err)
	}
	for name, args := range map[string][2]string{
		"no revision":    {proxy.Endpoint(), ""},
		"wrong endpoint": {"socks5://cage:x@127.0.0.1:18101", BoundRevision(proxy)},
	} {
		if _, err := Applied(instance, args[0], args[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBoundRevisionFollowsTheNodeConfiguration(t *testing.T) {
	s := hubFixture(t)
	l := listener("00000001", nodeID(t, s, "tokyo"), 18101)
	before := s.RevisionOf(l)
	for i := range s.Sources[0].Nodes {
		if s.Sources[0].Nodes[i].ID == l.Node {
			s.Sources[0].Nodes[i].Config["server"] = "192.0.2.99"
			s.Sources[0].Nodes[i].Config["port"] = 8443
		}
	}
	after := s.RevisionOf(l)
	if before == after {
		t.Fatalf("a changed server kept the exit revision %q", before)
	}
}

func TestChangingTheNodeClosesTheGateUntilReapplied(t *testing.T) {
	hubProfile, instance, proxy := boundFixture(t)
	var reader StoreReader
	if err := reader.Applied(instance, proxy.Endpoint(), BoundRevision(proxy)); err != nil {
		t.Fatal(err)
	}
	hub, err := Load(hubProfile)
	if err != nil {
		t.Fatal(err)
	}
	hub.Listeners[0].Node = nodeID(t, hub, "osaka")
	if err := hub.Save(hubProfile); err != nil {
		t.Fatal(err)
	}
	// The same second-by-second reader must see the change at once.
	if err := reader.Applied(instance, proxy.Endpoint(), BoundRevision(proxy)); err == nil {
		t.Fatal("the instance kept its network after its exit node changed")
	}
	if err := reader.Applied(instance, proxy.Endpoint(), hub.RevisionOf(hub.Listeners[0])); err != nil {
		t.Errorf("re-applying the new node: %v", err)
	}
}

func TestDeletedProxyLeavesTheInstanceOffline(t *testing.T) {
	hubProfile, instance, proxy := boundFixture(t)
	hub, _ := Load(hubProfile)
	hub.Listeners = []Listener{}
	if err := hub.Save(hubProfile); err != nil {
		t.Fatal(err)
	}
	view, err := Load(instance)
	if err != nil {
		t.Fatalf("a missing proxy must still load, to show why: %v", err)
	}
	if p, _ := view.Bound(); !p.Missing {
		t.Errorf("not reported missing: %+v", p)
	}
	if _, err := Applied(instance, proxy.Endpoint(), BoundRevision(proxy)); err == nil {
		t.Error("an instance whose proxy is deleted was allowed online")
	}
	if err := Start(t.Context(), instance, view); err == nil {
		t.Error("started an instance whose proxy is deleted")
	}
}

func TestBoundInstanceCannotChangeOrStopTheSharedCore(t *testing.T) {
	hubProfile, instance, _ := boundFixture(t)
	view, _ := Load(instance)
	if err := view.Save(instance); !errors.Is(err, ErrBound) {
		t.Errorf("saved the view: %v", err)
	}
	// Even a store built from scratch cannot be saved over the binding.
	if err := NewHubStore().Save(instance); !errors.Is(err, ErrBound) {
		t.Errorf("saved a store over a binding: %v", err)
	}
	if _, err := os.Stat(filepath.Join(Dir(instance), "sources.json")); !os.IsNotExist(err) {
		t.Error("a bound instance got a store of its own")
	}
	if err := API(t.Context(), instance, "PUT", "/configs", map[string]string{}, nil); !errors.Is(err, ErrBound) {
		t.Errorf("a bound instance changed the shared core: %v", err)
	}
	if err := Stop(instance); err != nil {
		t.Errorf("stopping a bound instance: %v", err)
	}
	if _, err := view.NodeEndpoint(view.Selected); !errors.Is(err, ErrBoundAccountExit) {
		t.Errorf("an account exit of a bound instance: %v", err)
	}
	if err := Validate(t.Context(), instance, view); err != nil {
		t.Errorf("validate: %v", err)
	}
	if _, err := os.Stat(Dir(hubProfile)); err != nil {
		t.Error(err)
	}
}

func TestBindingFileIsChecked(t *testing.T) {
	_, instance, _ := boundFixture(t)
	for name, body := range map[string]string{
		"relative hub": `{"version":1,"hub":"hub","proxy":"00000001"}`,
		"bad proxy":    `{"version":1,"hub":"` + filepath.ToSlash(filepath.Join(t.TempDir(), "h")) + `","proxy":"zz"}`,
		"no version":   `{"hub":"/h","proxy":"00000001"}`,
		"garbage":      `{`,
	} {
		if err := os.WriteFile(bindingPath(instance), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(instance); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if err := WriteBinding(instance, Binding{Hub: instance, Proxy: "00000001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(instance); err == nil {
		t.Error("a profile bound to itself loaded")
	}
}

func TestUnboundProfilesAreUnchanged(t *testing.T) {
	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil || s.Port != 17896 || s.Hub {
		t.Fatalf("a fresh profile: %+v %v", s, err)
	}
	if _, ok := s.Bound(); ok {
		t.Error("a fresh profile is reported bound")
	}
	if err := s.Save(profile); err != nil {
		t.Errorf("saving a per-instance store: %v", err)
	}
}
