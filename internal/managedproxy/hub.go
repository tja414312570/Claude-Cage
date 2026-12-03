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

	"go.yaml.in/yaml/v3"
)

// HubUser is the user name of every listener; the password tells them apart.
const HubUser = "cage"

// rejectTarget is the core's built-in outbound that refuses every connection.
// A listener whose node is gone keeps its port, so no other program can take
// it and receive the instances' credentials, and fails closed.
const rejectTarget = "REJECT"

// Listener is one port of the shared core.
type Listener struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Node     string    `json:"node"`
	Port     int       `json:"port"`
	Password string    `json:"password"`
	Created  time.Time `json:"created"`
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

// HubNodes are the nodes the shared core can load: usable, not waiting for a
// relay, and with every imported dialer they lean on also loaded. The value
// is the node's core configuration.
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
	// configuration invalid: leave it out, and its listener rejects instead.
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

// HubUsable reports whether a listener on this node would carry traffic, and
// why not.
func (s Store) HubUsable(nodeID string) error {
	n, ok := s.Find(nodeID)
	if !ok {
		return errors.New("节点不存在")
	}
	if reason := s.BlockedNodes()[nodeID]; reason != "" {
		return errors.New(reason)
	}
	if n.NeedsRelay() {
		return errors.New("这个节点需要中转，共享代理暂不支持")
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

// hubTarget is the outbound of a listener: its node, or REJECT.
func hubTarget(l Listener, configs map[string]map[string]any) string {
	if configs[l.Node] != nil {
		return l.Node
	}
	return rejectTarget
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
	listeners := make([]map[string]any, 0, len(s.Listeners))
	var routes []string
	for _, l := range s.Listeners {
		target := hubTarget(l, configs)
		if target != rejectTarget {
			// The listener's exit and every dialer before it.
			for id := target; id != ""; id, _ = configs[id]["dialer-proxy"].(string) {
				routes = append(routes, id)
			}
		}
		listeners = append(listeners, map[string]any{
			"name": "listen-" + l.ID, "type": "mixed", "listen": "127.0.0.1", "port": l.Port,
			"proxy": target, "udp": false,
			"users": []map[string]string{{"username": HubUser, "password": l.Password}},
		})
	}
	dns := map[string]any{"enable": true, "ipv6": false, "use-hosts": false, "use-system-hosts": false, "default-nameserver": s.NodeResolvers(), "proxy-server-nameserver": s.NodeResolvers(), "nameserver": s.coreNameservers()}
	policies, err := s.sourceDNSPolicies(s.BlockedNodes())
	if err != nil {
		return nil, err
	}
	if len(policies) > 0 {
		dns["proxy-server-nameserver-policy"] = policies
	}
	config := map[string]any{
		// No port of its own: only the listeners accept connections.
		"mixed-port": 0, "bind-address": "127.0.0.1", "allow-lan": false, "skip-auth-prefixes": []string{},
		"mode": "rule", "ipv6": routeHasIPv6Server(routes, configs), "log-level": "warning", "find-process-mode": "off",
		"external-controller-unix": socketPath, "tun": map[string]any{"enable": false}, "dns": dns,
		"geo-auto-update": false, "profile": map[string]any{"store-selected": false},
		"proxies": proxies, "listeners": listeners, "rules": []string{"MATCH,REJECT"},
		"unified-delay": true,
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
