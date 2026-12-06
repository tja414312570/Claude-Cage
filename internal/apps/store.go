package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
type appState struct {
	Enabled  bool              `json:"enabled"`
	Granted  []string          `json:"granted"`
	Network  []string          `json:"granted_network"`
	Settings map[string]string `json:"settings,omitempty"`
	Source   string            `json:"source,omitempty"`
	// Fingerprint pins the files the user granted. Files edited afterwards
	// no longer match, and the grant stops applying.
	Fingerprint string    `json:"fingerprint,omitempty"`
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

// granted reports whether the user agreed to exactly what the app declares
// now. An update that asks for more is not granted until agreed again.
func granted(m Manifest, st *appState) bool {
	if st == nil {
		return false
	}
	return sameSet(m.Permissions, st.Granted) && sameSet(m.Network, st.Network)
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
	Name        string        `json:"name"`
	Title       string        `json:"title"`
	Version     string        `json:"version"`
	Description string        `json:"description"`
	Author      string        `json:"author,omitempty"`
	Permissions []string      `json:"permissions"`
	Network     []string      `json:"network"`
	Actions     []Action      `json:"actions"`
	Settings    []SettingView `json:"settings"`
	Enabled     bool          `json:"enabled"`
	Granted     bool          `json:"granted"`
	Source      string        `json:"source,omitempty"`
	// Linked is the folder a linked app runs from (hot reload).
	Linked string `json:"linked,omitempty"`
	// Integrity is set when the files no longer match the granted ones.
	Integrity string `json:"integrity,omitempty"`
	Error     string `json:"error,omitempty"`
}

// SettingView never carries a secret's value.
type SettingView struct {
	Setting
	Value string `json:"value,omitempty"`
	Set   bool   `json:"set"`
}

func (e *Engine) view(name string, st *appState, secrets secretFile) AppView {
	v := AppView{Name: name, Title: name, Permissions: []string{}, Network: []string{}, Actions: []Action{}, Settings: []SettingView{}, Linked: e.LinkedPath(name)}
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
	v.Permissions = append(v.Permissions, m.Permissions...)
	v.Network = append(v.Network, m.Network...)
	v.Actions = m.Contributes.Actions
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
	return v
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
		st.Fingerprint = current
		st.Enabled = true
		return nil
	})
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
