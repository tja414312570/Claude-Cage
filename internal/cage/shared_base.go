package cage

// A profile managed by global management takes its environment from the one
// base template of the computer instead of building its own: the base holds
// the system and the preinstalled software, built once. Each environment is
// still its own copy of it, with its own identity.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// SharedBaseEnv names, for the commands an environment runs, the profile
// whose base template it is copied from.
const SharedBaseEnv = "CAGE_SHARED_BASE"

// BasePointerFile, in a profile, names the base profile it uses.
const BasePointerFile = "base-path.json"

// baseVersionMarker is written last by a finished build: the base can be
// copied (state.BaseVersion).
const baseVersionMarker = ".agent-vm-base-version"

// SharedBase is the base profile this profile's environment is copied from,
// when it uses the shared one.
func SharedBase(profile string) (string, bool, error) {
	data, err := os.ReadFile(filepath.Join(profile, BasePointerFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var pointer struct {
		Path string `json:"path"`
	}
	if len(data) > 4096 || json.Unmarshal(data, &pointer) != nil || !filepath.IsAbs(pointer.Path) || filepath.Clean(pointer.Path) != pointer.Path || filepath.Clean(pointer.Path) == filepath.Clean(profile) {
		return "", false, errors.New("共享基础环境的位置记录无效；现有文件未修改")
	}
	return pointer.Path, true, nil
}

// WriteSharedBase makes profile take its environment from base.
func WriteSharedBase(profile, base string) error {
	if !filepath.IsAbs(base) || filepath.Clean(base) != base || filepath.Clean(base) == filepath.Clean(profile) {
		return errors.New("共享基础环境的位置无效")
	}
	data, err := json.Marshal(map[string]string{"path": base})
	if err != nil {
		return err
	}
	if err := host.EnsurePrivateDir(profile); err != nil {
		return err
	}
	tmp := filepath.Join(profile, BasePointerFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(profile, BasePointerFile))
}

// SharedBaseState and SharedBaseHome are the state folder and Lima home of a
// base profile.
func SharedBaseState(base string) string { return filepath.Join(base, "state") }

func SharedBaseHome(base string) (string, error) { return ProfileLimaHome(base, false) }

// SharedBaseReady reports whether the base template of a base profile is
// built and can be copied.
func SharedBaseReady(base string) bool {
	if info, err := os.Stat(filepath.Join(SharedBaseState(base), baseVersionMarker)); err != nil || !info.Mode().IsRegular() {
		return false
	}
	home, err := SharedBaseHome(base)
	if err != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(home, vmname.Template, "lima.yaml"))
	return err == nil && info.Mode().IsRegular()
}
