package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/sealed"
)

// Layout under <root>/apps:
//
//	installed/<name>/    app folders
//	removed/<name>-<t>/  replaced or removed apps, kept for recovery
//	state.json           enabled, granted permissions, plain settings
//	local-secret.key     the machine key that seals the two files below
//	secrets.json         secret settings (sealed, private file)
//	providers.json       AI providers with their keys (sealed, private file)
//	store/<name>.json    each app's own key-value store
//	runs/<id>/           run.json, log.jsonl, artifacts/
// InstanceScope selects which Cage instances an app injects into or listens on.
type InstanceScope struct {
	Mode      string   `json:"mode"`
	Instances []string `json:"instances,omitempty"`
}

type appState struct {
	Enabled             bool              `json:"enabled"`
	Granted             []string          `json:"granted"`
	Network             []string          `json:"granted_network"`
	PermissionPolicies  map[string]string `json:"permission_policies,omitempty"`
	Trust               authz.TrustConfig `json:"trust,omitempty"`
	Reviewed            bool              `json:"reviewed,omitempty"`
	ReviewedPermissions []string          `json:"reviewed_permissions,omitempty"`
	ReviewedNetwork     []string          `json:"reviewed_network,omitempty"`
	Scope               *InstanceScope    `json:"scope,omitempty"`
	Settings            map[string]string `json:"settings,omitempty"`
	Source              string            `json:"source,omitempty"`
	// Fingerprint pins the files the user granted. Files edited afterwards
	// no longer match, and the grant stops applying.
	Fingerprint string    `json:"fingerprint,omitempty"`
	InstalledAt time.Time `json:"installed_at,omitempty"`
	Updated     time.Time `json:"updated"`
}

type stateFile struct {
	Apps map[string]*appState `json:"apps"`
}

func (e *Engine) dir(parts ...string) string {
	return filepath.Join(append([]string{e.Root, "apps"}, parts...)...)
}

func writePrivate(path string, data []byte) error {
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".app-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(data, '\n'))
}

// loadState reads state.json. Callers hold e.mu.
func (e *Engine) loadState() (*stateFile, error) {
	s := &stateFile{}
	if err := readJSONFile(e.dir("state.json"), s); err != nil {
		return nil, fmt.Errorf("无法读取应用状态：%w", err)
	}
	if s.Apps == nil {
		s.Apps = map[string]*appState{}
	}
	return s, nil
}

func (e *Engine) saveState(s *stateFile) error { return writeJSONFile(e.dir("state.json"), s) }

type secretFile map[string]map[string]string

const (
	secretsDomain   = "Cage app secrets v1"
	providersDomain = "Cage app providers v1"
	sealedLimit     = 1 << 20
)

// secretKey is this root's machine key, created the first time it is needed.
func (e *Engine) secretKey() ([]byte, error) {
	e.keyOnce.Do(func() { e.key, e.keyErr = sealed.LocalKey(e.dir()) })
	return e.key, e.keyErr
}

// loadSecrets reads the sealed secret settings. A file written before sealing
// is read once and sealed again; a file that cannot be decrypted is reported
// and left as it is, so no secret is ever silently lost.
func (e *Engine) loadSecrets() (secretFile, error) {
	s := secretFile{}
	key, err := e.secretKey()
	if err != nil {
		return nil, fmt.Errorf("无法读取应用密钥：%w", err)
	}
	found, err := sealed.Open(e.dir("secrets.json"), key, secretsDomain, sealedLimit, &s)
	if err != nil && !errors.Is(err, sealed.ErrNotSealed) {
		return nil, fmt.Errorf("无法读取应用密钥：%w", err)
	}
	if found {
		if s == nil {
			s = secretFile{}
		}
		return s, nil
	}
	raw, readErr := os.ReadFile(e.dir("secrets.json"))
	if errors.Is(readErr, os.ErrNotExist) {
		return s, nil
	}
	if readErr != nil {
		return nil, readErr
	}
	if json.Unmarshal(raw, &s) != nil || s == nil {
		return nil, errors.New("应用密钥文件损坏；现有文件未修改")
	}
	if err = e.saveSecrets(s); err != nil {
		return nil, err
	}
	return s, nil
}

func (e *Engine) saveSecrets(s secretFile) error {
	key, err := e.secretKey()
	if err != nil {
		return err
	}
	return sealed.Seal(e.dir("secrets.json"), key, secretsDomain, sealedLimit, s)
}

// granted reports whether the user reviewed the app's current declared
// permissions and network hosts. An update that adds or changes declared
// permissions is not granted until reviewed again.
func granted(m Manifest, st *appState) bool {
	if st == nil {
		return false
	}
	if sameSet(m.Permissions, st.Granted) && sameSet(m.Network, st.Network) {
		return true
	}
	return st.Reviewed &&
		sameSet(m.Permissions, st.ReviewedPermissions) &&
		sameSet(m.Network, st.ReviewedNetwork) &&
		isSubset(st.Granted, m.Permissions) &&
		isSubset(st.Network, m.Network)
}

