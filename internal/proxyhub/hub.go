// Package proxyhub is the proxy management of this computer: one node library
// and one shared proxy core for every Cage instance.
//
// A proxy is one loopback port of the core with its own password; every
// connection to it leaves through one node. Instances that use the same proxy
// share its port. Stopping an instance does not close the port: the core runs
// until it is stopped here.
package proxyhub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	// infrastructure DNS of the proxy core.
	Fetch func(ctx context.Context, url string) (data []byte, usage string, err error)
	// PortFree reports whether nothing listens on a port; nil checks it.
	PortFree func(port int) bool
	// UsedBy names the instances bound to a proxy; a proxy in use cannot be
	// deleted. Nil means no instance is known.
	UsedBy func(proxyID string) ([]string, error)

	mu sync.Mutex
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
	return s.Save(h.Profile())
}

// transaction runs fn on the store under the hub lock, which other Cage
// processes take as well.
func (h *Hub) transaction(fn func(*managedproxy.Store) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := host.EnsurePrivateDir(h.Profile()); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(h.Profile(), "hub.lock"))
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

// lockFile takes a lock by exclusive creation. A lock older than any hub
// operation is what a crashed process left.
func lockFile(path string) (func(), error) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > 5*time.Minute {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("代理管理正被另一个 Cage 操作使用，请稍后重试")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *Hub) fetch(ctx context.Context, url string) ([]byte, string, error) {
	if h.Fetch != nil {
		return h.Fetch(ctx, url)
	}
	return managedproxy.Fetch(ctx, managedproxy.BootstrapClient(), url)
}

func (h *Hub) portFree(port int) bool {
	if h.PortFree != nil {
		return h.PortFree(port)
	}
	return managedproxy.PortFree(port)
}

// ---- state ----

// Status is the core and every proxy.
type Status struct {
	Running bool `json:"running"`
	// Stage says why the core is not ready, when it should run.
	Stage         string       `json:"stage,omitempty"`
	CoreAvailable bool         `json:"core_available"`
	CoreError     string       `json:"core_error,omitempty"`
	Proxies       []ProxyView  `json:"proxies"`
	Sources       []SourceView `json:"sources"`
	NodeCount     int          `json:"node_count"`
	Checked       time.Time    `json:"checked"`
}

// ProxyView is a proxy without its password.
type ProxyView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Node     string    `json:"node"`
	NodeName string    `json:"node_name"`
	Port     int       `json:"port"`
	Created  time.Time `json:"created"`
	// UsedBy are the instances bound to it.
	UsedBy []string `json:"used_by,omitempty"`
	// Problem says why the proxy rejects every connection.
	Problem string `json:"problem,omitempty"`
}

// SourceView is a node source.
type SourceView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	URL      bool      `json:"subscription"`
	Interval int       `json:"interval_hours"`
	Updated  time.Time `json:"updated_at"`
	Error    string    `json:"error,omitempty"`
	Nodes    int       `json:"nodes"`
}

// NodeView is one node of the library.
type NodeView struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Source  string   `json:"source"`
	Problem string   `json:"problem,omitempty"`
	UsedBy  []string `json:"used_by,omitempty"`
}

func nodeName(s managedproxy.Store, id string) string {
	if n, ok := s.Find(id); ok {
		return n.Name
	}
	return ""
}

func views(s managedproxy.Store) []ProxyView {
	out := make([]ProxyView, 0, len(s.Listeners))
	for _, l := range s.Listeners {
		v := ProxyView{ID: l.ID, Name: l.Name, Node: l.Node, NodeName: nodeName(s, l.Node), Port: l.Port, Created: l.Created}
		if err := s.HubUsable(l.Node); err != nil {
			v.Problem = err.Error()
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
	st := Status{Proxies: views(s), NodeCount: s.Count(), Checked: time.Now().UTC()}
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
	for _, src := range s.Sources {
		st.Sources = append(st.Sources, SourceView{ID: src.ID, Name: src.Name, URL: src.URL != "", Interval: src.Interval, Updated: src.Updated, Error: src.Error, Nodes: len(src.Nodes)})
	}
	if len(s.Listeners) > 0 {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		st.Stage = managedproxy.RunningStage(probe, h.Profile(), s)
		st.Running = st.Stage == ""
	}
	return st, nil
}

// Nodes lists the library, with the proxies that use each node.
func (h *Hub) Nodes() ([]NodeView, error) {
	s, err := h.Load()
	if err != nil {
		return nil, err
	}
	used := map[string][]string{}
	for _, l := range s.Listeners {
		used[l.Node] = append(used[l.Node], l.Name)
	}
	var out []NodeView
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			v := NodeView{ID: n.ID, Name: n.Name, Type: n.Type, Source: src.Name, UsedBy: used[n.ID]}
			if err := s.HubUsable(n.ID); err != nil {
				v.Problem = err.Error()
			}
			out = append(out, v)
		}
	}
	return out, nil
}

// ---- the core ----

