package managedproxy

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func hubFixture(t *testing.T) Store {
	t.Helper()
	s := NewHubStore()
	data := []byte(`proxies:
- {name: tokyo, type: socks5, server: 192.0.2.1, port: 1080}
- {name: osaka, type: socks5, server: 192.0.2.2, port: 1080}
- {name: chained, type: socks5, server: 192.0.2.3, port: 1080, dialer-proxy: tokyo}
- {name: kyoto, type: socks5, server: 192.0.2.4, port: 1080}
`)
	if err := s.Import("test", "", data, "", 0, ""); err != nil {
		t.Fatal(err)
	}
	return s
}

func nodeID(t *testing.T, s Store, name string) string {
	t.Helper()
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if n.Name == name {
				return n.ID
			}
		}
	}
	t.Fatalf("no node %q", name)
	return ""
}

func listener(id, node string, port int) Listener {
	return Listener{ID: id, Name: "p-" + id, Node: node, Port: port, Password: strings.Repeat("ab", 24)}
}

type hubConfig struct {
	MixedPort int              `yaml:"mixed-port"`
	Auth      []string         `yaml:"authentication"`
	Rules     []string         `yaml:"rules"`
	Proxies   []map[string]any `yaml:"proxies"`
	Groups    []map[string]any `yaml:"proxy-groups"`
	Listeners []struct {
		Name   string `yaml:"name"`
		Type   string `yaml:"type"`
		Listen string `yaml:"listen"`
		Port   int    `yaml:"port"`
		Proxy  string `yaml:"proxy"`
		UDP    bool   `yaml:"udp"`
		Users  []struct {
			Username string `yaml:"username"`
			Password string `yaml:"password"`
		} `yaml:"users"`
	} `yaml:"listeners"`
}

