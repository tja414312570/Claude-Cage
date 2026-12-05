package proxyhub

// Creating many exits one at a time reloads the shared core once per exit.
// Batch creation resolves and validates every selected node first, then writes
// all listeners in one transaction and reloads the core once.

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// BatchFailure is one selected node that could not become an exit. Other
// selected nodes are still created.
type BatchFailure struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
	Selector string `json:"selector,omitempty"`
	Error    string `json:"error"`
}

// CreateNodes creates one single-node exit for each selected node. An empty
// prefix uses the node's name. Names are made unique by adding " 2", " 3"…
func (h *Hub) CreateNodes(ctx context.Context, nodeIDs []string, prefix string) ([]ProxyView, []BatchFailure, error) {
	created := []ProxyView{}
	failed := []BatchFailure{}
	seen := map[string]bool{}
	clean := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return created, failed, fmt.Errorf("请选择至少一个节点")
	}
	err := h.transaction(func(s *managedproxy.Store) error {
		next := *s
		next.Listeners = append([]managedproxy.Listener(nil), s.Listeners...)
		taken := map[string]bool{}
		for _, listener := range next.Listeners {
			taken[strings.ToLower(listener.Name)] = true
		}
		for _, nodeID := range clean {
			node, ok := next.Find(nodeID)
			if !ok {
				failed = append(failed, BatchFailure{NodeID: nodeID, Error: "节点不存在"})
				continue
			}
			alreadyUsed := false
			for _, listener := range next.Listeners {
				if usesNode(next, listener, nodeID) {
					alreadyUsed = true
					break
				}
			}
			if alreadyUsed {
				failed = append(failed, BatchFailure{NodeID: nodeID, NodeName: node.Name, Error: "这个节点已经有代理，批量创建只使用还没有代理的节点"})
				continue
			}
			name := uniqueProxyName(prefix, node.Name, taken)
			_, chain, routeErr := route(next, NodeHops(nodeID))
			if routeErr != nil {
				failed = append(failed, BatchFailure{NodeID: nodeID, NodeName: node.Name, Error: routeErr.Error()})
				continue
			}
			id, idErr := newListenerID(next)
			if idErr != nil {
				failed = append(failed, BatchFailure{NodeID: nodeID, NodeName: node.Name, Error: idErr.Error()})
				continue
			}
			port, portErr := h.allocatePort(next)
			if portErr != nil {
				failed = append(failed, BatchFailure{NodeID: nodeID, NodeName: node.Name, Error: portErr.Error()})
				continue
			}
			listener := managedproxy.Listener{ID: id, Name: name, Node: nodeID, RouteHops: chain, Port: port, Password: managedproxy.Token(), Created: time.Now().UTC()}
			if checkErr := next.CheckListener(listener); checkErr != nil {
				failed = append(failed, BatchFailure{NodeID: nodeID, NodeName: node.Name, Error: fmt.Sprintf("这个出口不能使用：%v", checkErr)})
				continue
			}
			next.Listeners = append(next.Listeners, listener)
			taken[strings.ToLower(name)] = true
			created = append(created, proxyView(next, listener))
		}
		if len(created) == 0 {
			// Report every selected node's reason instead of replacing the
			// list with one generic error.
			return nil
		}
		return h.commit(ctx, *s, next)
	})
	if err != nil {
		return []ProxyView{}, failed, err
	}
	return created, failed, nil
}

func uniqueProxyName(prefix, nodeName string, taken map[string]bool) string {
	base := strings.TrimSpace(prefix)
	if base == "" {
		base = strings.TrimSpace(nodeName)
	}
	if base == "" {
		base = "代理"
	}
	for n := 1; ; n++ {
		suffix := ""
		if n > 1 {
			suffix = fmt.Sprintf(" %d", n)
		}
		name := truncateRunes(base, 60-utf8.RuneCountInString(suffix)) + suffix
		if !taken[strings.ToLower(name)] {
			return name
		}
	}
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

// DeleteMany removes selected exits in one transaction and one core reload.
// An exit used by an instance is refused individually; the other selected
// exits still go.
func (h *Hub) DeleteMany(ctx context.Context, selectors []string) ([]ProxyView, []BatchFailure, error) {
	deleted := []ProxyView{}
	failed := []BatchFailure{}
	seen := map[string]bool{}
	clean := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector != "" && !seen[selector] {
			seen[selector] = true
			clean = append(clean, selector)
		}
	}
	if len(clean) == 0 {
		return deleted, failed, fmt.Errorf("请选择至少一个代理")
	}
	err := h.transaction(func(s *managedproxy.Store) error {
		next := *s
		next.Listeners = append([]managedproxy.Listener(nil), s.Listeners...)
		removed := map[string]bool{}
		for _, selector := range clean {
			listener, findErr := findProxy(next, selector)
			if findErr != nil {
				failed = append(failed, BatchFailure{Selector: selector, Error: findErr.Error()})
				continue
			}
			if h.UsedBy != nil {
				users, useErr := h.UsedBy(listener.ID)
				if useErr != nil {
					failed = append(failed, BatchFailure{Selector: selector, Error: fmt.Sprintf("无法确认实例占用：%v", useErr)})
					continue
				}
				if len(users) > 0 {
					failed = append(failed, BatchFailure{Selector: listener.Name, Error: fmt.Sprintf("实例“%s”正在使用这个代理", strings.Join(users, "”“"))})
					continue
				}
			}
			deleted = append(deleted, proxyView(next, listener))
			removed[listener.ID] = true
		}
		if len(deleted) == 0 {
			return nil
		}
		next.Listeners = next.Listeners[:0]
		for _, listener := range s.Listeners {
			if !removed[listener.ID] {
				next.Listeners = append(next.Listeners, listener)
			}
		}
		return h.commit(ctx, *s, next)
	})
	if err != nil {
		return []ProxyView{}, failed, err
	}
	return deleted, failed, nil
}