// apply makes the core run next, in place of previous. With no proxy left the
// core stops. When the change fails, the core goes back to previous.
func (h *Hub) apply(ctx context.Context, previous, next managedproxy.Store) error {
	profile := h.Profile()
	if len(next.Listeners) == 0 {
		return managedproxy.Stop(profile)
	}
	err := managedproxy.Reload(ctx, profile, previous, next)
	if err == nil {
		return nil
	}
	// Put back what ran, so the other proxies keep working.
	if len(previous.Listeners) > 0 {
		restore := context.WithoutCancel(ctx)
		if managedproxy.Reload(restore, profile, next, previous) != nil {
			_ = managedproxy.Start(restore, profile, previous)
		}
	}
	return err
}

// Start runs the core with every proxy. It does nothing when it already runs.
func (h *Hub) Start(ctx context.Context) error {
	return h.transaction(func(s *managedproxy.Store) error {
		if len(s.Listeners) == 0 {
			return errors.New("还没有代理，请先新建一个代理")
		}
		return managedproxy.Start(ctx, h.Profile(), *s)
	})
}

// Stop closes every proxy port. Instances using them lose their network.
func (h *Hub) Stop() error {
	return h.transaction(func(*managedproxy.Store) error { return managedproxy.Stop(h.Profile()) })
}

// Restart stops the core and starts it again, after a crash for example.
func (h *Hub) Restart(ctx context.Context) error {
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

// ---- proxies ----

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
	return findProxy(s, selector)
}

// Create adds a proxy for a node: a free port, a new password, and the core
// started or reloaded to listen on it.
func (h *Hub) Create(ctx context.Context, name, node string) (ProxyView, error) {
	name, err := validProxyName(name)
	if err != nil {
		return ProxyView{}, err
	}
	var created ProxyView
	err = h.transaction(func(s *managedproxy.Store) error {
		if nameTaken(*s, name, "") {
			return fmt.Errorf("已有名为“%s”的代理", name)
		}
		nodeID, err := resolveNode(*s, node)
		if err != nil {
			return err
		}
		if err := s.HubUsable(nodeID); err != nil {
			return fmt.Errorf("这个节点不能用作代理：%w", err)
		}
		id, err := newListenerID(*s)
		if err != nil {
			return err
		}
		port, err := h.allocatePort(*s)
		if err != nil {
			return err
		}
		previous := *s
		next := *s
		next.Listeners = append(append([]managedproxy.Listener(nil), s.Listeners...), managedproxy.Listener{
			ID: id, Name: name, Node: nodeID, Port: port, Password: managedproxy.Token(), Created: time.Now().UTC(),
		})
		if err := h.apply(ctx, previous, next); err != nil {
			return err
		}
		if err := h.save(next); err != nil {
			return err
		}
		created = views(next)[len(next.Listeners)-1]
		return nil
	})
	return created, err
}

// edit changes one proxy and applies the change.
func (h *Hub) edit(ctx context.Context, selector string, change func(s managedproxy.Store, l *managedproxy.Listener) error) (ProxyView, error) {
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
			if err := h.apply(ctx, *s, next); err != nil {
				return err
			}
			if err := h.save(next); err != nil {
				return err
			}
			edited = views(next)[i]
		}
		return nil
	})
	return edited, err
}

// SetNode changes a proxy's node. Its port and password stay, so instances
// using it keep working, now through the new node.
func (h *Hub) SetNode(ctx context.Context, selector, node string) (ProxyView, error) {
	return h.edit(ctx, selector, func(s managedproxy.Store, l *managedproxy.Listener) error {
		nodeID, err := resolveNode(s, node)
		if err != nil {
			return err
		}
		if err := s.HubUsable(nodeID); err != nil {
			return fmt.Errorf("这个节点不能用作代理：%w", err)
		}
		l.Node = nodeID
		return nil
	})
}

// Rename changes a proxy's name only.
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
				renamed = views(*s)[i]
			}
		}
		// The name is not part of the core's configuration.
		return h.save(*s)
	})
	return renamed, err
}

// Delete closes the port of a proxy no instance is bound to.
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
		next.Listeners = nil
		for _, other := range s.Listeners {
			if other.ID != l.ID {
				next.Listeners = append(next.Listeners, other)
			}
		}
		if next.Listeners == nil {
			next.Listeners = []managedproxy.Listener{}
		}
		if err := h.apply(ctx, *s, next); err != nil {
			return err
		}
		return h.save(next)
	})
}

// ---- sources ----

