package proxyhub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func pathEscape(s string) string { return url.PathEscape(s) }

func trimPrefix(s, prefix string) string { return strings.TrimPrefix(s, prefix) }

func urlHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return ""
}

func newListenerID(s managedproxy.Store) (string, error) {
	for range 16 {
		b := make([]byte, 4)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		id := hex.EncodeToString(b)
		if _, taken := s.FindListener(id); !taken {
			return id, nil
		}
	}
	return "", errors.New("无法生成代理编号")
}

func validProxyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 60 || strings.ContainsAny(name, "\x00\r\n") {
		return "", errors.New("代理名称需为 1 到 60 个字符")
	}
	return name, nil
}

func nameTaken(s managedproxy.Store, name, except string) bool {
	for _, l := range s.Listeners {
		if l.ID != except && strings.EqualFold(l.Name, name) {
			return true
		}
	}
	return false
}

func (h *Hub) allocatePort(s managedproxy.Store) (int, error) {
	used := map[int]bool{}
	for _, l := range s.Listeners {
		used[l.Port] = true
	}
	for port := portFirst; port <= portLast; port++ {
		if !used[port] && h.portFree(port) {
			return port, nil
		}
	}
	return 0, errors.New("没有可用的本机代理端口，请删除不用的代理")
}

// resolveNode finds a node by id, or by its exact name when only one has it.
func resolveNode(s managedproxy.Store, selector string) (string, error) {
	selector = strings.TrimSpace(selector)
	if _, ok := s.Find(selector); ok {
		return selector, nil
	}
	var match []string
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if n.Name == selector {
				match = append(match, n.ID)
			}
		}
	}
	switch len(match) {
	case 0:
		return "", fmt.Errorf("没有这个节点：%s", selector)
	case 1:
		return match[0], nil
	}
	return "", fmt.Errorf("有 %d 个节点叫“%s”，请改用节点编号", len(match), selector)
}

// findProxy resolves an id, a name, or a unique start of an id.
func findProxy(s managedproxy.Store, selector string) (managedproxy.Listener, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return managedproxy.Listener{}, ErrNotFound
	}
	if l, ok := s.FindListener(selector); ok {
		return l, nil
	}
	for _, l := range s.Listeners {
		if strings.EqualFold(l.Name, selector) {
			return l, nil
		}
	}
	var match []managedproxy.Listener
	if len(selector) >= 2 {
		for _, l := range s.Listeners {
			if strings.HasPrefix(l.ID, strings.ToLower(selector)) {
				match = append(match, l)
			}
		}
	}
	if len(match) == 1 {
		return match[0], nil
	}
	if len(match) > 1 {
		return managedproxy.Listener{}, fmt.Errorf("“%s”对应多个代理，请写完整的编号或名称", selector)
	}
	return managedproxy.Listener{}, fmt.Errorf("%w：%s", ErrNotFound, selector)
}

// Find is the proxy a user named, with its password.
func (h *Hub) Find(selector string) (managedproxy.Listener, error) {
	s, err := h.Load()
	if err != nil {
		return managedproxy.Listener{}, err
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return managedproxy.Listener{}, err
	}
	l.Digest = s.NodeDigest(l)
	return l, nil
}

// route turns the hops a user gave, entry to exit, into an exit's node and
// saved chain. Node names resolve as on the command line. One hop is the
// node alone, with the dialers its source configured.
func route(s managedproxy.Store, hops []managedproxy.RouteHop) (node string, chain []managedproxy.RouteHop, err error) {
	if len(hops) == 0 {
		return "", nil, errors.New("请选择最终出口节点")
	}
	chain = make([]managedproxy.RouteHop, len(hops))
	for i, hop := range hops {
		if (hop.NodeID != "") == (hop.Relay != nil) {
			return "", nil, errors.New("代理链的每一跳需要一个节点或一个自动切换组")
		}
		if hop.Relay != nil {
			if i == len(hops)-1 {
				return "", nil, errors.New("最终出口必须为单个固定节点，不能使用自动切换组")
			}
			relay := &managedproxy.RelayGroup{Strategy: hop.Relay.Strategy, SourceID: hop.Relay.SourceID}
			for _, id := range hop.Relay.NodeIDs {
				resolved, err := resolveNode(s, id)
				if err != nil {
					return "", nil, err
				}
				relay.NodeIDs = append(relay.NodeIDs, resolved)
			}
			chain[i] = managedproxy.RouteHop{Relay: relay}
			continue
		}
		resolved, err := resolveNode(s, hop.NodeID)
		if err != nil {
			return "", nil, err
		}
		chain[i] = managedproxy.RouteHop{NodeID: resolved}
	}
	node = chain[len(chain)-1].NodeID
	if len(chain) == 1 {
		chain = nil
	}
	return node, chain, nil
}

