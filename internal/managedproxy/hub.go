package managedproxy

// Shared mode ("hub"): one core serves every Cage instance of this computer.
// Each Listener is one loopback port with its own password, and every
// connection to it leaves through one node. Instances that use the same node
// share its port. The core has no mixed port, no global authentication and no
// route selection: a listener's node is its only exit, and anything else is
// rejected.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"go.yaml.in/yaml/v3"
)

// HubUser is the user name of every listener; the password tells them apart.
const HubUser = "cage"

// rejectTarget is the core's built-in outbound that refuses every connection.
// A listener whose node is gone keeps its port, so no other program can take
// it and receive the instances' credentials, and fails closed.
const rejectTarget = "REJECT"

// Listener is one port of the shared core: an exit.
type Listener struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Node is the final exit. Without RouteHops the exit is this node alone,
	// with the dialers its source configured for it.
	Node string `json:"node"`
	// RouteHops, when set, is the whole chain from entry to exit: fixed
	// relays or automatic relay groups, ending with Node.
	RouteHops []RouteHop `json:"route_hops,omitempty"`
	// ExitPolicies are the IP rules of this exit, kept per final node so a
	// rule comes back when the exit returns to a node.
	ExitPolicies map[string]exitpolicy.Policy `json:"exit_policies,omitempty"`
	Port         int                          `json:"port"`
	Password     string                       `json:"password"`
	Created      time.Time                    `json:"created"`
	// Digest fingerprints the node configuration this exit uses. It is
	// computed from the store when the exit is read, never saved: a source
	// refresh changes it even when node ids stay the same.
	Digest string `json:"-"`
}

// ExitPolicy is the rule of the exit's current final node, and whether one
// was saved.
func (l Listener) ExitPolicy() (exitpolicy.Policy, bool) {
	p, ok := l.ExitPolicies[l.Node]
	return p.Normalized(), ok
}

// Endpoint is the proxy URL an instance uses for this listener. It contains
// the listener's password.
func (l Listener) Endpoint() string {
	return fmt.Sprintf("socks5://%s:%s@127.0.0.1:%d", HubUser, l.Password, l.Port)
}

// NewHubStore is an empty shared store.
func NewHubStore() Store {
	return Store{Version: 1, Hub: true, Auth: Token(), Sources: []Source{}, Listeners: []Listener{}}
}

func validListenerID(id string) bool {
	if len(id) != 8 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// validateHub checks what the shared store adds to a store.
func (s Store) validateHub() error {
	if !s.Hub {
		if len(s.Listeners) > 0 {
			return errors.New("只有共享代理配置可以包含监听端口")
		}
		return nil
	}
	ids, ports := map[string]bool{}, map[int]bool{}
	for _, l := range s.Listeners {
		name := strings.TrimSpace(l.Name)
		switch {
		case !validListenerID(l.ID) || ids[l.ID]:
			return errors.New("代理编号无效或重复")
		case name == "" || utf8.RuneCountInString(name) > 60 || strings.ContainsAny(name, "\x00\r\n"):
			return errors.New("代理名称需为 1 到 60 个字符")
		case l.Port < 1024 || l.Port > 65535 || ports[l.Port]:
			return errors.New("代理端口无效或重复")
		case len(l.Password) != 48 || strings.Trim(l.Password, "0123456789abcdef") != "":
			return errors.New("代理密码无效")
		case l.Node == "":
			return errors.New("代理没有选择节点")
		case len(l.RouteHops) == 1 || len(l.RouteHops) > 0 && l.RouteHops[len(l.RouteHops)-1].NodeID != l.Node:
			return errors.New("代理链与最终出口不一致")
		case len(l.RouteHops) > maxHubHops:
			return fmt.Errorf("代理链最多 %d 跳", maxHubHops)
		}
		for _, p := range l.ExitPolicies {
			if err := p.Validate(); err != nil {
				return fmt.Errorf("代理“%s”的出口规则无效：%w", name, err)
			}
		}
		ids[l.ID], ports[l.Port] = true, true
	}
	return nil
}

// FindListener is the listener with this id.
func (s Store) FindListener(id string) (Listener, bool) {
	for _, l := range s.Listeners {
		if l.ID == id {
			return l, true
		}
	}
	return Listener{}, false
}

// maxHubHops bounds the chain of one exit.
const maxHubHops = 8

// HubNodes are the library nodes the shared core loads on their own, so
// that each can be timed: usable, not waiting for a relay, and with every
// imported dialer they lean on also loaded. The value is the node's core
// configuration. Exits do not use these entries; each has its own copies
// (hubRoute).
func (s Store) hubNodes() (order []string, configs map[string]map[string]any, err error) {
	blocked := s.BlockedNodes()
	configs = map[string]map[string]any{}
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if blocked[n.ID] != "" || n.NeedsRelay() {
				continue
			}
			config := maps.Clone(n.Config)
			if err := normalizeWebSocket(config); err != nil {
				return nil, nil, fmt.Errorf("节点 %q：%w", n.Name, err)
			}
			configs[n.ID] = config
			order = append(order, n.ID)
		}
	}
	// A node chained through a dialer that is not loaded would make the whole
	// configuration invalid: leave it out.
	for changed := true; changed; {
		changed = false
		for id, config := range configs {
			if via, _ := config["dialer-proxy"].(string); via != "" && configs[via] == nil {
				delete(configs, id)
				changed = true
			}
		}
	}
	kept := order[:0]
	for _, id := range order {
		if configs[id] != nil {
			kept = append(kept, id)
		}
	}
	return kept, configs, nil
}

