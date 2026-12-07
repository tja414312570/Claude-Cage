package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

const hubSettingsFile = "settings.json"

// HubSettings persists Hub UI appearance, global resource defaults, and service
// startup preferences under <root>/hub/settings.json.
type HubSettings struct {
	Theme            string `json:"theme,omitempty"`
	DefaultMemoryGiB int    `json:"default_memory_gib,omitempty"`
	DefaultCPUs      int    `json:"default_cpus,omitempty"`
	DefaultDiskGiB   int    `json:"default_disk_gib,omitempty"`
	MCPPort          int    `json:"mcp_port,omitempty"`
	MCPAutoStart     bool   `json:"mcp_auto_start,omitempty"`
	ProxyAutoStart   *bool  `json:"proxy_auto_start,omitempty"`
}

// hubSettingsPatch represents partial updates submitted to PUT /api/hub/settings.
type hubSettingsPatch struct {
	Theme            *string `json:"theme,omitempty"`
	DefaultMemoryGiB *int    `json:"default_memory_gib,omitempty"`
	DefaultCPUs      *int    `json:"default_cpus,omitempty"`
	DefaultDiskGiB   *int    `json:"default_disk_gib,omitempty"`
	MCPPort          *int    `json:"mcp_port,omitempty"`
	MCPAutoStart     *bool   `json:"mcp_auto_start,omitempty"`
	ProxyAutoStart   *bool   `json:"proxy_auto_start,omitempty"`
}

func (s *Server) hubSettingsPath() string {
	return filepath.Join(Dir(s.Root), hubSettingsFile)
}

func defaultHubSettings() HubSettings {
	proxyAuto := true
	return HubSettings{
		Theme:          "system",
		ProxyAutoStart: &proxyAuto,
	}
}

func normalizeHubSettings(in HubSettings) HubSettings {
	out := in
	if out.Theme != "system" && out.Theme != "light" && out.Theme != "dark" {
		out.Theme = "system"
	}
	if out.ProxyAutoStart == nil {
		proxyAuto := true
		out.ProxyAutoStart = &proxyAuto
	}
	return out
}

func (s *Server) loadHubSettings() HubSettings {
	s.hubSettingsMu.Lock()
	defer s.hubSettingsMu.Unlock()
	return s.loadHubSettingsLocked()
}

func (s *Server) loadHubSettingsLocked() HubSettings {
	out := defaultHubSettings()
	raw, err := os.ReadFile(s.hubSettingsPath())
	if err != nil {
		return out
	}
	var loaded HubSettings
	if json.Unmarshal(raw, &loaded) != nil {
		return out
	}
	return normalizeHubSettings(loaded)
}

func (s *Server) saveHubSettings(in HubSettings) (HubSettings, error) {
	if in.Theme == "" {
		in.Theme = "system"
	}
	if in.Theme != "system" && in.Theme != "light" && in.Theme != "dark" {
		return HubSettings{}, errors.New("主题模式无效，必须是 system、light 或 dark")
	}
	maxMemory, maxCPUs := cage.ResourceLimits()
	if in.DefaultMemoryGiB != 0 && (in.DefaultMemoryGiB < cage.MinMemoryGiB || in.DefaultMemoryGiB > maxMemory) {
		return HubSettings{}, fmt.Errorf("默认内存须为 %d–%d GiB，或设为 0（自动）", cage.MinMemoryGiB, maxMemory)
	}
	if in.DefaultCPUs != 0 && (in.DefaultCPUs < 1 || in.DefaultCPUs > maxCPUs) {
		return HubSettings{}, fmt.Errorf("默认 CPU 须为 1–%d 个逻辑核心，或设为 0（自动）", maxCPUs)
	}
	minDisk, maxDisk := cage.DiskBounds(s.Root, 0, 0)
	if in.DefaultDiskGiB != 0 && (in.DefaultDiskGiB < minDisk || in.DefaultDiskGiB > maxDisk) {
		return HubSettings{}, fmt.Errorf("默认磁盘须为 %d–%d GiB，或设为 0（自动）", minDisk, maxDisk)
	}
	if in.MCPPort != 0 && (in.MCPPort < 1024 || in.MCPPort > 65535) {
		return HubSettings{}, fmt.Errorf("MCP 端口须为 1024–65535，或设为 0（默认 %d）", mcpservice.DefaultPort)
	}
	out := normalizeHubSettings(in)
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return HubSettings{}, err
	}
	s.hubSettingsMu.Lock()
	defer s.hubSettingsMu.Unlock()
	if err := managedproxy.Write(s.hubSettingsPath(), append(data, '\n')); err != nil {
		return HubSettings{}, err
	}
	return out, nil
}