func isSubset(sub, sup []string) bool {
	if len(sub) == 0 {
		return true
	}
	set := make(map[string]bool, len(sup))
	for _, s := range sup {
		set[s] = true
	}
	for _, s := range sub {
		if !set[s] {
			return false
		}
	}
	return true
}

func intersectOrdered(declared, allowed []string) []string {
	if len(allowed) == 0 {
		return []string{}
	}
	set := make(map[string]bool, len(allowed))
	for _, s := range allowed {
		set[s] = true
	}
	out := make([]string, 0, len(allowed))
	for _, d := range declared {
		if set[d] {
			out = append(out, d)
		}
	}
	return out
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// AppView is an installed app as the Hub shows it.
type AppView struct {
	Name               string          `json:"name"`
	Title              string          `json:"title"`
	Version            string          `json:"version"`
	Description        string          `json:"description"`
	Author             string          `json:"author,omitempty"`
	Readme             string          `json:"readme,omitempty"`
	IconURL            string          `json:"icon_url,omitempty"`
	WindowIconURL      string          `json:"window_icon_url,omitempty"`
	Permissions             []string          `json:"permissions"`
	Network                 []string          `json:"network"`
	GrantedPermissions      []string          `json:"granted_permissions"`
	GrantedNetwork          []string          `json:"granted_network"`
	DeclaredFinePermissions []string          `json:"declared_fine_permissions"`
	PermissionPolicies      map[string]string `json:"permission_policies"`
	Trust                   authz.TrustConfig `json:"trust,omitempty"`
	Entries            *Entries        `json:"entries,omitempty"`
	HasLaunch          bool            `json:"has_launch"`
	HasSettings        bool            `json:"has_settings"`
	HasTriggers        bool            `json:"has_triggers"`
	Triggers           *TriggersSpec   `json:"triggers,omitempty"`
	HasInstance        bool            `json:"has_instance"`
	StatusBar          []StatusBarItem `json:"status_bar,omitempty"`
	MenuTitles         []string        `json:"menu_titles,omitempty"`
	Scope              InstanceScope   `json:"scope"`
	Actions            []Action        `json:"actions"`
	Settings           []SettingView   `json:"settings"`
	Enabled            bool            `json:"enabled"`
	Granted            bool            `json:"granted"`
	Source             string          `json:"source,omitempty"`
	InstalledAt        *time.Time      `json:"installed_at,omitempty"`
	UpdatedAt          *time.Time      `json:"updated_at,omitempty"`
	// Linked is the folder a linked app runs from (hot reload).
	Linked string `json:"linked,omitempty"`
	// Integrity is set when the files no longer match the granted ones.
	Integrity string `json:"integrity,omitempty"`
	Error     string `json:"error,omitempty"`
}

// StatusBarView is one status-bar item contributed by an enabled app.
type StatusBarView struct {
	App      string `json:"app"`
	AppTitle string `json:"app_title"`
	IconURL  string `json:"icon_url,omitempty"`
	StatusBarItem
}

// SettingView never carries a secret's value.
type SettingView struct {
	Setting
	Value string `json:"value,omitempty"`
	Set   bool   `json:"set"`
}

func (e *Engine) view(name string, st *appState, secrets secretFile) AppView {
	v := AppView{
		Name: name, Title: name,
		Permissions: []string{}, Network: []string{},
		GrantedPermissions: []string{}, GrantedNetwork: []string{},
		DeclaredFinePermissions: []string{}, PermissionPolicies: map[string]string{},
		Actions: []Action{}, Settings: []SettingView{},
		Linked: e.LinkedPath(name),
	}
	m, err := LoadManifest(e.appDir(name))
	if err != nil {
		v.Error = err.Error()
		return v
	}
	if m.Name != name {
		v.Error = "app.json 的 name 与目录名不同"
		return v
	}
	v.Title, v.Version, v.Description, v.Author = m.Title(), m.Version, m.Description, m.Author
	v.Readme = loadAppReadme(e.appDir(name), m.Readme)
	if m.Icon != "" {
		if _, err := resolveAppFile(e.appDir(name), m.Icon); err == nil {
			v.IconURL = "/api/apps/icon/" + url.PathEscape(name)
		}
	}
	winIconRel := m.WindowIcon
	if winIconRel == "" {
		winIconRel = m.Icon
	}
	if winIconRel != "" {
		if _, err := resolveAppFile(e.appDir(name), winIconRel); err == nil {
			v.WindowIconURL = "/api/apps/icon/" + url.PathEscape(name) + "?kind=window"
		}
	}
	v.Permissions = append(v.Permissions, m.Permissions...)
	v.Network = append(v.Network, m.Network...)
	v.Actions = m.Contributes.Actions
	v.HasTriggers = m.Contributes.Triggers != nil && (len(m.Contributes.Triggers.Schedules) > 0 || len(m.Contributes.Triggers.Events) > 0)
	v.Triggers = m.Contributes.Triggers
	v.HasInstance = m.Contributes.Instance != nil
	if len(m.Contributes.StatusBar) > 0 {
		v.StatusBar = append([]StatusBarItem{}, m.Contributes.StatusBar...)
	}
	if len(m.Contributes.Menus) > 0 {
		v.MenuTitles = make([]string, 0, len(m.Contributes.Menus))
		for _, menu := range m.Contributes.Menus {
			v.MenuTitles = append(v.MenuTitles, menu.Title)
		}
	}
	if m.Entries != nil {
		entriesCopy := *m.Entries
		v.Entries = &entriesCopy
		v.HasLaunch = entriesCopy.Launch != nil
		v.HasSettings = entriesCopy.Settings != nil || len(m.Contributes.Settings) > 0
	} else {
		var inferred *EntrySpec
		for _, a := range m.Contributes.Actions {
			if a.Window != nil {
				inferred = &EntrySpec{Action: a.ID, Title: a.Title, Width: a.Window.Width, Height: a.Window.Height, Topmost: a.Window.Topmost}
				break
			}
		}
		if inferred == nil && len(m.Contributes.Actions) > 0 && !v.HasTriggers && !v.HasInstance {
			a := m.Contributes.Actions[0]
			inferred = &EntrySpec{Action: a.ID, Title: a.Title}
		}
		if inferred != nil {
			v.Entries = &Entries{Launch: inferred}
			v.HasLaunch = true
		}
		v.HasSettings = len(m.Contributes.Settings) > 0
	}
	if st != nil && st.Scope != nil {
		v.Scope = InstanceScope{Mode: st.Scope.Mode, Instances: append([]string{}, st.Scope.Instances...)}
	} else if v.HasInstance && m.Contributes.Instance.DefaultScope != "none" {
		v.Scope = InstanceScope{Mode: "all"}
	} else {
		v.Scope = InstanceScope{Mode: "none"}
	}
	for _, s := range m.Contributes.Settings {
		sv := SettingView{Setting: s}
		if s.Type == "secret" {
			sv.Set = secrets[name][s.ID] != ""
		} else if st != nil {
			sv.Value = st.Settings[s.ID]
			sv.Set = sv.Value != ""
		}
		v.Settings = append(v.Settings, sv)
	}
	if st != nil {
		v.Enabled = st.Enabled
		v.Source = st.Source
		installed := st.InstalledAt
		if installed.IsZero() {
			installed = st.Updated
		}
		if !installed.IsZero() {
			t := installed
			v.InstalledAt = &t
		}
		if !st.Updated.IsZero() {
			t := st.Updated
			v.UpdatedAt = &t
		}
	}
	v.DeclaredFinePermissions = declaredFinePermissions(m)
	v.PermissionPolicies = effectiveAppPolicies(m, st)
	if st != nil {
		v.Trust = st.Trust
	}
	v.Granted = granted(m, st)
	// A grant covers the files the user saw, so edited files end it. A linked
	// app is edited on purpose and reloads on every run; it is not pinned.
	if v.Granted && st.Fingerprint != "" && v.Linked == "" {
		if current, err := fingerprint(e.appDir(name)); err == nil && current != st.Fingerprint {
			v.Granted = false
			v.Integrity = "应用文件在授权后被修改，请重新确认权限"
		}
	}
	if v.Granted && st != nil {
		v.GrantedPermissions = intersectOrdered(m.Permissions, st.Granted)
		v.GrantedNetwork = intersectOrdered(m.Network, st.Network)
	}
	return v
}

func declaredFinePermissions(m Manifest) []string {
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		for _, fine := range authz.LegacyAppPermissionToFine(p) {
			seen[fine] = true
		}
	}
	out := make([]string, 0, len(seen))
	for _, def := range authz.Catalog().Permissions {
		if seen[def.ID] {
			out = append(out, def.ID)
		}
	}
	return out
}

