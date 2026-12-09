package managedproxy

// An instance bound to a proxy of the shared core (see hub.go) has no core
// and no node list of its own. Its proxy/binding.json names the shared store
// and the proxy; every Load of the instance returns a read-only view of that
// proxy, built so the instance's existing checks hold unchanged:
//
//   - Endpoint() is the proxy's URL (Port and Auth are the listener's port
//     and password, and the user name is the same),
//   - Selected is the proxy's node, so Route, exit policies and the node
//     list resolve against the shared library,
//   - Revision names the proxy and its node: when the node changes, the
//     instance's applied revision no longer matches and its network gate
//     closes until the instance applies the new revision and checks again.
//
// Writes to the view are refused, and starting or stopping the instance's
// proxy never starts or stops the shared core.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
)

const bindingFile = "binding.json"

// Binding ties an instance to one proxy of the shared core.
type Binding struct {
	Version int `json:"version"`
	// Hub is the profile of the shared core.
	Hub   string `json:"hub"`
	Proxy string `json:"proxy"`
}

// ErrBound is returned for a change an instance cannot make to the proxy it
// shares with other instances.
var ErrBound = errors.New("此实例的代理由管理中心中的代理管理统一配置，请在那里修改")

// ErrBoundAccountExit is returned for a per-account exit of a bound instance:
// every program of an instance leaves through its one proxy.
var ErrBoundAccountExit = errors.New("此实例的所有流量都经过它绑定的代理，不支持账号独立出口")

func bindingPath(profile string) string { return filepath.Join(Dir(profile), bindingFile) }

// ReadBinding reads the instance's binding; ok is false when it has none.
func ReadBinding(profile string) (b Binding, ok bool, err error) {
	data, err := os.ReadFile(bindingPath(profile))
	if errors.Is(err, os.ErrNotExist) {
		return b, false, nil
	}
	if err != nil {
		return b, false, err
	}
	if len(data) > 4096 || json.Unmarshal(data, &b) != nil || b.Version != 1 || !filepath.IsAbs(b.Hub) ||
		filepath.Clean(b.Hub) != b.Hub || !validListenerID(b.Proxy) {
		return b, false, errors.New("实例的代理绑定记录无效；现有文件未修改")
	}
	if filepath.Clean(profile) == b.Hub {
		return b, false, errors.New("共享代理不能绑定自身")
	}
	return b, true, nil
}

