// Package proxyhub is the proxy management of this computer: one node library
// and one shared proxy core for every Cage instance.
//
// Sources and nodes are global. An exit ("proxy") is one loopback port of the
// core with its own password, leaving through one node or a chain of relays
// ending with a fixed node. Exits are created on their own; an instance picks
// one, and instances on the same exit share its port. Stopping an instance
// does not close the port: the core runs until it is stopped here.
package proxyhub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// Ports of the shared core's listeners. Clear of the control services
// (17777+), the per-instance cores (17896, 17900–17999) and the guest ports.
const (
	portFirst = 18100
	portLast  = 18399
)

// Hub manages the shared store under Root/hub.
type Hub struct {
	Root string
	// Fetch downloads a subscription; nil uses the host network, with the
	// infrastructure DNS of the proxy core, or the exit the caller named.
	Fetch func(ctx context.Context, url string) (data []byte, usage string, err error)
	// PortFree reports whether nothing listens on a port; nil checks it.
	PortFree func(port int) bool
	// UsedBy names the instances bound to a proxy; a proxy in use cannot be
	// deleted. Nil means no instance is known.
	UsedBy func(proxyID string) ([]string, error)
	// LocalKey signs the handles of the proxy configurations found on this
	// computer, so an import names one found by this process.
	LocalKey []byte

	mu          sync.Mutex
	probeMu     sync.Mutex
	probeDigest string
	probePort   int
	probeReady  bool
}

// ErrNotFound is returned for a selector that matches nothing.
var ErrNotFound = errors.New("没有这个代理")

// Profile is the managed-proxy profile of the shared core.
func (h *Hub) Profile() string { return filepath.Join(h.Root, "hub") }

func (h *Hub) storePath() string {
	return filepath.Join(managedproxy.Dir(h.Profile()), "sources.json")
}

// Load reads the shared store; a missing one is empty.
func (h *Hub) Load() (managedproxy.Store, error) {
	if _, err := os.Stat(h.storePath()); errors.Is(err, os.ErrNotExist) {
		return managedproxy.NewHubStore(), nil
	} else if err != nil {
		return managedproxy.Store{}, err
	}
	s, err := managedproxy.Load(h.Profile())
	if err != nil {
		return s, err
	}
	if !s.Hub {
		return s, errors.New("代理管理的配置文件不是共享代理配置，现有文件未修改")
	}
	return s, nil
}

func (h *Hub) save(s managedproxy.Store) error {
	if err := host.EnsurePrivateDir(h.Profile()); err != nil {
		return err
	}
	return writeStore(s, h.Profile())
}

// The filesystem write and core reload are variables so tests can prove
// their order: the store is written before the core changes.
var (
	writeStore = func(s managedproxy.Store, profile string) error { return s.Save(profile) }
	reloadCore = managedproxy.Reload
)

// transaction runs fn on the store under the hub lock, which other Cage
// processes take as well.
func (h *Hub) transaction(fn func(*managedproxy.Store) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := host.EnsurePrivateDir(h.Profile()); err != nil {
		return err
	}
	unlock, err := managedproxy.LockHub(h.Profile())
	if err != nil {
		return err
	}
	defer unlock()
	s, err := h.Load()
	if err != nil {
		return err
	}
	return fn(&s)
}

func (h *Hub) portFree(port int) bool {
	if h.PortFree != nil {
		return h.PortFree(port)
	}
	return managedproxy.PortFree(port)
}

// ---- state ----

// Status is the core, every exit and the node library.
type Status struct {
	Running bool `json:"running"`
	// Stage says why the core is not ready, when it should run.
	Stage         string       `json:"stage,omitempty"`
	CoreAvailable bool         `json:"core_available"`
	CoreError     string       `json:"core_error,omitempty"`
	Version       string       `json:"version,omitempty"`
	Proxies       []ProxyView  `json:"proxies"`
	Sources       []SourceView `json:"sources"`
	NodeCount     int          `json:"node_count"`
	Checked       time.Time    `json:"checked"`
}

