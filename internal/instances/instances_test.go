package instances

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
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

// newManager uses a short root: Lima's socket paths must fit under it.
func newManager(t *testing.T) (*Manager, *fakeController) {
	t.Helper()
	root, err := os.MkdirTemp("", "ci")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	controller := &fakeController{states: map[string]State{}}
	check := func(string) error { return nil }
	return &Manager{Root: filepath.Join(root, "c"), Controller: controller, CheckPaths: check}, controller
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
	if _, err := m.Create("alpha"); err == nil {
		t.Fatal("created an instance whose sockets cannot fit")
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Root, instancesDir)); len(entries) != 0 {
		t.Errorf("profile left behind: %v", entries)
	}
}

func TestCreateWritesIndependentProfile(t *testing.T) {
	m, _ := newManager(t)
	a, err := m.Create("  工作  ")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Create("个人")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "工作" || !validID(a.ID) || a.ID == b.ID {
		t.Fatalf("instances: %+v %+v", a, b)
	}
	for _, inst := range []Instance{a, b} {
		cfg, err := cage.Load(m.ConfigPath(inst))
		if err != nil {
			t.Fatalf("%s config: %v", inst.Name, err)
		}
		port := proxyPortOf(m.Profile(inst))
		if port < proxyPortFirst || port > proxyPortLast || !strings.Contains(cfg.ProxyURL, ":"+strconv.Itoa(port)) {
			t.Errorf("%s: port %d, proxy %s", inst.Name, port, cfg.ProxyURL)
		}
	}
	if proxyPortOf(m.Profile(a)) == proxyPortOf(m.Profile(b)) {
		t.Errorf("two instances share proxy port %d", proxyPortOf(m.Profile(a)))
	}
	if proxyPortOf(m.Profile(a)) == proxyPortOf(m.Root) {
		t.Error("an instance took the default profile's port")
	}
	auth := func(inst Instance) string { return readAuth(t, m.Profile(inst)) }
	if auth(a) == auth(b) {
		t.Error("instances share a proxy credential")
	}
}