// WriteBinding binds the instance at profile to a proxy.
func WriteBinding(profile string, b Binding) error {
	b.Version = 1
	if !filepath.IsAbs(b.Hub) || filepath.Clean(b.Hub) != b.Hub || !validListenerID(b.Proxy) {
		return errors.New("代理绑定无效")
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return Write(bindingPath(profile), append(data, '\n'))
}

// BoundRevision is the revision an instance applies for a proxy. It changes
// with the proxy's node, its chain, and the configuration of every node the
// chain uses: refreshing a subscription in place keeps each node's id, but a
// changed server, port or credential is still a different exit that must be
// checked again.
func BoundRevision(l Listener) string {
	revision := "hub-" + l.ID + "-" + l.Node
	switch {
	case l.Digest != "":
		revision += "-" + l.Digest
	case len(l.RouteHops) > 0:
		// A changed chain is a new exit, as a changed node is.
		b, _ := json.Marshal(l.RouteHops)
		sum := sha256.Sum256(b)
		revision += "-" + hex.EncodeToString(sum[:4])
	}
	return revision
}

// NodeDigest fingerprints the configuration of every node an exit uses,
// entry to exit. Nodes are looked up by id, so a source refresh that keeps
// ids but rewrites a node's server or credentials changes the digest.
func (s Store) NodeDigest(l Listener) string {
	type hop struct {
		Node     string   `json:"node,omitempty"`
		SourceID string   `json:"source_id,omitempty"`
		Relay    []string `json:"relay,omitempty"`
		Strategy string   `json:"strategy,omitempty"`
	}
	hops := make([]hop, 0, len(l.RouteHops)+1)
	if len(l.RouteHops) == 0 {
		hops = append(hops, hop{Node: l.Node})
	} else {
		for _, h := range l.RouteHops {
			if h.Relay != nil {
				hops = append(hops, hop{SourceID: h.Relay.SourceID, Relay: append([]string(nil), h.Relay.NodeIDs...), Strategy: h.Relay.Strategy})
			} else {
				hops = append(hops, hop{Node: h.NodeID})
			}
		}
	}
	type node struct {
		ID      string         `json:"id"`
		Type    string         `json:"type,omitempty"`
		Config  map[string]any `json:"config,omitempty"`
		Missing bool           `json:"missing,omitempty"`
	}
	nodes := make([]node, 0, len(hops))
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if n, ok := s.Find(id); ok {
			nodes = append(nodes, node{ID: id, Type: n.Type, Config: n.Config})
			return
		}
		nodes = append(nodes, node{ID: id, Missing: true})
	}
	for _, h := range hops {
		add(h.Node)
		for _, id := range h.Relay {
			add(id)
		}
	}
	b, _ := json.Marshal(struct {
		Hops  []hop  `json:"hops"`
		Nodes []node `json:"nodes"`
	}{hops, nodes})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// RevisionOf is BoundRevision evaluated against a store: it fills the
// listener's node digest and returns the revision an instance would apply.
func (s Store) RevisionOf(l Listener) string {
	l.Digest = s.NodeDigest(l)
	return BoundRevision(l)
}

// boundInfo is what a view keeps about the shared proxy it shows.
type boundInfo struct {
	hub      string
	listener Listener
	// missing: the proxy was deleted; the view carries traffic nowhere.
	missing bool
}

// BoundProxy describes the shared proxy of a bound instance.
type BoundProxy struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Node    string `json:"node"`
	Hub     string `json:"-"`
	Missing bool   `json:"missing,omitempty"`
}

// Bound reports the shared proxy when s is the view of a bound instance.
func (s Store) Bound() (BoundProxy, bool) {
	if s.bound == nil {
		return BoundProxy{}, false
	}
	l := s.bound.listener
	return BoundProxy{ID: l.ID, Name: l.Name, Port: l.Port, Node: l.Node, Hub: s.bound.hub, Missing: s.bound.missing}, true
}

// boundView is the instance's view of one proxy of the shared store hub.
func boundView(b Binding, hub Store) (Store, error) {
	if !hub.Hub {
		return Store{}, errors.New("实例绑定的代理配置不是共享代理")
	}
	view := Store{
		Version: 1, Sources: hub.Sources,
		GuestDNS: hub.GuestDNS, BootstrapDNS: hub.BootstrapDNS,
	}
	l, ok := hub.FindListener(b.Proxy)
	if !ok {
		// Nothing to apply: Applied fails and the gate stays closed.
		view.bound = &boundInfo{hub: b.Hub, listener: Listener{ID: b.Proxy}, missing: true}
		return view, nil
	}
	l.Digest = hub.NodeDigest(l)
	view.Port, view.Auth, view.Selected, view.Revision = l.Port, l.Password, l.Node, BoundRevision(l)
	// The exit's chain and IP rules belong to the exit, shared by every
	// instance bound to it.
	view.RouteHops, view.ExitPolicies = cloneRouteHops(l.RouteHops), maps.Clone(l.ExitPolicies)
	view.bound = &boundInfo{hub: b.Hub, listener: l}
	return view, nil
}

func loadBound(b Binding) (Store, error) {
	if _, nested, err := ReadBinding(b.Hub); err != nil || nested {
		return Store{}, errors.New("实例绑定的共享代理配置无效")
	}
	data, missing, err := readStore(b.Hub)
	if err != nil {
		return Store{}, fmt.Errorf("无法读取共享代理配置：%w", err)
	}
	if missing {
		return boundView(b, NewHubStore())
	}
	hub, err := parseStore(data, false)
	if err != nil {
		return Store{}, err
	}
	return boundView(b, hub)
}

