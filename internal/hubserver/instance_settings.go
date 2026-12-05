package hubserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

const settingsLeaseLife = 30 * time.Second

type settingsLeaseRecord struct {
	Instance  string    `json:"instance"`
	Session   string    `json:"session"`
	Dirty     bool      `json:"dirty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type instanceSettingsReply struct {
	Instance       map[string]any          `json:"instance"`
	Features       cage.InstanceFeatures   `json:"features"`
	Resources      cage.ResourceAllocation `json:"resources"`
	Limits         map[string]any          `json:"limits"`
	RestartPending bool                    `json:"restart_pending"`
	Memory         any                     `json:"memory,omitempty"`
}

type instanceSettingsInput struct {
	Name      *string                  `json:"name,omitempty"`
	Proxy     *string                  `json:"proxy,omitempty"`
	Features  *cage.InstanceFeatures   `json:"features,omitempty"`
	Resources *cage.ResourceAllocation `json:"resources,omitempty"`
}

func (s *Server) instanceSettingsGet(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	profile := s.Instances.Profile(inst)
	features, err := cage.LoadInstanceFeatures(s.Instances.ConfigPath(inst))
	if err != nil {
		requestError(w, err)
		return
	}
	allocation, err := cage.LoadResourceAllocation(s.Instances.ConfigPath(inst))
	if err != nil {
		requestError(w, err)
		return
	}
	maxMemory, maxCPUs := cage.ResourceLimits()
	state, _ := workbench.ProfileState(profile)
	memory := s.instanceMemoryObservation(profile, state.VM)
	displayAllocation := allocation
	if allocation.Automatic {
		if memoryGiB, cpus, limitErr := allocation.Limits(host.WindowsAvailableMemory()); limitErr == nil {
			displayAllocation.MemoryGiB, displayAllocation.CPUs = memoryGiB, cpus
		}
		if observation, ok := memory.(cage.ResourceStatus); ok && observation.Maximum > 0 {
			displayAllocation.MemoryGiB = int((observation.Maximum + (1 << 30) - 1) >> 30)
			if observation.CPUs > 0 {
				displayAllocation.CPUs = observation.CPUs
			}
		}
	}
	var diskBytes int64
	if info, usageErr := cage.DiskImageUsage(instanceSettingsDir(profile)); usageErr == nil {
		diskBytes = info.HostAllocatedBytes
		if diskBytes == 0 {
			diskBytes = info.VirtualBytes
		}
	}
	reply := instanceSettingsReply{
		Instance: map[string]any{
			"id": inst.ID, "name": inst.Name, "proxy": inst.Proxy,
			"service": state.Service, "vm": state.VM, "disk_bytes": diskBytes,
		},
		Features: features, Resources: displayAllocation,
		Limits: map[string]any{
			"min_memory_gib": cage.MinMemoryGiB, "max_memory_gib": maxMemory,
			"max_cpus": maxCPUs, "max_renderer_limit": cage.MaxRendererLimit,
		},
		RestartPending: false,
		Memory:         memory,
	}
	jsonReply(w, reply)
}

// instanceCreateDefaults supplies the create-configuration dialog before an
// instance exists, so it has the same limits and feature defaults as the
// per-instance settings page.
func (s *Server) instanceCreateDefaults(w http.ResponseWriter, r *http.Request) {
	maxMemory, maxCPUs := cage.ResourceLimits()
	minDisk, maxDisk := cage.DiskBounds(s.Root, 0, 0)
	jsonReply(w, map[string]any{
		"automatic":      true,
		"memory_gib":     cage.AutomaticMemoryGiB(maxMemory, host.WindowsAvailableMemory()),
		"min_memory_gib": cage.MinMemoryGiB,
		"max_memory_gib": maxMemory,
		"cpus":           maxCPUs,
		"max_cpus":       maxCPUs,
		"disk_gib":       cage.DefaultDiskGiB,
		"min_disk_gib":   minDisk,
		"max_disk_gib":   maxDisk,
		"features":       cage.DefaultInstanceFeatures(),
	})
}

func (s *Server) instanceSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	var in instanceSettingsInput
	if !readJSON(w, r, &in, 1<<20) {
		return
	}
	profile := s.Instances.Profile(inst)
	configPath := s.Instances.ConfigPath(inst)
	state, _ := workbench.ProfileState(profile)
	restartNeeded := false
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			requestError(w, errors.New("实例名称不能为空"))
			return
		}
		if name != inst.Name {
			if _, err = s.Instances.Rename(inst.ID, name); err != nil {
				requestError(w, err)
				return
			}
		}
	}
	if in.Proxy != nil && strings.TrimSpace(*in.Proxy) != "" && *in.Proxy != inst.Proxy {
		if state.VM {
			requestError(w, errors.New("请先停止实例，再更换代理"))
			return
		}
		if _, err = s.Instances.SetProxy(r.Context(), inst.ID, *in.Proxy); err != nil {
			requestError(w, err)
			return
		}
	}
	if in.Features != nil {
		features := *in.Features
		features.ApplyDefaults()
		if err = features.Validate(); err != nil {
			requestError(w, err)
			return
		}
		current, loadErr := cage.LoadInstanceFeatures(configPath)
		if loadErr != nil {
			requestError(w, loadErr)
			return
		}
		restartNeeded = restartNeeded || current != features
		if err = writeJSONPrivate(cage.InstanceFeaturesPath(configPath), features); err != nil {
			requestError(w, err)
			return
		}
	}
	if in.Resources != nil {
		allocation := *in.Resources
		if _, _, err = allocation.Limits(0); err != nil {
			requestError(w, err)
			return
		}
		if allocation.Automatic {
			// Automatic allocations are resolved at start time. Keep the
			// stored file free of stale effective numbers.
			allocation.MemoryGiB, allocation.CPUs = 0, 0
		}
		if _, maxCPUs := cage.ResourceLimits(); !allocation.Automatic && allocation.CPUs > maxCPUs {
			requestError(w, fmt.Errorf("CPU 须为 1–%d 个逻辑核心", maxCPUs))
			return
		}
		current, loadErr := cage.LoadResourceAllocation(configPath)
		if loadErr != nil {
			requestError(w, loadErr)
			return
		}
		restartNeeded = restartNeeded || current != allocation
		if err = writeJSONPrivate(cage.ResourceAllocationPath(configPath), allocation); err != nil {
			requestError(w, err)
			return
		}
	}
	jsonReply(w, map[string]any{
		"ok":              true,
		"restart_pending": state.VM && restartNeeded,
	})
}

func (s *Server) instanceMemoryObservation(profile string, running bool) any {
	if !running || containerenv.Configured(profile) {
		return nil
	}
	instanceDir := instanceSettingsDir(profile)
	status, err := cage.ReadResourceStatus(instanceDir)
	if err != nil {
		return nil
	}
	return status
}

func instanceSettingsDir(profile string) string {
	return filepath.Join(profile, "state", "lima", cage.InstanceName(profile, cage.EnvironmentDir(profile)))
}

func (s *Server) settingsLeaseGet(w http.ResponseWriter, r *http.Request) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	lease := s.currentSettingsLease()
	if lease == nil {
		jsonReply(w, map[string]any{"holder": nil})
		return
	}
	jsonReply(w, map[string]any{"holder": lease})
}

func (s *Server) settingsLeaseUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Instance string `json:"instance"`
		Session  string `json:"session"`
		Dirty    bool   `json:"dirty"`
		Force    bool   `json:"force,omitempty"`
	}
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	if strings.TrimSpace(in.Session) == "" {
		requestError(w, errors.New("设置会话标识不能为空"))
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	lease := s.currentSettingsLease()
	if lease != nil && lease.Session != in.Session && !in.Force {
		if lease.Dirty {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"holder": lease, "code": "settings_locked"})
			return
		}
		// An untouched settings window does not block another instance. The
		// previous window learns it lost the lease on its next heartbeat.
		s.settingsLease = nil
		lease = nil
	}
	if strings.TrimSpace(in.Instance) == "" {
		s.settingsLease = nil
		jsonReply(w, map[string]any{"ok": true})
		return
	}
	inst, err := s.Instances.Resolve(in.Instance)
	if err != nil {
		requestError(w, err)
		return
	}
	s.settingsLease = &settingsLeaseRecord{
		Instance: inst.ID, Session: in.Session, Dirty: in.Dirty, UpdatedAt: time.Now(),
	}
	jsonReply(w, map[string]any{"ok": true, "holder": s.settingsLease})
}

func (s *Server) currentSettingsLease() *settingsLeaseRecord {
	if s.settingsLease != nil && time.Since(s.settingsLease.UpdatedAt) > settingsLeaseLife {
		s.settingsLease = nil
	}
	return s.settingsLease
}

func (s *Server) settingsWindowOpen(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	if err = LaunchSettingsShell(s.Root, inst.ID, inst.Name); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true})
}

func writeJSONPrivate(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
