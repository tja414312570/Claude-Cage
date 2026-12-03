package hubserver

// The password vault page: every instance's saved website logins, in one
// place. Instances created after the first share one vault, but an instance
// may still have its own (it was created before any account existed, or its
// account differs). Each distinct vault is shown with the instances that use
// it. Opening them takes the Cage account password; the master keys stay in
// memory only while the page is unlocked, and lock after a while unused.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// vaultIdle locks the page after this long without a vault request.
const vaultIdle = 15 * time.Minute

type vaultState struct {
	mu   sync.Mutex
	keys map[string][]byte // account id -> master key
	used time.Time
	wait time.Time // next password attempt
}

func (v *vaultState) lockLocked() {
	for id, key := range v.keys {
		clear(key)
		delete(v.keys, id)
	}
}

// key is the master key of an unlocked account, or nil.
func (v *vaultState) key(account string) []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	if time.Since(v.used) > vaultIdle {
		v.lockLocked()
		return nil
	}
	v.used = time.Now()
	return v.keys[account]
}

func (v *vaultState) unlocked() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if time.Since(v.used) > vaultIdle {
		v.lockLocked()
	}
	return len(v.keys) > 0
}

// vaultPlace is one vault file, the account sealing it and the profiles
// that use it.
type vaultPlace struct {
	id, path, account, username, profile string
	instances                            []string
	shared                               bool
	err                                  string
}

func vaultID(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return hex.EncodeToString(sum[:6])
}

// vaultPlaces finds every vault of the root and its instances.
func (s *Server) vaultPlaces() ([]*vaultPlace, []string, error) {
	all, err := s.Instances.Registered()
	if err != nil {
		return nil, nil, err
	}
	byPath := map[string]*vaultPlace{}
	var order []*vaultPlace
	var none []string
	shared := filepath.Join(s.Root, "password-vault.json")
	add := func(profile, name string) {
		account, username, err := workbench.VaultAccount(profile)
		if errors.Is(err, workbench.ErrNoVaultAccount) {
			if name != "" {
				none = append(none, name)
			}
			return
		}
		path, pathErr := workbench.VaultFile(profile)
		if pathErr != nil {
			path = filepath.Join(profile, "password-vault.json")
		}
		p := byPath[filepath.Clean(path)]
		if p == nil {
			p = &vaultPlace{id: vaultID(path), path: path, account: account, username: username, profile: profile, shared: filepath.Clean(path) == filepath.Clean(shared)}
			byPath[filepath.Clean(path)] = p
			order = append(order, p)
		}
		if err != nil && p.err == "" {
			p.err = err.Error()
		} else if pathErr != nil && p.err == "" {
			p.err = pathErr.Error()
		}
		if name != "" {
			p.instances = append(p.instances, name)
		}
	}
	add(s.Root, "")
	for _, inst := range all {
		if !inst.Deleting {
			add(s.Instances.Profile(inst), inst.Name)
		}
	}
	return order, none, nil
}

type vaultEntryView struct {
	ID       string `json:"id"`
	Origin   string `json:"origin"`
	Username string `json:"username"`
	Updated  string `json:"updated"`
}

type vaultView struct {
	ID        string           `json:"id"`
	Shared    bool             `json:"shared"`
	Username  string           `json:"account"`
	Instances []string         `json:"instances"`
	Unlocked  bool             `json:"unlocked"`
	Entries   []vaultEntryView `json:"entries"`
	Error     string           `json:"error,omitempty"`
}

func (s *Server) vaultStatus(w http.ResponseWriter, r *http.Request) {
	places, none, err := s.vaultPlaces()
	if err != nil {
		requestError(w, err)
		return
	}
	out := []vaultView{}
	for _, p := range places {
		v := vaultView{ID: p.id, Shared: p.shared, Username: p.username, Instances: p.instances, Entries: []vaultEntryView{}, Error: p.err}
		if v.Instances == nil {
			v.Instances = []string{}
		}
		if key := s.vault.key(p.account); key != nil && p.err == "" {
			entries, err := workbench.ReadVault(r.Context(), key, p.path)
			if err != nil {
				v.Error = err.Error()
			} else {
				v.Unlocked = true
				for _, e := range entries {
					v.Entries = append(v.Entries, vaultEntryView{ID: e.ID, Origin: e.Origin, Username: e.Username, Updated: e.Updated})
				}
				sort.SliceStable(v.Entries, func(i, j int) bool { return v.Entries[i].Origin < v.Entries[j].Origin })
			}
		}
		out = append(out, v)
	}
	if none == nil {
		none = []string{}
	}
	jsonReply(w, map[string]any{"unlocked": s.vault.unlocked(), "vaults": out, "without_account": none, "idle_minutes": int(vaultIdle / time.Minute)})
}

