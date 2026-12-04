package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// VaultPointerFile names, inside a profile, the password vault file that
// profile shares with the other instances. The workbench reads it.
const VaultPointerFile = "vault-path.json"

// boundProxyOf is the proxy an instance's profile is bound to, as the
// instance sees it.
func boundProxyOf(profile string) (name string, port int, problem string) {
	view, err := managedproxy.Load(profile)
	if err != nil {
		return "", 0, err.Error()
	}
	p, ok := view.Bound()
	switch {
	case !ok:
		return "", 0, "没有绑定代理"
	case p.Missing:
		return "", 0, "绑定的代理已被删除"
	}
	if _, err := view.Route(); err != nil {
		return p.Name, p.Port, err.Error()
	}
	return p.Name, p.Port, ""
}

// sharedAccount is the account record new instances copy, so that they all
// open the one password vault: the root's when there is one, else the first
// instance's. The vault key comes from the account's master key, so every
// copy (same password, same master key) opens it. Logins bound to this
// computer's devices are left out: they are not valid for another profile.
// An account only a trusted device unlocks is not shared.
func (m *Manager) sharedAccount(reg *registry) (map[string]json.RawMessage, error) {
	candidates := []string{filepath.Join(m.Root, "account.json")}
	for _, inst := range reg.Instances {
		candidates = append(candidates, filepath.Join(m.Profile(inst), "account.json"))
	}
	for i, path := range candidates {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.New("无法读取已有的账户，不能共用密码保险箱")
		}
		var record map[string]json.RawMessage
		if len(raw) > 256<<10 || json.Unmarshal(raw, &record) != nil {
			return nil, errors.New("已有的账户文件损坏，不能共用密码保险箱")
		}
		if id, ok := record["trusted_device"]; ok && string(id) != `""` {
			continue
		}
		// "Remember me" (trusted_unlock) is kept: its secret belongs to this
		// computer's system user, not to one profile, so every copy opens
		// with it. Shortcut logins of the system keychain are per profile.
		for _, key := range []string{"trusted_device", "devices"} {
			delete(record, key)
		}
		if i > 0 {
			// Later instances copy the root's, which this one now becomes.
			if data, err := json.MarshalIndent(record, "", "  "); err == nil {
				_ = host.CreatePrivateFile(candidates[0], append(data, '\n'))
			}
			// The instance whose account is shared kept its own vault: it
			// moves to the shared place, so every copy sees the same logins.
			if m.AdoptVault != nil {
				_ = m.AdoptVault(filepath.Dir(path), filepath.Join(m.Root, "password-vault.json"))
			}
		}
		return record, nil
	}
	return nil, nil
}

// AccountExists reports whether the shared Cage account exists, and makes it
// shared when only an instance has one.
func (m *Manager) AccountExists() (bool, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return false, err
	}
	record, err := m.sharedAccount(&reg)
	return record != nil, err
}

// ShareAccount gives the shared Cage account and password vault to every
// instance that has no account yet, and returns how many it gave them to.
// An instance with its own account keeps it.
func (m *Manager) ShareAccount() (int, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return 0, err
	}
	if record, err := m.sharedAccount(&reg); err != nil || record == nil {
		return 0, err
	}
	shared := 0
	for _, inst := range reg.Instances {
		profile := m.Profile(inst)
		if inst.Deleting {
			continue
		}
		if _, err := os.Stat(filepath.Join(profile, "account.json")); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := m.shareAccountAndVault(profile, &reg); err != nil {
			return shared, fmt.Errorf("实例“%s”：%w", inst.Name, err)
		}
		shared++
	}
	return shared, nil
}

func (m *Manager) shareAccountAndVault(profile string, reg *registry) error {
	record, err := m.sharedAccount(reg)
	if err != nil || record == nil {
		return err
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

// bindTo points the instance's configuration and binding at a proxy.
func (m *Manager) bindTo(profile, configPath string, l managedproxy.Listener) error {
	if err := host.EnsurePrivateDir(managedproxy.Dir(profile)); err != nil {
		return err
	}
	if err := managedproxy.WriteBinding(profile, managedproxy.Binding{Hub: filepath.Clean(m.Proxies.Profile()), Proxy: l.ID}); err != nil {
		return err
	}
	cfg := cage.DefaultConfig()
	if existing, err := cage.Load(configPath); err == nil {
		cfg = existing
		cfg.GuestProfile = nil
	}
	cfg.ProxyURL, cfg.ProxyRevision = l.Endpoint(), managedproxy.BoundRevision(l)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(configPath, append(data, '\n'))
}

// initProfile writes the first files of a new instance: a private directory,
// the default configuration and its binding to a shared proxy. The instance
// has no proxy core or node list of its own; its fingerprint and logins are
// its own.
func (m *Manager) initProfile(inst Instance, reg *registry, l managedproxy.Listener) error {
	profile := m.Profile(inst)
	if _, err := os.Lstat(profile); err == nil {
		return errors.New("实例目录已存在，已拒绝覆盖")
	}
	if err := host.EnsurePrivateDir(profile); err != nil {
		return err
	}
	if err := m.bindTo(profile, m.ConfigPath(inst), l); err != nil {
		return err
	}
	if _, err := cage.Load(m.ConfigPath(inst)); err != nil {
		return err
	}
	if err := m.shareAccountAndVault(profile, reg); err != nil {
		return err
	}
	if m.CheckPaths != nil {
		return m.CheckPaths(profile)
	}
	return cage.ValidateProfileLimaSocketPaths(profile)
}

// SetProxy binds a stopped instance to another proxy. Its next start applies
// the proxy and checks the network again.
func (m *Manager) SetProxy(ctx context.Context, selector, proxy string) (Instance, error) {
	inst, err := m.usable(selector)
	if err != nil {
		return Instance{}, err
	}
	l, err := m.resolveProxy(proxy)
	if err != nil {
		return Instance{}, err
	}
	if err = m.requireStopped(ctx, inst); err != nil {
		return Instance{}, err
	}
	var bound Instance
	err = m.mutate(func(reg *registry) error {
		for i := range reg.Instances {
			if reg.Instances[i].ID != inst.ID {
				continue
			}
			if err := m.bindTo(m.Profile(inst), m.ConfigPath(inst), l); err != nil {
				return err
			}
			reg.Instances[i].Proxy = l.ID
			bound = reg.Instances[i]
		}
		return nil
	})
	return bound, err
}

// ProxyUsers are the names of the instances bound to a proxy.
func (m *Manager) ProxyUsers(proxyID string) ([]string, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, inst := range reg.Instances {
		b, ok, err := managedproxy.ReadBinding(m.Profile(inst))
		if err != nil {
			return nil, err
		}
		if ok && b.Proxy == proxyID {
			names = append(names, inst.Name)
		}
	}
	return names, nil
}
