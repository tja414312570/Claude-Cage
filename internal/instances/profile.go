package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// VaultPointerFile names, inside a profile, the password vault file that
// profile shares with the other instances. The workbench reads it.
const VaultPointerFile = "vault-path.json"

// basePinnedFile marks an instance deliberately created from a named template
// version. Global default rollbacks leave it on that version.
const basePinnedFile = "base-pinned.json"

// boundProxyOf is the proxy an instance's profile is bound to, as the
// instance sees it.
func boundProxyOf(profile string) (name string, port int, problem string) {
	view, err := managedproxy.Load(profile)
	if err != nil {
		return "", 0, err.Error()
	}
	p, ok := view.Bound()
	if !ok {
		// The default environment keeps its own proxy store from before
		// global management; it is still an exit the inventory can show.
		if view.Selected == "" {
			return "", 0, "没有绑定代理"
		}
		name := ""
		if n, found := view.Find(view.Selected); found {
			name = n.Name
		}
		if _, err := view.Route(); err != nil {
			return name, view.Port, err.Error()
		}
		return name, view.Port, ""
	}
	switch {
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
	candidates := m.accountCandidates(reg)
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
		if err := validateSharedAccount(record); err != nil {
			return nil, fmt.Errorf("已有的账户文件损坏，不能共用密码保险箱：%w", err)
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

// validateSharedAccount checks the shape the workbench requires before a
// record is copied to another profile. Without this, a truncated account
// would be copied and only fail later when the new profile's service starts.
func validateSharedAccount(record map[string]json.RawMessage) error {
	var version int
	if err := json.Unmarshal(record["version"], &version); err != nil || version != 1 {
		return errors.New("缺少有效的账户版本")
	}
	var username string
	if err := json.Unmarshal(record["username"], &username); err != nil || strings.TrimSpace(username) == "" ||
		utf8.RuneCountInString(username) > 40 || strings.ContainsAny(username, "\x00\r\n") {
		return errors.New("缺少有效的用户名")
	}
	for key, want := range map[string]int{"salt": 16, "nonce": 12, "sealed_key": 48} {
		var value []byte
		if err := json.Unmarshal(record[key], &value); err != nil || len(value) != want {
			return fmt.Errorf("缺少有效的 %s", key)
		}
	}
	return nil
}

// accountCandidates are the profiles an account may be taken from: the
// default profile first, then instances in creation order.
func (m *Manager) accountCandidates(reg *registry) []string {
	candidates := []string{filepath.Join(m.Root, "account.json")}
	for _, inst := range reg.Instances {
		candidates = append(candidates, filepath.Join(m.Profile(inst), "account.json"))
	}
	return candidates
}

// accountFound reports whether any profile holds a readable Cage account,
// including an account that only this computer's trusted device opens and
// that therefore cannot be copied to a new profile.
func (m *Manager) accountFound(reg *registry) (bool, error) {
	for _, path := range m.accountCandidates(reg) {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, errors.New("无法读取已有的账户，不能共用密码保险箱")
		}
		var record map[string]json.RawMessage
		if len(raw) > 256<<10 || json.Unmarshal(raw, &record) != nil {
			return false, errors.New("已有的账户文件损坏，不能共用密码保险箱")
		}
		return true, nil
	}
	return false, nil
}

// AccountExists reports whether a Cage account exists, and makes it shared
// when only an instance has one. An account that only this computer's
// trusted device opens counts: creating a second account because of it would
// silently split the user's identity and vault.
func (m *Manager) AccountExists() (bool, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return false, err
	}
	record, err := m.sharedAccount(&reg)
	if err != nil || record != nil {
		return record != nil, err
	}
	return m.accountFound(&reg)
}

// ShareableAccount reports whether an account exists that can be copied to
// a profile such as the base environment. A trusted-device-only account
// cannot: its record is opened by a device secret rather than a password.
func (m *Manager) ShareableAccount() (bool, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return false, err
	}
	record, err := m.sharedAccount(&reg)
	return record != nil, err
}

// ShareAccount is retained for callers of the former account-based setup.
// Local Cage no longer uses an account and setup never copies account files.
func (m *Manager) ShareAccount() (int, error) {
	return 0, nil
}

// ShareVault points profiles without a vault of their own at the root's
// plaintext vault. Existing vault files and pointers are never replaced.
func (m *Manager) ShareVault() (int, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return 0, err
	}
	shared := 0
	for _, inst := range reg.Instances {
		profile := m.Profile(inst)
		if inst.Deleting || inst.Reinitializing {
			continue
		}
		if _, err := os.Stat(filepath.Join(profile, VaultPointerFile)); err == nil || !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if _, err := os.Stat(filepath.Join(profile, "password-vault.json")); err == nil || !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := m.shareVault(profile); err != nil {
			return shared, fmt.Errorf("实例“%s”：%w", inst.Name, err)
		}
		shared++
	}
	return shared, nil
}