// HopView is one hop of an exit's chain, for display.
type HopView struct {
	NodeID     string                   `json:"node_id,omitempty"`
	NodeName   string                   `json:"node_name,omitempty"`
	Relay      *managedproxy.RelayGroup `json:"relay,omitempty"`
	SourceName string                   `json:"source_name,omitempty"`
	Candidates int                      `json:"candidate_count,omitempty"`
	// ActiveNodeID is the node an automatic group uses now, when the core
	// runs.
	ActiveNodeID   string `json:"active_node_id,omitempty"`
	ActiveNodeName string `json:"active_node_name,omitempty"`
}

// ProxyView is an exit without its password.
type ProxyView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Node     string    `json:"node"`
	NodeName string    `json:"node_name"`
	Port     int       `json:"port"`
	Created  time.Time `json:"created"`
	// RouteHops is the chain as saved; empty for a single node.
	RouteHops []managedproxy.RouteHop `json:"route_hops"`
	// Route is the chain resolved, entry first; it ends with the exit node.
	Route []HopView `json:"route"`
	// ExitPolicy is the IP rule of the exit's current node; ExitPolicySaved
	// is false until one was saved or bound on first use.
	ExitPolicy      exitpolicy.Policy `json:"exit_policy"`
	ExitPolicySaved bool              `json:"exit_policy_saved"`
	// UsedBy are the instances bound to it.
	UsedBy []string `json:"used_by,omitempty"`
	// Problem says why the exit rejects every connection.
	Problem string `json:"problem,omitempty"`
	// Exit is what is known about the exit's public address without measuring
	// it; every page reads the same cached measurement.
	Exit *ExitInfo `json:"exit,omitempty"`
}

// SourceView is a node source with its nodes. Credentials are never shown.
type SourceView struct {
	ID        string                   `json:"id"`
	Name      string                   `json:"name"`
	Remote    bool                     `json:"remote"`
	Host      string                   `json:"host,omitempty"`
	Interval  int                      `json:"interval_hours"`
	Updated   time.Time                `json:"updated_at"`
	Attempted time.Time                `json:"attempted_at"`
	Error     string                   `json:"error,omitempty"`
	Usage     string                   `json:"usage,omitempty"`
	NodeCount int                      `json:"node_count"`
	Nodes     []NodeView               `json:"nodes"`
	Skipped   []managedproxy.NodeIssue `json:"skipped,omitempty"`
	// Pruned counts relay candidates a refresh removed from exits.
	Pruned int `json:"pruned,omitempty"`
}

// NodeView is one node of the library.
type NodeView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Source   string `json:"source"`
	SourceID string `json:"source_id"`
	// Server and Port are shown for nodes of a local source, which can be
	// edited in place; a subscription rewrites its own.
	Server        any    `json:"server,omitempty"`
	Port          any    `json:"port,omitempty"`
	RelayRequired bool   `json:"relay_required,omitempty"`
	Blocked       string `json:"blocked_reason,omitempty"`
	// Problem says why the node cannot be timed on its own.
	Problem    string   `json:"problem,omitempty"`
	UsedBy     []string `json:"used_by,omitempty"`
	ExitUsedBy []string `json:"exit_used_by,omitempty"`
}

func nodeName(s managedproxy.Store, id string) string {
	if n, ok := s.Find(id); ok {
		return n.Name
	}
	return ""
}

func sourceName(s managedproxy.Store, id string) string {
	for _, src := range s.Sources {
		if src.ID == id {
			return src.Name
		}
	}
	return ""
}

func proxyView(s managedproxy.Store, l managedproxy.Listener) ProxyView {
	v := ProxyView{ID: l.ID, Name: l.Name, Node: l.Node, NodeName: nodeName(s, l.Node), Port: l.Port, Created: l.Created, RouteHops: l.RouteHops}
	if v.RouteHops == nil {
		v.RouteHops = []managedproxy.RouteHop{}
	}
	v.ExitPolicy, v.ExitPolicySaved = l.ExitPolicy()
	if hops, err := s.ListenerRoute(l); err == nil {
		for _, hop := range hops {
			hv := HopView{NodeID: hop.NodeID, NodeName: nodeName(s, hop.NodeID), Relay: hop.Relay, Candidates: hop.CandidateCount}
			if hop.Relay != nil {
				hv.SourceName = sourceName(s, hop.Relay.SourceID)
			}
			v.Route = append(v.Route, hv)
		}
	} else {
		for _, hop := range l.RouteHops {
			v.Route = append(v.Route, HopView{NodeID: hop.NodeID, NodeName: nodeName(s, hop.NodeID), Relay: hop.Relay})
		}
		if len(v.Route) == 0 {
			v.Route = []HopView{{NodeID: l.Node, NodeName: v.NodeName}}
		}
	}
	if err := s.ListenerProblem(l); err != nil {
		v.Problem = err.Error()
	}
	return v
}