// HubUsable reports whether a node can be timed on its own, and why not.
func (s Store) HubUsable(nodeID string) error {
	n, ok := s.Find(nodeID)
	if !ok {
		return errors.New("节点不存在")
	}
	if reason := s.BlockedNodes()[nodeID]; reason != "" {
		return errors.New(reason)
	}
	if n.NeedsRelay() {
		return errors.New("这个节点需要中转，请在代理链中为它配置中转")
	}
	_, configs, err := s.hubNodes()
	if err != nil {
		return err
	}
	if configs[nodeID] == nil {
		return errors.New("这个节点依赖的前置节点不可用")
	}
	return nil
}

// ListenerRoute resolves the hops of an exit, from entry to exit.
func (s Store) ListenerRoute(l Listener) ([]ResolvedHop, error) {
	return s.listenerRoute(l, s.BlockedNodes(), 1)
}

func (s Store) listenerRoute(l Listener, blocked map[string]string, minRelayNodes int) ([]ResolvedHop, error) {
	if len(l.RouteHops) > maxHubHops {
		return nil, fmt.Errorf("代理链最多 %d 跳", maxHubHops)
	}
	view := Store{Version: 1, Sources: s.Sources, Selected: l.Node, RouteHops: cloneRouteHops(l.RouteHops)}
	return view.resolveRoute(blocked, minRelayNodes)
}

// CheckListener validates a new or changed exit as the user set it: an
// automatic relay group then needs two usable nodes, as in an instance.
func (s Store) CheckListener(l Listener) error {
	minRelayNodes := 1
	for _, hop := range l.RouteHops {
		if hop.Relay != nil {
			minRelayNodes = 2
		}
	}
	blocked := s.BlockedNodes()
	hops, err := s.listenerRoute(l, blocked, minRelayNodes)
	if err != nil {
		return err
	}
	_, _, _, _, err = s.hubRoute(l, hops, blocked)
	return err
}

// ListenerProblem says why an exit rejects every connection, or nil.
func (s Store) ListenerProblem(l Listener) error {
	blocked := s.BlockedNodes()
	hops, err := s.listenerRoute(l, blocked, 1)
	if err == nil {
		_, _, _, _, err = s.hubRoute(l, hops, blocked)
	}
	return err
}

// ListenerTarget is the core's name for the last hop of an exit: timing it
// times the whole chain.
func (s Store) ListenerTarget(l Listener) (string, error) {
	hops, err := s.ListenerRoute(l)
	if err != nil {
		return "", err
	}
	return listenerHopName(l, len(hops)-1), nil
}

// ListenerGroup is the core's name of an automatic relay group of an exit.
func ListenerGroup(l Listener, hop int) string { return listenerHopName(l, hop) }

func listenerHopName(l Listener, hop int) string { return fmt.Sprintf("L%s-%d", l.ID, hop) }

