package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// errSharedBaseMissing: the profile copies its environment from the shared
// base template, which is not built yet.
var errSharedBaseMissing = errors.New("全局基础环境尚未准备好，请先在全局管理中完成初始化")

// sharedBase is the base profile this Cage profile copies its environment
// from (cage.SharedBaseEnv), or "" when it uses its own base template.
func (s *start) sharedBase() string {
	if s.cageProfile == "" {
		return ""
	}
	return os.Getenv(cage.SharedBaseEnv)
}

// sharedBaseReady checks the shared base before a new environment needs it.
func (s *start) sharedBaseReady(base string) error {
	if !cage.SharedBaseReady(base) {
		return errSharedBaseMissing
	}
	return nil
}

// cloneSharedBase copies the shared base template into this profile's Lima
// home as the VM s.name: Lima copies it inside the base's home, with a new
// machine identity, and the copy then moves here, as a profile move does.
// The base's lock is held throughout, so that a rebuild never swaps the base
// while it is copied, and its markers are read under it.
func (s *start) cloneSharedBase(base string) (baseMarkers, error) {
	var m baseMarkers
	if err := s.sharedBaseReady(base); err != nil {
		return m, err
	}
	baseState := state.Dir(cage.SharedBaseState(base))
	baseHome, err := cage.SharedBaseHome(base)
	if err != nil {
		return m, err
	}
	unlock, err := s.lockVMIn(s.ctx, baseState, vmname.Template)
	if err != nil {
		return m, err
	}
	defer unlock()
	here := LimaHome(s.state)
	if _, err := os.Lstat(filepath.Join(baseHome, s.name)); err == nil {
		// A copy an interrupted run left in the base's home.
		if err := host.RemoveAllWritable(filepath.Join(baseHome, s.name)); err != nil {
			return m, err
		}
	}
	if err := cage.ValidateLimaSocketPath(filepath.Join(here, s.name)); err != nil {
		return m, err
	}
	cloneName, err := vmname.HomeLimit(baseHome, true).Temporary()
	if err != nil {
		return m, err
	}
	if _, err := os.Lstat(filepath.Join(baseHome, cloneName)); err == nil {
		return m, errors.New("基础环境里的临时克隆名已被占用，请稍后重试")
	}
	lima, err := vm.NewLima(baseHome, string(baseState))
	if err != nil {
		return m, err
	}
	cloneErr := lima.Clone(s.ctx, vmname.Template, cloneName)
	// Lima's packages follow the process's LIMA_HOME: back to this profile's.
	if _, err := vm.NewLima(here, string(s.state)); err != nil && cloneErr == nil {
		cloneErr = err
	}
	if cloneErr != nil {
		_ = host.RemoveAllWritable(filepath.Join(baseHome, cloneName))
		return m, cloneErr
	}
	// The base never runs: a copied running record would hold every change.
	_ = os.Remove(filepath.Join(baseHome, cloneName, "cage-running.json"))
	if err := vm.MoveOld(s.ctx, baseHome, here, cloneName, s.name); err != nil {
		_ = host.RemoveAllWritable(filepath.Join(baseHome, cloneName))
		return m, err
	}
	m.builtBy, _ = os.ReadFile(baseState.Path(state.BaseBuiltBy))
	m.version, _ = os.ReadFile(baseState.Path(state.BaseVersion))
	return m, nil
}
