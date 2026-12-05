package instances

// The single environment Cage had before global management lives directly
// in the root (~/.claude-cage). It is registered as the reserved "default"
// instance so an upgrade shows it in the inventory instead of hiding an
// existing VM, account and projects. Its profile is never moved.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// EnsureDefault registers the root environment when it has one. A root used
// only for global management (hub/, instances.json, account.json) has no
// config.json and is not an instance.
func (m *Manager) EnsureDefault() (bool, error) {
	config := filepath.Join(m.Root, "config.json")
	info, err := os.Stat(config)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("默认环境的配置不是普通文件")
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return false, err
	}
	for _, inst := range reg.Instances {
		if inst.ID == DefaultID {
			return false, nil
		}
	}
	added := false
	err = m.mutate(func(reg *registry) error {
		for _, inst := range reg.Instances {
			if inst.ID == DefaultID {
				return nil
			}
		}
		name := DefaultName
		for suffix := 1; reg.nameTaken(name, ""); suffix++ {
			if suffix == 1 {
				name = DefaultName + "（旧）"
				continue
			}
			name = fmt.Sprintf("%s（旧 %d）", DefaultName, suffix)
		}
		created := info.ModTime().UTC().Format(time.RFC3339)
		reg.Instances = append([]Instance{{ID: DefaultID, Name: name, Created: created}}, reg.Instances...)
		added = true
		return nil
	})
	return added, err
}