// AddSource imports nodes from a subscription URL or from content (a
// Clash/Mihomo configuration or share links). The core checks every new node
// before the source is saved; proxies are not changed.
func (h *Hub) AddSource(ctx context.Context, name, url string, content []byte, interval int) (SourceView, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return SourceView{}, errors.New("请填写 1–100 字节的来源名称")
	}
	if interval < 0 || interval > 168 {
		return SourceView{}, errors.New("更新间隔应为 0–168 小时，0 表示手动更新")
	}
	if (url == "") == (len(content) == 0) {
		return SourceView{}, errors.New("请提供订阅链接或配置内容其中一项")
	}
	if len(content) > managedproxy.MaxImport {
		return SourceView{}, errors.New("配置超过 8 MiB")
	}
	usage := ""
	if url != "" {
		var err error
		if content, usage, err = h.fetch(ctx, url); err != nil {
			return SourceView{}, fmt.Errorf("下载订阅失败：%w", err)
		}
	}
	var added SourceView
	err := h.transaction(func(s *managedproxy.Store) error {
		next := *s
		next.Sources = append([]managedproxy.Source(nil), s.Sources...)
		if err := next.Import(name, url, content, "", interval, usage); err != nil {
			return err
		}
		if err := h.check(ctx, next); err != nil {
			return err
		}
		if err := h.save(next); err != nil {
			return err
		}
		src := next.Sources[len(next.Sources)-1]
		added = SourceView{ID: src.ID, Name: src.Name, URL: src.URL != "", Interval: src.Interval, Updated: src.Updated, Nodes: len(src.Nodes)}
		return nil
	})
	return added, err
}

// check has the core validate the whole configuration of s.
func (h *Hub) check(ctx context.Context, s managedproxy.Store) error {
	if err := managedproxy.Validate(ctx, h.Profile(), s); err != nil {
		return fmt.Errorf("代理核心不接受这些节点：%w", err)
	}
	return nil
}

func sourceIndex(s managedproxy.Store, id string) int {
	for i, src := range s.Sources {
		if src.ID == id {
			return i
		}
	}
	return -1
}

// RefreshSource downloads a subscription again. Nodes keep their ids by
// name, so proxies on them keep working; a proxy whose node is gone rejects
// every connection until it gets another node.
func (h *Hub) RefreshSource(ctx context.Context, id string) (SourceView, error) {
	s, err := h.Load()
	if err != nil {
		return SourceView{}, err
	}
	i := sourceIndex(s, id)
	if i < 0 {
		return SourceView{}, errors.New("订阅来源不存在")
	}
	if s.Sources[i].URL == "" {
		return SourceView{}, errors.New("这个来源不是订阅，没有可以更新的链接")
	}
	content, usage, err := h.fetch(ctx, s.Sources[i].URL)
	if err != nil {
		return SourceView{}, fmt.Errorf("下载订阅失败：%w", err)
	}
	var refreshed SourceView
	err = h.transaction(func(s *managedproxy.Store) error {
		i := sourceIndex(*s, id)
		if i < 0 {
			return errors.New("订阅来源不存在")
		}
		src := s.Sources[i]
		next := *s
		next.Sources = append([]managedproxy.Source(nil), s.Sources...)
		if err := next.Import(src.Name, src.URL, content, src.ID, src.Interval, usage); err != nil {
			return err
		}
		if err := h.check(ctx, next); err != nil {
			return err
		}
		if len(next.Listeners) > 0 && managedproxy.Running(ctx, h.Profile(), *s) {
			if err := h.apply(ctx, *s, next); err != nil {
				return err
			}
		}
		if err := h.save(next); err != nil {
			return err
		}
		updated := next.Sources[sourceIndex(next, id)]
		refreshed = SourceView{ID: updated.ID, Name: updated.Name, URL: true, Interval: updated.Interval, Updated: updated.Updated, Nodes: len(updated.Nodes)}
		return nil
	})
	return refreshed, err
}

// RemoveSource deletes a source no proxy uses.
func (h *Hub) RemoveSource(id string) error {
	return h.transaction(func(s *managedproxy.Store) error {
		i := sourceIndex(*s, id)
		if i < 0 {
			return errors.New("订阅来源不存在")
		}
		inSource := map[string]bool{}
		for _, n := range s.Sources[i].Nodes {
			inSource[n.ID] = true
		}
		for _, l := range s.Listeners {
			if inSource[l.Node] {
				return fmt.Errorf("代理“%s”正在使用这个来源的节点，请先给它换一个节点或删除它", l.Name)
			}
		}
		s.Sources = append(s.Sources[:i:i], s.Sources[i+1:]...)
		return h.save(*s)
	})
}

// ---- delay ----

const (
	delayPrimary  = "https://www.gstatic.com/generate_204"
	delayFallback = "https://cp.cloudflare.com/generate_204"
)

// Delay times one node through the running core, retrying once on a second
// target when the first times out.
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
	if len(s.Listeners) == 0 || !managedproxy.Running(ctx, h.Profile(), s) {
		return 0, errors.New("代理核心没有运行，请先新建代理或启动核心")
	}
	var lastErr error
	for _, target := range []string{delayPrimary, delayFallback} {
		var v struct {
			Delay int `json:"delay"`
		}
		path := "/proxies/" + url.PathEscape(nodeID) + "/delay?timeout=5000&url=" + url.QueryEscape(target)
		lastErr = managedproxy.API(ctx, h.Profile(), "GET", path, nil, &v)
		if lastErr == nil {
			return v.Delay, nil
		}
		if !managedproxy.DelayTimedOut(lastErr) {
			break
		}
	}
	return 0, managedproxy.DelayError(lastErr)
}
