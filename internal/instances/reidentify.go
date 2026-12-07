package instances

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/lima-vm/lima/v2/pkg/guestidentity"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// ReidentifyVM gives an imported, stopped VM a fresh Lima guest identity.
// This is the same identity boundary a normal clone crosses: host name and
// machine identity values come from the destination profile, while the
// imported disk remains intact.
func (m *Manager) ReidentifyVM(ctx context.Context, selector string) error {
	if m.Reidentifier != nil {
		return m.Reidentifier(ctx, selector)
	}
	inst, unlock, err := m.lockedInstance(ctx, selector, changeWait, false)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.requireStopped(ctx, inst); err != nil {
		return err
	}
	return m.reidentifyVM(ctx, inst)
}

func (m *Manager) reidentifyVM(ctx context.Context, inst Instance) error {
	if m.Reidentifier != nil {
		return m.Reidentifier(ctx, inst.ID)
	}
	profile := m.Profile(inst)
	home, err := cage.ProfileLimaHome(profile, false)
	if err != nil {
		return err
	}
	name := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	if _, err := os.Stat(filepath.Join(home, name, "lima.yaml")); err != nil {
		return errors.New("导入内容中没有可用的虚拟机")
	}
	identity, err := guestidentity.New()
	if err != nil {
		return err
	}
	if profileRecord, loadErr := guestprofile.Load(profile); loadErr == nil && profileRecord != nil && profileRecord.Hostname != "" {
		identity.Hostname = profileRecord.Hostname
	}
	if err := vm.RotateIdentityIn(ctx, home, name, identity); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(home, name, "cage-running.json"))
	return nil
}
