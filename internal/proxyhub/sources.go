package proxyhub

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyimport"
	socks "golang.org/x/net/proxy"
)

// SourceInput is a source to import.
type SourceInput struct {
	Name string
	// URL is an HTTPS subscription; give URL or Content.
	URL     string
	Content []byte
	// Interval is the refresh interval in hours; 0 refreshes by hand.
	Interval int
	// Via names the exit a subscription downloads through; empty uses this
	// computer's network.
	Via string
}

// exitClient is an HTTP client that leaves only through an exit. Names are
// resolved by the exit, never on this computer.
func exitClient(l managedproxy.Listener, timeout time.Duration) (*http.Client, error) {
	dialer, err := socks.SOCKS5("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(l.Port)),
		&socks.Auth{User: managedproxy.HubUser, Password: l.Password}, &net.Dialer{Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	contextDialer, ok := dialer.(socks.ContextDialer)
	if !ok {
		return nil, errors.New("代理拨号器不支持超时")
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil, DialContext: contextDialer.DialContext, DisableKeepAlives: true,
			ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 3 || r.URL.Scheme != "https" || r.URL.User != nil {
				return errors.New("订阅重定向被拒绝")
			}
			return nil
		},
	}, nil
}

// download fetches a subscription, through an exit when via names one.
func (h *Hub) download(ctx context.Context, via, rawURL string) ([]byte, string, error) {
	if h.Fetch != nil {
		return h.Fetch(ctx, rawURL)
	}
	if strings.TrimSpace(via) == "" {
		return managedproxy.Fetch(ctx, managedproxy.BootstrapClient(), rawURL)
	}
	s, err := h.Load()
	if err != nil {
		return nil, "", err
	}
	l, err := findProxy(s, via)
	if err != nil {
		return nil, "", err
	}
	if err := s.ListenerProblem(l); err != nil {
		return nil, "", fmt.Errorf("代理“%s”现在不能使用：%w", l.Name, err)
	}
	if !h.running(ctx, s) {
		return nil, "", errors.New("经代理下载需要代理核心在运行，请先启动核心或改用本机网络")
	}
	client, err := exitClient(l, 45*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer client.CloseIdleConnections()
	return managedproxy.Fetch(ctx, client, rawURL)
}

func checkSourceFields(name string, interval int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return "", errors.New("请填写 1–100 字节的来源名称")
	}
	if interval < 0 || interval > 168 {
		return "", errors.New("更新间隔应为 0–168 小时，0 表示手动更新")
	}
	return name, nil
}

func subscriptionURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func sourceIndex(s managedproxy.Store, id string) int {
	for i, src := range s.Sources {
		if src.ID == id {
			return i
		}
	}
	return -1
}

// AddSource imports nodes from a subscription or from content (a
// Clash/Mihomo configuration or share links). The core checks every new node
// before the source is saved; exits are not changed.
func (h *Hub) AddSource(ctx context.Context, in SourceInput) (SourceView, error) {
	name, err := checkSourceFields(in.Name, in.Interval)
	if err != nil {
		return SourceView{}, err
	}
	if (in.URL == "") == (len(in.Content) == 0) {
		return SourceView{}, errors.New("请提供订阅链接或配置内容其中一项")
	}
	if in.URL != "" && !subscriptionURL(in.URL) {
		return SourceView{}, errors.New("订阅需要完整的 HTTPS 网址，不支持地址内用户名和密码")
	}
	if len(in.Content) > managedproxy.MaxImport {
		return SourceView{}, errors.New("配置超过 8 MiB")
	}
	content, usage := in.Content, ""
	if in.URL != "" {
		if content, usage, err = h.download(ctx, in.Via, in.URL); err != nil {
			return SourceView{}, fmt.Errorf("下载订阅失败：%w", err)
		}
	}
	return h.importSource(ctx, "", name, in.URL, content, in.Interval, usage)
}

// importSource adds a source, or replaces the one with id in place: nodes
// keep their ids by name, so exits on them keep working.
func (h *Hub) importSource(ctx context.Context, id, name, rawURL string, content []byte, interval int, usage string) (SourceView, error) {
	var result SourceView
	err := h.transaction(func(s *managedproxy.Store) error {
		next := *s
		next.Sources = append([]managedproxy.Source(nil), s.Sources...)
		replacing := id != "" && sourceIndex(*s, id) >= 0
		if err := next.Import(name, rawURL, content, id, interval, usage); err != nil {
			h.recordFailure(s, id, err)
			return err
		}
		i := len(next.Sources) - 1
		if replacing {
			i = sourceIndex(next, id)
		}
		if len(next.Sources[i].Nodes) == 0 {
			return errors.New("没有找到可用的节点")
		}
		pruned := pruneRelays(&next)
		if err := h.check(ctx, next); err != nil {
			h.recordFailure(s, id, err)
			return err
		}
		if replacing && h.running(ctx, *s) {
			if err := h.commit(ctx, *s, next); err != nil {
				return err
			}
		} else {
			if err := h.save(next); err != nil {
				return err
			}
		}
		result = sourceViews(next)[i]
		result.Pruned = pruned
		return nil
	})
	return result, err
}

// recordFailure keeps the reason a source could not be refreshed. Saving it
// is best effort; the caller reports the failure itself.
func (h *Hub) recordFailure(s *managedproxy.Store, id string, failure error) {
	if i := sourceIndex(*s, id); i >= 0 {
		s.Sources[i].Error, s.Sources[i].Attempted = failure.Error(), time.Now()
		_ = h.save(*s)
	}
}

// pruneRelays drops from every exit's own relay groups the nodes a source no
// longer has, as long as one remains; a group left empty makes its exit
// reject until it is changed.
func pruneRelays(s *managedproxy.Store) int {
	pruned := 0
	s.Listeners = append([]managedproxy.Listener(nil), s.Listeners...)
	for i := range s.Listeners {
		l := &s.Listeners[i]
		var hops []managedproxy.RouteHop
		changed := false
		for _, hop := range l.RouteHops {
			if hop.Relay != nil && len(hop.Relay.NodeIDs) > 0 {
				var kept []string
				for _, id := range hop.Relay.NodeIDs {
					if _, ok := s.Find(id); ok {
						kept = append(kept, id)
					}
				}
				if len(kept) > 0 && len(kept) < len(hop.Relay.NodeIDs) {
					pruned += len(hop.Relay.NodeIDs) - len(kept)
					hop.Relay = &managedproxy.RelayGroup{Strategy: hop.Relay.Strategy, NodeIDs: kept}
					changed = true
				}
			}
			hops = append(hops, hop)
		}
		if changed {
			l.RouteHops = hops
		}
	}
	return pruned
}

// check has the core validate the whole configuration of s.
func (h *Hub) check(ctx context.Context, s managedproxy.Store) error {
	if err := managedproxy.Validate(ctx, h.Profile(), s); err != nil {
		return fmt.Errorf("代理核心不接受这些节点：%w", err)
	}
	return nil
}

// EditSource changes a source's name, interval and subscription address.
// Nodes stay until the next refresh.
func (h *Hub) EditSource(id, name, rawURL string, interval int) (SourceView, error) {
	name, err := checkSourceFields(name, interval)
	if err != nil {
		return SourceView{}, err
	}
	var edited SourceView
	err = h.transaction(func(s *managedproxy.Store) error {
		i := sourceIndex(*s, id)
		if i < 0 {
			return errors.New("订阅来源不存在")
		}
		if rawURL != "" {
			if s.Sources[i].URL == "" {
				return errors.New("本地来源没有订阅链接；请改为新增订阅来源")
			}
			if !subscriptionURL(rawURL) {
				return errors.New("订阅需要完整的 HTTPS 网址，不支持地址内用户名和密码")
			}
			s.Sources[i].URL = rawURL
		}
		s.Sources[i].Name, s.Sources[i].Interval = name, interval
		if err := h.save(*s); err != nil {
			return err
		}
		edited = sourceViews(*s)[i]
		return nil
	})
	return edited, err
}

// RefreshSource updates a source: a subscription downloads again, through
// via when it names an exit; a local source takes new content. Exits on a
// node that is gone reject every connection until they get another node.
func (h *Hub) RefreshSource(ctx context.Context, id string, content []byte, via string) (SourceView, error) {
	s, err := h.Load()
	if err != nil {
		return SourceView{}, err
	}
	i := sourceIndex(s, id)
	if i < 0 {
		return SourceView{}, errors.New("订阅来源不存在")
	}
	src := s.Sources[i]
	usage := ""
	switch {
	case src.URL != "" && len(content) > 0:
		return SourceView{}, errors.New("订阅来源从订阅链接更新，不能用粘贴的内容替换")
	case src.URL == "" && len(content) == 0:
		return SourceView{}, errors.New("本地来源需要提供新的配置内容才能更新")
	case len(content) > managedproxy.MaxImport:
		return SourceView{}, errors.New("配置超过 8 MiB")
	case src.URL != "":
		if content, usage, err = h.download(ctx, via, src.URL); err != nil {
			err = fmt.Errorf("下载订阅失败：%w", err)
			_ = h.transaction(func(s *managedproxy.Store) error { h.recordFailure(s, id, err); return nil })
			return SourceView{}, err
		}
	}
	return h.importSource(ctx, id, src.Name, src.URL, content, src.Interval, usage)
}

// RefreshDue refreshes the subscriptions whose interval passed, each at most
// once in half an hour when it keeps failing. It returns how many it tried.
func (h *Hub) RefreshDue(ctx context.Context) int {
	s, err := h.Load()
	if err != nil {
		return 0
	}
	tried := 0
	for _, src := range s.Sources {
		if src.URL == "" || src.Interval <= 0 {
			continue
		}
		due := time.Since(src.Updated) >= time.Duration(src.Interval)*time.Hour
		if !due || time.Since(src.Attempted) < 30*time.Minute {
			continue
		}
		tried++
		_, _ = h.RefreshSource(ctx, src.ID, nil, "")
	}
	return tried
}

// RemoveSource deletes a source no exit uses.
func (h *Hub) RemoveSource(id string) error {
	return h.transaction(func(s *managedproxy.Store) error {
		i := sourceIndex(*s, id)
		if i < 0 {
			return errors.New("订阅来源不存在")
		}
		for _, l := range s.Listeners {
			used := false
			for _, hop := range l.RouteHops {
				used = used || hop.Relay != nil && hop.Relay.SourceID == id
			}
			for _, n := range s.Sources[i].Nodes {
				used = used || usesNode(*s, l, n.ID)
			}
			if used {
				return fmt.Errorf("代理“%s”正在使用这个来源的节点，请先给它换一个节点或删除它", l.Name)
			}
		}
		s.Sources = append(s.Sources[:i:i], s.Sources[i+1:]...)
		return h.save(*s)
	})
}

var nodeHostname = regexp.MustCompile(`^(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))*$`)

// EditNode changes the address and port of a node of a local source in
// place; its credentials and options stay as imported. Nodes of a
// subscription are rewritten by its next refresh, so they are refused.
func (h *Hub) EditNode(ctx context.Context, sourceID, nodeID, server string, port int) (NodeView, error) {
	server = strings.Trim(strings.TrimSpace(server), "[]")
	if len(server) > 253 || net.ParseIP(server) == nil && !nodeHostname.MatchString(server) {
		return NodeView{}, errors.New("服务器地址无效，请填写 IP 地址或域名")
	}
	if port < 1 || port > 65535 {
		return NodeView{}, errors.New("节点端口应为 1–65535")
	}
	var edited NodeView
	err := h.transaction(func(s *managedproxy.Store) error {
		i := sourceIndex(*s, sourceID)
		if i < 0 {
			return errors.New("订阅来源不存在")
		}
		if s.Sources[i].URL != "" {
			return errors.New("订阅节点会在更新订阅时被覆盖，请在服务商处修改；只能编辑本地导入的节点")
		}
		next := *s
		next.Sources = append([]managedproxy.Source(nil), s.Sources...)
		src := next.Sources[i]
		src.Nodes = append([]managedproxy.Node(nil), src.Nodes...)
		found := -1
		for j, n := range src.Nodes {
			if n.ID == nodeID {
				config := maps.Clone(n.Config)
				config["server"], config["port"] = server, port
				src.Nodes[j].Config = config
				found = j
			}
		}
		if found < 0 {
			return errors.New("节点不存在")
		}
		next.Sources[i] = src
		if err := h.check(ctx, next); err != nil {
			return err
		}
		if h.running(ctx, *s) {
			if err := h.commit(ctx, *s, next); err != nil {
				return err
			}
		} else {
			if err := h.save(next); err != nil {
				return err
			}
		}
		edited = sourceViews(next)[i].Nodes[found]
		return nil
	})
	return edited, err
}

// ---- configurations of other proxy programs ----

// LocalConfigs lists the proxy configurations saved on this computer by
// other proxy programs. Their contents stay here until one is imported.
func (h *Hub) LocalConfigs() ([]proxyimport.Config, error) {
	if len(h.LocalKey) == 0 {
		return nil, errors.New("本机配置导入不可用")
	}
	configs, err := proxyimport.Discover(h.LocalKey)
	if configs == nil {
		configs = []proxyimport.Config{}
	}
	return configs, err
}

// ImportLocal imports one configuration LocalConfigs found. A configuration
// imported again replaces its earlier import; a subscription keeps its
// address for later refreshes.
func (h *Hub) ImportLocal(ctx context.Context, id string) (SourceView, error) {
	configs, err := h.LocalConfigs()
	if err != nil {
		return SourceView{}, err
	}
	for _, c := range configs {
		if c.ID != id {
			continue
		}
		if c.Error != "" {
			return SourceView{}, errors.New(c.Error)
		}
		name := c.Client + " · " + c.Name
		if len(name) > 100 {
			name = name[:100]
			for !utf8.ValidString(name) {
				name = name[:len(name)-1]
			}
		}
		return h.importSource(ctx, c.SourceID, name, c.URL, c.Data, 0, "")
	}
	return SourceView{}, errors.New("这份配置已经更新或不在原位置，请点击“重新检测”后再导入")
}