func effectiveAppPolicies(m Manifest, st *appState) map[string]string {
	declared := declaredFinePermissions(m)
	out := make(map[string]string, len(declared))
	grantedFine := map[string]bool{}
	if st != nil {
		for _, p := range st.Granted {
			for _, fine := range authz.LegacyAppPermissionToFine(p) {
				grantedFine[fine] = true
			}
		}
	}
	for _, id := range declared {
		if st != nil && len(st.PermissionPolicies) > 0 {
			if pol, ok := st.PermissionPolicies[id]; ok && authz.ValidPolicy(pol) {
				out[id] = pol
				continue
			}
		}
		if grantedFine[id] {
			out[id] = authz.PolicyAllow
		} else {
			out[id] = authz.PolicyAsk
		}
	}
	return out
}

func syncLegacyGrantsFromPolicies(m Manifest, policies map[string]string) []string {
	out := make([]string, 0, len(m.Permissions))
	for _, p := range m.Permissions {
		fines := authz.LegacyAppPermissionToFine(p)
		if len(fines) == 0 {
			continue
		}
		if p == PermMCP {
			anyEnabled := false
			for _, f := range fines {
				if policies[f] == authz.PolicyAllow || policies[f] == authz.PolicyAsk {
					anyEnabled = true
					break
				}
			}
			if anyEnabled {
				out = append(out, p)
			}
			continue
		}
		allAllow := true
		for _, f := range fines {
			if policies[f] != authz.PolicyAllow {
				allAllow = false
				break
			}
		}
		if allAllow {
			out = append(out, p)
		}
	}
	return out
}