func (m *Manager) shareVault(profile string) error {
	pointer, err := json.Marshal(map[string]string{"path": filepath.Join(m.Root, "password-vault.json")})
	if err != nil {
		return err
	}
	return host.CreatePrivateFile(filepath.Join(profile, VaultPointerFile), pointer)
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
	return m.shareVault(profile)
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
	return m.initProfileFrom(inst, reg, l, "")
}

func (m *Manager) initProfileFrom(inst Instance, reg *registry, l managedproxy.Listener, base string) error {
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
	if err := m.shareVault(profile); err != nil {
		return err
	}
	// Its environment comes from the chosen base template. A global rollback
	// changes the default for future instances, not one that was made from an
	// explicit version.
	source := base
	if source == "" {
		source = m.baseSource()
	}
	if err := m.validateBaseSource(source, base != ""); err != nil {
		return err
	}
	if err := cage.WriteSharedBase(profile, source); err != nil {
		return err
	}
	if base != "" {
		data, _ := json.Marshal(map[string]string{"path": source})
		if err := managedproxy.Write(filepath.Join(profile, basePinnedFile), append(data, '\n')); err != nil {
			return err
		}
	}
	// A copied VM already contains the base image's Linux users and homes.
	// Keep the profile describing those same accounts; generating a fresh
	// profile here would make maintenance and desktop helpers address users
	// that do not exist in the guest (systemd reports 217/USER).
	if err := inheritBaseGuestProfile(profile, source); err != nil {
		return err
	}
	if m.CheckPaths != nil {
		return m.CheckPaths(profile)
	}
	return cage.ValidateProfileLimaSocketPaths(profile)
}

func (m *Manager) baseSource() string {
	if m.BaseSource != nil {
		if source := strings.TrimSpace(m.BaseSource()); source != "" && cage.SharedBaseReady(source) {
			return source
		}
	}
	return m.BaseProfile()
}

func (m *Manager) validateBaseSource(source string, requireReady bool) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return errors.New("基础模板路径无效")
	}
	baseRoot := filepath.Join(m.Root, "hub", "bases")
	rel, err := filepath.Rel(baseRoot, source)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if filepath.Clean(source) != filepath.Clean(m.BaseProfile()) {
			return errors.New("基础模板不在 Cage 管理的模板库中")
		}
	}
	if requireReady && !cage.SharedBaseReady(source) {
		return errors.New("所选基础模板尚未准备完成")
	}
	return nil
}

func inheritBaseGuestProfile(profile, base string) error {
	if filepath.Clean(profile) == filepath.Clean(base) {
		return nil
	}
	// Older snapshots were created by an elevated process and inherited the
	// Administrators group as owner. The record is still ours; take it back
	// before the private-owner check.
	_ = host.ProtectFile(filepath.Join(base, guestprofile.Filename))
	p, err := guestprofile.Load(base)
	if err != nil {
		return fmt.Errorf("无法读取基础环境的客机账户配置：%w", err)
	}
	if p == nil {
		return nil
	}
	if err := guestprofile.Replace(profile, p); err != nil {
		return fmt.Errorf("无法为新实例继承基础环境的客机账户配置：%w", err)
	}
	return nil
}

// SetProxy binds a stopped instance to another proxy. Its next start applies
// the proxy and checks the network again.
func (m *Manager) SetProxy(ctx context.Context, selector, proxy string) (Instance, error) {
	inst, unlock, err := m.lockedInstance(ctx, selector, changeWait, false)
	if err != nil {
		return Instance{}, err
	}
	defer unlock()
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

// ProxyUsers are the names of the instances bound to a proxy. The base
// environment and the default profile count too: deleting an exit they use
// would silently close their network.
func (m *Manager) ProxyUsers(proxyID string) ([]string, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, extra := range []struct{ profile, name string }{
		{m.Root, "默认环境"},
		{m.BaseProfile(), "基础环境"},
	} {
		b, ok, err := managedproxy.ReadBinding(extra.profile)
		if err != nil {
			return nil, err
		}
		if ok && b.Proxy == proxyID {
			names = append(names, extra.name)
		}
	}
	for _, inst := range reg.Instances {
		if inst.ID == DefaultID {
			// The default profile was checked above; its binding is the
			// root's, not a second user of the exit.
			continue
		}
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
