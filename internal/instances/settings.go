package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

type SettingsSpec struct {
	Features  *cage.InstanceFeatures   `json:"features,omitempty"`
	Resources *cage.ResourceAllocation `json:"resources,omitempty"`
}

type SettingsPatch struct {
	SettingsSpec
	Name     *string `json:"name,omitempty"`
	Proxy    *string `json:"proxy,omitempty"`
	DNSURL   *string `json:"dns_url,omitempty"`
	Revision *uint64 `json:"revision,omitempty"`
}

var ErrSettingsChanged = errors.New("实例设置已变化，请重新读取后再保存")

func (spec SettingsSpec) normalized() (SettingsSpec, error) {
	if spec.Features != nil {
		features := *spec.Features
		features.ApplyDefaults()
		if err := features.Validate(); err != nil {
			return spec, err
		}
		spec.Features = &features
	}
	if spec.Resources != nil {
		allocation := *spec.Resources
		if _, _, err := allocation.Limits(cage.HostMemory{}); err != nil {
			return spec, err
		}
		if allocation.Automatic {
			allocation.MemoryGiB, allocation.CPUs = 0, 0
		} else if allocation.DiskGiB != 0 && (allocation.DiskGiB < cage.MinDiskGiB || allocation.DiskGiB > cage.MaxDiskCapGiB) {
			return spec, fmt.Errorf("硬盘上限须为 %d–%d GiB", cage.MinDiskGiB, cage.MaxDiskCapGiB)
		}
		spec.Resources = &allocation
	}
	return spec, nil
}

func writeSetting(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return managedproxy.Write(path, append(data, '\n'))
}

func (spec SettingsSpec) write(config string) error {
	if spec.Features != nil {
		if err := writeSetting(cage.InstanceFeaturesPath(config), spec.Features); err != nil {
			return err
		}
	}
	if spec.Resources != nil {
		return writeSetting(cage.ResourceAllocationPath(config), spec.Resources)
	}
	return nil
}

type settingsJournal struct {
	Revision uint64   `json:"revision"`
	Old      [][]byte `json:"old"`
}

func (m *Manager) settingPaths(inst Instance) []string {
	config := m.ConfigPath(inst)
	return []string{config, filepath.Join(managedproxy.Dir(m.Profile(inst)), "binding.json"),
		cage.InstanceFeaturesPath(config), cage.ResourceAllocationPath(config)}
}

func (m *Manager) settingsJournalPath(inst Instance) string {
	return filepath.Join(m.Profile(inst), "settings-write.json")
}

// recoverSettings is run with the instance's operation lock held. Registry
// revision is the commit point for the files that older controllers read.
func (m *Manager) recoverSettings(inst Instance) error {
	path := m.settingsJournalPath(inst)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	paths := m.settingPaths(inst)
	var pending settingsJournal
	if json.Unmarshal(data, &pending) != nil || len(pending.Old) != len(paths) || pending.Revision == 0 {
		return errors.New("实例设置恢复记录损坏")
	}
	if inst.SettingsRevision < pending.Revision {
		for i, file := range paths {
			if pending.Old[i] == nil {
				if err = os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			} else if err = managedproxy.Write(file, pending.Old[i]); err != nil {
				return err
			}
		}
	}
	return os.Remove(path)
}

// UpdateSettings validates the whole request before publishing any changes,
// serializes it against lifecycle operations, and journals file changes.
func (m *Manager) UpdateSettings(ctx context.Context, selector string, in SettingsPatch) (Instance, State, error) {
	spec, err := in.SettingsSpec.normalized()
	if err != nil {
		return Instance{}, State{}, err
	}
	inst, unlock, err := m.lockedInstance(ctx, selector, changeWait, false)
	if err != nil {
		return inst, State{}, err
	}
	defer unlock()
	if in.Revision != nil && *in.Revision != inst.SettingsRevision {
		return inst, State{}, ErrSettingsChanged
	}
	state, err := m.Controller.State(ctx, m.Profile(inst))
	if err != nil {
		return inst, state, err
	}
	name := inst.Name
	if in.Name != nil {
		if name, err = validName(*in.Name); err != nil {
			return inst, state, err
		}
	}
	proxy := ""
	if in.Proxy != nil && strings.TrimSpace(*in.Proxy) != "" && *in.Proxy != inst.Proxy {
		if state.Running() {
			return inst, state, errors.New("请先停止实例，再更换代理")
		}
		proxy = *in.Proxy
	}
	if spec.Features != nil {
		current, err := cage.LoadInstanceFeatures(m.ConfigPath(inst))
		if err != nil {
			return inst, state, err
		}
		if current == *spec.Features {
			spec.Features = nil
		}
	}
	if spec.Resources != nil {
		current, err := cage.LoadResourceAllocation(m.ConfigPath(inst))
		if err != nil {
			return inst, state, err
		}
		if current == *spec.Resources {
			spec.Resources = nil
		}
	}
	var dns *cage.Config
	if in.DNSURL != nil {
		current, err := cage.Load(m.ConfigPath(inst))
		if err != nil {
			return inst, state, err
		}
		if url := strings.TrimSpace(*in.DNSURL); url != current.DNSURL {
			current.DNSURL = url
			if err := current.Validate(); err != nil {
				return inst, state, err
			}
			dns = &current
		}
	}
	runtimeChanged := spec.Features != nil || spec.Resources != nil || dns != nil
	if !runtimeChanged && name == inst.Name && proxy == "" {
		return inst, state, nil
	}
	listener, bindErr := m.resolveProxy(proxy)
	if proxy != "" && bindErr != nil {
		return inst, state, bindErr
	}
	next := inst
	wroteJournal := false
	err = m.mutate(func(reg *registry) error {
		for i, current := range reg.Instances {
			if current.ID != inst.ID {
				continue
			}
			if current.SettingsRevision != inst.SettingsRevision || current.Name != inst.Name || current.Proxy != inst.Proxy {
				return ErrSettingsChanged
			}
			if reg.nameTaken(name, inst.ID) {
				return fmt.Errorf("已有名为“%s”的实例", name)
			}
			files := m.settingPaths(inst)
			pending := settingsJournal{Revision: inst.SettingsRevision + 1, Old: make([][]byte, len(files))}
			if runtimeChanged || proxy != "" {
				for j, path := range files {
					raw, readErr := os.ReadFile(path)
					if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
						return readErr
					}
					pending.Old[j] = raw
				}
				if err := writeSetting(m.settingsJournalPath(inst), pending); err != nil {
					return err
				}
				wroteJournal = true
			}
			next = current
			next.Name, next.SettingsRevision = name, pending.Revision
			if dns != nil {
				if err := writeSetting(m.ConfigPath(inst), dns); err != nil {
					return err
				}
			}
			if proxy != "" {
				if err := m.bindTo(m.Profile(inst), m.ConfigPath(inst), listener); err != nil {
					return err
				}
				next.Proxy = listener.ID
			}
			if runtimeChanged {
				if err := spec.write(m.ConfigPath(inst)); err != nil {
					return err
				}
				next.RuntimeRevision = next.SettingsRevision
			}
			reg.Instances[i] = next
			return nil
		}
		return ErrNotFound
	})
	if err != nil {
		if wroteJournal {
			err = errors.Join(err, m.recoverSettings(inst))
		}
		return inst, state, err
	}
	if wroteJournal {
		// The registry already committed. If removing the journal fails,
		// recovery will safely discard it against the committed revision.
		_ = m.recoverSettings(next)
	}
	return next, state, nil
}
