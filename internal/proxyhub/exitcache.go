package proxyhub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// An exit's public address does not change while its node, its chain and the
// configuration of every node the chain uses stay the same, and a change
// shows up as a broken exit before it shows up as a different address. So a
// measurement is kept and reused: nothing is measured on a timer, and a
// measurement is only thrown away when the exit's revision changed, when the
// exit cannot be used, or when a measurement failed.

const exitCacheFile = "exit-cache.json"

// exitCache is what was measured about each exit, by exit id.
type exitCache struct {
	Version int                       `json:"version"`
	Exits   map[string]exitCacheEntry `json:"exits"`
}

type exitCacheEntry struct {
	// Revision is the exit's bound revision when it was measured. A
	// different one means the exit is not the same exit any more.
	Revision string `json:"revision"`
	// Verification is the last measurement that worked.
	Verification *Verification `json:"verification,omitempty"`
	// Error is why the last measurement failed.
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// ExitInfo is one exit with what is known about it without measuring it.
type ExitInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Port     int    `json:"port"`
	NodeName string `json:"node_name,omitempty"`
	// State is fresh, stale, failed, missing or unusable. Only a fresh exit
	// may be trusted for what its verification says.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Verification is the last measurement that worked. It is left out when
	// the exit's configuration changed, because then it describes another
	// exit.
	Verification *Verification `json:"verification,omitempty"`
}

var exitCacheMu sync.Mutex

func (h *Hub) exitCachePath() string {
	return filepath.Join(managedproxy.Dir(h.Profile()), exitCacheFile)
}

func (h *Hub) readExitCache() exitCache {
	empty := exitCache{Version: 1, Exits: map[string]exitCacheEntry{}}
	data, err := os.ReadFile(h.exitCachePath())
	if err != nil || len(data) > 1<<20 {
		return empty
	}
	var c exitCache
	if json.Unmarshal(data, &c) != nil || c.Version != 1 || c.Exits == nil {
		return empty
	}
	return c
}

func (h *Hub) writeExitCache(c exitCache) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(h.exitCachePath(), append(data, '\n'))
}

// exitRevision is the revision of an exit as it is configured now.
func exitRevision(s managedproxy.Store, l managedproxy.Listener) string {
	l.Digest = s.NodeDigest(l)
	return managedproxy.BoundRevision(l)
}

// rememberExit stores what a measurement found, or why it failed, for the
// exit's current configuration. Entries of exits that no longer exist go.
func (h *Hub) rememberExit(selector string, v Verification, measureErr error) {
	s, err := h.Load()
	if err != nil {
		return
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return
	}
	exitCacheMu.Lock()
	defer exitCacheMu.Unlock()
	cache := h.readExitCache()
	previous := cache.Exits[l.ID]
	entry := exitCacheEntry{Revision: exitRevision(s, l), CheckedAt: time.Now().UTC(), Verification: previous.Verification}
	if measureErr != nil {
		entry.Error = measureErr.Error()
	} else {
		entry.Verification = &v
	}
	kept := map[string]exitCacheEntry{}
	for _, other := range s.Listeners {
		if other.ID == l.ID {
			kept[other.ID] = entry
			continue
		}
		if e, ok := cache.Exits[other.ID]; ok {
			kept[other.ID] = e
		}
	}
	cache.Exits = kept
	_ = h.writeExitCache(cache)
}

// Exits lists every exit with its last measurement. Nothing is measured here:
// an exit that has to be measured again says so in its state.
func (h *Hub) Exits(ctx context.Context) ([]ExitInfo, error) {
	s, err := h.Load()
	if err != nil {
		return nil, err
	}
	return h.exitInfos(s), nil
}

// EnsureExit returns what is known about one exit, measuring it only when its
// current configuration has no measurement yet (missing or stale). A fresh
// exit is never measured again and a failed one keeps its last result until an
// explicit verify, so two pages opening one after another measure once.
// Concurrent asks for the same exit share one measurement.
func (h *Hub) EnsureExit(ctx context.Context, selector string) (ExitInfo, error) {
	s, err := h.Load()
	if err != nil {
		return ExitInfo{}, err
	}
	l, err := findProxy(s, selector)
	if err != nil {
		return ExitInfo{}, err
	}
	if s.ListenerProblem(l) == nil {
		entry, known := h.readExitCache().Exits[l.ID]
		if !known || entry.Revision != exitRevision(s, l) {
			_, _ = h.verifyExitShared(ctx, l.ID)
		}
	}
	for _, info := range h.exitInfos(s) {
		if info.ID == l.ID {
			return info, nil
		}
	}
	return ExitInfo{}, nil
}

// exitInfos lists every exit with its last measurement, from a store already
// loaded. Nothing is measured here.
func (h *Hub) exitInfos(s managedproxy.Store) []ExitInfo {
	cache := h.readExitCache()
	out := []ExitInfo{}
	for _, l := range s.Listeners {
		info := ExitInfo{ID: l.ID, Name: l.Name, Port: l.Port, NodeName: nodeName(s, l.Node)}
		entry, known := cache.Exits[l.ID]
		problem := s.ListenerProblem(l)
		switch {
		case problem != nil:
			info.State, info.Reason = "unusable", problem.Error()
		case !known:
			info.State = "missing"
		case entry.Revision != exitRevision(s, l):
			info.State, info.Reason = "stale", "出口的节点、代理链或节点配置已变化，需要重新检测"
		case entry.Error != "":
			info.State, info.Reason = "failed", entry.Error
			info.Verification = entry.Verification
		default:
			info.State = "fresh"
			info.Verification = entry.Verification
		}
		out = append(out, info)
	}
	return out
}
