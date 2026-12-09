package managedproxy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
)

func proxyNamed(c hubConfig, name string) map[string]any {
	for _, p := range c.Proxies {
		if p["name"] == name {
			return p
		}
	}
	return nil
}

func groupNamed(c hubConfig, name string) map[string]any {
	for _, g := range c.Groups {
		if g["name"] == name {
			return g
		}
	}
	return nil
}

// exitServer is the server of the proxy a listener sends its traffic to.
func exitServer(t *testing.T, c hubConfig, name string) string {
	t.Helper()
	p := proxyNamed(c, name)
	if p == nil {
		t.Fatalf("listener target %q is not a loaded proxy", name)
	}
	server, _ := p["server"].(string)
	return server
}

func dialerOf(c hubConfig, name string) string {
	via, _ := proxyNamed(c, name)["dialer-proxy"].(string)
	return via
}

func serverOf(t *testing.T, s Store, id string) string {
	t.Helper()
	n, ok := s.Find(id)
	if !ok {
		t.Fatalf("no node %s", id)
	}
	server, _ := n.Config["server"].(string)
	return server
}

func TestHubChainDialsEachHopThroughThePreviousOne(t *testing.T) {
	s := hubFixture(t)
	tokyo, osaka, kyoto := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka"), nodeID(t, s, "kyoto")
	chain := listener("00000001", tokyo, 18101)
	chain.RouteHops = []RouteHop{{NodeID: osaka}, {NodeID: kyoto}, {NodeID: tokyo}}
	// A second exit on the same final node, alone: the chains must not mix.
	plain := listener("00000002", tokyo, 18102)
	s.Listeners = []Listener{chain, plain}
	if err := s.CheckListener(chain); err != nil {
		t.Fatalf("a valid chain was refused: %v", err)
	}
	c := runtimeOf(t, s)
	target := c.Listeners[0].Proxy
	if target != "L00000001-2" {
		t.Fatalf("chain exit target = %q", target)
	}
	if exitServer(t, c, "L00000001-2") != "192.0.2.1" || dialerOf(c, "L00000001-2") != "L00000001-1" {
		t.Errorf("exit hop: %v", proxyNamed(c, "L00000001-2"))
	}
	if exitServer(t, c, "L00000001-1") != "192.0.2.4" || dialerOf(c, "L00000001-1") != "L00000001-0" {
		t.Errorf("middle hop: %v", proxyNamed(c, "L00000001-1"))
	}
	if exitServer(t, c, "L00000001-0") != "192.0.2.2" || dialerOf(c, "L00000001-0") != "" {
		t.Errorf("entry hop must connect directly: %v", proxyNamed(c, "L00000001-0"))
	}
	if c.Listeners[1].Proxy != "L00000002-0" || dialerOf(c, "L00000002-0") != "" {
		t.Errorf("the plain exit on the same node took a dialer: %v", proxyNamed(c, c.Listeners[1].Proxy))
	}
	// The library's own entry of the node is left as imported.
	if base := proxyNamed(c, tokyo); base == nil || base["dialer-proxy"] != nil {
		t.Errorf("the library node was changed: %v", base)
	}
	if got, _ := s.ListenerTarget(chain); got != target {
		t.Errorf("ListenerTarget = %q, want %q", got, target)
	}
}

func TestHubRelayGroupHop(t *testing.T) {
	s := hubFixture(t)
	tokyo, osaka, kyoto := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka"), nodeID(t, s, "kyoto")
	l := listener("00000001", tokyo, 18101)
	l.RouteHops = []RouteHop{{Relay: &RelayGroup{Strategy: RelayStrategyURLTest, NodeIDs: []string{osaka, kyoto}}}, {NodeID: tokyo}}
	s.Listeners = []Listener{l}
	if err := s.CheckListener(l); err != nil {
		t.Fatalf("relay group refused: %v", err)
	}
	c := runtimeOf(t, s)
	g := groupNamed(c, "L00000001-0")
	if g == nil || g["type"] != RelayStrategyURLTest {
		t.Fatalf("relay group: %v (groups %v)", g, c.Groups)
	}
	members, _ := g["proxies"].([]any)
	if len(members) != 2 || members[0] != "L00000001-0-"+osaka || members[1] != "L00000001-0-"+kyoto {
		t.Errorf("members %v", members)
	}
	for _, m := range members {
		if dialerOf(c, m.(string)) != "" {
			t.Errorf("entry relay member %v has a dialer", m)
		}
	}
	if c.Listeners[0].Proxy != "L00000001-1" || dialerOf(c, "L00000001-1") != "L00000001-0" {
		t.Errorf("exit must dial through the group: %v", proxyNamed(c, "L00000001-1"))
	}
	// One node is no automatic group.
	l.RouteHops[0].Relay.NodeIDs = []string{osaka}
	if err := s.CheckListener(l); err == nil {
		t.Error("an automatic relay group of one node was accepted")
	}
	// The exit cannot also be a relay candidate.
	l.RouteHops[0].Relay.NodeIDs = []string{osaka, tokyo}
	if err := s.CheckListener(l); err == nil {
		t.Error("a relay group containing the exit was accepted")
	}
}

