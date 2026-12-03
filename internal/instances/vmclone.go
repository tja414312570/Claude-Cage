package instances

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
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
	if _, err = os.Lstat(filepath.Join(srcHome, dstName)); err == nil {
		return fmt.Errorf("源实例的存储里已有同名虚拟机 %s，已拒绝覆盖", dstName)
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
	if err = lima.Clone(ctx, srcName, dstName); err != nil {
		return fmt.Errorf("复制虚拟机失败：%w", err)
	}
	if err = vm.MoveOld(ctx, srcHome, dstHome, dstName, dstName); err != nil {
		// The half-made copy sits in the source's home under the new name.
		_ = os.RemoveAll(filepath.Join(srcHome, dstName))
		return fmt.Errorf("移动复制出的虚拟机失败：%w", err)
	}
	return nil
}
