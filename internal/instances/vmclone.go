package instances

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// ErrNoVM is returned when the source instance has no virtual machine yet.
var ErrNoVM = errors.New("源实例还没有虚拟机，无法复制；请先启动它完成初始化，或直接新建实例")

// CloneVM copies the stopped source profile's virtual machine into the empty
// destination profile. Lima makes the copy inside the source's home, with a
// new machine identity and no hostname of the source; the folder is then
// moved under the destination's name, as a profile move does.
//
// It sets CLAUDE_CAGE_CONFIG to the destination while it runs, so that the
// new identity follows the destination's guest profile, and Lima's home for
// the rest of the process: run it in a process that does nothing else.
func CloneVM(ctx context.Context, src, dst string) error {
	srcHome, err := cage.ProfileLimaHome(src, false)
	if err != nil {
		return err
	}
	dstHome, err := cage.ProfileLimaHome(dst, false)
	if err != nil {
		return err
	}
	srcName := cage.InstanceName(src, cage.EnvironmentDir(src))
	dstName := cage.InstanceName(dst, cage.EnvironmentDir(dst))
	if _, err = os.Stat(filepath.Join(srcHome, srcName, "lima.yaml")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNoVM
		}
		return err
	}
	if _, err = os.Lstat(filepath.Join(dstHome, dstName)); err == nil {
		return fmt.Errorf("目标实例已有虚拟机：%s", dstName)
	}
	if err := cage.ValidateLimaSocketPath(filepath.Join(dstHome, dstName)); err != nil {
		return err
	}
	cloneName, err := vmname.HomeLimit(srcHome, true).Temporary()
	if err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(srcHome, cloneName)); err == nil {
		return fmt.Errorf("源实例的存储里已有临时虚拟机 %s，已拒绝覆盖", cloneName)
	}
	previous, had := os.LookupEnv(cage.ConfigEnv)
	if err = os.Setenv(cage.ConfigEnv, filepath.Join(dst, "config.json")); err != nil {
		return err
	}
	defer func() {
		if had {
			os.Setenv(cage.ConfigEnv, previous)
		} else {
			os.Unsetenv(cage.ConfigEnv)
		}
	}()
	lima, err := vm.NewLima(srcHome, filepath.Join(src, "state"))
	if err != nil {
		return err
	}
	if err = lima.Clone(ctx, srcName, cloneName); err != nil {
		return fmt.Errorf("复制虚拟机失败：%w", err)
	}
	if err = vm.MoveOld(ctx, srcHome, dstHome, cloneName, dstName); err != nil {
		// The half-made copy sits in the source's home under its temporary name.
		_ = os.RemoveAll(filepath.Join(srcHome, cloneName))
		return fmt.Errorf("移动复制出的虚拟机失败：%w", err)
	}
	if err := inheritVMMarkers(filepath.Join(src, "state"), filepath.Join(dst, "state"), srcName, dstName); err != nil {
		return fmt.Errorf("复制虚拟机的版本记录失败：%w", err)
	}
	return nil
}

// inheritVMMarkers carries the immutable provenance of the copied disk to its
// new VM name. Lima's VM clone does not know about Cage's sidecar markers; a
// copy without them is mistaken for a legacy 0.1.0 VM and refuses to start.
func inheritVMMarkers(src, dst, oldName, newName string) error {
	from, to := state.Dir(src), state.Dir(dst)
	for _, kind := range []string{state.VersionOf, state.BuiltByOf, state.SSHFSOf, state.TermOf} {
		data, err := os.ReadFile(from.Marker(kind, oldName))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := to.Write(kind+newName, data); err != nil {
			return err
		}
	}
	return nil
}