func (s *Server) effectiveMCPPort() int {
	port := s.loadHubSettings().MCPPort
	if port >= 1024 && port <= 65535 {
		return port
	}
	return mcpservice.DefaultPort
}

func (s *Server) proxyAutoStartEnabled() bool {
	cfg := s.loadHubSettings()
	return cfg.ProxyAutoStart == nil || *cfg.ProxyAutoStart
}

func (s *Server) resolvedResourceDefaults(settings HubSettings) (memGiB, cpus, diskGiB int) {
	maxMemory, maxCPUs := cage.ResourceLimits()
	minDisk, maxDisk := cage.DiskBounds(s.Root, 0, 0)
	memGiB = maxMemory
	if settings.DefaultMemoryGiB >= cage.MinMemoryGiB && settings.DefaultMemoryGiB <= maxMemory {
		memGiB = settings.DefaultMemoryGiB
	}
	cpus = maxCPUs
	if settings.DefaultCPUs >= 1 && settings.DefaultCPUs <= maxCPUs {
		cpus = settings.DefaultCPUs
	}
	diskGiB = min(max(cage.DefaultDiskGiB, minDisk), maxDisk)
	if settings.DefaultDiskGiB >= minDisk && settings.DefaultDiskGiB <= maxDisk {
		diskGiB = settings.DefaultDiskGiB
	}
	return memGiB, cpus, diskGiB
}

func (s *Server) updateHubSettings(w http.ResponseWriter, r *http.Request) {
	var patch hubSettingsPatch
	if !readJSON(w, r, &patch, 4096) {
		return
	}
	next := s.loadHubSettings()
	if patch.Theme != nil {
		next.Theme = *patch.Theme
	}
	if patch.DefaultMemoryGiB != nil {
		next.DefaultMemoryGiB = *patch.DefaultMemoryGiB
	}
	if patch.DefaultCPUs != nil {
		next.DefaultCPUs = *patch.DefaultCPUs
	}
	if patch.DefaultDiskGiB != nil {
		next.DefaultDiskGiB = *patch.DefaultDiskGiB
	}
	if patch.MCPPort != nil {
		next.MCPPort = *patch.MCPPort
	}
	if patch.MCPAutoStart != nil {
		next.MCPAutoStart = *patch.MCPAutoStart
	}
	if patch.ProxyAutoStart != nil {
		val := *patch.ProxyAutoStart
		next.ProxyAutoStart = &val
	}
	if _, err := s.saveHubSettings(next); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.hubStatus(w, r)
}

func (s *Server) openHubDir(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target      string `json:"target"`
		ResolveOnly bool   `json:"resolve_only,omitempty"`
	}
	if !readJSON(w, r, &in, 1024) {
		return
	}
	var dir string
	switch in.Target {
	case "root":
		dir = s.Root
	case "instances":
		dir = s.Instances.Root
	case "base":
		dir = s.Instances.BaseProfile()
	case "proxy":
		dir = s.Proxies.Profile()
	default:
		http.Error(w, "无效的目录目标", http.StatusBadRequest)
		return
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		http.Error(w, "目标目录尚不存在", http.StatusNotFound)
		return
	}
	if in.ResolveOnly {
		jsonReply(w, map[string]any{"ok": true, "path": dir})
		return
	}
	opener := s.OpenDir
	if opener == nil {
		opener = openLocalDirectory
	}
	if err := opener(dir); err != nil {
		http.Error(w, "无法打开目录："+err.Error(), http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "path": dir})
}

// startMCPService brings up the Hub MCP server automatically when configured.
func (s *Server) startMCPService() {
	ctx, cancel := context.WithTimeout(s.lifetime, time.Minute)
	defer cancel()
	if _, running := s.mcpCurrent(ctx); running {
		return
	}
	if _, err := s.mcpStart(ctx); err != nil {
		diagnostics.Log("error", "hub", "MCP 服务自动启动失败："+err.Error())
	}
}