func views(s managedproxy.Store) []ProxyView {
	out := make([]ProxyView, 0, len(s.Listeners))
	for _, l := range s.Listeners {
		out = append(out, proxyView(s, l))
	}
	return out
}

// usesNode reports whether an exit's chain uses a node anywhere.
func usesNode(s managedproxy.Store, l managedproxy.Listener, id string) bool {
	if l.Node == id {
		return true
	}
	for _, hop := range l.RouteHops {
		if hop.NodeID == id {
			return true
		}
		if hop.Relay != nil {
			for _, n := range hop.Relay.NodeIDs {
				if n == id {
					return true
				}
			}
			if hop.Relay.SourceID != "" {
				if i := sourceIndex(s, hop.Relay.SourceID); i >= 0 {
					for _, n := range s.Sources[i].Nodes {
						if n.ID == id {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func sourceViews(s managedproxy.Store) []SourceView {
	blocked := s.BlockedNodes()
	out := make([]SourceView, 0, len(s.Sources))
	for _, src := range s.Sources {
		v := SourceView{ID: src.ID, Name: src.Name, Remote: src.URL != "", Host: urlHost(src.URL), Interval: src.Interval,
			Updated: src.Updated, Attempted: src.Attempted, Error: src.Error, Usage: src.Usage, NodeCount: len(src.Nodes),
			Nodes: []NodeView{}, Skipped: src.Skipped}
		for _, n := range src.Nodes {
			nv := NodeView{ID: n.ID, Name: n.Name, Type: n.Type, Source: src.Name, SourceID: src.ID, RelayRequired: n.NeedsRelay(), Blocked: blocked[n.ID]}
			// The address is not a credential and helps the user recognise
			// the exit they are choosing. Credentials stay in the store.
			nv.Server, nv.Port = n.Config["server"], n.Config["port"]
			if err := s.HubUsable(n.ID); err != nil {
				nv.Problem = err.Error()
			}
			for _, l := range s.Listeners {
				if usesNode(s, l, n.ID) {
					nv.UsedBy = append(nv.UsedBy, l.Name)
				}
				if l.Node == n.ID {
					nv.ExitUsedBy = append(nv.ExitUsedBy, l.Name)
				}
			}
			v.Nodes = append(v.Nodes, nv)
		}
		out = append(out, v)
	}
	return out
}

// Status reads the store and asks the core whether it runs.
func (h *Hub) Status(ctx context.Context) (Status, error) {
	s, err := h.Load()
	if err != nil {
		return Status{}, err
	}
	st := Status{Proxies: views(s), Sources: sourceViews(s), NodeCount: s.Count(), Checked: time.Now().UTC()}
	exits := map[string]ExitInfo{}
	for _, info := range h.exitInfos(s) {
		exits[info.ID] = info
	}
	for i := range st.Proxies {
		if info, ok := exits[st.Proxies[i].ID]; ok {
			st.Proxies[i].Exit = &info
		}
	}
	if h.UsedBy != nil {
		for i := range st.Proxies {
			st.Proxies[i].UsedBy, _ = h.UsedBy(st.Proxies[i].ID)
		}
	}
	_, coreErr := managedproxy.CorePath()
	st.CoreAvailable = coreErr == nil
	if coreErr != nil {
		st.CoreError = coreErr.Error()
	}
	if len(s.Listeners) > 0 {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		st.Stage = managedproxy.RunningStage(probe, h.Profile(), s)
		st.Running = st.Stage == ""
		if st.Running {
			var version struct {
				Version string `json:"version"`
			}
			if managedproxy.API(probe, h.Profile(), "GET", "/version", nil, &version) == nil {
				st.Version = version.Version
			}
			h.fillActiveRelays(probe, s, st.Proxies)
		}
	}
	return st, nil
}

// fillActiveRelays reads which node each automatic relay group uses now.
func (h *Hub) fillActiveRelays(ctx context.Context, s managedproxy.Store, proxies []ProxyView) {
	for i := range proxies {
		l, ok := s.FindListener(proxies[i].ID)
		if !ok {
			continue
		}
		for j := range proxies[i].Route {
			if proxies[i].Route[j].Relay == nil {
				continue
			}
			group := managedproxy.ListenerGroup(l, j)
			var reply struct {
				Now string `json:"now"`
			}
			if managedproxy.API(ctx, h.Profile(), "GET", "/proxies/"+pathEscape(group), nil, &reply) == nil && reply.Now != "" {
				id := trimPrefix(reply.Now, group+"-")
				proxies[i].Route[j].ActiveNodeID, proxies[i].Route[j].ActiveNodeName = id, nodeName(s, id)
			}
		}
	}
}

// Nodes lists the library, with the exits that use each node.
func (h *Hub) Nodes() ([]NodeView, error) {
	s, err := h.Load()
	if err != nil {
		return nil, err
	}
	out := []NodeView{}
	for _, src := range sourceViews(s) {
		out = append(out, src.Nodes...)
	}
	return out, nil
}

// ---- the core ----

// apply makes the core run next, in place of previous. With no exit left the
// core stops. When the change fails, the core goes back to previous.
func (h *Hub) apply(ctx context.Context, previous, next managedproxy.Store) error {
	profile := h.Profile()
	if len(next.Listeners) == 0 {
		return managedproxy.Stop(profile)
	}
	err := reloadCore(ctx, profile, previous, next)
	if err == nil {
		return nil
	}
	// Put back what ran, so the other exits keep working.
	if len(previous.Listeners) > 0 {
		restore := context.WithoutCancel(ctx)
		if reloadCore(restore, profile, next, previous) != nil {
			_ = managedproxy.Start(restore, profile, previous)
		}
	}
	return err
}

// commit makes a change durable before it reaches the core. Saving first
// means a crash between the two steps leaves a configuration the core
// reloads on its next start, instead of a listener that runs with a password
// no stored file knows. When the core refuses the new configuration, the
// previous one is saved again so a later restart does not repeat it.
func (h *Hub) commit(ctx context.Context, previous, next managedproxy.Store) error {
	if err := h.save(next); err != nil {
		return err
	}
	if err := h.apply(ctx, previous, next); err != nil {
		if restoreErr := h.save(previous); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("代理配置未能恢复：%w", restoreErr))
		}
		// The core may have accepted part of the change before the error, or
		// stopped with an empty next store; put back what ran.
		_ = h.apply(context.WithoutCancel(ctx), next, previous)
		return err
	}
	return nil
}

// Start runs the core with every exit. It does nothing when it already runs.
func (h *Hub) Start(ctx context.Context) error {
	return h.transaction(func(s *managedproxy.Store) error {
		if len(s.Listeners) == 0 {
			return errors.New("还没有代理，请先新建一个代理")
		}
		return managedproxy.Start(ctx, h.Profile(), *s)
	})
}

// Stop closes every exit's port. Instances using them lose their network.
func (h *Hub) Stop() error {
	h.StopProbe()
	return h.transaction(func(*managedproxy.Store) error { return managedproxy.Stop(h.Profile()) })
}

// Restart stops the core and starts it again, after a crash for example.
func (h *Hub) Restart(ctx context.Context) error {
	h.StopProbe()
	return h.transaction(func(s *managedproxy.Store) error {
		if err := managedproxy.Stop(h.Profile()); err != nil {
			return err
		}
		if len(s.Listeners) == 0 {
			return nil
		}
		return managedproxy.Start(ctx, h.Profile(), *s)
	})
}

// running reports whether the core runs s now.
func (h *Hub) running(ctx context.Context, s managedproxy.Store) bool {
	return len(s.Listeners) > 0 && managedproxy.Running(ctx, h.Profile(), s)
}
