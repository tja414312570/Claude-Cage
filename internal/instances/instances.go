// Package instances runs several independent Cage environments side by side.
//
// An instance is one Cage profile: its own configuration directory, control
// service, virtual machine, proxy and network egress. The default profile
// (~/.claude-cage) is always instance "default"; every other instance lives
// in <root>/inst/<id>. The manager creates, starts, stops, clones and
// deletes instances by driving the same `cage` commands a user would run
// with CLAUDE_CAGE_CONFIG set to that profile, so each instance keeps the
// isolation guarantees of a single Cage.
package instances

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

const (
	registryFile = "instances.json"
	lockFile     = "instances.lock"
	// Short names keep Lima's socket paths under the 107 bytes it allows.
	instancesDir = "inst"
	maxNameRunes = 40
	registryMax  = 1 << 20
	// DefaultID is the legacy single environment at the root. It appears in
	// the platform inventory but keeps its original profile directory.
	DefaultID   = "default"
	DefaultName = "默认环境"
)

// Instance is one entry of the registry.
type Instance struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Created    string `json:"created,omitempty"`
	ClonedFrom string `json:"cloned_from,omitempty"`
	// Deleting marks an instance whose removal began and may need finishing.
	Deleting bool `json:"deleting,omitempty"`
	// Cloning marks a copy whose virtual machine is still being copied. It
	// cannot be started; if the copy was interrupted it can be reinitialized
	// or deleted.
	Cloning bool `json:"cloning,omitempty"`
	// Reinitializing marks a repair that is replacing the profile with a
	// clean one. If interrupted, reinitialize again to finish it.
	Reinitializing bool `json:"reinitializing,omitempty"`
	// Proxy is the id of the shared proxy the instance is bound to. All of
	// its traffic leaves through it.
	Proxy              string `json:"proxy,omitempty"`
	SettingsRevision   uint64 `json:"settings_revision,omitempty"`
	RuntimeRevision    uint64 `json:"runtime_revision,omitempty"`
	AppliedRevision    uint64 `json:"applied_revision,omitempty"`
	CreatedRequest     string `json:"created_request,omitempty"`
	CreatedFingerprint string `json:"created_fingerprint,omitempty"`
	// Group and Tags organize instances for batch work. They are labels only:
	// nothing about the instance's environment depends on them.
	Group string   `json:"group,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

type registry struct {
	Version   int        `json:"version"`
	Instances []Instance `json:"instances"`
}

// State is what runs for one profile.
type State struct {
	// Service is the instance's control service.
	Service bool `json:"service"`
	// VM is its virtual machine.
	VM bool `json:"vm"`
}

// Running reports whether anything of the instance is still running.
func (s State) Running() bool { return s.Service || s.VM }

// Info is an instance together with where it is and what runs.
type Info struct {
	Instance
	Default bool   `json:"default,omitempty"`
	Profile string `json:"profile"`
	State   State  `json:"state"`
	// StateError is why State could not be read; State is then unreliable.
	StateError string `json:"state_error,omitempty"`
	// The bound proxy as the instance sees it.
	ProxyName       string `json:"proxy_name,omitempty"`
	ProxyPort       int    `json:"proxy_port,omitempty"`
	ProxyProblem    string `json:"proxy_problem,omitempty"`
	ExitIP          string `json:"exit_ip,omitempty"`
	ExitCountry     string `json:"exit_country,omitempty"`
	ExitCountryName string `json:"exit_country_name,omitempty"`
}

// Proxies is the proxy management an instance is bound through.
type Proxies interface {
	// Find resolves a proxy by id or name, with its password.
	Find(selector string) (managedproxy.Listener, error)
	// Profile is the shared core's profile, recorded in every binding.
	Profile() string
}

// Controller starts, stops and inspects the processes of a profile.
type Controller interface {
	State(ctx context.Context, profile string) (State, error)
	Start(ctx context.Context, profile string, out, errOut io.Writer) error
	Stop(ctx context.Context, profile string, out, errOut io.Writer) error
	// Open brings the instance's workbench window forward.
	Open(ctx context.Context, profile string, out, errOut io.Writer) error
}

// Cloner copies the virtual machine of the stopped profile src to dst.
type Cloner func(ctx context.Context, src, dst string) error

// Manager owns the registry under Root.
type Manager struct {
	Root       string
	Controller Controller
	Cloner     Cloner
	Proxies    Proxies
	// Reidentifier gives an imported VM a new identity; nil uses Lima's
	// stopped-instance identity rotation.
	Reidentifier func(context.Context, string) error
	// BaseSource selects the built template a new instance copies. Empty
	// means the manager's own base profile.
	BaseSource func() string
	// CheckPaths validates a new profile's Lima socket paths; nil uses the
	// real check, cage.ValidateProfileLimaSocketPaths.
	CheckPaths func(profile string) error
	// AdoptVault moves an instance's own password vault to the shared one
	// and points the instance at it; nil leaves it.
	AdoptVault func(profile, shared string) error
	// Now is time.Now; tests replace it.
	Now func() time.Time

	mu sync.Mutex
}

// ErrNotFound is returned for a selector that matches no instance.
var ErrNotFound = errors.New("没有这个实例")

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Profile is the directory of the instance's profile.
func (m *Manager) Profile(inst Instance) string {
	if inst.ID == DefaultID {
		return filepath.Clean(m.Root)
	}
	return filepath.Join(m.Root, instancesDir, inst.ID)
}

// ConfigPath is the CLAUDE_CAGE_CONFIG value of the instance.
func (m *Manager) ConfigPath(inst Instance) string {
	return filepath.Join(m.Profile(inst), "config.json")
}

func (m *Manager) loadRegistry() (registry, error) {
	var reg registry
	b, err := os.ReadFile(filepath.Join(m.Root, registryFile))
	if errors.Is(err, os.ErrNotExist) {
		return registry{Version: 1, Instances: []Instance{}}, nil
	}
	if err != nil {
		return reg, err
	}
	if len(b) > registryMax || json.Unmarshal(b, &reg) != nil || reg.Version != 1 {
		return reg, errors.New("实例清单已损坏，现有文件未修改；请从备份恢复")
	}
	seen := map[string]bool{}
	for _, inst := range reg.Instances {
		if !validInstanceID(inst.ID) || seen[inst.ID] {
			return reg, errors.New("实例清单已损坏，现有文件未修改；请从备份恢复")
		}
		seen[inst.ID] = true
	}
	return reg, nil
}

func (m *Manager) saveRegistry(reg registry) error {
	reg.Version = 1
	if reg.Instances == nil {
		reg.Instances = []Instance{}
	}
	b, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	if err = host.EnsurePrivateDir(m.Root); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.Root, ".instances-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(m.Root, registryFile))
}

// mutate runs fn on the registry under the registry lock, and saves what fn
// left unless it failed. Other `cage` processes take the same lock.
func (m *Manager) mutate(fn func(*registry) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := host.EnsurePrivateDir(m.Root); err != nil {
		return err
	}
	unlock, err := acquireFileLock(filepath.Join(m.Root, lockFile))
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := m.loadRegistry()
	if err != nil {
		return err
	}
	if err = fn(&reg); err != nil {
		return err
	}
	return m.saveRegistry(reg)
}

// acquireFileLock serialises registry changes. The lock belongs to an open
// file, so the operating system releases it with a crashed process; its age
// is never used to decide that it is stale.
func acquireFileLock(path string) (func(), error) {
	return filelock.Acquire(context.Background(), path, 10*time.Second, "实例清单正被另一个 Cage 命令使用")
}

// Operation waits. A start copies or boots a whole environment, so another
// start may legitimately keep the lock for many minutes; file changes wait
// only for short operations.
const (
	lifecycleWait = 30 * time.Minute
	changeWait    = 5 * time.Minute
)

// lockInstances serialises the operations that change instances between
// processes: the command line, the Hub and MCP. Locks are taken in ID order,
// so a clone that locks two instances cannot deadlock against the reverse.
func (m *Manager) lockInstances(ctx context.Context, wait time.Duration, ids ...string) (func(), error) {
	unique := map[string]bool{}
	ordered := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && !unique[id] {
			unique[id] = true
			ordered = append(ordered, id)
		}
	}
	sort.Strings(ordered)
	releases := make([]func(), 0, len(ordered))
	release := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	for _, id := range ordered {
		unlock, err := filelock.Acquire(ctx, filepath.Join(m.Root, "locks", id+".lock"), wait,
			"这个实例上的另一个操作仍在进行")
		if err != nil {
			release()
			return nil, err
		}
		releases = append(releases, unlock)
	}
	return release, nil
}

// instanceByID is the registry entry after a lock was taken. The profile
// path is named by the ID, so a name given before the lock cannot make a
// command touch another instance after a concurrent rename.
func (m *Manager) instanceByID(id string) (Instance, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return Instance{}, err
	}
	for _, inst := range reg.Instances {
		if inst.ID == id {
			return inst, nil
		}
	}
	return Instance{}, ErrNotFound
}

// lockedInstance resolves an instance and holds its operation lock. The
// entry is re-read under the lock: a delete, clone or rename that finished
// while this command waited is seen here.
func (m *Manager) lockedInstance(ctx context.Context, selector string, wait time.Duration, allowUnusable bool) (Instance, func(), error) {
	inst, err := m.usable(selector)
	if err != nil {
		return Instance{}, nil, err
	}
	unlock, err := m.lockInstances(ctx, wait, inst.ID)
	if err != nil {
		return Instance{}, nil, err
	}
	current, err := m.instanceByID(inst.ID)
	if err == nil && !allowUnusable {
		switch {
		case current.Deleting:
			err = errors.New("这个实例正在删除，请重新执行删除")
		case current.Cloning:
			err = errors.New("这个实例的虚拟机仍在复制，或上次复制没有完成；等它完成，或将它删除")
		case current.Reinitializing:
			err = errors.New("这个实例正在重新初始化，或上次初始化没有完成；请重新执行重新初始化")
		}
	}
	if err == nil {
		err = m.recoverSettings(current)
	}
	if err != nil {
		unlock()
		return Instance{}, nil, err
	}
	return current, unlock, nil
}

func validID(id string) bool {
	if len(id) != 6 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validInstanceID accepts the reserved default id and six-hex ids.
func validInstanceID(id string) bool { return id == DefaultID || validID(id) }

func newID(taken func(string) bool) (string, error) {
	for range 16 {
		b := make([]byte, 3)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		if id := hex.EncodeToString(b); !taken(id) {
			return id, nil
		}
	}
	return "", errors.New("无法生成实例编号")
}

// validName trims and checks a user-chosen name.
func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n == 0 || n > maxNameRunes || !utf8.ValidString(name) {
		return "", fmt.Errorf("实例名称需为 1 到 %d 个字符", maxNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("实例名称不能包含控制字符")
		}
	}
	return name, nil
}

func (reg registry) nameTaken(name, except string) bool {
	for _, inst := range reg.Instances {
		if inst.ID != except && strings.EqualFold(inst.Name, name) {
			return true
		}
	}
	return false
}

// find resolves an id, a name, or a unique id prefix.
func (reg registry) find(selector string) (Instance, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return Instance{}, ErrNotFound
	}
	for _, inst := range reg.Instances {
		if inst.ID == selector {
			return inst, nil
		}
	}
	for _, inst := range reg.Instances {
		if strings.EqualFold(inst.Name, selector) {
			return inst, nil
		}
	}
	var match []Instance
	if len(selector) >= 2 {
		for _, inst := range reg.Instances {
			if strings.HasPrefix(inst.ID, strings.ToLower(selector)) {
				match = append(match, inst)
			}
		}
	}
	switch len(match) {
	case 0:
		return Instance{}, fmt.Errorf("%w：%s", ErrNotFound, selector)
	case 1:
		return match[0], nil
	}
	return Instance{}, fmt.Errorf("“%s”对应多个实例，请写完整的编号或名称", selector)
}

// Resolve finds the instance a user named.
func (m *Manager) Resolve(selector string) (Instance, error) {
	if _, err := m.EnsureDefault(); err != nil {
		return Instance{}, err
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return Instance{}, err
	}
	return reg.find(selector)
}

// Registered is every instance by creation time, without probing what runs.
func (m *Manager) Registered() ([]Instance, error) {
	if _, err := m.EnsureDefault(); err != nil {
		return nil, err
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	all := append([]Instance(nil), reg.Instances...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Created < all[j].Created })
	return all, nil
}

// List is every instance by creation time.
func (m *Manager) List(ctx context.Context) ([]Info, error) {
	if _, err := m.EnsureDefault(); err != nil {
		return nil, err
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	all := append([]Instance(nil), reg.Instances...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Created < all[j].Created })
	out := make([]Info, len(all))
	var wg sync.WaitGroup
	for i, inst := range all {
		out[i] = Info{Instance: inst, Default: inst.ID == DefaultID, Profile: m.Profile(inst)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			probe, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			state, err := m.Controller.State(probe, out[i].Profile)
			out[i].State = state
			if err != nil {
				out[i].StateError = err.Error()
			}
			out[i].ProxyName, out[i].ProxyPort, out[i].ProxyProblem = boundProxyOf(out[i].Profile)
		}()
	}
	wg.Wait()
	return out, nil
}

// Create makes an empty instance bound to a proxy of proxy management, with
// no virtual machine yet. The first `start` builds the environment; all of
// its traffic leaves through that proxy.
func (m *Manager) Create(name, proxy string) (Instance, error) { return m.create(name, proxy, false) }

// CreateFrom creates an empty instance that copies base when it first starts.
// The chosen base is recorded in the instance, so later rollbacks of the
// global default do not alter it.
func (m *Manager) CreateFrom(name, proxy, base string) (Instance, error) {
	return m.createFrom(name, proxy, false, base)
}

// CreateConfigured publishes only after the complete profile is saved.
func (m *Manager) CreateConfigured(name, proxy, base string, spec SettingsSpec) (Instance, error) {
	return m.CreateConfiguredRequest(name, proxy, base, "", spec)
}

func (m *Manager) CreateConfiguredRequest(name, proxy, base, requestID string, spec SettingsSpec) (Instance, error) {
	normalized, err := spec.normalized()
	if err != nil {
		return Instance{}, err
	}
	if len(requestID) > 128 {
		return Instance{}, errors.New("操作请求编号过长")
	}
	return m.prepareProfile(name, proxy, false, base, true, requestID, normalized)
}

// resolveProxy finds the proxy an instance is to be bound to.
func (m *Manager) resolveProxy(selector string) (managedproxy.Listener, error) {
	if m.Proxies == nil {
		return managedproxy.Listener{}, errors.New("代理管理不可用")
	}
	if strings.TrimSpace(selector) == "" {
		return managedproxy.Listener{}, errors.New("请为实例选择一个代理；可在代理管理中新建")
	}
	return m.Proxies.Find(selector)
}

func (m *Manager) create(name, proxy string, cloning bool) (Instance, error) {
	return m.createFrom(name, proxy, cloning, "")
}

func (m *Manager) createFrom(name, proxy string, cloning bool, base string, settings ...SettingsSpec) (Instance, error) {
	return m.prepareProfile(name, proxy, cloning, base, true, "", settings...)
}

func (m *Manager) prepareProfile(name, proxy string, cloning bool, base string, publish bool, requestID string, settings ...SettingsSpec) (Instance, error) {
	name, err := validName(name)
	if err != nil {
		return Instance{}, err
	}
	listener, err := m.resolveProxy(proxy)
	if err != nil {
		return Instance{}, err
	}
	var inst Instance
	var fingerprint string
	if requestID != "" {
		raw, _ := json.Marshal([]any{name, listener.ID, base, settings})
		fingerprint = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	err = m.mutate(func(reg *registry) error {
		for _, previous := range reg.Instances {
			if requestID != "" && previous.CreatedRequest == requestID {
				if previous.CreatedFingerprint != fingerprint {
					return ErrSettingsChanged
				}
				inst = previous
				return nil
			}
		}
		if reg.nameTaken(name, "") {
			return fmt.Errorf("已有名为“%s”的实例", name)
		}
		id, err := newID(func(id string) bool {
			for _, other := range reg.Instances {
				if other.ID == id {
					return true
				}
			}
			_, statErr := os.Lstat(filepath.Join(m.Root, instancesDir, id))
			return statErr == nil
		})
		if err != nil {
			return err
		}
		inst = Instance{ID: id, Name: name, Created: m.now().UTC().Format(time.RFC3339), Cloning: cloning, Proxy: listener.ID}
		inst.CreatedRequest, inst.CreatedFingerprint = requestID, fingerprint
		if err = m.initProfileFrom(inst, reg, listener, base); err != nil {
			_ = os.RemoveAll(m.Profile(inst))
			return err
		}
		if len(settings) != 0 {
			if err = settings[0].write(m.ConfigPath(inst)); err != nil {
				_ = os.RemoveAll(m.Profile(inst))
				return err
			}
		}
		if publish {
			reg.Instances = append(reg.Instances, inst)
		} else if err := managedproxy.Write(filepath.Join(m.Profile(inst), "import-staging.json"), []byte("{}\n")); err != nil {
			return err
		}
		return nil
	})
	if err != nil && validID(inst.ID) {
		// A failed save leaves a profile the registry does not know about.
		// Remove only what this call made; a concurrent command cannot have
		// published the same random id under the registry lock.
		if _, known := m.instanceByID(inst.ID); errors.Is(known, ErrNotFound) {
			_ = os.RemoveAll(m.Profile(inst))
		}
	}
	return inst, err
}

// Rename changes the name of an instance; its id and data stay.
func (m *Manager) Rename(selector, name string) (Instance, error) {
	name, err := validName(name)
	if err != nil {
		return Instance{}, err
	}
	var renamed Instance
	err = m.mutate(func(reg *registry) error {
		inst, err := reg.find(selector)
		if err != nil {
			return err
		}
		if reg.nameTaken(name, inst.ID) {
			return fmt.Errorf("已有名为“%s”的实例", name)
		}
		for i := range reg.Instances {
			if reg.Instances[i].ID == inst.ID {
				if reg.Instances[i].Name != name {
					reg.Instances[i].SettingsRevision++
				}
				reg.Instances[i].Name = name
				renamed = reg.Instances[i]
			}
		}
		return nil
	})
	return renamed, err
}

func (m *Manager) usable(selector string) (Instance, error) {
	inst, err := m.Resolve(selector)
	if err != nil {
		return inst, err
	}
	if inst.Deleting {
		return inst, errors.New("这个实例正在删除，请重新执行删除")
	}
	if inst.Cloning {
		return inst, errors.New("这个实例的虚拟机仍在复制，或上次复制没有完成；等它完成，或将它删除")
	}
	return inst, nil
}

// Start boots the instance and waits until its environment is ready.
func (m *Manager) Start(ctx context.Context, selector string, out, errOut io.Writer) error {
	inst, unlock, err := m.lockedInstance(ctx, selector, lifecycleWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	return m.startLocked(ctx, inst, out, errOut)
}

// Stop shuts the instance's environment and service down.
func (m *Manager) Stop(ctx context.Context, selector string, out, errOut io.Writer) error {
	inst, unlock, err := m.lockedInstance(ctx, selector, lifecycleWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	return m.Controller.Stop(ctx, m.Profile(inst), out, errOut)
}

// Restart stops and starts one instance under a single lock, so that a
// concurrent start cannot slip between the two halves.
func (m *Manager) Restart(ctx context.Context, selector string, out, errOut io.Writer) error {
	inst, unlock, err := m.lockedInstance(ctx, selector, lifecycleWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.Controller.Stop(ctx, m.Profile(inst), out, errOut); err != nil {
		return err
	}
	return m.startLocked(ctx, inst, out, errOut)
}

func (m *Manager) startLocked(ctx context.Context, inst Instance, out, errOut io.Writer) error {
	if _, platform := m.Controller.(ExecController); platform {
		// Serialize admission (including starts from another Cage process).
		// The next start samples after the preceding VM has committed RAM and
		// completed its initial clone, never against the same free budget.
		release, err := filelock.Acquire(ctx, filepath.Join(m.Root, "locks", "host-start.lock"), lifecycleWait, "主机正在启动另一个实例")
		if err != nil {
			return err
		}
		defer release()
		if err := m.checkStartBudget(ctx, inst, errOut); err != nil {
			return err
		}
	}
	if err := m.Controller.Start(ctx, m.Profile(inst), out, errOut); err != nil {
		return err
	}
	if inst.RuntimeRevision <= inst.AppliedRevision {
		return nil
	}
	return m.mutate(func(reg *registry) error {
		for i, item := range reg.Instances {
			if item.ID == inst.ID {
				reg.Instances[i].AppliedRevision = inst.RuntimeRevision
				return nil
			}
		}
		return ErrNotFound
	})
}

func (m *Manager) checkStartBudget(ctx context.Context, inst Instance, log io.Writer) error {
	profile := m.Profile(inst)
	state, err := m.Controller.State(ctx, profile)
	if err != nil {
		return err
	}
	if state.VM {
		return nil
	}
	allocation, err := cage.LoadResourceAllocation(m.ConfigPath(inst))
	if err != nil {
		return err
	}
	sample := cage.SampleHostMemory()
	memory, _, err := allocation.Limits(sample)
	if err != nil {
		return err
	}
	if available, known := sample.GuestGiB(); known && available < memory {
		return fmt.Errorf("主机可为新实例分配约 %d GiB，实例需要 %d GiB（%s）", available, memory, sample.Describe())
	}
	location, err := cage.GetStorageLocation(profile)
	if err != nil {
		return err
	}
	required := 2
	if !location.HasEnvironment {
		if base, ok, _ := cage.SharedBase(profile); ok {
			if home, err := cage.SharedBaseHome(base); err == nil {
				if disk, err := cage.DiskImageUsage(filepath.Join(home, "base")); err == nil && disk.HostAllocatedBytes > 0 {
					required += int((disk.HostAllocatedBytes + (1<<30 - 1)) >> 30)
				}
			}
		}
	}
	if free, known := host.FreeGiB(location.Directory); known && free < required {
		return fmt.Errorf("实例存储所在卷只剩 %d GiB，本次启动至少需要 %d GiB", free, required)
	}
	return nil
}

// Open brings the instance's workbench forward, starting its service.
func (m *Manager) Open(ctx context.Context, selector string, out, errOut io.Writer) error {
	inst, unlock, err := m.lockedInstance(ctx, selector, lifecycleWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	return m.Controller.Open(ctx, m.Profile(inst), out, errOut)
}

// requireStopped refuses to touch files of a running instance.
func (m *Manager) requireStopped(ctx context.Context, inst Instance) error {
	state, err := m.Controller.State(ctx, m.Profile(inst))
	if err != nil {
		return fmt.Errorf("无法确认实例“%s”是否已停止：%w", inst.Name, err)
	}
	if state.Running() {
		return fmt.Errorf("实例“%s”仍在运行，请先停止它", inst.Name)
	}
	return nil
}

// requireDefaultStorage refuses profiles whose environment storage was moved
// elsewhere: copying or removing it would reach outside the profile.
func requireDefaultStorage(profile string) error {
	location, err := cage.GetStorageLocation(profile)
	if err != nil {
		return err
	}
	if location.Custom || filepath.Clean(location.Directory) != filepath.Join(filepath.Clean(profile), "state") {
		return errors.New("这个实例的环境存储不在默认位置；请先在设置中改回默认位置，再继续")
	}
	return nil
}

// Delete removes a stopped instance with its virtual machine and data. The
// default instance cannot be deleted.
func (m *Manager) Delete(ctx context.Context, selector string) error {
	inst, err := m.Resolve(selector)
	if err != nil {
		return err
	}
	if inst.ID == DefaultID {
		return errors.New("默认环境不能删除；它会保留原来的磁盘、登录和项目")
	}
	unlock, err := m.lockInstances(ctx, changeWait, inst.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if inst, err = m.instanceByID(inst.ID); err != nil {
		return err
	}
	profile := m.Profile(inst)
	if err = m.requireStopped(ctx, inst); err != nil {
		return err
	}
	if err = requireDefaultStorage(profile); err != nil {
		return err
	}
	// A workbench window's connection service may outlive the instance's
	// own; it holds files the removal needs.
	if r, ok := m.Controller.(interface {
		Release(ctx context.Context, profile string) error
	}); ok {
		if err = r.Release(ctx, profile); err != nil {
			return fmt.Errorf("无法关闭实例“%s”的工作台连接服务：%w", inst.Name, err)
		}
	}
	// WebView2 keeps profile cache files open until its native window exits.
	// Close that window before marking and removing the profile.
	windowErr := closeInstanceWindow(ctx, profile)
	// Marked first: a crash halfway leaves an instance that can only be
	// deleted, never started on half its files.
	if err = m.mutate(func(reg *registry) error {
		for i := range reg.Instances {
			if reg.Instances[i].ID == inst.ID {
				reg.Instances[i].Deleting = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err = removeProfile(profile, inst.ID); err != nil {
		if windowErr != nil {
			return fmt.Errorf("删除实例文件失败，可重新执行删除：%w（关闭窗口失败：%v）", err, windowErr)
		}
		return fmt.Errorf("删除实例文件失败，可重新执行删除：%w", err)
	}
	return m.mutate(func(reg *registry) error {
		kept := reg.Instances[:0]
		for _, other := range reg.Instances {
			if other.ID != inst.ID {
				kept = append(kept, other)
			}
		}
		reg.Instances = kept
		return nil
	})
}

// removeProfile deletes the profile and the transfer directory Cage made for
// it. A directory the user chose as the environment directory is never
// removed: only the one named after the instance.
func removeProfile(profile, id string) error {
	if filepath.Base(profile) != id {
		return errors.New("实例目录与编号不符，已拒绝删除")
	}
	transfer := cage.DefaultEnvironmentDir(profile)
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		if err = os.RemoveAll(profile); err == nil {
			break
		}
		// WebView2 releases its cache handles asynchronously after its host
		// exits. A short retry also covers antivirus scanners on Windows.
		if !errors.Is(err, os.ErrPermission) && !strings.Contains(strings.ToLower(err.Error()), "access is denied") {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	return removeProfileTransfer(transfer, id)
}

func removeProfileTransfer(transfer, id string) error {
	if base := filepath.Base(transfer); base == id || base == id+"-downloads" {
		return os.RemoveAll(transfer)
	}
	return nil
}

// Clone copies the stopped instance's virtual machine into a new instance.
// The copy gets its own machine identity, proxy port and (empty) proxy
// configuration: it has no network until the user configures its egress.
func (m *Manager) Clone(ctx context.Context, selector, name, proxy string) (Instance, error) {
	if m.Cloner == nil {
		return Instance{}, errors.New("此版本不支持复制实例")
	}
	src, srcUnlock, err := m.lockedInstance(ctx, selector, changeWait, false)
	if err != nil {
		return Instance{}, err
	}
	defer srcUnlock()
	if _, err = validName(name); err != nil {
		return Instance{}, err
	}
	if _, err = m.resolveProxy(proxy); err != nil {
		return Instance{}, err
	}
	if err = m.requireStopped(ctx, src); err != nil {
		return Instance{}, err
	}
	// A source on a moved storage is fine: the copy is moved, or copied
	// across disks, into the new instance's own default storage. The source
	// storage must only be reachable.
	if _, err = cage.GetStorageLocation(m.Profile(src)); err != nil {
		return Instance{}, err
	}
	dst, err := m.create(name, proxy, true)
	if err != nil {
		return Instance{}, err
	}
	dstUnlock, err := m.lockInstances(ctx, changeWait, dst.ID)
	if err != nil {
		return Instance{}, err
	}
	dstLocked := true
	defer func() {
		if dstLocked {
			dstUnlock()
		}
	}()
	if dst, err = m.instanceByID(dst.ID); err != nil {
		return Instance{}, err
	}
	if err = m.Cloner(ctx, m.Profile(src), m.Profile(dst)); err != nil {
		dstUnlock()
		dstLocked = false
		if cleanupErr := m.Delete(context.WithoutCancel(ctx), dst.ID); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("清理未完成的副本失败：%w", cleanupErr))
		}
		return Instance{}, err
	}
	err = m.mutate(func(reg *registry) error {
		for i := range reg.Instances {
			if reg.Instances[i].ID == dst.ID {
				reg.Instances[i].ClonedFrom = src.ID
				reg.Instances[i].Cloning = false
				// A copy keeps the source's tags but starts outside its group,
				// so a group stays a deliberate choice.
				reg.Instances[i].Tags = append([]string(nil), src.Tags...)
				dst = reg.Instances[i]
			}
		}
		return nil
	})
	return dst, err
}
