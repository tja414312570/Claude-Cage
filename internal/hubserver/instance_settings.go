package hubserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"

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
	instances.SettingsPatch
	Session string `json:"session,omitempty"`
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
		if memoryGiB, cpus, limitErr := allocation.Limits(cage.SampleHostMemory()); limitErr == nil {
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
			"id": inst.ID, "name": inst.Name, "proxy": inst.Proxy, "settings_revision": inst.SettingsRevision,
			"service": state.Service, "vm": state.VM, "disk_bytes": diskBytes,
		},
		Features: features, Resources: displayAllocation,
		Limits: map[string]any{
			"min_memory_gib": cage.MinMemoryGiB, "max_memory_gib": maxMemory,
			"max_cpus": maxCPUs, "max_renderer_limit": cage.MaxRendererLimit,
		},
		RestartPending: state.VM && inst.RuntimeRevision > inst.AppliedRevision,
		Memory:         memory,
	}
	jsonReply(w, reply)
}

// instanceCreateDefaults supplies the create-configuration dialog before an
// instance exists, so it has the same limits and feature defaults as the
// per-instance settings page.
func (s *Server) instanceCreateDefaults(w http.ResponseWriter, r *http.Request) {
	settings := s.loadHubSettings()
	maxMemory, maxCPUs := cage.ResourceLimits()
	minDisk, maxDisk := cage.DiskBounds(s.Root, 0, 0)
	automatic := true
	memGiB := cage.AutomaticMemoryGiB(maxMemory, cage.SampleHostMemory())
	cpus := maxCPUs
	if settings.DefaultMemoryGiB >= cage.MinMemoryGiB && settings.DefaultMemoryGiB <= maxMemory {
		memGiB = settings.DefaultMemoryGiB
		automatic = false
	}
	if settings.DefaultCPUs >= 1 && settings.DefaultCPUs <= maxCPUs {
		cpus = settings.DefaultCPUs
		automatic = false
	}
	diskGiB := min(max(cage.DefaultDiskGiB, minDisk), maxDisk)
	if settings.DefaultDiskGiB >= minDisk && settings.DefaultDiskGiB <= maxDisk {
		diskGiB = settings.DefaultDiskGiB
	}
	jsonReply(w, map[string]any{
		"automatic":      automatic,
		"memory_gib":     memGiB,
		"min_memory_gib": cage.MinMemoryGiB,
		"max_memory_gib": maxMemory,
		"cpus":           cpus,
		"max_cpus":       maxCPUs,
		"disk_gib":       diskGiB,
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
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	lease := s.currentSettingsLease()
	if (in.Session != "" && (lease == nil || lease.Session != in.Session || lease.Instance != inst.ID)) ||
		(in.Session == "" && lease != nil && lease.Instance == inst.ID && lease.Dirty) {
		w.WriteHeader(http.StatusConflict)
		jsonReply(w, map[string]any{"holder": lease, "code": "settings_locked"})
		return
	}
	updated, state, err := s.Instances.UpdateSettings(r.Context(), inst.ID, in.SettingsPatch)
	if errors.Is(err, instances.ErrSettingsChanged) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{
		"ok": true, "settings_revision": updated.SettingsRevision,
		"restart_pending": state.VM && updated.RuntimeRevision > updated.AppliedRevision,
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
	var in struct {
		ClientMode string `json:"client_mode,omitempty"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !readJSON(w, r, &in, 4<<10) {
			return
		}
	}
	_, desktopShellAvailable := DesktopShellPath()
	if strings.EqualFold(strings.TrimSpace(in.ClientMode), "browser") || !desktopShellAvailable {
		jsonReply(w, map[string]any{
			"ok":      true,
			"desktop": false,
			"url":     "/#instance-settings/" + url.PathEscape(inst.ID),
		})
		return
	}
	if err = LaunchSettingsShell(s.Root, inst.ID, inst.Name); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "desktop": true})
}