func readAuth(t *testing.T, profile string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(profile, "proxy", "sources.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(b), `"auth": "`)
	if !ok {
		t.Fatalf("no auth in %s", b)
	}
	return after[:strings.Index(after, `"`)]
}

func TestCreateRejectsBadAndDuplicateNames(t *testing.T) {
	m, _ := newManager(t)
	if _, err := m.Create("Work"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "   ", "work", "WORK", "default", "Default", "a\nb", strings.Repeat("长", maxNameRunes+1)} {
		if _, err := m.Create(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	list, err := m.List(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
}

func TestResolve(t *testing.T) {
	m, _ := newManager(t)
	a, _ := m.Create("alpha")
	b, _ := m.Create("beta")
	for selector, want := range map[string]string{
		a.ID: a.ID, "ALPHA": a.ID, "Beta": b.ID, "default": DefaultID, "DEFAULT": DefaultID, a.ID[:4]: a.ID,
	} {
		got, err := m.Resolve(selector)
		if err != nil || got.ID != want {
			t.Errorf("%q: %+v %v", selector, got, err)
		}
	}
	if _, err := m.Resolve("nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := m.Resolve(""); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty: %v", err)
	}
	if _, err := m.Resolve("a"); err == nil { // single character: no prefix match
		t.Error("one-character prefix matched")
	}
}

func TestRename(t *testing.T) {
	m, _ := newManager(t)
	a, _ := m.Create("alpha")
	m.Create("beta")
	if _, err := m.Rename("alpha", "beta"); err == nil {
		t.Error("renamed onto another instance's name")
	}
	if _, err := m.Rename("default", "x"); err == nil {
		t.Error("renamed the default instance")
	}
	got, err := m.Rename(a.ID, "gamma")
	if err != nil || got.Name != "gamma" || got.ID != a.ID {
		t.Fatalf("rename: %+v %v", got, err)
	}
	if _, err := m.Rename("gamma", "GAMMA"); err != nil {
		t.Errorf("case-only rename of itself: %v", err)
	}
}

func TestStartStopUseTheInstanceProfile(t *testing.T) {
	m, fake := newManager(t)
	a, _ := m.Create("alpha")
	ctx := context.Background()
	if err := m.Start(ctx, "alpha", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(ctx, a.ID, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "default", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []call{{"start", m.Profile(a)}, {"stop", m.Profile(a)}, {"start", filepath.Clean(m.Root)}}
	if len(fake.calls) != len(want) {
		t.Fatalf("calls: %+v", fake.calls)
	}
	for i := range want {
		if fake.calls[i] != want[i] {
			t.Errorf("call %d: %+v, want %+v", i, fake.calls[i], want[i])
		}
	}
	if err := m.Start(ctx, "missing", io.Discard, io.Discard); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown instance: %v", err)
	}
}

func TestDelete(t *testing.T) {
	m, fake := newManager(t)
	a, _ := m.Create("alpha")
	b, _ := m.Create("beta")
	ctx := context.Background()
	if err := m.Delete(ctx, "default"); err == nil {
		t.Error("deleted the default instance")
	}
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
	// The name and the proxy port are free again.
	c, err := m.Create("alpha")
	if err != nil || proxyPortOf(m.Profile(c)) == proxyPortOf(m.Profile(b)) {
		t.Errorf("recreate: %+v %v", c, err)
	}
}

func TestDeleteRefusesWhenStateUnknown(t *testing.T) {
	m, fake := newManager(t)
	a, _ := m.Create("alpha")
	fake.failing = errors.New("cannot probe")
	if err := m.Delete(context.Background(), "alpha"); err == nil {
		t.Error("deleted an instance whose state is unknown")
	}
	if _, err := os.Stat(m.Profile(a)); err != nil {
		t.Error(err)
	}
}

func TestInterruptedDeleteCanFinish(t *testing.T) {
	m, _ := newManager(t)
	a, _ := m.Create("alpha")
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
	profile := filepath.Join(root, "instances", "abcd1234")
	mine := filepath.Join(root, "my-project")
	for _, dir := range []string{profile, mine} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(profile, "environment.json"), []byte(`{"directory": `+quote(mine)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeProfile(profile, "abcd1234"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a directory the user chose was removed: %v", err)
	}
	if err := removeProfile(filepath.Join(root, "instances", "other"), "abcd1234"); err == nil {
		t.Error("removed a profile whose directory does not match the id")
	}
}

func quote(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

func TestClone(t *testing.T) {
	m, fake := newManager(t)
	src, _ := m.Create("alpha")
	ctx := context.Background()
	var cloned [][2]string
	m.Cloner = func(_ context.Context, from, to string) error {
		cloned = append(cloned, [2]string{from, to})
		return os.WriteFile(filepath.Join(to, "vm-copied"), nil, 0o600)
	}
	fake.states[m.Profile(src)] = State{Service: true}
	if _, err := m.Clone(ctx, "alpha", "copy"); err == nil {
		t.Error("cloned a running instance")
	}
	if len(cloned) != 0 {
		t.Error("the cloner ran for a running instance")
	}
	fake.states[m.Profile(src)] = State{}
	dst, err := m.Clone(ctx, "alpha", "copy")
	if err != nil {
		t.Fatal(err)
	}
	if dst.ClonedFrom != src.ID || len(cloned) != 1 || cloned[0] != [2]string{m.Profile(src), m.Profile(dst)} {
		t.Errorf("clone: %+v %v", dst, cloned)
	}
	if proxyPortOf(m.Profile(dst)) == proxyPortOf(m.Profile(src)) || readAuth(t, m.Profile(dst)) == readAuth(t, m.Profile(src)) {
		t.Error("the copy shares the source's proxy port or credential")
	}
	if _, err := os.Stat(filepath.Join(m.Profile(dst), "vm-copied")); err != nil {
		t.Error(err)
	}
	got, _ := m.Resolve("copy")
	if got.ClonedFrom != src.ID {
		t.Errorf("not recorded: %+v", got)
	}
}

func TestFailedCloneLeavesNothingBehind(t *testing.T) {
	m, _ := newManager(t)
	m.Create("alpha")
	m.Cloner = func(context.Context, string, string) error { return ErrNoVM }
	if _, err := m.Clone(context.Background(), "alpha", "copy"); !errors.Is(err, ErrNoVM) {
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

func TestListReportsStateAndPorts(t *testing.T) {
	m, fake := newManager(t)
	a, _ := m.Create("alpha")
	fake.states[m.Profile(a)] = State{Service: true, VM: true}
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].Default || list[0].Profile != filepath.Clean(m.Root) || list[1].ID != a.ID {
		t.Fatalf("list: %+v", list)
	}
	if !list[1].State.VM || list[0].State.Running() || list[1].ProxyPort == 0 {
		t.Errorf("states: %+v", list)
	}
}

func TestConcurrentCreatesStayDistinct(t *testing.T) {
	m, _ := newManager(t)
	// Two managers on one root, as two `cage` processes would be.
	other := &Manager{Root: m.Root, Controller: m.Controller, CheckPaths: m.CheckPaths}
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
			if _, err := manager.Create(name); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}()
	}
	wg.Wait()
	list, err := m.List(context.Background())
	if err != nil || len(list) != len(names)+1 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	ports := map[int]string{}
	for _, info := range list {
		if prior, dup := ports[info.ProxyPort]; dup {
			t.Errorf("%s and %s share port %d", prior, info.Name, info.ProxyPort)
		}
		ports[info.ProxyPort] = info.Name
	}
}

func TestCorruptRegistryIsNotOverwritten(t *testing.T) {
	m, _ := newManager(t)
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.Root, registryFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create("alpha"); err == nil {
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
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(m.Root, lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create("alpha"); err != nil {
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