// hubRoute is the core configuration of one exit's chain: copies of its
// nodes named for the exit, each dialing through the hop before it, so two
// exits never share or change each other's hops. The first hop connects
// directly. servers are the library nodes the chain uses.
func (s Store) hubRoute(l Listener, hops []ResolvedHop, blocked map[string]string) (proxies, groups []map[string]any, target string, servers []string, err error) {
	upstream := ""
	clone := func(id, name string) (map[string]any, error) {
		n, ok := s.Find(id)
		if !ok {
			return nil, errors.New("代理链中的节点已被移除，请重新选择")
		}
		config := maps.Clone(n.Config)
		if err := normalizeWebSocket(config); err != nil {
			return nil, fmt.Errorf("节点 %q：%w", n.Name, err)
		}
		config["name"] = name
		delete(config, "dialer-proxy")
		if upstream != "" {
			config["dialer-proxy"] = upstream
		}
		servers = append(servers, id)
		return config, nil
	}
	for i, hop := range hops {
		name := listenerHopName(l, i)
		if hop.Relay == nil {
			config, err := clone(hop.NodeID, name)
			if err != nil {
				return nil, nil, "", nil, err
			}
			proxies = append(proxies, config)
		} else {
			var members []string
			for _, id := range hop.Candidates {
				if blocked[id] != "" {
					continue
				}
				config, err := clone(id, name+"-"+id)
				if err != nil {
					return nil, nil, "", nil, err
				}
				proxies = append(proxies, config)
				members = append(members, config["name"].(string))
			}
			if len(members) == 0 {
				return nil, nil, "", nil, errors.New("自动切换中转组没有可用的中转节点，请重新选择")
			}
			groups = append(groups, relayProxyGroup(name, hop.Relay.Strategy, members, false))
		}
		upstream = name
	}
	if upstream == "" {
		return nil, nil, "", nil, errors.New("请先选择有效的最终出口")
	}
	return proxies, groups, upstream, servers, nil
}

func (s Store) hubRuntime(socketPath string) ([]byte, error) {
	if err := s.validateHub(); err != nil {
		return nil, err
	}
	order, configs, err := s.hubNodes()
	if err != nil {
		return nil, err
	}
	proxies := make([]map[string]any, 0, len(order))
	for _, id := range order {
		proxies = append(proxies, configs[id])
	}
	all := map[string]map[string]any{}
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			all[n.ID] = n.Config
		}
	}
	blocked := s.BlockedNodes()
	listeners := make([]map[string]any, 0, len(s.Listeners))
	groups := []map[string]any{}
	var routes []string
	for _, l := range s.Listeners {
		// An exit that cannot be built keeps its port and rejects: no
		// connection of its instances leaves another way.
		target := rejectTarget
		if hops, err := s.listenerRoute(l, blocked, 1); err == nil {
			if p, g, t, used, err := s.hubRoute(l, hops, blocked); err == nil {
				proxies, groups, target = append(proxies, p...), append(groups, g...), t
				routes = append(routes, used...)
			}
		}
		listeners = append(listeners, map[string]any{
			"name": "listen-" + l.ID, "type": "mixed", "listen": "127.0.0.1", "port": l.Port,
			"proxy": target, "udp": false,
			"users": []map[string]string{{"username": HubUser, "password": l.Password}},
		})
	}
	dns := map[string]any{"enable": true, "ipv6": false, "use-hosts": false, "use-system-hosts": false, "default-nameserver": s.NodeResolvers(), "proxy-server-nameserver": s.NodeResolvers(), "nameserver": s.coreNameservers()}
	policies, err := s.sourceDNSPolicies(blocked)
	if err != nil {
		return nil, err
	}
	if len(policies) > 0 {
		dns["proxy-server-nameserver-policy"] = policies
	}
	config := map[string]any{
		// No port of its own: only the listeners accept connections.
		"mixed-port": 0, "bind-address": "127.0.0.1", "allow-lan": false, "skip-auth-prefixes": []string{},
		"mode": "rule", "ipv6": routeHasIPv6Server(routes, all), "log-level": "warning", "find-process-mode": "off",
		"external-controller-unix": socketPath, "tun": map[string]any{"enable": false}, "dns": dns,
		"geo-auto-update": false, "profile": map[string]any{"store-selected": false},
		"proxies": proxies, "listeners": listeners, "rules": []string{"MATCH,REJECT"},
		"unified-delay": true,
	}
	if len(groups) > 0 {
		config["proxy-groups"] = groups
	}
	return yaml.Marshal(config)
}

