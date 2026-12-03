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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
var ErrBound = errors.New("此实例的代理由全局管理中的代理管理统一配置，请在那里修改")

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
// with the proxy's node.
func BoundRevision(l Listener) string { return "hub-" + l.ID + "-" + l.Node }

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
		Version: 1, Sources: hub.Sources, ExitPolicies: hub.ExitPolicies,
		GuestDNS: hub.GuestDNS, BootstrapDNS: hub.BootstrapDNS,
	}
	l, ok := hub.FindListener(b.Proxy)
	if !ok {
		// Nothing to apply: Applied fails and the gate stays closed.
		view.bound = &boundInfo{hub: b.Hub, listener: Listener{ID: b.Proxy}, missing: true}
		return view, nil
	}
	view.Port, view.Auth, view.Selected, view.Revision = l.Port, l.Password, l.Node, BoundRevision(l)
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
