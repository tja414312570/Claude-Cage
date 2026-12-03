package instances

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// VaultPointerFile names, inside a profile, the password vault file that
// profile shares with the default environment. The workbench reads it.
const VaultPointerFile = "vault-path.json"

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

// shareAccountAndVault lets a new instance open the default environment's
// password vault. The vault key comes from the account's master key, so the
// instance gets a copy of the account record (same password, same master
// key) and a pointer to the one vault file. Logins bound to this computer's
// devices are left out of the copy: they are not valid for another profile.
// Nothing happens when the default environment has no account yet, or one
// that is only unlocked by a trusted device.
func (m *Manager) shareAccountAndVault(profile string) error {
	raw, err := os.ReadFile(filepath.Join(m.Root, "account.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("无法读取默认环境的账户，不能共用密码保险箱")
	}
	var record map[string]json.RawMessage
	if len(raw) > 256<<10 || json.Unmarshal(raw, &record) != nil {
		return errors.New("默认环境的账户文件损坏，不能共用密码保险箱")
	}
	if id, ok := record["trusted_device"]; ok && string(id) != `""` {
		return nil
	}
	for _, key := range []string{"trusted_device", "trusted_unlock", "devices"} {
		delete(record, key)
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	if err = host.CreatePrivateFile(filepath.Join(profile, "account.json"), append(data, '\n')); err != nil {
		return err
	}
	pointer, err := json.Marshal(map[string]string{"path": filepath.Join(m.Root, "password-vault.json")})
	if err != nil {
		return err
	}
	return host.CreatePrivateFile(filepath.Join(profile, VaultPointerFile), pointer)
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
	if err = m.shareAccountAndVault(profile); err != nil {
		return err
	}
	if m.CheckPaths != nil {
		return m.CheckPaths(profile)
	}
	return cage.ValidateProfileLimaSocketPaths(profile)
}
