package proxyhub

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func testHub(t *testing.T) *Hub {
	t.Helper()
	return &Hub{Root: t.TempDir(), PortFree: func(int) bool { return true }}
}

// seed writes a store with two sources and the given proxies, without a core.
func seed(t *testing.T, h *Hub, listeners ...managedproxy.Listener) managedproxy.Store {
	t.Helper()
	s := managedproxy.NewHubStore()
	if err := s.Import("one", "", []byte("proxies:\n- {name: tokyo, type: socks5, server: 192.0.2.1, port: 1080}\n- {name: twin, type: socks5, server: 192.0.2.2, port: 1080}\n"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Import("two", "", []byte("proxies:\n- {name: twin, type: socks5, server: 192.0.2.3, port: 1080}\n"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
	for i := range listeners {
		if listeners[i].Node == "tokyo" {
			listeners[i].Node = s.Sources[0].Nodes[0].ID
		}
	}
	s.Listeners = listeners
	if err := h.save(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func proxy(id, name string, port int) managedproxy.Listener {
	return managedproxy.Listener{ID: id, Name: name, Node: "tokyo", Port: port, Password: strings.Repeat("cd", 24), Created: time.Now()}
}

func TestEmptyHubLoads(t *testing.T) {
	h := testHub(t)
	s, err := h.Load()
	if err != nil || !s.Hub || len(s.Listeners) != 0 {
		t.Fatalf("empty hub: %+v %v", s, err)
	}
}

func TestHubRefusesAPerInstanceStore(t *testing.T) {
	h := testHub(t)
	plain := managedproxy.Store{Version: 1, Port: 17896, Auth: managedproxy.Token(), Sources: []managedproxy.Source{}}
	if err := os.MkdirAll(managedproxy.Dir(h.Profile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := plain.Save(h.Profile()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(); err == nil {
		t.Error("a per-instance store was used as the shared store")
	}
}

func TestResolveNodeByIDOrUniqueName(t *testing.T) {
	h := testHub(t)
	s := seed(t, h)
	tokyo := s.Sources[0].Nodes[0].ID
	for selector, want := range map[string]string{tokyo: tokyo, "tokyo": tokyo} {
		if got, err := resolveNode(s, selector); err != nil || got != want {
			t.Errorf("%q: %q %v", selector, got, err)
		}
	}
	if _, err := resolveNode(s, "twin"); err == nil || !strings.Contains(err.Error(), "2") {
		t.Errorf("a name two nodes share must ask for the id: %v", err)
	}
	if _, err := resolveNode(s, "nowhere"); err == nil {
		t.Error("an unknown node resolved")
	}
}

func TestFindProxy(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("aabb0001", "Work", 18100), proxy("aabb0002", "Home", 18101))
	for selector, want := range map[string]string{"aabb0001": "aabb0001", "work": "aabb0001", "HOME": "aabb0002"} {
		if l, err := findProxy(s, selector); err != nil || l.ID != want {
			t.Errorf("%q: %+v %v", selector, l, err)
		}
	}
	if _, err := findProxy(s, "aabb"); err == nil {
		t.Error("an ambiguous prefix resolved")
	}
	if _, err := findProxy(s, "zz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestAllocatePortSkipsTakenAndBusyPorts(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("aabb0001", "a", portFirst))
	h.PortFree = func(port int) bool { return port != portFirst+1 }
	got, err := h.allocatePort(s)
	if err != nil || got != portFirst+2 {
		t.Errorf("port %d %v, want %d", got, err, portFirst+2)
	}
	h.PortFree = func(int) bool { return false }
	if _, err := h.allocatePort(s); err == nil {
		t.Error("allocated a port while every port is busy")
	}
}

func TestRenameKeepsNamesUnique(t *testing.T) {
	h := testHub(t)
	seed(t, h, proxy("aabb0001", "a", 18100), proxy("aabb0002", "b", 18101))
	if _, err := h.Rename("a", "B"); err == nil {
		t.Error("renamed onto another proxy's name")
	}
	v, err := h.Rename("a", "c")
	if err != nil || v.Name != "c" || v.Port != 18100 {
		t.Fatalf("rename: %+v %v", v, err)
	}
	s, _ := h.Load()
	if l, _ := s.FindListener("aabb0001"); l.Name != "c" || l.Password != strings.Repeat("cd", 24) {
		t.Errorf("saved: %+v", l)
	}
}

func TestRemoveSourceRefusesOneInUse(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("aabb0001", "Work", 18100))
	if err := h.RemoveSource(s.Sources[0].ID); err == nil || !strings.Contains(err.Error(), "Work") {
		t.Errorf("removed a source a proxy uses: %v", err)
	}
	if err := h.RemoveSource(s.Sources[1].ID); err != nil {
		t.Errorf("an unused source: %v", err)
	}
	after, _ := h.Load()
	if len(after.Sources) != 1 || after.Sources[0].ID != s.Sources[0].ID {
		t.Errorf("sources: %+v", after.Sources)
	}
}

func TestDeleteRefusesAProxyInUse(t *testing.T) {
	h := testHub(t)
	seed(t, h, proxy("aabb0001", "Work", 18100))
	h.UsedBy = func(id string) ([]string, error) {
		if id == "aabb0001" {
			return []string{"alpha", "beta"}, nil
		}
		return nil, nil
	}
	err := h.Delete(t.Context(), "Work")
	if err == nil || !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
		t.Fatalf("deleted a proxy instances use: %v", err)
	}
	if s, _ := h.Load(); len(s.Listeners) != 1 {
		t.Error("the proxy is gone")
	}
	st, _ := h.Status(t.Context())
	if len(st.Proxies) != 1 || len(st.Proxies[0].UsedBy) != 2 {
		t.Errorf("status users: %+v", st.Proxies)
	}
}

func TestAddSourceInputChecks(t *testing.T) {
	h := testHub(t)
	for name, call := range map[string]func() error{
		"no name":      func() error { _, err := h.AddSource(t.Context(), " ", "", []byte("x"), 0); return err },
		"both":         func() error { _, err := h.AddSource(t.Context(), "n", "https://x", []byte("x"), 0); return err },
		"neither":      func() error { _, err := h.AddSource(t.Context(), "n", "", nil, 0); return err },
		"bad interval": func() error { _, err := h.AddSource(t.Context(), "n", "", []byte("x"), 999); return err },
	} {
		if call() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStatusWithoutProxiesDoesNotProbe(t *testing.T) {
	h := testHub(t)
	seed(t, h)
	st, err := h.Status(t.Context())
	if err != nil || st.Running || st.Stage != "" || st.NodeCount != 3 || len(st.Sources) != 2 {
		t.Fatalf("status: %+v %v", st, err)
	}
}

func TestViewsHideThePasswordAndReportProblems(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("aabb0001", "Work", 18100))
	s.Listeners[0].Node = "gone"
	v := views(s)
	if len(v) != 1 || v[0].Problem == "" {
		t.Errorf("a proxy without its node must report it: %+v", v)
	}
}