func runtimeOf(t *testing.T, s Store) hubConfig {
	t.Helper()
	b, err := s.runtimeWithSocket("/tmp/socket")
	if err != nil {
		t.Fatal(err)
	}
	var c hubConfig
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHubRuntimeGivesEachListenerOneExit(t *testing.T) {
	s := hubFixture(t)
	tokyo, osaka := nodeID(t, s, "tokyo"), nodeID(t, s, "osaka")
	s.Listeners = []Listener{listener("00000001", tokyo, 18101), listener("00000002", osaka, 18102), listener("00000003", tokyo, 18103)}
	c := runtimeOf(t, s)
	if c.MixedPort != 0 || len(c.Auth) != 0 {
		t.Errorf("the shared core opened a port or a login of its own: mixed=%d auth=%v", c.MixedPort, c.Auth)
	}
	if len(c.Rules) != 1 || c.Rules[0] != "MATCH,REJECT" {
		t.Errorf("rules %v: anything but a listener's exit must be rejected", c.Rules)
	}
	want := map[int]string{18101: tokyo, 18102: osaka, 18103: tokyo}
	if len(c.Listeners) != 3 {
		t.Fatalf("listeners: %+v", c.Listeners)
	}
	for _, l := range c.Listeners {
		if exitServer(t, c, l.Proxy) != serverOf(t, s, want[l.Port]) || l.Listen != "127.0.0.1" || l.Type != "mixed" || l.UDP {
			t.Errorf("listener %+v", l)
		}
		if len(l.Users) != 1 || l.Users[0].Username != HubUser || len(l.Users[0].Password) != 48 {
			t.Errorf("listener %d is not password protected: %+v", l.Port, l.Users)
		}
	}
}

func TestHubListenerOfAMissingNodeRejects(t *testing.T) {
	s := hubFixture(t)
	s.Listeners = []Listener{listener("00000001", "gone-node", 18101)}
	c := runtimeOf(t, s)
	if len(c.Listeners) != 1 || c.Listeners[0].Proxy != rejectTarget || c.Listeners[0].Port != 18101 {
		t.Fatalf("a listener without its node must keep its port and reject: %+v", c.Listeners)
	}
}

func TestHubDropsANodeWhoseDialerIsNotLoaded(t *testing.T) {
	s := hubFixture(t)
	chained := nodeID(t, s, "chained")
	n, _ := s.Find(chained)
	if via, _ := n.Config["dialer-proxy"].(string); via != nodeID(t, s, "tokyo") {
		t.Fatalf("fixture: imported dialer is %v", n.Config["dialer-proxy"])
	}
	s.Listeners = []Listener{listener("00000001", chained, 18101)}
	if c := runtimeOf(t, s); exitServer(t, c, c.Listeners[0].Proxy) != "192.0.2.3" || dialerOf(c, c.Listeners[0].Proxy) == "" {
		t.Fatalf("a chained node with its dialer loaded must be the exit: %+v", c.Listeners)
	}
	if err := s.HubUsable(chained); err != nil {
		t.Errorf("usable: %v", err)
	}
	// Its dialer disappears: the chained node must not be loaded alone,
	// which would make the core refuse the whole configuration.
	for i := range s.Sources[0].Nodes {
		if s.Sources[0].Nodes[i].ID == chained {
			s.Sources[0].Nodes[i].Config["dialer-proxy"] = "missing"
		}
	}
	c := runtimeOf(t, s)
	if c.Listeners[0].Proxy != rejectTarget {
		t.Errorf("listener exit = %q, want REJECT", c.Listeners[0].Proxy)
	}
	for _, p := range c.Proxies {
		if p["name"] == chained {
			t.Error("a node whose dialer is missing was loaded")
		}
	}
	if err := s.HubUsable(chained); err == nil {
		t.Error("a node without its dialer was reported usable")
	}
}

func TestHubStoreValidation(t *testing.T) {
	s := hubFixture(t)
	tokyo := nodeID(t, s, "tokyo")
	good := listener("00000001", tokyo, 18101)
	for name, l := range map[string][]Listener{
		"duplicate port": {good, listener("00000002", tokyo, 18101)},
		"duplicate id":   {good, listener("00000001", tokyo, 18102)},
		"low port":       {listener("00000001", tokyo, 80)},
		"bad id":         {listener("xyz", tokyo, 18101)},
		"no node":        {listener("00000001", "", 18101)},
		"short password": {{ID: "00000001", Name: "x", Node: tokyo, Port: 18101, Password: "abc"}},
		"no name":        {{ID: "00000001", Name: " ", Node: tokyo, Port: 18101, Password: good.Password}},
	} {
		s.Listeners = l
		if err := s.validateHub(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	plain := Store{Listeners: []Listener{good}}
	if err := plain.validateHub(); err == nil {
		t.Error("a per-instance store accepted listeners")
	}
}

func TestHubStoreRoundTrip(t *testing.T) {
	s := hubFixture(t)
	s.Listeners = []Listener{listener("00000001", nodeID(t, s, "tokyo"), 18101)}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseStore(b, false)
	if err != nil {
		t.Fatalf("a valid shared store was refused: %v", err)
	}
	if !got.Hub || got.Port != 0 || len(got.Listeners) != 1 || got.Listeners[0].Port != 18101 {
		t.Errorf("round trip: %+v", got)
	}
	// A shared store must not grow a port of its own, nor a per-instance
	// store lose its port.
	got.Port = 17896
	b, _ = json.Marshal(got)
	if _, err := parseStore(b, false); err == nil {
		t.Error("a shared store with a port was accepted")
	}
	got.Hub, got.Listeners, got.Port = false, nil, 0
	b, _ = json.Marshal(got)
	if _, err := parseStore(b, false); err == nil {
		t.Error("a per-instance store without a port was accepted")
	}
}

func TestHubPortCheckIgnoresPortsTheCoreHolds(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	s := hubFixture(t)
	s.Listeners = []Listener{listener("00000001", nodeID(t, s, "tokyo"), port)}
	if err := s.checkPortsFree(nil); err == nil {
		t.Error("started over a port another program listens on")
	}
	if err := s.checkPortsFree(map[int]bool{port: true}); err != nil {
		t.Errorf("a port the running core holds was refused: %v", err)
	}
}

// fakeSocks answers one SOCKS5 password login.
func fakeSocks(t *testing.T, accept func(user, password string) bool, askPassword bool) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		hello := make([]byte, 3)
		if _, err := io.ReadFull(conn, hello); err != nil {
			return
		}
		if !askPassword {
			conn.Write([]byte{5, 0})
			return
		}
		conn.Write([]byte{5, 2})
		head := make([]byte, 2)
		io.ReadFull(conn, head)
		user := make([]byte, head[1])
		io.ReadFull(conn, user)
		size := make([]byte, 1)
		io.ReadFull(conn, size)
		password := make([]byte, size[0])
		io.ReadFull(conn, password)
		status := byte(1)
		if accept(string(user), string(password)) {
			status = 0
		}
		conn.Write([]byte{1, status})
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestSocksLoginNeedsTheListenersPassword(t *testing.T) {
	ctx := context.Background()
	right := func(user, password string) bool { return user == HubUser && password == "pw" }
	if err := socksLogin(ctx, fakeSocks(t, right, true), HubUser, "pw"); err != nil {
		t.Errorf("right password: %v", err)
	}
	if err := socksLogin(ctx, fakeSocks(t, right, true), HubUser, "other"); err == nil {
		t.Error("a listener that refused the password passed")
	}
	if err := socksLogin(ctx, fakeSocks(t, right, false), HubUser, "pw"); err == nil {
		t.Error("a listener without a password login passed: it is not the core's")
	}
}
