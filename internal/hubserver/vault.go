package hubserver

// The password vault page: every instance's saved website logins in one
// place. Local Cage has no account or unlock step. The vault is stored as
// plain JSON in password-vault.json and protected by host file permissions.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"sort"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type vaultPlace struct {
	id, path, profile string
	instances         []string
	shared            bool
	err               string
}

func vaultID(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return hex.EncodeToString(sum[:6])
}

// vaultPlaces finds every vault of the root and its instances.
func (s *Server) vaultPlaces() ([]*vaultPlace, error) {
	all, err := s.Instances.Registered()
	if err != nil {
		return nil, err
	}
	byPath := map[string]*vaultPlace{}
	var order []*vaultPlace
	shared := filepath.Join(s.Root, "password-vault.json")
	add := func(profile, name string) {
		path, pathErr := workbench.VaultFile(profile)
		if pathErr != nil {
			path = filepath.Join(profile, "password-vault.json")
		}
		p := byPath[filepath.Clean(path)]
		if p == nil {
			p = &vaultPlace{
				id: vaultID(path), path: path, profile: profile,
				shared: filepath.Clean(path) == filepath.Clean(shared),
			}
			byPath[filepath.Clean(path)] = p
			order = append(order, p)
		}
		if pathErr != nil && p.err == "" {
			p.err = pathErr.Error()
		}
		if name != "" {
			p.instances = append(p.instances, name)
		}
	}
	add(s.Root, "")
	for _, inst := range all {
		if !inst.Deleting && !inst.Reinitializing {
			add(s.Instances.Profile(inst), inst.Name)
		}
	}
	return order, nil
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
	Plaintext bool             `json:"plaintext,omitempty"`
	Instances []string         `json:"instances"`
	Unlocked  bool             `json:"unlocked"`
	Entries   []vaultEntryView `json:"entries"`
	Error     string           `json:"error,omitempty"`
}

func (s *Server) vaultStatus(w http.ResponseWriter, r *http.Request) {
	places, err := s.vaultPlaces()
	if err != nil {
		requestError(w, err)
		return
	}
	key, open := s.vaultActiveKey()
	defer clear(key)
	hasPassphrase := s.vaultHasPassphrase()
	label := "本机明文"
	if hasPassphrase {
		label = "口令加密"
	}
	out := []vaultView{}
	for _, p := range places {
		v := vaultView{
			ID: p.id, Shared: p.shared, Username: label,
			Instances: p.instances, Entries: []vaultEntryView{},
			Plaintext: !hasPassphrase, Unlocked: open, Error: p.err,
		}
		if v.Instances == nil {
			v.Instances = []string{}
		}
		// A locked vault is not read at all: the page shows nothing of it.
		if p.err == "" && open {
			var entries []workbench.VaultEntry
			var readErr error
			if hasPassphrase {
				entries, readErr = workbench.ReadVault(r.Context(), key, p.path)
			} else {
				entries, readErr = workbench.ReadPlainVault(r.Context(), p.path)
			}
			if readErr != nil {
				v.Error = readErr.Error()
			} else {
				for _, e := range entries {
					v.Entries = append(v.Entries, vaultEntryView{
						ID: e.ID, Origin: e.Origin, Username: e.Username, Updated: e.Updated,
					})
				}
				sort.SliceStable(v.Entries, func(i, j int) bool {
					return v.Entries[i].Origin < v.Entries[j].Origin
				})
			}
		}
		out = append(out, v)
	}
	jsonReply(w, map[string]any{
		"unlocked": open, "plaintext": !hasPassphrase, "has_passphrase": hasPassphrase,
		"unlock_minutes": int(vaultUnlockFor / time.Minute), "vaults": out,
		"without_account": []string{},
	})
}

func (s *Server) vaultAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action        string               `json:"action"`
		Vault         string               `json:"vault"`
		ID            string               `json:"id"`
		Entry         workbench.VaultEntry `json:"entry"`
		Passphrase    string               `json:"passphrase"`
		NewPassphrase string               `json:"new_passphrase"`
	}
	if !readJSON(w, r, &in, 32<<10) {
		return
	}
	ctx := r.Context()
	switch in.Action {
	case "unlock":
		if err := s.vaultUnlock(ctx, in.Passphrase); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "unlocked": true})
		return
	case "lock":
		s.vaultRelock()
		jsonReply(w, map[string]any{"ok": true, "unlocked": false})
		return
	case "set-passphrase":
		if err := s.vaultSetPassphrase(ctx, in.Passphrase, in.NewPassphrase); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "has_passphrase": true})
		return
	case "remove-passphrase":
		if err := s.vaultRemovePassphrase(ctx, in.Passphrase); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "has_passphrase": false})
		return
	}
	// Everything below reads or changes the records themselves.
	key, open := s.vaultActiveKey()
	defer clear(key)
	if !open {
		http.Error(w, errVaultLocked.Error(), http.StatusForbidden)
		return
	}
	hasPassphrase := s.vaultHasPassphrase()
	places, err := s.vaultPlaces()
	if err != nil {
		requestError(w, err)
		return
	}
	var place *vaultPlace
	for _, p := range places {
		if p.id == in.Vault {
			place = p
			break
		}
	}
	if place == nil {
		http.Error(w, "这个密码保险箱不存在，请刷新", http.StatusNotFound)
		return
	}
	if place.err != "" {
		http.Error(w, place.err, http.StatusConflict)
		return
	}
	reply := map[string]any{"ok": true}
	switch in.Action {
	case "reveal":
		var entries []workbench.VaultEntry
		var readErr error
		if hasPassphrase {
			entries, readErr = workbench.ReadVault(ctx, key, place.path)
		} else {
			entries, readErr = workbench.ReadPlainVault(ctx, place.path)
		}
		if readErr != nil {
			requestError(w, readErr)
			return
		}
		found := false
		for _, e := range entries {
			if e.ID == in.ID {
				reply["password"], found = e.Password, true
				break
			}
		}
		if !found {
			http.Error(w, "密码记录不存在，请刷新", http.StatusNotFound)
			return
		}
	case "save":
		if hasPassphrase {
			err = workbench.SaveVaultEntry(ctx, key, place.path, in.Entry)
		} else {
			err = workbench.SavePlainVaultEntry(ctx, place.path, in.Entry)
		}
	case "delete":
		if hasPassphrase {
			err = workbench.DeleteVaultEntry(ctx, key, place.path, in.ID)
		} else {
			err = workbench.DeletePlainVaultEntry(ctx, place.path, in.ID)
		}
	default:
		err = errors.New("密码保险箱操作无效")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	jsonReply(w, reply)
}
