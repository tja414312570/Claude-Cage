package instances

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// Proxy ports of new instances come from this range. The default profile
// keeps 17896, and the control services take 17777 and up.
const (
	proxyPortFirst = 17900
	proxyPortLast  = 17999
)

// proxyPortOf is the managed-proxy port a profile is configured with, 0 when
// it cannot be read.
func proxyPortOf(profile string) int {
	store, err := managedproxy.Load(profile)
	if err != nil {
		return 0
	}
	return store.Port
}

// allocateProxyPort picks a port no other instance is configured with and
// that nothing on this host listens on right now. Stopped instances hold no
// socket, so the registry is what keeps their ports apart.
func (m *Manager) allocateProxyPort(reg *registry) (int, error) {
	used := map[int]bool{proxyPortOf(m.Root): true}
	for _, inst := range reg.Instances {
		used[proxyPortOf(m.Profile(inst))] = true
	}
	for port := proxyPortFirst; port <= proxyPortLast; port++ {
		if used[port] {
			continue
		}
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		l.Close()
		return port, nil
	}
	return 0, errors.New("没有可用的本机代理端口，请删除不用的实例")
}

// initProfile writes the first files of a new instance: a private directory,
// the default configuration pointing at its own proxy port, and an empty
// proxy store with a fresh credential. Nothing is shared with other
// instances, so each one gets its own egress, fingerprint and logins.
func (m *Manager) initProfile(inst Instance, reg *registry) error {
	profile := m.Profile(inst)
	if _, err := os.Lstat(profile); err == nil {
		return errors.New("实例目录已存在，已拒绝覆盖")
	}
	if err := host.EnsurePrivateDir(profile); err != nil {
		return err
	}
	port, err := m.allocateProxyPort(reg)
	if err != nil {
		return err
	}
	cfg := cage.DefaultConfig()
	cfg.ProxyURL = fmt.Sprintf("socks5://127.0.0.1:%d", port)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err = host.CreatePrivateFile(m.ConfigPath(inst), append(data, '\n')); err != nil {
		return err
	}
	store := managedproxy.Store{Version: 1, Port: port, Auth: managedproxy.Token(), Sources: []managedproxy.Source{}}
	if err = store.Save(profile); err != nil {
		return err
	}
	if _, err = cage.Load(m.ConfigPath(inst)); err != nil {
		return err
	}
	if m.CheckPaths != nil {
		return m.CheckPaths(profile)
	}
	return cage.ValidateProfileLimaSocketPaths(profile)
}
