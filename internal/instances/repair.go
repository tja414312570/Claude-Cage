package instances

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// Reinitialize replaces a broken instance with a clean profile while keeping
// its stable identity: id, name, creation order and proxy binding. The caller
// is expected to start it again when the user wants the rebuilt environment.
func (m *Manager) Reinitialize(ctx context.Context, selector string, out, errOut io.Writer) (Instance, error) {
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	inst, err := m.resolveRegistered(selector)
	if err != nil {
		return Instance{}, err
	}
	if inst.ID == DefaultID {
		return Instance{}, errors.New("默认环境不能重新初始化；它会保留原来的磁盘、登录和项目")
	}
	unlock, err := m.lockInstanceForRepair(ctx, inst.ID)
	if err != nil {
		return Instance{}, err
	}
	defer unlock()
	if inst, err = m.instanceByID(inst.ID); err != nil {
		return Instance{}, err
	}
	if inst.Deleting {
		return inst, errors.New("这个实例正在删除，不能重新初始化")
	}
	listener, err := m.resolveProxy(inst.Proxy)
	if err != nil {
		return inst, fmt.Errorf("重新初始化需要保留当前代理，但该代理现在不可用：%w", err)
	}

	fmt.Fprintf(out, "正在停止实例“%s”…\n", inst.Name)
	state, stateErr := m.Controller.State(ctx, m.Profile(inst))
	if stateErr != nil || state.Running() {
		if stopErr := m.Controller.Stop(ctx, m.Profile(inst), out, errOut); stopErr != nil {
			return inst, fmt.Errorf("无法停止实例，未重新初始化：%w", stopErr)
		}
	} else if release, ok := m.Controller.(interface {
		Release(ctx context.Context, profile string) error
	}); ok {
		if err := release.Release(ctx, m.Profile(inst)); err != nil {
			return inst, fmt.Errorf("无法关闭实例工作台，未重新初始化：%w", err)
		}
	}

	if err := m.mutateRepairing(func(reg *registry) error {
		for i := range reg.Instances {
			if reg.Instances[i].ID != inst.ID {
				continue
			}
			if reg.Instances[i].Deleting {
				return errors.New("这个实例正在删除，不能重新初始化")
			}
			reg.Instances[i].Reinitializing = true
			inst = reg.Instances[i]
			return nil
		}
		return ErrNotFound
	}); err != nil {
		return inst, err
	}

	profile := m.Profile(inst)
	backup, err := m.moveProfileAside(profile, inst.ID)
	if err != nil {
		_ = m.clearReinitializing(inst.ID)
		return inst, fmt.Errorf("无法保存旧实例用于恢复，未重新初始化：%w", err)
	}
	restore := func(cause error) (Instance, error) {
		_ = os.RemoveAll(profile)
		if backup != "" {
			if err := os.Rename(backup, profile); err != nil {
				return inst, fmt.Errorf("%w；旧实例保存在 %s，自动恢复失败：%v", cause, backup, err)
			}
		}
		if err := m.clearReinitializing(inst.ID); err != nil {
			return inst, fmt.Errorf("%w；清理重新初始化标记失败：%v", cause, err)
		}
		return inst, cause
	}

	reg, err := m.loadRegistry()
	if err != nil {
		return restore(err)
	}
	if err := m.initProfileFrom(inst, &reg, listener, ""); err != nil {
		return restore(fmt.Errorf("重建实例失败：%w", err))
	}
	var repaired Instance
	if err := m.mutateRepairing(func(next *registry) error {
		for i := range next.Instances {
			if next.Instances[i].ID != inst.ID {
				continue
			}
			next.Instances[i].Reinitializing = false
			next.Instances[i].Cloning = false
			next.Instances[i].ClonedFrom = ""
			repaired = next.Instances[i]
			return nil
		}
		return ErrNotFound
	}); err != nil {
		return restore(fmt.Errorf("保存重新初始化结果失败：%w", err))
	}

	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	_ = removeProfileTransfer(cage.DefaultEnvironmentDir(profile), inst.ID)
	fmt.Fprintf(out, "实例“%s”已重新初始化；保留代理“%s”。启动后将使用当前基础环境。\n", repaired.Name, listener.Name)
	return repaired, nil
}

func (m *Manager) resolveRegistered(selector string) (Instance, error) {
	reg, err := m.loadRegistry()
	if err != nil {
		return Instance{}, err
	}
	return reg.find(selector)
}

func (m *Manager) lockInstanceForRepair(ctx context.Context, id string) (func(), error) {
	lock := filepath.Join(m.Root, "locks", id+".lock")
	if err := archiveMalformedLock(lock); err != nil {
		return nil, fmt.Errorf("无法修复实例锁：%w", err)
	}
	return m.lockInstances(ctx, lifecycleWait, id)
}

func (m *Manager) mutateRepairing(fn func(*registry) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := host.EnsurePrivateDir(m.Root); err != nil {
		return err
	}
	lock := filepath.Join(m.Root, lockFile)
	if err := archiveMalformedLock(lock); err != nil {
		return fmt.Errorf("无法修复实例清单锁：%w", err)
	}
	unlock, err := acquireFileLock(lock)
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := m.loadRegistry()
	if err != nil {
		return err
	}
	if err = fn(&reg); err != nil {
		return err
	}
	return m.saveRegistry(reg)
}

// archiveMalformedLock moves a non-file occupying a lock path aside. A
// regular file continues to be used as an OS advisory lock and is never
// removed merely because another live process holds it.
func archiveMalformedLock(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return nil
	}
	dst := filepath.Join(filepath.Dir(path), fmt.Sprintf(".invalid-%s-%s", filepath.Base(path), time.Now().UTC().Format("20060102-150405.000000000")))
	return os.Rename(path, dst)
}

func (m *Manager) clearReinitializing(id string) error {
	return m.mutateRepairing(func(reg *registry) error {
		for i := range reg.Instances {
			if reg.Instances[i].ID == id {
				reg.Instances[i].Reinitializing = false
				return nil
			}
		}
		return ErrNotFound
	})
}

func (m *Manager) moveProfileAside(profile, id string) (string, error) {
	if filepath.Base(profile) != id {
		return "", errors.New("实例目录与编号不符，已拒绝重新初始化")
	}
	if _, err := os.Lstat(profile); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	root := filepath.Join(m.Root, "reinitialize-recovery")
	if err := host.EnsurePrivateDir(root); err != nil {
		return "", err
	}
	dst := filepath.Join(root, id+"-"+time.Now().UTC().Format("20060102-150405.000000000"))
	if err := os.Rename(profile, dst); err != nil {
		return "", err
	}
	return dst, nil
}