// checkPortsFree refuses to start over a port another program listens on.
// The core never attaches to, or stops, a listener it did not start.
func (s Store) checkPortsFree(held map[int]bool) error {
	if !s.Hub {
		if !PortFree(s.Port) {
			return errors.New("Cage 代理端口已被占用，请更换独立端口")
		}
		return nil
	}
	for _, l := range s.Listeners {
		if !held[l.Port] && !PortFree(l.Port) {
			return fmt.Errorf("代理“%s”的端口 %d 已被其他程序占用，请删除后重新创建这个代理", l.Name, l.Port)
		}
	}
	return nil
}

func checkHubRunningSocket(ctx context.Context, socketPath, bound string, s Store) error {
	var cfg struct {
		Port         int    `json:"mixed-port"`
		Interface    string `json:"interface-name"`
		UnifiedDelay bool   `json:"unified-delay"`
	}
	if err := apiOnSocket(ctx, socketPath, "GET", "/configs", nil, &cfg); err != nil {
		return &coreError{stage: "readiness.configs", err: err}
	}
	if cfg.Port != 0 {
		return &coreError{stage: "readiness.port"}
	}
	if cfg.Interface != bound {
		return &coreError{stage: "readiness.interface"}
	}
	if !cfg.UnifiedDelay {
		return &coreError{stage: "readiness.unified-delay"}
	}
	for _, l := range s.Listeners {
		if err := socksLogin(ctx, l.Port, HubUser, l.Password); err != nil {
			return &coreError{stage: "readiness.listener", err: err}
		}
	}
	return nil
}

// socksLogin completes the SOCKS5 password login on a loopback port. Only the
// core that holds this listener's random password accepts it.
func socksLogin(ctx context.Context, port int, user, password string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err = conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	reply := make([]byte, 2)
	if _, err = io.ReadFull(conn, reply); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != 2 {
		return errors.New("监听端口没有要求密码登录")
	}
	login := append([]byte{1, byte(len(user))}, user...)
	login = append(append(login, byte(len(password))), password...)
	if _, err = conn.Write(login); err != nil {
		return err
	}
	if _, err = io.ReadFull(conn, reply); err != nil {
		return err
	}
	if reply[1] != 0 {
		return errors.New("监听端口拒绝了代理密码")
	}
	return nil
}

// Reload applies s to the running shared core without restarting it, so the
// instances on other listeners keep their connections. previous is what the
// core runs now: its ports are held by the core itself. When the core is not
// running, or its network interface changed, Reload starts it instead.
func Reload(ctx context.Context, profile string, previous, s Store) error {
	if !s.Hub {
		return errors.New("只有共享代理支持热加载")
	}
	if len(s.Listeners) == 0 {
		return Stop(profile)
	}
	path := filepath.Join(Dir(profile), "config.yaml")
	name, err := PhysicalInterface(ctx)
	if err != nil {
		return err
	}
	if len(previous.Listeners) == 0 || !BindingMatches(path, name) || !Running(ctx, profile, previous) {
		return Start(ctx, profile, s)
	}
	if err := Validate(ctx, profile, s); err != nil {
		return err
	}
	held := map[int]bool{}
	for _, l := range previous.Listeners {
		held[l.Port] = true
	}
	if err := s.checkPortsFree(held); err != nil {
		return err
	}
	b, err := s.Runtime(profile)
	if err != nil {
		return err
	}
	if b, err = BindInterface(b, name); err != nil {
		return err
	}
	if err := Write(path, b); err != nil {
		return err
	}
	if err := API(ctx, profile, "PUT", "/configs?force=true", map[string]string{"path": path}, nil); err != nil {
		return fmt.Errorf("代理核心没有接受新配置：%w", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := checkRunning(ctx, profile, s)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("代理核心加载新配置后未就绪：%w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