func TestHubChainProblemsRejectOnlyThatExit(t *testing.T) {
	s := hubFixture(t)
	tokyo, osaka := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka")
	broken := listener("00000001", tokyo, 18101)
	broken.RouteHops = []RouteHop{{NodeID: "gone"}, {NodeID: tokyo}}
	good := listener("00000002", osaka, 18102)
	s.Listeners = []Listener{broken, good}
	if s.ListenerProblem(broken) == nil || s.ListenerProblem(good) != nil {
		t.Fatalf("problems: broken=%v good=%v", s.ListenerProblem(broken), s.ListenerProblem(good))
	}
	c := runtimeOf(t, s)
	if c.Listeners[0].Proxy != rejectTarget || c.Listeners[1].Proxy != "L00000002-0" {
		t.Errorf("targets %q %q", c.Listeners[0].Proxy, c.Listeners[1].Proxy)
	}
}

func TestHubRouteValidation(t *testing.T) {
	s := hubFixture(t)
	tokyo, osaka := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka")
	l := listener("00000001", tokyo, 18101)
	for name, hops := range map[string][]RouteHop{
		"one hop":         {{NodeID: tokyo}},
		"other exit":      {{NodeID: osaka}, {NodeID: osaka}},
		"too long":        make([]RouteHop, maxHubHops+1),
		"exit not at end": {{NodeID: tokyo}, {NodeID: osaka}},
	} {
		l.RouteHops = hops
		s.Listeners = []Listener{l}
		if err := s.validateHub(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	l.RouteHops = nil
	l.ExitPolicies = map[string]exitpolicy.Policy{tokyo: {Mode: "static", IP: "10.0.0.1"}}
	s.Listeners = []Listener{l}
	if err := s.validateHub(); err == nil {
		t.Error("an invalid exit rule was accepted")
	}
}

func TestBoundRevisionFollowsTheChain(t *testing.T) {
	l := listener("00000001", "exit", 18101)
	plain := BoundRevision(l)
	l.RouteHops = []RouteHop{{NodeID: "a"}, {NodeID: "exit"}}
	a := BoundRevision(l)
	l.RouteHops = []RouteHop{{NodeID: "b"}, {NodeID: "exit"}}
	b := BoundRevision(l)
	if plain == a || a == b || !strings.HasPrefix(a, plain+"-") {
		t.Errorf("revisions %q %q %q", plain, a, b)
	}
	lSrcA := listener("00000001", "exit", 18101)
	lSrcA.RouteHops = []RouteHop{{Relay: &RelayGroup{SourceID: "src-a", Strategy: "select"}}, {NodeID: "exit"}}
	lSrcB := listener("00000001", "exit", 18101)
	lSrcB.RouteHops = []RouteHop{{Relay: &RelayGroup{SourceID: "src-b", Strategy: "select"}}, {NodeID: "exit"}}
	s := NewHubStore()
	if s.NodeDigest(lSrcA) == s.NodeDigest(lSrcB) {
		t.Fatal("changing relay SourceID did not change NodeDigest")
	}
	if BoundRevision(lSrcA) == BoundRevision(lSrcB) {
		t.Fatal("changing relay SourceID did not change BoundRevision")
	}
}

func TestBoundExitPolicyIsTheExits(t *testing.T) {
	root := t.TempDir()
	hubProfile, inst := filepath.Join(root, "hub"), filepath.Join(root, "inst")
	s := hubFixture(t)
	tokyo, osaka := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka")
	s.Listeners = []Listener{listener("00000001", tokyo, 18101)}
	if err := s.Save(hubProfile); err != nil {
		t.Fatal(err)
	}
	if err := WriteBinding(inst, Binding{Hub: hubProfile, Proxy: "00000001"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := BoundExitPolicy(inst); ok || err != nil {
		t.Fatalf("no rule yet: ok=%v err=%v", ok, err)
	}
	rule := exitpolicy.Policy{Mode: "static", IP: "8.8.8.8"}
	if err := SaveBoundExitPolicy(inst, tokyo, rule); err != nil {
		t.Fatal(err)
	}
	got, ok, err := BoundExitPolicy(inst)
	if err != nil || !ok || got.IP != "8.8.8.8" || got.Mode != "static" {
		t.Fatalf("read back: %+v %v %v", got, ok, err)
	}
	view, err := Load(inst)
	if err != nil || view.ExitPolicies[tokyo].IP != "8.8.8.8" {
		t.Errorf("the bound view does not carry the exit's rules: %+v %v", view.ExitPolicies, err)
	}
	// A rule for a node the exit no longer uses is refused.
	if err := SaveBoundExitPolicy(inst, osaka, rule); err == nil {
		t.Error("saved a rule for another node")
	}
	if err := SaveBoundExitPolicy(inst, tokyo, exitpolicy.Policy{Mode: "static", IP: "192.168.1.1"}); err == nil {
		t.Error("saved an invalid rule")
	}
	// Switching the exit to another node and back restores its rule.
	hub, _ := Load(hubProfile)
	hub.Listeners[0].Node = osaka
	if err := hub.Save(hubProfile); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := BoundExitPolicy(inst); ok {
		t.Error("the rule of the previous node applies to the new one")
	}
	hub.Listeners[0].Node = tokyo
	_ = hub.Save(hubProfile)
	if got, ok, _ := BoundExitPolicy(inst); !ok || got.IP != "8.8.8.8" {
		t.Errorf("rule not restored: %+v %v", got, ok)
	}
}