// checkBoundRunning: the shared core runs, on this view's network
// interface, and its listener for this proxy takes the proxy's password.
func checkBoundRunning(ctx context.Context, s Store) error {
	if s.bound.missing {
		return &coreError{stage: "bound.proxy-missing"}
	}
	bound, err := BoundInterface(filepath.Join(Dir(s.bound.hub), "config.yaml"))
	if err != nil || bound == "" {
		return &coreError{stage: "readiness.bound-interface", err: err}
	}
	var cfg struct {
		Port      int    `json:"mixed-port"`
		Interface string `json:"interface-name"`
	}
	if err := apiOnSocket(ctx, Socket(s.bound.hub), "GET", "/configs", nil, &cfg); err != nil {
		return &coreError{stage: "readiness.configs", err: err}
	}
	if cfg.Port != 0 || cfg.Interface != bound {
		return &coreError{stage: "readiness.shared-core"}
	}
	if err := socksLogin(ctx, s.Port, HubUser, s.Auth); err != nil {
		return &coreError{stage: "readiness.listener", err: err}
	}
	return nil
}

// LockHub takes the lock of the shared store at hub, which every Cage
// process changing it takes: proxy management and the instances saving an
// exit's IP rule. The operating system releases the lock with a crashed
// process, so it is never stolen by age.
func LockHub(hub string) (func(), error) {
	return filelock.Acquire(context.Background(), filepath.Join(hub, "hub.lock"), 30*time.Second,
		"代理管理正被另一个 Cage 操作使用")
}

// SaveBoundExitPolicy saves the IP rule of a bound instance's exit for the
// exit's node: the one rule every instance on that exit follows.
func SaveBoundExitPolicy(profile, node string, policy exitpolicy.Policy) error {
	b, ok, err := ReadBinding(profile)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("实例没有绑定代理")
	}
	policy = policy.Normalized()
	if err := policy.Validate(); err != nil {
		return err
	}
	unlock, err := LockHub(b.Hub)
	if err != nil {
		return err
	}
	defer unlock()
	data, missing, err := readStore(b.Hub)
	if err != nil {
		return err
	}
	if missing {
		return errors.New("实例绑定的代理已被删除")
	}
	hub, err := parseStore(data, false)
	if err != nil {
		return err
	}
	for i, l := range hub.Listeners {
		if l.ID != b.Proxy {
			continue
		}
		if l.Node != node {
			return errors.New("代理的最终出口已经更换，请重新检查网络后再保存出口规则")
		}
		policies := maps.Clone(l.ExitPolicies)
		if policies == nil {
			policies = map[string]exitpolicy.Policy{}
		}
		policies[node] = policy
		hub.Listeners[i].ExitPolicies = policies
		return hub.Save(b.Hub)
	}
	return errors.New("实例绑定的代理已被删除")
}

// boundPolicyCache keeps the parsed shared store between reads: instances
// read their exit's rule with every configuration load.
var boundPolicyCache struct {
	sync.Mutex
	path    string
	size    int64
	modTime time.Time
	hub     Store
}

// BoundExitPolicy is the IP rule of a bound instance's exit for its current
// node. ok is false when the instance is not bound or no rule was saved for
// the node yet; the instance then keeps its own.
func BoundExitPolicy(profile string) (policy exitpolicy.Policy, ok bool, err error) {
	b, bound, err := ReadBinding(profile)
	if err != nil || !bound {
		return policy, false, err
	}
	path := filepath.Join(Dir(b.Hub), "sources.json")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return policy, false, nil
	}
	if err != nil {
		return policy, false, err
	}
	boundPolicyCache.Lock()
	defer boundPolicyCache.Unlock()
	c := &boundPolicyCache
	if c.path != path || c.size != info.Size() || !c.modTime.Equal(info.ModTime()) {
		data, missing, err := readStore(b.Hub)
		if err != nil || missing {
			return policy, false, err
		}
		hub, err := parseStore(data, false)
		if err != nil {
			return policy, false, err
		}
		c.path, c.size, c.modTime, c.hub = path, info.Size(), info.ModTime(), hub
	}
	l, found := c.hub.FindListener(b.Proxy)
	if !found {
		return policy, false, nil
	}
	policy, ok = l.ExitPolicy()
	return policy, ok, nil
}
