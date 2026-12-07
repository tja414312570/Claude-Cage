package instances

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
)

type call struct{ op, profile string }

type fakeController struct {
	mu      sync.Mutex
	calls   []call
	states  map[string]State
	failing error
}

func (f *fakeController) record(op, profile string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{op, profile})
}

func (f *fakeController) State(_ context.Context, profile string) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[profile], f.failing
}

func (f *fakeController) Start(_ context.Context, profile string, _, _ io.Writer) error {
	f.record("start", profile)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[profile] = State{Service: true, VM: true}
	return nil
}

func (f *fakeController) Stop(_ context.Context, profile string, _, _ io.Writer) error {
	f.record("stop", profile)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[profile] = State{}
	return nil
}

func (f *fakeController) Open(_ context.Context, profile string, _, _ io.Writer) error {
	f.record("open", profile)
	return nil
}

// Proxies "Tokyo" (port 18100) and "Osaka" (port 18101), saved in the shared
// store without a core.
var testProxies = map[string]managedproxy.Listener{}

// newManager uses a short root: Lima's socket paths must fit under it.
func newManager(t *testing.T) (*Manager, *fakeController) {
	t.Helper()
	root, err := os.MkdirTemp("", "ci")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	root = filepath.Join(root, "c")
	hub := &proxyhub.Hub{Root: root}
	s := managedproxy.NewHubStore()
	if err := s.Import("lib", "", []byte("proxies:\n- {name: tokyo, type: socks5, server: 192.0.2.1, port: 1080}\n- {name: osaka, type: socks5, server: 192.0.2.2, port: 1080}\n"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
	s.Listeners = []managedproxy.Listener{
		{ID: "0000000a", Name: "Tokyo", Node: s.Sources[0].Nodes[0].ID, Port: 18100, Password: strings.Repeat("aa", 24)},
		{ID: "0000000b", Name: "Osaka", Node: s.Sources[0].Nodes[1].ID, Port: 18101, Password: strings.Repeat("bb", 24)},
	}
	if err := os.MkdirAll(managedproxy.Dir(hub.Profile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(hub.Profile()); err != nil {
		t.Fatal(err)
	}
	for _, l := range s.Listeners {
		testProxies[l.Name] = l
	}
	controller := &fakeController{states: map[string]State{}}
	check := func(string) error { return nil }
	return &Manager{Root: root, Controller: controller, CheckPaths: check, Proxies: hub}, controller
}

func create(t *testing.T, m *Manager, name string) Instance {
	t.Helper()
	inst, err := m.Create(name, "Tokyo")
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return inst
}

// A home directory this long still leaves room for Lima's longest socket.
func TestInstanceSocketPathsFitUnderALongHome(t *testing.T) {
	root := `C:\Users\` + strings.Repeat("u", 20) + `\.claude-cage`
	if filepath.Separator == '/' {
		root = "/Users/" + strings.Repeat("u", 20) + "/.claude-cage"
	}
	dir := filepath.Join(root, instancesDir, "abcdef", "state", "lima", "abcdef-12345678")
	if err := cage.ValidateLimaSocketPath(dir); err != nil {
		t.Errorf("a 20-character user name no longer fits: %v", err)
	}
}

func TestCreateFailsWhenLimaSocketPathsAreTooLong(t *testing.T) {
	m, _ := newManager(t)
	m.CheckPaths = nil
	m.Root = filepath.Join(m.Root, strings.Repeat("d", 120))
	if _, err := m.Create("alpha", "Tokyo"); err == nil {
		t.Fatal("created an instance whose sockets cannot fit")
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Root, instancesDir)); len(entries) != 0 {
		t.Errorf("profile left behind: %v", entries)
	}
}

func TestCreateBindsTheInstanceToItsProxy(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "  工作  ")
	b, err := m.Create("个人", "0000000b")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "工作" || !validID(a.ID) || a.ID == b.ID || a.Proxy != "0000000a" || b.Proxy != "0000000b" {
		t.Fatalf("instances: %+v %+v", a, b)
	}
	for _, pair := range []struct {
		inst  Instance
		proxy managedproxy.Listener
	}{{a, testProxies["Tokyo"]}, {b, testProxies["Osaka"]}} {
		inst, proxy := pair.inst, pair.proxy
		cfg, err := cage.Load(m.ConfigPath(inst))
		if err != nil {
			t.Fatalf("%s config: %v", inst.Name, err)
		}
		bound, err := m.Proxies.Find(proxy.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ProxyURL != proxy.Endpoint() || cfg.ProxyRevision != managedproxy.BoundRevision(bound) {
			t.Errorf("%s points at %s", inst.Name, cfg.ProxyURL)
		}
		// The shared check of the gate accepts what was written.
		if err := cfg.RequireManagedProxy(m.Profile(inst)); err != nil {
			t.Errorf("%s: %v", inst.Name, err)
		}
		if _, err := os.Stat(filepath.Join(managedproxy.Dir(m.Profile(inst)), "sources.json")); !os.IsNotExist(err) {
			t.Errorf("%s has a proxy store of its own", inst.Name)
		}
	}
}

func TestCreateNeedsAProxy(t *testing.T) {
	m, _ := newManager(t)
	for _, proxy := range []string{"", "nowhere"} {
		if _, err := m.Create("x", proxy); err == nil {
			t.Errorf("created with proxy %q", proxy)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Root, instancesDir)); len(entries) != 0 {
		t.Errorf("a refused create left %v", entries)
	}
}

func TestCreateInheritsBaseGuestAccounts(t *testing.T) {
	m, _ := newManager(t)
	if err := m.EnsureBase("Tokyo"); err != nil {
		t.Fatal(err)
	}
	base, err := guestprofile.Create(m.BaseProfile(), guestprofile.Options{
		Hostname:        "BASE-GUEST",
		Username:        "basework",
		BrowserUsername: "baseweb",
	})
	if err != nil {
		t.Fatal(err)
	}
	inst := create(t, m, "inherits accounts")
	got, err := guestprofile.Load(m.Profile(inst))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != *base {
		t.Fatalf("instance profile = %+v, want base profile %+v", got, base)
	}
}

func TestVMMarkersFollowACloneToItsNewName(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	from := state.Dir(src)
	for kind, value := range map[string]string{
		state.VersionOf: "1796348313\n",
		state.BuiltByOf: "0.2.4\n",
		state.SSHFSOf:   "1\n",
		state.TermOf:    "xterm-256color\n",
		state.PolicyOf:  "stale-source-policy\n",
	} {
		if err := from.Write(kind+"old-vm", []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := inheritVMMarkers(src, dst, "old-vm", "new-vm"); err != nil {
		t.Fatal(err)
	}
	to := state.Dir(dst)
	for _, kind := range []string{state.VersionOf, state.BuiltByOf, state.SSHFSOf, state.TermOf} {
		if got, want := to.ReadMarker(kind, "new-vm"), from.ReadMarker(kind, "old-vm"); got != want {
			t.Errorf("%s = %q, want %q", kind, got, want)
		}
	}
	if got := to.ReadMarker(state.PolicyOf, "new-vm"); got != "" {
		t.Errorf("source policy leaked into clone: %q", got)
	}
}

func TestCreateRejectsBadAndDuplicateNames(t *testing.T) {
	m, _ := newManager(t)
	create(t, m, "Work")
	for _, name := range []string{"", "   ", "work", "WORK", "a\nb", strings.Repeat("长", maxNameRunes+1)} {
		if _, err := m.Create(name, "Tokyo"); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	list, err := m.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
}

func TestNoDefaultInstance(t *testing.T) {
	m, _ := newManager(t)
	if list, _ := m.List(context.Background()); len(list) != 0 {
		t.Errorf("an empty manager lists %+v", list)
	}
	if _, err := m.Resolve("default"); !errors.Is(err, ErrNotFound) {
		t.Errorf("default: %v", err)
	}
}

func TestLegacyRootBecomesTheDefaultInstance(t *testing.T) {
	m, _ := newManager(t)
	if err := os.WriteFile(filepath.Join(m.Root, "config.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.Root, "state", "lima", "existing-vm"), 0o700); err != nil {
		t.Fatal(err)
	}
	added, err := m.EnsureDefault()
	if err != nil || !added {
		t.Fatalf("default registration: %v %v", added, err)
	}
	inst, err := m.Resolve(DefaultID)
	if err != nil || inst.ID != DefaultID || inst.Name != DefaultName {
		t.Fatalf("default: %+v %v", inst, err)
	}
	if got := m.Profile(inst); got != filepath.Clean(m.Root) {
		t.Errorf("default profile %q, want the root %q", got, m.Root)
	}
	if added, err := m.EnsureDefault(); err != nil || added {
		t.Errorf("registered twice: %v %v", added, err)
	}
	if err := m.Delete(context.Background(), DefaultID); err == nil || !strings.Contains(err.Error(), "不能删除") {
		t.Errorf("deleted the default environment: %v", err)
	}
}

func TestConfigOnlyHubRootIsNotAnInstance(t *testing.T) {
	m, controller := newManager(t)
	work := create(t, m, "work")
	for _, name := range []string{"config.json", "environment.json", "workbench.json"} {
		if err := os.WriteFile(filepath.Join(m.Root, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(m.Root, "state", "lima", "_config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if added, err := m.EnsureDefault(); err != nil || added {
		t.Fatalf("setup files registered a default instance: %v %v", added, err)
	}
	// Simulate the stale row produced by an earlier Hub, with a root controller
	// still running. The registry is cleaned only after that controller stops.
	if err := m.mutate(func(reg *registry) error {
		reg.Instances = append(reg.Instances, Instance{ID: DefaultID, Name: DefaultName})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.Root, "control.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	controller.states[m.Root] = State{Service: true}
	if _, err := m.Resolve(DefaultID); err != nil {
		t.Fatalf("removed an active root controller: %v", err)
	}
	controller.states[m.Root] = State{}
	for range 2 {
		list, err := m.Registered()
		if err != nil || len(list) != 1 || list[0].ID != work.ID {
			t.Fatalf("inventory after repair: %+v %v", list, err)
		}
	}
	if _, err := m.Resolve(DefaultID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale row still resolves: %v", err)
	}
	for _, path := range []string{m.ConfigPath(work), filepath.Join(m.Root, "config.json"), filepath.Join(m.Root, "environment.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("reconciliation touched %s: %v", path, err)
		}
	}
}

func TestLegacyRootRecoveryRecordsKeepDefaultInstance(t *testing.T) {
	for _, name := range []string{"environment-storage.json", "environment-storage-pending.json", "container.json", "account.json", "projects.json", "workbench.json"} {
		t.Run(name, func(t *testing.T) {
			m, _ := newManager(t)
			if err := os.WriteFile(filepath.Join(m.Root, "config.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(m.Root, name), []byte(`{"workspace":"legacy-project"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Resolve(DefaultID); err != nil {
				t.Fatalf("legacy root with %s disappeared: %v", name, err)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "alpha")
	b := create(t, m, "beta")
	for selector, want := range map[string]string{a.ID: a.ID, "ALPHA": a.ID, "Beta": b.ID, a.ID[:4]: a.ID} {
		got, err := m.Resolve(selector)
		if err != nil || got.ID != want {
			t.Errorf("%q: %+v %v", selector, got, err)
		}
	}
	for _, selector := range []string{"nothing", "", "a"} {
		if _, err := m.Resolve(selector); err == nil {
			t.Errorf("%q resolved", selector)
		}
	}
}

func TestRename(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "alpha")
	create(t, m, "beta")
	if _, err := m.Rename("alpha", "beta"); err == nil {
		t.Error("renamed onto another instance's name")
	}
	got, err := m.Rename(a.ID, "gamma")
	if err != nil || got.Name != "gamma" || got.ID != a.ID || got.Proxy != a.Proxy {
		t.Fatalf("rename: %+v %v", got, err)
	}
	if _, err := m.Rename("gamma", "GAMMA"); err != nil {
		t.Errorf("case-only rename of itself: %v", err)
	}
}

func TestStartStopUseTheInstanceProfile(t *testing.T) {
	m, fake := newManager(t)
	a := create(t, m, "alpha")
	ctx := context.Background()
	if err := m.Start(ctx, "alpha", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(ctx, a.ID, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []call{{"start", m.Profile(a)}, {"stop", m.Profile(a)}}
	if len(fake.calls) != len(want) || fake.calls[0] != want[0] || fake.calls[1] != want[1] {
		t.Fatalf("calls: %+v", fake.calls)
	}
	if err := m.Start(ctx, "missing", io.Discard, io.Discard); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown instance: %v", err)
	}
}

func TestSetProxyRebindsAStoppedInstance(t *testing.T) {
	m, fake := newManager(t)
	a := create(t, m, "alpha")
	ctx := context.Background()
	fake.states[m.Profile(a)] = State{VM: true}
	if _, err := m.SetProxy(ctx, "alpha", "Osaka"); err == nil {
		t.Error("rebound a running instance")
	}
	fake.states[m.Profile(a)] = State{}
	got, err := m.SetProxy(ctx, "alpha", "Osaka")
	if err != nil || got.Proxy != "0000000b" {
		t.Fatalf("set proxy: %+v %v", got, err)
	}
	cfg, _ := cage.Load(m.ConfigPath(a))
	if cfg.ProxyURL != testProxies["Osaka"].Endpoint() {
		t.Errorf("config still points at %s", cfg.ProxyURL)
	}
	if users, _ := m.ProxyUsers("0000000a"); len(users) != 0 {
		t.Errorf("Tokyo still used by %v", users)
	}
	if users, _ := m.ProxyUsers("0000000b"); len(users) != 1 || users[0] != "alpha" {
		t.Errorf("Osaka users %v", users)
	}
}

func TestListShowsTheBoundProxy(t *testing.T) {
	m, fake := newManager(t)
	a := create(t, m, "alpha")
	fake.states[m.Profile(a)] = State{Service: true, VM: true}
	list, err := m.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if got := list[0]; got.ProxyName != "Tokyo" || got.ProxyPort != 18100 || got.ProxyProblem != "" || !got.State.VM {
		t.Errorf("info: %+v", got)
	}
	// The proxy is deleted in proxy management: the list says why it is offline.
	hub := m.Proxies.(*proxyhub.Hub)
	s, _ := hub.Load()
	s.Listeners = []managedproxy.Listener{}
	if err := s.Save(hub.Profile()); err != nil {
		t.Fatal(err)
	}
	list, _ = m.List(context.Background())
	if list[0].ProxyProblem == "" {
		t.Error("a deleted proxy is not reported")
	}
}

func TestDelete(t *testing.T) {
	m, fake := newManager(t)
	a := create(t, m, "alpha")
	b := create(t, m, "beta")
	ctx := context.Background()
	fake.states[m.Profile(a)] = State{VM: true}
	if err := m.Delete(ctx, "alpha"); err == nil || !strings.Contains(err.Error(), "运行") {
		t.Errorf("deleted a running instance: %v", err)
	}
	if _, err := os.Stat(m.Profile(a)); err != nil {
		t.Errorf("a running instance lost its files: %v", err)
	}
	fake.states[m.Profile(a)] = State{}
	if err := m.Delete(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Profile(a)); !os.IsNotExist(err) {
		t.Errorf("profile remains: %v", err)
	}
	if _, err := m.Resolve("alpha"); !errors.Is(err, ErrNotFound) {
		t.Errorf("still listed: %v", err)
	}
	if _, err := os.Stat(m.Profile(b)); err != nil {
		t.Errorf("another instance was touched: %v", err)
	}
	if users, _ := m.ProxyUsers("0000000a"); len(users) != 1 || users[0] != "beta" {
		t.Errorf("users after delete: %v", users)
	}
	// Deleting an instance never touches the shared proxy.
	if _, err := m.Proxies.Find("Tokyo"); err != nil {
		t.Errorf("the proxy went with the instance: %v", err)
	}
}

func TestDeleteRefusesWhenStateUnknown(t *testing.T) {
	m, fake := newManager(t)
	a := create(t, m, "alpha")
	fake.failing = errors.New("cannot probe")
	if err := m.Delete(context.Background(), "alpha"); err == nil {
		t.Error("deleted an instance whose state is unknown")
	}
	if _, err := os.Stat(m.Profile(a)); err != nil {
		t.Error(err)
	}
}

func TestReinitializeKeepsIdentityAndProxyButRebuildsTheProfile(t *testing.T) {
	m, _ := newManager(t)
	inst := create(t, m, "alpha")
	if err := os.WriteFile(filepath.Join(m.Profile(inst), "old-marker"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	repaired, err := m.Reinitialize(context.Background(), inst.ID, &out, &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if repaired.ID != inst.ID || repaired.Name != inst.Name || repaired.Proxy != inst.Proxy || repaired.Created != inst.Created {
		t.Fatalf("identity changed: before=%+v after=%+v", inst, repaired)
	}
	if repaired.Reinitializing || repaired.Cloning || repaired.Deleting {
		t.Fatalf("temporary flags survived: %+v", repaired)
	}
	if _, err := os.Stat(filepath.Join(m.Profile(repaired), "old-marker")); !os.IsNotExist(err) {
		t.Fatalf("old profile data survived: %v", err)
	}
	if _, err := os.ReadFile(m.ConfigPath(repaired)); err != nil {
		t.Fatalf("new profile has no config: %v", err)
	}
	cfg, err := cage.Load(m.ConfigPath(repaired))
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := m.Proxies.Find(repaired.Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProxyURL != proxy.Endpoint() {
		t.Fatalf("proxy changed: %s, want %s", cfg.ProxyURL, proxy.Endpoint())
	}
	if _, err := m.Proxies.Find("Tokyo"); err != nil {
		t.Fatalf("shared proxy was removed: %v", err)
	}
	if !strings.Contains(out.String(), "保留代理") {
		t.Fatalf("progress does not explain proxy preservation:\n%s", out.String())
	}
}

func TestReinitializeRepairsMalformedLocks(t *testing.T) {
	m, _ := newManager(t)
	inst := create(t, m, "alpha")
	instanceLock := filepath.Join(m.Root, "locks", inst.ID+".lock")
	registryLock := filepath.Join(m.Root, lockFile)
	for _, path := range []string{instanceLock, registryLock} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Reinitialize(context.Background(), inst.ID, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	archived := 0
	for _, dir := range []string{filepath.Join(m.Root, "locks"), m.Root} {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".invalid-") {
				archived++
			}
		}
	}
	if archived != 2 {
		t.Fatalf("malformed locks archived = %d, want 2", archived)
	}
}

func TestReinitializeRefusesDefaultDeletingAndUnavailableProxy(t *testing.T) {
	m, _ := newManager(t)
	if _, err := m.Reinitialize(context.Background(), DefaultID, io.Discard, io.Discard); err == nil {
		t.Fatal("reinitialized the default environment")
	}
	inst := create(t, m, "alpha")
	if err := m.mutate(func(reg *registry) error {
		reg.Instances[0].Deleting = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Reinitialize(context.Background(), inst.ID, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "删除") {
		t.Fatalf("reinitialized a deleting instance: %v", err)
	}
	if err := m.mutate(func(reg *registry) error {
		reg.Instances[0].Deleting = false
		reg.Instances[0].Proxy = "missing"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Reinitialize(context.Background(), inst.ID, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "代理") {
		t.Fatalf("reinitialized with a missing proxy: %v", err)
	}
}

func TestInterruptedReinitializeCanRetry(t *testing.T) {
	m, _ := newManager(t)
	inst := create(t, m, "alpha")
	if err := m.mutate(func(reg *registry) error {
		reg.Instances[0].Reinitializing = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), inst.ID, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "重新初始化") {
		t.Fatalf("started an interrupted reinitialize: %v", err)
	}
	if _, err := m.Reinitialize(context.Background(), inst.ID, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedDeleteCanFinish(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "alpha")
	if err := m.mutate(func(reg *registry) error { reg.Instances[0].Deleting = true; return nil }); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := m.Start(ctx, "alpha", io.Discard, io.Discard); err == nil {
		t.Error("started an instance being deleted")
	}
	if err := m.Delete(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Profile(a)); !os.IsNotExist(err) {
		t.Error("profile remains")
	}
}

func TestRemoveProfileKeepsUserChosenDirectories(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "inst", "abcd12")
	mine := filepath.Join(root, "my-project")
	for _, dir := range []string{profile, mine} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(profile, "environment.json"), []byte(`{"directory": `+quote(mine)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeProfile(profile, "abcd12"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a directory the user chose was removed: %v", err)
	}
	if err := removeProfile(filepath.Join(root, "inst", "other"), "abcd12"); err == nil {
		t.Error("removed a profile whose directory does not match the id")
	}
}

func quote(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

func TestClone(t *testing.T) {
	m, fake := newManager(t)
	src := create(t, m, "alpha")
	ctx := context.Background()
	var cloned [][2]string
	m.Cloner = func(_ context.Context, from, to string) error {
		cloned = append(cloned, [2]string{from, to})
		return os.WriteFile(filepath.Join(to, "vm-copied"), nil, 0o600)
	}
	fake.states[m.Profile(src)] = State{Service: true}
	if _, err := m.Clone(ctx, "alpha", "copy", "Osaka"); err == nil {
		t.Error("cloned a running instance")
	}
	fake.states[m.Profile(src)] = State{}
	if _, err := m.Clone(ctx, "alpha", "copy", ""); err == nil {
		t.Error("cloned without choosing a proxy")
	}
	if len(cloned) != 0 {
		t.Error("the cloner ran for a refused copy")
	}
	dst, err := m.Clone(ctx, "alpha", "copy", "Osaka")
	if err != nil {
		t.Fatal(err)
	}
	if dst.ClonedFrom != src.ID || dst.Cloning || dst.Proxy != "0000000b" || len(cloned) != 1 || cloned[0] != [2]string{m.Profile(src), m.Profile(dst)} {
		t.Errorf("clone: %+v %v", dst, cloned)
	}
	if _, err := os.Stat(filepath.Join(m.Profile(dst), "vm-copied")); err != nil {
		t.Error(err)
	}
	cfg, _ := cage.Load(m.ConfigPath(dst))
	if cfg.ProxyURL != testProxies["Osaka"].Endpoint() {
		t.Errorf("the copy leaves through %s", cfg.ProxyURL)
	}
}

func TestFailedCloneLeavesNothingBehind(t *testing.T) {
	m, _ := newManager(t)
	create(t, m, "alpha")
	m.Cloner = func(context.Context, string, string) error { return ErrNoVM }
	if _, err := m.Clone(context.Background(), "alpha", "copy", "Tokyo"); !errors.Is(err, ErrNoVM) {
		t.Fatalf("error: %v", err)
	}
	if _, err := m.Resolve("copy"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the failed copy is listed: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(m.Root, instancesDir))
	if len(entries) != 1 {
		t.Errorf("leftover directories: %v", entries)
	}
}

type gatedController struct {
	*fakeController
	entered chan struct{}
	release chan struct{}
}

func (g *gatedController) Start(ctx context.Context, profile string, out, errOut io.Writer) error {
	g.entered <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.fakeController.Start(ctx, profile, out, errOut)
}

func TestLifecycleOperationsOfOneInstanceDoNotOverlap(t *testing.T) {
	m, fake := newManager(t)
	create(t, m, "alpha")
	gated := &gatedController{fakeController: fake, entered: make(chan struct{}, 1), release: make(chan struct{})}
	m.Controller = gated
	ctx := context.Background()
	started := make(chan error, 1)
	go func() { started <- m.Start(ctx, "alpha", io.Discard, io.Discard) }()
	<-gated.entered
	stopped := make(chan error, 1)
	go func() { stopped <- m.Stop(ctx, "alpha", io.Discard, io.Discard) }()
	select {
	case err := <-stopped:
		t.Fatalf("stop ran while start held the instance: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(gated.release)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.calls) != 2 || fake.calls[0].op != "start" || fake.calls[1].op != "stop" {
		t.Errorf("operations ran out of order: %+v", fake.calls)
	}
}

func TestLegacyTrustedDeviceAccountDoesNotBlockBase(t *testing.T) {
	m, _ := newManager(t)
	const validShape = `{"version":1,"username":"本机用户","trusted_device":"abc","salt":"AAAAAAAAAAAAAAAAAAAAAA==","nonce":"AAAAAAAAAAAAAAAA","sealed_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`
	if err := os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(validShape), 0o600); err != nil {
		t.Fatal(err)
	}
	exists, err := m.AccountExists()
	if err != nil || !exists {
		t.Fatalf("a trusted-device account was treated as absent: %v %v", exists, err)
	}
	shareable, err := m.ShareableAccount()
	if err != nil || shareable {
		t.Fatalf("a trusted-device account was offered for copying: %v %v", shareable, err)
	}
	if err := m.EnsureBase("Tokyo"); err != nil {
		t.Fatalf("legacy account state blocked the account-free base: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.BaseProfile(), "config.json")); err != nil {
		t.Errorf("base configuration was not written: %v", err)
	}
}

func TestCorruptLegacyAccountDoesNotBlockBase(t *testing.T) {
	m, _ := newManager(t)
	if err := os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(`{"version":1,"username":"demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AccountExists(); err == nil || !strings.Contains(err.Error(), "账户文件损坏") {
		t.Fatalf("a truncated account looked usable: %v", err)
	}
	if err := m.EnsureBase("Tokyo"); err != nil {
		t.Fatalf("a legacy account file blocked the account-free base: %v", err)
	}
}

func TestUnfinishedCloneCannotStart(t *testing.T) {
	m, _ := newManager(t)
	create(t, m, "alpha")
	if err := m.mutate(func(reg *registry) error { reg.Instances[0].Cloning = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), "alpha", io.Discard, io.Discard); err == nil {
		t.Error("started a copy whose virtual machine is incomplete")
	}
}

func TestConcurrentCreatesStayDistinct(t *testing.T) {
	m, _ := newManager(t)
	// Two managers on one root, as two `cage` processes would be.
	other := &Manager{Root: m.Root, Controller: m.Controller, CheckPaths: m.CheckPaths, Proxies: m.Proxies}
	var wg sync.WaitGroup
	names := []string{"a", "b", "c", "d", "e", "f"}
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager := m
			if i%2 == 1 {
				manager = other
			}
			if _, err := manager.Create(name, "Tokyo"); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}()
	}
	wg.Wait()
	list, err := m.List(context.Background())
	if err != nil || len(list) != len(names) {
		t.Fatalf("list: %d %v", len(list), err)
	}
	if users, _ := m.ProxyUsers("0000000a"); len(users) != len(names) {
		t.Errorf("Tokyo users: %v", users)
	}
}

func TestCorruptRegistryIsNotOverwritten(t *testing.T) {
	m, _ := newManager(t)
	path := filepath.Join(m.Root, registryFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create("alpha", "Tokyo"); err == nil {
		t.Error("created over a corrupt registry")
	}
	if b, _ := os.ReadFile(path); string(b) != "{not json" {
		t.Errorf("registry rewritten: %q", b)
	}
	entries, _ := os.ReadDir(filepath.Join(m.Root, instancesDir))
	if len(entries) != 0 {
		t.Errorf("profile made despite the failure: %v", entries)
	}
}

func TestStaleLockIsBroken(t *testing.T) {
	m, _ := newManager(t)
	lock := filepath.Join(m.Root, lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create("alpha", "Tokyo"); err != nil {
		t.Errorf("stale lock blocked a create: %v", err)
	}
}

func TestEnvForReplacesProfileVariables(t *testing.T) {
	env := envFor([]string{"PATH=/bin", "CLAUDE_CAGE_CONFIG=/other/config.json", "CAGE_LIMA_CACHE_DIR=/x", "CAGE_LOGICAL_LIMA_HOME=/y", "CLAUDE_CAGE_JOB_ID=7", "HOME=/h"}, "/me/config.json")
	got := strings.Join(env, "|")
	if got != "PATH=/bin|HOME=/h|CLAUDE_CAGE_CONFIG=/me/config.json" {
		t.Errorf("env: %s", got)
	}
}

func TestInstanceCommandsRunOutsideTheCageSourceTree(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "inst", "abc123")
	workdir := instanceWorkdir(profile)
	if workdir == profile || strings.HasPrefix(workdir, profile+string(filepath.Separator)) {
		t.Fatalf("instance workdir is inside the profile: %q", workdir)
	}
	if filepath.Base(workdir) != "abc123" {
		t.Fatalf("unexpected instance workdir: %q", workdir)
	}
}

func TestInstanceWorkdirAvoidsTheExecutableDirectory(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "_output", "hub", "inst", "abc123")
	exe := filepath.Join(root, "_output", "cage.exe")
	workdir := instanceWorkdirFor(profile, exe)
	if strings.HasPrefix(workdir, filepath.Join(root, "_output")+string(filepath.Separator)) {
		t.Fatalf("workdir remained inside the executable directory: %q", workdir)
	}
}
