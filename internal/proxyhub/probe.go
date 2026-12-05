package proxyhub

// Node and exit tests normally use the shared core. Before any exit exists
// the shared core has nothing to run, so a private temporary core is started
// on a free port and used only for measurements. It never receives instance
// traffic and never changes the shared store.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func probeProfile(hub string) string { return filepath.Join(hub, "probe") }

func probeDigest(s managedproxy.Store, l managedproxy.Listener) string {
	b, _ := json.Marshal(struct {
		Sources      []managedproxy.Source   `json:"sources"`
		GuestDNS     []string                `json:"guest_dns,omitempty"`
		BootstrapDNS []string                `json:"bootstrap_dns,omitempty"`
		Node         string                  `json:"node"`
		RouteHops    []managedproxy.RouteHop `json:"route_hops,omitempty"`
	}{s.Sources, s.GuestDNS, s.BootstrapDNS, l.Node, l.RouteHops})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

func freeProbePort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// probeNodeListener is a stable dummy listener for node tests. The listener
// itself is irrelevant: library nodes are loaded on their own, and using one
// fixed node means concurrent tests of different nodes reuse one core
// instead of restarting it for every node id.
func probeNodeListener(s managedproxy.Store, fallback string) managedproxy.Listener {
	blocked := s.BlockedNodes()
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if blocked[n.ID] == "" && !n.NeedsRelay() {
				return managedproxy.Listener{ID: "00000000", Name: "probe", Node: n.ID}
			}
		}
	}
	return managedproxy.Listener{ID: "00000000", Name: "probe", Node: fallback}
}

// ensureProbe starts or reuses the private measurement core. The returned
// profile is used for the core API call outside the probe lock, so several
// node tests can run concurrently.
func (h *Hub) ensureProbe(ctx context.Context, s managedproxy.Store, l managedproxy.Listener) (string, error) {
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	profile := probeProfile(h.Profile())
	unlock, err := managedproxy.LockHub(profile)
	if err != nil {
		return "", err
	}
	defer unlock()
	digest := probeDigest(s, l)
	if h.probeDigest == digest && h.probeReady {
		return profile, nil
	}
	probe := s
	probe.Port, probe.Hub = 0, true
	probe.Listeners = nil
	if h.probePort == 0 || !managedproxy.PortFree(h.probePort) {
		port, err := freeProbePort()
		if err != nil {
			return "", err
		}
		h.probePort = port
	}
	probe.Listeners = []managedproxy.Listener{{
		ID: "00000000", Name: "probe", Node: l.Node, RouteHops: l.RouteHops,
		Port: h.probePort, Password: managedproxy.Token(), Created: time.Now().UTC(),
	}}
	_ = managedproxy.Stop(profile)
	h.probeReady = false
	startCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := managedproxy.Start(startCtx, profile, probe); err != nil {
		return "", errors.New("无法启动临时测速核心：" + err.Error())
	}
	h.probeDigest = digest
	h.probeReady = true
	return profile, nil
}

// probeDelay times target through a temporary core, without requiring an
// exit or the shared core.
func (h *Hub) probeDelay(ctx context.Context, s managedproxy.Store, l managedproxy.Listener, target string) (int, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		profile, err := h.ensureProbe(ctx, s, l)
		if err != nil {
			return 0, err
		}
		started := time.Now()
		ms, err := h.delayOn(ctx, profile, target)
		if err == nil {
			return ms, nil
		}
		lastErr = err
		if managedproxy.DelayUnavailable(err) {
			// Another process (or a crash) closed the probe socket. Mark it
			// unchecked so the next iteration starts a fresh one.
			h.markProbeDown()
			continue
		}
		// A freshly started core can briefly answer 400 before a node is
		// registered. Retry a quick failure, but do not double a real
		// five-second timeout.
		if ctx.Err() != nil || time.Since(started) > 2*time.Second {
			break
		}
		select {
		case <-ctx.Done():
			return 0, lastErr
		case <-time.After(300 * time.Millisecond):
		}
	}
	return 0, lastErr
}

func (h *Hub) markProbeDown() {
	h.probeMu.Lock()
	h.probeReady = false
	h.probeMu.Unlock()
}

// StopProbe stops the private measurement core. The shared core is not
// touched. It is called when proxy management stops or restarts.
func (h *Hub) StopProbe() {
	h.probeMu.Lock()
	defer h.probeMu.Unlock()
	profile := probeProfile(h.Profile())
	unlock, err := managedproxy.LockHub(profile)
	if err != nil {
		return
	}
	defer unlock()
	_ = managedproxy.Stop(profile)
	if _, statErr := os.Stat(profile); statErr == nil {
		_ = host.RemoveAllWritable(profile)
	}
	h.probeDigest, h.probePort, h.probeReady = "", 0, false
}