// NodeHops is the chain of nodes given by id or name, entry to exit.
func NodeHops(nodes ...string) []managedproxy.RouteHop {
	hops := make([]managedproxy.RouteHop, len(nodes))
	for i, n := range nodes {
		hops[i] = managedproxy.RouteHop{NodeID: n}
	}
	return hops
}

// Create adds an exit on one node.
func (h *Hub) Create(ctx context.Context, name, node string) (ProxyView, error) {
	return h.CreateRoute(ctx, name, NodeHops(node))
}

// CreateRoute adds an exit leaving through hops: a free port, a new
// password, and the core started or reloaded to listen on it.
func (h *Hub) CreateRoute(ctx context.Context, name string, hops []managedproxy.RouteHop) (ProxyView, error) {
	name, err := validProxyName(name)
	if err != nil {
		return ProxyView{}, err
	}
	var created ProxyView
	err = h.transaction(func(s *managedproxy.Store) error {
		if nameTaken(*s, name, "") {
			return fmt.Errorf("已有名为“%s”的代理", name)
		}
		node, chain, err := route(*s, hops)
		if err != nil {
			return err
		}
		if err := nodeClaimConflict(*s, managedproxy.Listener{Node: node, RouteHops: chain}, ""); err != nil {
			return err
		}
		id, err := newListenerID(*s)
		if err != nil {
			return err
		}
		port, err := h.allocatePort(*s)
		if err != nil {
			return err
		}
		l := managedproxy.Listener{ID: id, Name: name, Node: node, RouteHops: chain, Port: port, Password: managedproxy.Token(), Created: time.Now().UTC()}
		if err := s.CheckListener(l); err != nil {
			return fmt.Errorf("这个出口不能使用：%w", err)
		}
		next := *s
		next.Listeners = append(append([]managedproxy.Listener(nil), s.Listeners...), l)
		if err := h.commit(ctx, *s, next); err != nil {
			return err
		}
		created = proxyView(next, l)
		return nil
	})
	return created, err
}

// edit changes one exit and applies the change to the core.
func (h *Hub) edit(ctx context.Context, selector string, reload bool, change func(s managedproxy.Store, l *managedproxy.Listener) error) (ProxyView, error) {
	var edited ProxyView
	err := h.transaction(func(s *managedproxy.Store) error {
		l, err := findProxy(*s, selector)
		if err != nil {
			return err
		}
		next := *s
		next.Listeners = append([]managedproxy.Listener(nil), s.Listeners...)
		for i := range next.Listeners {
			if next.Listeners[i].ID != l.ID {
				continue
			}
			if err := change(*s, &next.Listeners[i]); err != nil {
				return err
			}
			if reload {
				if err := h.commit(ctx, *s, next); err != nil {
					return err
				}
			} else {
				if err := h.save(next); err != nil {
					return err
				}
			}
			edited = proxyView(next, next.Listeners[i])
		}
		return nil
	})
	return edited, err
}

// SetNode makes an exit leave through one node.
func (h *Hub) SetNode(ctx context.Context, selector, node string) (ProxyView, error) {
	return h.SetRoute(ctx, selector, NodeHops(node))
}

// SetRoute changes the chain of an exit. Its port and password stay, so the
// instances using it keep it; each closes its network and checks the new
// exit before it opens again.
func (h *Hub) SetRoute(ctx context.Context, selector string, hops []managedproxy.RouteHop) (ProxyView, error) {
	return h.edit(ctx, selector, true, func(s managedproxy.Store, l *managedproxy.Listener) error {
		node, chain, err := route(s, hops)
		if err != nil {
			return err
		}
		candidate := *l
		candidate.Node, candidate.RouteHops = node, chain
		if err := nodeClaimConflict(s, candidate, l.ID); err != nil {
			return err
		}
		l.Node, l.RouteHops = node, chain
		if err := s.CheckListener(*l); err != nil {
			return fmt.Errorf("这个出口不能使用：%w", err)
		}
		return nil
	})
}

// nodeClaimConflict keeps every final exit node bound to at most one proxy.
// Relay hops and relay source groups may be shared across proxies so multiple
// exits can traverse the same transit server.
// Editing an exit ignores that exit itself, so its current exit node stays valid.
func nodeClaimConflict(s managedproxy.Store, candidate managedproxy.Listener, except string) error {
	if candidate.Node == "" {
		return nil
	}
	for _, listener := range s.Listeners {
		if listener.ID != except && listener.Node == candidate.Node {
			name := nodeName(s, candidate.Node)
			if name == "" {
				name = candidate.Node
			}
			return fmt.Errorf("节点“%s”已被代理“%s”用作最终出口，不能重复作为最终出口", name, listener.Name)
		}
	}
	return nil
}

