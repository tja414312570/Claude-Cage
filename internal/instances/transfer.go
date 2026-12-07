package instances

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// WithStopped holds the same lifecycle lock through a cold snapshot/export.
func (m *Manager) WithStopped(ctx context.Context, selector string, work func(Instance) error) error {
	inst, unlock, err := m.lockedInstance(ctx, selector, changeWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.requireStopped(ctx, inst); err != nil {
		return err
	}
	return work(inst)
}

// PrepareImport reserves a unique private profile under its final ID but
// keeps it outside the registry until the caller verifies the entire archive.
func (m *Manager) PrepareImport(name, proxy string) (Instance, error) {
	return m.prepareProfile(name, proxy, false, "", false, "")
}

func (m *Manager) AbortImport(inst Instance) error {
	if !validID(inst.ID) {
		return errors.New("导入实例编号无效")
	}
	if _, err := m.instanceByID(inst.ID); !errors.Is(err, ErrNotFound) {
		return errors.New("已登记的实例不能按未完成导入清理")
	}
	if _, err := os.Stat(filepath.Join(m.Profile(inst), "import-staging.json")); err != nil {
		return err
	}
	return removeProfile(m.Profile(inst), inst.ID)
}

func (m *Manager) CommitImport(ctx context.Context, inst Instance, group string, tags []string) error {
	if !validID(inst.ID) {
		return errors.New("导入实例编号无效")
	}
	path := filepath.Join(m.Profile(inst), "import-staging.json")
	if _, err := os.Stat(path); err != nil {
		return err
	}
	var err error
	if inst.Group, err = cleanGroup(group); err != nil {
		return err
	}
	if inst.Tags, err = cleanTags(tags); err != nil {
		return err
	}
	features, err := cage.LoadInstanceFeatures(m.ConfigPath(inst))
	if err != nil {
		return err
	}
	resources, err := cage.LoadResourceAllocation(m.ConfigPath(inst))
	if err != nil {
		return err
	}
	if _, err := (SettingsSpec{Features: &features, Resources: &resources}).normalized(); err != nil {
		return err
	}
	if err := m.reidentifyVM(ctx, inst); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.mutate(func(reg *registry) error {
		if reg.nameTaken(inst.Name, "") {
			return errors.New("导入期间已创建同名实例，请选择不同名称")
		}
		for _, existing := range reg.Instances {
			if existing.ID == inst.ID {
				return errors.New("导入实例编号已被登记")
			}
		}
		reg.Instances = append(reg.Instances, inst)
		return nil
	}); err != nil {
		return err
	}
	_ = os.Remove(path)
	return nil
}
