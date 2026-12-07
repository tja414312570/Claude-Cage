package instances

// The single environment Cage had before global management lives directly
// in the root (~/.claude-cage). It is registered as the reserved "default"
// instance so an upgrade shows it in the inventory instead of hiding an
// existing VM, account and projects. Its profile is never moved.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// EnsureDefault registers a real legacy root environment and reconciles
// stale entries created when config.json alone was treated as an environment.
// Only the registry row is changed; the Hub root is never removed.
func (m *Manager) EnsureDefault() (bool, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return false, err
	}
	index, _, keep, err := m.defaultRegistration(reg)
	if err != nil || keep == (index >= 0) {
		return false, err
	}
	added := false
	err = m.mutate(func(reg *registry) error {
		index, config, keep, err := m.defaultRegistration(*reg)
		if err != nil || keep == (index >= 0) {
			return err
		}
		if !keep {
			reg.Instances = slices.Delete(reg.Instances, index, index+1)
			return nil
		}
		name := DefaultName
		for suffix := 1; reg.nameTaken(name, ""); suffix++ {
			if suffix == 1 {
				name = DefaultName + "（旧）"
				continue
			}
			name = fmt.Sprintf("%s（旧 %d）", DefaultName, suffix)
		}
		created := config.ModTime().UTC().Format(time.RFC3339)
		reg.Instances = append([]Instance{{ID: DefaultID, Name: name, Created: created}}, reg.Instances...)
		added = true
		return nil
	})
	return added, err
}

func (m *Manager) defaultRegistration(reg registry) (index int, config fs.FileInfo, keep bool, err error) {
	index = slices.IndexFunc(reg.Instances, func(inst Instance) bool { return inst.ID == DefaultID })
	config, err = os.Stat(filepath.Join(m.Root, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err != nil {
		return index, nil, false, err
	} else if !config.Mode().IsRegular() {
		return index, nil, false, errors.New("默认环境的配置不是普通文件")
	}
	if index < 0 && config == nil {
		return index, nil, false, nil
	}
	if index >= 0 {
		inst := reg.Instances[index]
		if inst.Proxy != "" || inst.Group != "" || len(inst.Tags) != 0 {
			return index, config, true, nil
		}
	}
	hasData, err := m.hasLegacyRootData()
	if err != nil || hasData || index < 0 || m.Controller == nil {
		return index, config, hasData, err
	}
	// A root controller opened with an older binary may still be in use.
	// Leave its existing row visible while it runs or its state is uncertain.
	if _, err := os.Lstat(filepath.Join(m.Root, "control.lock")); errors.Is(err, os.ErrNotExist) {
		return index, config, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	state, probeErr := m.Controller.State(ctx, m.Root)
	return index, config, state.Running() || probeErr != nil, nil
}

func (m *Manager) hasLegacyRootData() (bool, error) {
	// A state link with an unavailable target still marks an actual environment.
	// A controller launch can write config.json and environment.json before any
	// VM or user data exists, so neither file alone is evidence.
	for _, name := range []string{
		"environment-storage.json", "environment-storage-pending.json",
		"container.json", "windows-guest.json", "macos-guest.json",
		"account.json", "projects.json",
	} {
		if _, err := os.Lstat(filepath.Join(m.Root, name)); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	storage, err := legacyRootStorage(filepath.Join(m.Root, "state"))
	if err != nil || storage {
		return storage, err
	}
	data, err := os.ReadFile(filepath.Join(m.Root, "workbench.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var preferences struct {
		Workspace string `json:"workspace"`
	}
	// Preserve a legacy workspace that predates projects.json, and leave a
	// damaged preferences file visible for recovery.
	return json.Unmarshal(data, &preferences) != nil || preferences.Workspace != "", nil
}

func legacyRootStorage(state string) (bool, error) {
	info, err := os.Lstat(state)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return err == nil, err
	}
	entries, err := os.ReadDir(state)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != "lima" || !entry.IsDir() {
			return true, nil
		}
		vms, err := os.ReadDir(filepath.Join(state, "lima"))
		if err != nil || hasVM(vms) {
			return err == nil, err
		}
	}
	return false, nil
}