func (s *Server) vaultAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action   string               `json:"action"`
		Password string               `json:"password"`
		Vault    string               `json:"vault"`
		ID       string               `json:"id"`
		Entry    workbench.VaultEntry `json:"entry"`
	}
	if !readJSON(w, r, &in, 32<<10) {
		return
	}
	if in.Action == "lock" {
		s.vault.mu.Lock()
		s.vault.lockLocked()
		s.vault.mu.Unlock()
		jsonReply(w, map[string]bool{"ok": true})
		return
	}
	places, _, err := s.vaultPlaces()
	if err != nil {
		requestError(w, err)
		return
	}
	if in.Action == "unlock" {
		s.unlockVaults(w, places, in.Password)
		return
	}
	var place *vaultPlace
	for _, p := range places {
		if p.id == in.Vault {
			place = p
		}
	}
	if place == nil {
		http.Error(w, "这个密码保险箱不存在，请刷新", http.StatusNotFound)
		return
	}
	key := s.vault.key(place.account)
	if key == nil {
		http.Error(w, "密码保险箱已锁定，请输入 Cage 账户密码解锁", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	reply := map[string]any{"ok": true}
	switch in.Action {
	case "reveal":
		entries, err := workbench.ReadVault(ctx, key, place.path)
		if err != nil {
			requestError(w, err)
			return
		}
		found := false
		for _, e := range entries {
			if e.ID == in.ID {
				reply["password"], found = e.Password, true
			}
		}
		if !found {
			http.Error(w, "密码记录不存在，请刷新", http.StatusNotFound)
			return
		}
	case "save":
		err = workbench.SaveVaultEntry(ctx, key, place.path, in.Entry)
	case "delete":
		err = workbench.DeleteVaultEntry(ctx, key, place.path, in.ID)
	default:
		err = errors.New("密码保险箱操作无效")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonReply(w, reply)
}

// unlockVaults tries the password on every account that seals a vault.
func (s *Server) unlockVaults(w http.ResponseWriter, places []*vaultPlace, password string) {
	s.vault.mu.Lock()
	if time.Now().Before(s.vault.wait) {
		s.vault.mu.Unlock()
		http.Error(w, "请稍后再试", http.StatusTooManyRequests)
		return
	}
	s.vault.mu.Unlock()
	if len(places) == 0 {
		http.Error(w, "还没有实例创建 Cage 账户，没有可以打开的密码保险箱", http.StatusBadRequest)
		return
	}
	opened, tried := map[string][]byte{}, map[string]bool{}
	var lastErr error
	for _, p := range places {
		if tried[p.account] || p.err != "" {
			continue
		}
		tried[p.account] = true
		key, err := workbench.OpenVaultKey(p.profile, password)
		if err != nil {
			lastErr = err
			continue
		}
		opened[p.account] = key
	}
	s.vault.mu.Lock()
	defer s.vault.mu.Unlock()
	if len(opened) == 0 {
		s.vault.wait = time.Now().Add(time.Second)
		if lastErr == nil {
			lastErr = errors.New("密码不正确")
		}
		http.Error(w, lastErr.Error(), http.StatusUnauthorized)
		return
	}
	if s.vault.keys == nil {
		s.vault.keys = map[string][]byte{}
	}
	for id, key := range opened {
		if old := s.vault.keys[id]; old != nil {
			clear(old)
		}
		s.vault.keys[id] = key
	}
	s.vault.used = time.Now()
	jsonReply(w, map[string]any{"ok": true, "opened": len(opened), "accounts": len(tried)})
}