// List returns every installed app, sorted by title.
func (e *Engine) List() ([]AppView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, err := e.loadState()
	if err != nil {
		return nil, err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(e.dir("installed"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	out := []AppView{}
	for _, entry := range entries {
		if !entry.IsDir() || !appName.MatchString(entry.Name()) {
			continue
		}
		out = append(out, e.view(entry.Name(), st.Apps[entry.Name()], secrets))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out, nil
}

// App returns one installed app.
func (e *Engine) App(name string) (AppView, error) {
	if !appName.MatchString(name) {
		return AppView{}, errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := os.Stat(e.dir("installed", name)); err != nil {
		return AppView{}, fmt.Errorf("没有安装应用“%s”", name)
	}
	st, err := e.loadState()
	if err != nil {
		return AppView{}, err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return AppView{}, err
	}
	return e.view(name, st.Apps[name], secrets), nil
}

func (e *Engine) changeState(name string, change func(m Manifest, st *appState) error) (AppView, error) {
	if !appName.MatchString(name) {
		return AppView{}, errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m, err := LoadManifest(e.appDir(name))
	if err != nil {
		return AppView{}, err
	}
	s, err := e.loadState()
	if err != nil {
		return AppView{}, err
	}
	st := s.Apps[name]
	if st == nil {
		st = &appState{}
		s.Apps[name] = st
	}
	if err = change(m, st); err != nil {
		return AppView{}, err
	}
	st.Updated = time.Now().UTC()
	if err = e.saveState(s); err != nil {
		return AppView{}, err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return AppView{}, err
	}
	return e.view(name, st, secrets), nil
}

// Grant records that the user agreed to the app's current permissions and
// network hosts, and to the files as they are now, and enables it.
func (e *Engine) Grant(name string) (AppView, error) {
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return AppView{}, err
	}
	return e.changeState(name, func(m Manifest, st *appState) error {
		st.Granted = append([]string{}, m.Permissions...)
		st.Network = append([]string{}, m.Network...)
		st.PermissionPolicies = map[string]string{}
		for _, fine := range declaredFinePermissions(m) {
			st.PermissionPolicies[fine] = authz.PolicyAllow
		}
		st.Reviewed = true
		st.ReviewedPermissions = append([]string{}, m.Permissions...)
		st.ReviewedNetwork = append([]string{}, m.Network...)
		st.Fingerprint = current
		st.Enabled = true
		return nil
	})
}

// SetPermissions saves the exact subset of declared permissions and network
// hosts the user chose for this app, marks it reviewed, and enables it if this
// is the initial review.
func (e *Engine) SetPermissions(name string, perms, network []string) (AppView, error) {
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return AppView{}, err
	}
	return e.changeState(name, func(m Manifest, st *appState) error {
		if !isSubset(perms, m.Permissions) {
			return errors.New("包含应用未声明的权限")
		}
		if !isSubset(network, m.Network) {
			return errors.New("包含应用未声明的网络主机")
		}
		wasGranted := granted(m, st)
		cleanPerms := intersectOrdered(m.Permissions, perms)
		hasNet := false
		for _, p := range cleanPerms {
			if p == PermNetwork {
				hasNet = true
				break
			}
		}
		var cleanNet []string
		if hasNet {
			cleanNet = intersectOrdered(m.Network, network)
		} else {
			cleanNet = []string{}
		}
		st.Granted = cleanPerms
		st.Network = cleanNet
		st.PermissionPolicies = map[string]string{}
		cleanSet := make(map[string]bool, len(cleanPerms))
		for _, p := range cleanPerms {
			cleanSet[p] = true
		}
		for _, p := range m.Permissions {
			pol := authz.PolicyAsk
			if cleanSet[p] {
				pol = authz.PolicyAllow
			}
			for _, fine := range authz.LegacyAppPermissionToFine(p) {
				st.PermissionPolicies[fine] = pol
			}
		}
		st.Reviewed = true
		st.ReviewedPermissions = append([]string{}, m.Permissions...)
		st.ReviewedNetwork = append([]string{}, m.Network...)
		st.Fingerprint = current
		if !wasGranted {
			st.Enabled = true
		}
		return nil
	})
}

// SetPermissionsPolicy saves fine-grained allow/ask/deny policies, network whitelist,
// and trust mode for an app.
func (e *Engine) SetPermissionsPolicy(name string, policies map[string]string, network []string, trust *authz.TrustConfig) (AppView, error) {
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return AppView{}, err
	}
	return e.changeState(name, func(m Manifest, st *appState) error {
		declared := declaredFinePermissions(m)
		if err := authz.ValidatePolicyMap(policies, declared); err != nil {
			return err
		}
		if !isSubset(network, m.Network) {
			return errors.New("包含应用未声明的网络主机")
		}
		var normTrust authz.TrustConfig
		if trust != nil {
			var err error
			if normTrust, err = authz.NormalizeTrust(*trust, time.Now().UTC()); err != nil {
				return err
			}
		}
		wasGranted := granted(m, st)
		merged := effectiveAppPolicies(m, st)
		for _, id := range declared {
			if pol, ok := policies[id]; ok {
				merged[id] = pol
			}
		}
		st.PermissionPolicies = merged
		st.Granted = syncLegacyGrantsFromPolicies(m, merged)
		if merged["network.fetch"] == authz.PolicyDeny {
			st.Network = []string{}
		} else if network != nil {
			st.Network = intersectOrdered(m.Network, network)
		} else {
			st.Network = append([]string{}, m.Network...)
		}
		if trust != nil {
			st.Trust = normTrust
		}
		st.Reviewed = true
		st.ReviewedPermissions = append([]string{}, m.Permissions...)
		st.ReviewedNetwork = append([]string{}, m.Network...)
		st.Fingerprint = current
		if !wasGranted {
			st.Enabled = true
		}
		return nil
	})
}

// SetAppTrust updates an app's trust mode ("none", "24h", "always").
func (e *Engine) SetAppTrust(name string, trust authz.TrustConfig) (AppView, error) {
	normTrust, err := authz.NormalizeTrust(trust, time.Now().UTC())
	if err != nil {
		return AppView{}, err
	}
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return AppView{}, err
	}
	return e.changeState(name, func(m Manifest, st *appState) error {
		wasGranted := granted(m, st)
		st.Trust = normTrust
		if !wasGranted {
			st.Reviewed = true
			st.ReviewedPermissions = append([]string{}, m.Permissions...)
			st.ReviewedNetwork = append([]string{}, m.Network...)
			st.Fingerprint = current
			st.Enabled = true
		}
		return nil
	})
}

// setAppOnePolicy persistently records allow or deny for a single fine-grained permission
// and/or network host from runtime approval.
func (e *Engine) setAppOnePolicy(name, finePerm, policy, host string) error {
	if finePerm != "" && (!authz.KnownPermission(finePerm) || !authz.ValidPolicy(policy)) {
		return errors.New("权限参数无效")
	}
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return err
	}
	_, err = e.changeState(name, func(m Manifest, st *appState) error {
		policies := effectiveAppPolicies(m, st)
		if finePerm != "" {
			if _, declared := policies[finePerm]; declared {
				policies[finePerm] = policy
			}
		}
		st.PermissionPolicies = policies
		st.Granted = syncLegacyGrantsFromPolicies(m, policies)
		if host != "" && policy == authz.PolicyAllow && isSubset([]string{host}, m.Network) && !isSubset([]string{host}, st.Network) {
			st.Network = intersectOrdered(m.Network, append(st.Network, host))
		}
		st.Reviewed = true
		st.ReviewedPermissions = append([]string{}, m.Permissions...)
		st.ReviewedNetwork = append([]string{}, m.Network...)
		st.Fingerprint = current
		return nil
	})
	return err
}

func (e *Engine) authzState(name string) (Manifest, *appState, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, err := LoadManifest(e.appDir(name))
	if err != nil {
		return Manifest{}, nil, false
	}
	sf, err := e.loadState()
	if err != nil {
		return m, nil, true
	}
	st := sf.Apps[name]
	if st == nil {
		return m, nil, true
	}
	cp := *st
	return m, &cp, true
}

// grantOnePermission persistently grants one declared permission and/or network
// host after the user chooses "always allow" during a dynamic permission prompt.
func (e *Engine) grantOnePermission(name, perm, host string) error {
	current, err := fingerprint(e.appDir(name))
	if err != nil {
		return err
	}
	_, err = e.changeState(name, func(m Manifest, st *appState) error {
		if perm != "" && m.Has(perm) && !isSubset([]string{perm}, st.Granted) {
			st.Granted = intersectOrdered(m.Permissions, append(st.Granted, perm))
		}
		if perm != "" {
			policies := effectiveAppPolicies(m, st)
			for _, fine := range authz.LegacyAppPermissionToFine(perm) {
				if _, ok := policies[fine]; ok {
					policies[fine] = authz.PolicyAllow
				}
			}
			st.PermissionPolicies = policies
		}
		if host != "" && isSubset([]string{host}, m.Network) && !isSubset([]string{host}, st.Network) {
			st.Network = intersectOrdered(m.Network, append(st.Network, host))
		}
		st.Reviewed = true
		st.ReviewedPermissions = append([]string{}, m.Permissions...)
		st.ReviewedNetwork = append([]string{}, m.Network...)
		st.Fingerprint = current
		return nil
	})
	return err
}

// Revoke takes the grant back: the app is disabled and has to be granted
// again, with its current files, before it can run.
func (e *Engine) Revoke(name string) (AppView, error) {
	if !appName.MatchString(name) {
		return AppView{}, errors.New("应用名称无效")
	}
	if _, err := os.Stat(e.dir("installed", name)); err != nil {
		return AppView{}, fmt.Errorf("没有安装应用“%s”", name)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	if e.appBusyLocked(name) {
		return AppView{}, errors.New("应用正在运行，请先停止")
	}
	s, err := e.loadState()
	if err != nil {
		return AppView{}, err
	}
	st := s.Apps[name]
	if st == nil {
		st = &appState{}
		s.Apps[name] = st
	}
	st.Granted, st.Network, st.Fingerprint, st.Enabled = nil, nil, "", false
	st.Reviewed, st.ReviewedPermissions, st.ReviewedNetwork = false, nil, nil
	st.Trust, st.PermissionPolicies = authz.TrustConfig{}, nil
	st.Updated = time.Now().UTC()
	if err = e.saveState(s); err != nil {
		return AppView{}, err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return AppView{}, err
	}
	return e.view(name, st, secrets), nil
}

// SetEnabled turns an app on or off. Turning on needs a current grant.
func (e *Engine) SetEnabled(name string, on bool) (AppView, error) {
	return e.changeState(name, func(m Manifest, st *appState) error {
		if on && !granted(m, st) {
			return errors.New("请先确认应用的权限")
		}
		st.Enabled = on
		return nil
	})
}

// SaveSettings stores setting values. An empty secret value keeps the
// stored one; clear removes the given ids.
func (e *Engine) SaveSettings(name string, values map[string]string, clear []string) (AppView, error) {
	var secretChanges map[string]*string
	view, err := e.changeState(name, func(m Manifest, st *appState) error {
		byID := map[string]Setting{}
		for _, s := range m.Contributes.Settings {
			byID[s.ID] = s
		}
		secretChanges = map[string]*string{}
		if st.Settings == nil {
			st.Settings = map[string]string{}
		}
		for id, v := range values {
			s, ok := byID[id]
			if !ok {
				return fmt.Errorf("未知设置“%s”", id)
			}
			if len(v) > 8<<10 {
				return fmt.Errorf("设置“%s”超过 8 KB", s.Title)
			}
			if s.Type == "secret" {
				if v != "" {
					v := v
					secretChanges[id] = &v
				}
				continue
			}
			st.Settings[id] = v
		}
		for _, id := range clear {
			s, ok := byID[id]
			if !ok {
				return fmt.Errorf("未知设置“%s”", id)
			}
			if s.Type == "secret" {
				secretChanges[id] = nil
			} else {
				delete(st.Settings, id)
			}
		}
		return nil
	})
	if err != nil || len(secretChanges) == 0 {
		return view, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	secrets, err := e.loadSecrets()
	if err != nil {
		return view, err
	}
	if secrets[name] == nil {
		secrets[name] = map[string]string{}
	}
	for id, v := range secretChanges {
		if v == nil {
			delete(secrets[name], id)
		} else {
			secrets[name][id] = *v
		}
	}
	if err = e.saveSecrets(secrets); err != nil {
		return view, err
	}
	for _, v := range secretChanges {
		if v != nil {
			e.rememberSecretLocked(*v)
		}
	}
	s, err := e.loadState()
	if err != nil {
		return view, err
	}
	return e.view(name, s.Apps[name], secrets), nil
}

// Remove moves an app's folder to removed/ and forgets its grant, settings,
// secrets and store. Runs already recorded stay.
func (e *Engine) Remove(name string) error {
	if !appName.MatchString(name) {
		return errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	if e.appBusyLocked(name) {
		return errors.New("应用正在运行，请先停止")
	}
	src := e.dir("installed", name)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("没有安装应用“%s”", name)
	}
	if _, err := e.retire(name); err != nil {
		return err
	}
	s, err := e.loadState()
	if err != nil {
		return err
	}
	delete(s.Apps, name)
	if err = e.saveState(s); err != nil {
		return err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return err
	}
	if _, ok := secrets[name]; ok {
		delete(secrets, name)
		if err = e.saveSecrets(secrets); err != nil {
			return err
		}
	}
	_ = os.Remove(e.dir("store", name+".json"))
	return nil
}

func (e *Engine) uniqueRetiredPath(name string) string {
	base := fmt.Sprintf("%s-%s", name, time.Now().UTC().Format("20060102-150405.000000000"))
	for n := 1; ; n++ {
		path := e.dir("removed", base)
		if n > 1 {
			path = e.dir("removed", fmt.Sprintf("%s-%d", base, n))
		}
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path
		}
	}
}

// retire moves installed/<name> aside and returns its recovery path. Callers
// hold e.mu.
func (e *Engine) retire(name string) (string, error) {
	src := e.dir("installed", name)
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err := os.MkdirAll(e.dir("removed"), 0o700); err != nil {
		return "", err
	}
	dst := e.uniqueRetiredPath(name)
	if err := os.Rename(src, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// SetScope updates which instances an installed app applies to.
func (e *Engine) SetScope(name string, scope InstanceScope) (AppView, error) {
	switch scope.Mode {
	case "all", "selected", "none":
	default:
		return AppView{}, errors.New("实例范围只能是 all、selected 或 none")
	}
	var cleanInstances []string
	if scope.Mode == "selected" {
		seen := map[string]bool{}
		for _, id := range scope.Instances {
			id = strings.TrimSpace(id)
			if id == "" || len(id) > 80 || seen[id] {
				continue
			}
			seen[id] = true
			cleanInstances = append(cleanInstances, id)
		}
	}
	return e.changeState(name, func(_ Manifest, st *appState) error {
		st.Scope = &InstanceScope{Mode: scope.Mode, Instances: cleanInstances}
		return nil
	})
}

// StatusBarItems lists permanent status bar items registered by enabled, granted apps.
func (e *Engine) StatusBarItems() ([]StatusBarView, error) {
	appsList, err := e.List()
	if err != nil {
		return nil, err
	}
	out := []StatusBarView{}
	for _, a := range appsList {
		if !a.Enabled || !a.Granted || len(a.StatusBar) == 0 {
			continue
		}
		for _, item := range a.StatusBar {
			out = append(out, StatusBarView{App: a.Name, AppTitle: a.Title, IconURL: a.IconURL, StatusBarItem: item})
		}
	}
	return out, nil
}

// PagePath resolves an enabled app's static UI asset inside its folder.
func (e *Engine) PagePath(name, rel string) (string, error) {
	view, err := e.App(name)
	if err != nil {
		return "", err
	}
	if !view.Granted || !view.Enabled {
		return "", errors.New("应用未授权或已停用")
	}
	return resolveAppFile(e.appDir(name), rel)
}

// IconPath resolves an installed app's icon ("app" or "window") inside its folder.
func (e *Engine) IconPath(name, kind string) (string, error) {
	if _, err := e.App(name); err != nil {
		return "", err
	}
	m, err := LoadManifest(e.appDir(name))
	if err != nil {
		return "", err
	}
	rel := m.Icon
	if kind == "window" && m.WindowIcon != "" {
		rel = m.WindowIcon
	}
	if rel == "" {
		return "", errors.New("应用没有配置图标")
	}
	if err := validateIconPath(rel); err != nil {
		return "", err
	}
	return resolveAppFile(e.appDir(name), rel)
}

// UIState returns the persisted shared UI state JSON object for an installed app.
func (e *Engine) UIState(name string) (json.RawMessage, error) {
	view, err := e.App(name)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	data, err := os.ReadFile(e.dir("ui-state", view.Name+".json"))
	if errors.Is(err, os.ErrNotExist) || len(data) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// SaveUIState persists an app's UI preferences/selection state atomically on the Hub
// so desktop AppWindow and browser tabs stay synchronized.
func (e *Engine) SaveUIState(name string, raw json.RawMessage) error {
	view, err := e.App(name)
	if err != nil {
		return err
	}
	if !json.Valid(raw) {
		return errors.New("界面状态格式无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return writePrivate(e.dir("ui-state", view.Name+".json"), raw)
}

const viewLeaseTTL = 10 * time.Second

type viewLease struct {
	ClientID    string
	ClientLabel string
	HeartbeatAt time.Time
}

// ViewLeaseInput is sent by an app workbench view to claim, renew, or release
// the single-active-window lease for an app.
type ViewLeaseInput struct {
	Action      string `json:"action"`
	ClientID    string `json:"client_id"`
	ClientLabel string `json:"client_label,omitempty"`
	Force       bool   `json:"force,omitempty"`
}

// ViewLeaseHolder describes the client currently owning an app's singleton UI.
type ViewLeaseHolder struct {
	ClientID    string    `json:"client_id"`
	ClientLabel string    `json:"client_label"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
}

// ViewLeaseStatus reports lease ownership or remote takeover back to the view.
type ViewLeaseStatus struct {
	Owner     bool             `json:"owner"`
	Displaced bool             `json:"displaced,omitempty"`
	Holder    *ViewLeaseHolder `json:"holder,omitempty"`
}

// ViewLeaseAction enforces single-instance UI mode per app with optional remote
// migration/takeover.
func (e *Engine) ViewLeaseAction(appName string, in ViewLeaseInput) (ViewLeaseStatus, error) {
	view, err := e.App(appName)
	if err != nil {
		return ViewLeaseStatus{}, err
	}
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		return ViewLeaseStatus{}, errors.New("缺少窗口标识")
	}
	clientLabel := strings.TrimSpace(in.ClientLabel)
	if clientLabel == "" {
		clientLabel = "未知窗口"
	}

	now := time.Now()
	e.viewMu.Lock()
	defer e.viewMu.Unlock()
	if e.viewLeases == nil {
		e.viewLeases = map[string]*viewLease{}
	}
	if e.displacedLeases == nil {
		e.displacedLeases = map[string]map[string]*ViewLeaseHolder{}
	}

	cur := e.viewLeases[view.Name]
	if cur != nil && now.Sub(cur.HeartbeatAt) > viewLeaseTTL {
		delete(e.viewLeases, view.Name)
		cur = nil
	}

	holderOf := func(l *viewLease) *ViewLeaseHolder {
		if l == nil {
			return nil
		}
		return &ViewLeaseHolder{ClientID: l.ClientID, ClientLabel: l.ClientLabel, HeartbeatAt: l.HeartbeatAt}
	}

	switch in.Action {
	case "claim":
		if cur == nil || cur.ClientID == clientID {
			if e.displacedLeases[view.Name] != nil {
				delete(e.displacedLeases[view.Name], clientID)
			}
			cur = &viewLease{ClientID: clientID, ClientLabel: clientLabel, HeartbeatAt: now}
			e.viewLeases[view.Name] = cur
			return ViewLeaseStatus{Owner: true, Holder: holderOf(cur)}, nil
		}
		if !in.Force {
			return ViewLeaseStatus{Owner: false, Holder: holderOf(cur)}, nil
		}
		if e.displacedLeases[view.Name] == nil {
			e.displacedLeases[view.Name] = map[string]*ViewLeaseHolder{}
		}
		next := &viewLease{ClientID: clientID, ClientLabel: clientLabel, HeartbeatAt: now}
		e.displacedLeases[view.Name][cur.ClientID] = holderOf(next)
		delete(e.displacedLeases[view.Name], clientID)
		e.viewLeases[view.Name] = next
		return ViewLeaseStatus{Owner: true, Holder: holderOf(next)}, nil

	case "heartbeat":
		if cur != nil && cur.ClientID == clientID {
			cur.ClientLabel = clientLabel
			cur.HeartbeatAt = now
			return ViewLeaseStatus{Owner: true, Holder: holderOf(cur)}, nil
		}
		if disp := e.displacedLeases[view.Name]; disp != nil {
			if by := disp[clientID]; by != nil {
				return ViewLeaseStatus{Owner: false, Displaced: true, Holder: by}, nil
			}
		}
		if cur != nil {
			return ViewLeaseStatus{Owner: false, Displaced: true, Holder: holderOf(cur)}, nil
		}
		// Lease expired quietly with no takeover: let the active window reclaim it.
		cur = &viewLease{ClientID: clientID, ClientLabel: clientLabel, HeartbeatAt: now}
		e.viewLeases[view.Name] = cur
		return ViewLeaseStatus{Owner: true, Holder: holderOf(cur)}, nil

	case "release":
		if cur != nil && cur.ClientID == clientID {
			delete(e.viewLeases, view.Name)
		}
		return ViewLeaseStatus{Owner: false, Holder: holderOf(e.viewLeases[view.Name])}, nil

	default:
		return ViewLeaseStatus{}, errors.New("未知窗口租约操作")
	}
}

func resolveAppFile(root, rel string) (string, error) {
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "/")
	if err := checkRelative(rel); err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	rCheck, err := filepath.Rel(root, full)
	if err != nil || strings.HasPrefix(rCheck, "..") {
		return "", errors.New("页面路径无效")
	}
	info, err := os.Lstat(full)
	if err != nil {
		return "", errors.New("页面不存在")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("页面路径无效")
	}
	return full, nil
}

func loadAppReadme(root, declared string) string {
	candidates := []string{"README.md", "readme.md"}
	if declared != "" {
		candidates = []string{declared}
	}
	const maxReadmeBytes = 128 << 10
	for _, rel := range candidates {
		p, err := resolveAppFile(root, rel)
		if err != nil {
			continue
		}
		info, err := os.Lstat(p)
		if err != nil || info.Size() > maxReadmeBytes {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if s := strings.TrimSpace(string(data)); s != "" {
			return s
		}
	}
	return ""
}
