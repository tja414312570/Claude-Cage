package instances

// The base environment: one hidden profile under the root whose base
// template (the system and preinstalled software) every instance's
// environment is copied from. It is built once by global management; an
// instance only copies it, with its own identity, on its first start.

import (
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

const baseDir = "base"

// BaseProfile is the profile that holds the base template.
func (m *Manager) BaseProfile() string { return filepath.Join(m.Root, baseDir) }

// BaseConfigPath is the base profile's configuration.
func (m *Manager) BaseConfigPath() string { return filepath.Join(m.BaseProfile(), "config.json") }

// BaseReady reports whether the template new instances would copy is built.
func (m *Manager) BaseReady() bool { return cage.SharedBaseReady(m.baseSource()) }

// EnsureBase creates the base profile, or rebinds it, to build through proxy.
func (m *Manager) EnsureBase(proxy string) error {
	l, err := m.resolveProxy(proxy)
	if err != nil {
		return err
	}
	profile := m.BaseProfile()
	if err := host.EnsurePrivateDir(profile); err != nil {
		return err
	}
	if err := m.bindTo(profile, m.BaseConfigPath(), l); err != nil {
		return err
	}
	if m.CheckPaths != nil {
		return m.CheckPaths(profile)
	}
	return cage.ValidateProfileLimaSocketPaths(profile)
}

// PointToBase makes every instance without an environment of its own take
// it from the base template, and returns how many it changed. An instance
// that has an environment, or a base of its own, keeps it.
func (m *Manager) PointToBase() (int, error) {
	return m.pointToBaseSource(m.baseSource(), true)
}

// PointToBaseSource moves every instance that has no environment of its own
// to source. These instances have not cloned a template yet, so changing the
// default cannot alter an existing disk.
func (m *Manager) PointToBaseSource(source string) (int, error) {
	return m.pointToBaseSource(source, false)
}

func (m *Manager) pointToBaseSource(source string, onlyUnready bool) (int, error) {
	if err := m.validateBaseSource(source, false); err != nil {
		return 0, err
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, inst := range reg.Instances {
		profile := m.Profile(inst)
		if inst.Deleting || inst.Reinitializing {
			continue
		}
		if onlyUnready {
			if pointer, exists, err := cage.SharedBase(profile); err == nil && exists && cage.SharedBaseReady(pointer) {
				continue
			}
		}
		state := filepath.Join(profile, "state")
		if _, err := os.Stat(filepath.Join(profile, basePinnedFile)); err == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(state, ".agent-vm-base-version")); err == nil {
			continue
		}
		if entries, err := os.ReadDir(filepath.Join(state, "lima")); err == nil && hasVM(entries) {
			continue
		}
		if err := cage.WriteSharedBase(profile, source); err != nil {
			return changed, err
		}
		if err := inheritBaseGuestProfile(profile, source); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// hasVM reports a Lima home holding a virtual machine (not only its cache
// and configuration folders, whose names start with "_").
func hasVM(entries []os.DirEntry) bool {
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) > 0 && e.Name()[0] != '_' {
			return true
		}
	}
	return false
}