// SetExitPolicy saves the IP rule of an exit for its current final node.
// Every instance on the exit follows it from its next check.
func (h *Hub) SetExitPolicy(selector string, policy exitpolicy.Policy) (ProxyView, error) {
	policy = policy.Normalized()
	if err := policy.Validate(); err != nil {
		return ProxyView{}, err
	}
	return h.edit(context.Background(), selector, false, func(_ managedproxy.Store, l *managedproxy.Listener) error {
		policies := maps.Clone(l.ExitPolicies)
		if policies == nil {
			policies = map[string]exitpolicy.Policy{}
		}
		policies[l.Node] = policy
		l.ExitPolicies = policies
		return nil
	})
}

// Rename changes an exit's name only.
func (h *Hub) Rename(selector, name string) (ProxyView, error) {
	name, err := validProxyName(name)
	if err != nil {
		return ProxyView{}, err
	}
	var renamed ProxyView
	err = h.transaction(func(s *managedproxy.Store) error {
		l, err := findProxy(*s, selector)
		if err != nil {
			return err
		}
		if nameTaken(*s, name, l.ID) {
			return fmt.Errorf("已有名为“%s”的代理", name)
		}
		for i := range s.Listeners {
			if s.Listeners[i].ID == l.ID {
				s.Listeners[i].Name = name
				renamed = proxyView(*s, s.Listeners[i])
			}
		}
		// The name is not part of the core's configuration.
		return h.save(*s)
	})
	return renamed, err
}

// Delete closes the port of an exit no instance is bound to.
func (h *Hub) Delete(ctx context.Context, selector string) error {
	return h.transaction(func(s *managedproxy.Store) error {
		l, err := findProxy(*s, selector)
		if err != nil {
			return err
		}
		if h.UsedBy != nil {
			users, err := h.UsedBy(l.ID)
			if err != nil {
				return fmt.Errorf("无法确认哪些实例在使用这个代理：%w", err)
			}
			if len(users) > 0 {
				return fmt.Errorf("实例“%s”正在使用代理“%s”，请先给它们换一个代理或删除它们", strings.Join(users, "”“"), l.Name)
			}
		}
		next := *s
		next.Listeners = []managedproxy.Listener{}
		for _, other := range s.Listeners {
			if other.ID != l.ID {
				next.Listeners = append(next.Listeners, other)
			}
		}
		return h.commit(ctx, *s, next)
	})
}

// ---- delay ----

const (
	delayPrimary  = "https://www.gstatic.com/generate_204"
	delayFallback = "https://cp.cloudflare.com/generate_204"
)

// delayOf times one core proxy, retrying once on a second target when the
// first times out.
func (h *Hub) delayOf(ctx context.Context, name string) (int, error) {
	return h.delayOn(ctx, h.Profile(), name)
}

func (h *Hub) delayOn(ctx context.Context, profile, name string) (int, error) {
	var lastErr error
	for _, target := range []string{delayPrimary, delayFallback} {
		var v struct {
			Delay int `json:"delay"`
		}
		path := "/proxies/" + url.PathEscape(name) + "/delay?timeout=5000&url=" + url.QueryEscape(target)
		lastErr = managedproxy.API(ctx, profile, "GET", path, nil, &v)
		if lastErr == nil {
			return v.Delay, nil
		}
		if !managedproxy.DelayTimedOut(lastErr) {
			break
		}
	}
	return 0, managedproxy.DelayError(lastErr)
}

// Delay times one library node through the running core.
func (h *Hub) Delay(ctx context.Context, node string) (int, error) {
	s, err := h.Load()
	if err != nil {
		return 0, err
	}
	nodeID, err := resolveNode(s, node)
	if err != nil {
		return 0, err
	}
	if err := s.HubUsable(nodeID); err != nil {
		return 0, err
	}
	if !h.running(ctx, s) {
		return h.probeDelay(ctx, s, probeNodeListener(s, nodeID), nodeID)
	}
	delay, err := h.delayOf(ctx, nodeID)
	if err != nil && managedproxy.DelayUnavailable(err) {
		return h.probeDelay(ctx, s, probeNodeListener(s, nodeID), nodeID)
	}
	return delay, err
}

// DelayProxy times an exit's whole chain through the running core.
func (h *Hub) DelayProxy(ctx context.Context, selector string) (int, error) {
	s, err := h.Load()
	if err != nil {
		return 0, err
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return 0, err
	}
	if err := s.ListenerProblem(l); err != nil {
		return 0, err
	}
	target, err := s.ListenerTarget(l)
	if err != nil {
		return 0, err
	}
	if !h.running(ctx, s) {
		return h.probeDelay(ctx, s, l, target)
	}
	delay, err := h.delayOf(ctx, target)
	if err != nil && managedproxy.DelayUnavailable(err) {
		return h.probeDelay(ctx, s, l, target)
	}
	return delay, err
}
