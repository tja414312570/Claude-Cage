package hubserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

func TestHubSettingsPersistenceAndDefaults(t *testing.T) {
	s, _ := testServer(t)

	// Initial defaults on GET /api/hub.
	w := do(s, "GET", "/api/hub", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/hub = %d: %s", w.Code, w.Body.String())
	}
	var initial struct {
		Settings struct {
			Theme          string `json:"theme"`
			DefaultMemory  int    `json:"default_memory_gib"`
			DefaultCPUs    int    `json:"default_cpus"`
			DefaultDisk    int    `json:"default_disk_gib"`
			MCPPort        int    `json:"mcp_port"`
			MCPAutoStart   bool   `json:"mcp_auto_start"`
			ProxyAutoStart bool   `json:"proxy_auto_start"`
		} `json:"settings"`
		Limits struct {
			MinMemory int `json:"min_memory_gib"`
			MaxMemory int `json:"max_memory_gib"`
			MaxCPUs   int `json:"max_cpus"`
			MinDisk   int `json:"min_disk_gib"`
			MaxDisk   int `json:"max_disk_gib"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Settings.Theme != "system" || !initial.Settings.ProxyAutoStart || initial.Settings.MCPPort != mcpservice.DefaultPort || initial.Settings.MCPAutoStart {
		t.Fatalf("unexpected initial settings: %+v", initial.Settings)
	}
	if initial.Limits.MaxMemory < initial.Limits.MinMemory || initial.Limits.MaxCPUs < 1 || initial.Limits.MaxDisk < initial.Limits.MinDisk {
		t.Fatalf("invalid limits: %+v", initial.Limits)
	}

	// Partial update: set theme only.
	w = do(s, "PUT", "/api/hub/settings", `{"theme":"dark"}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT theme = %d: %s", w.Code, w.Body.String())
	}
	if got := s.loadHubSettings(); got.Theme != "dark" || !s.proxyAutoStartEnabled() {
		t.Fatalf("partial theme update lost proxy auto-start or theme: %+v", got)
	}

	// Update resource defaults, mcp port, and auto-start flags.
	body, _ := json.Marshal(map[string]any{
		"default_memory_gib": initial.Limits.MinMemory,
		"default_cpus":       1,
		"default_disk_gib":   initial.Limits.MinDisk,
		"mcp_port":           18899,
		"mcp_auto_start":     true,
		"proxy_auto_start":   false,
	})
	w = do(s, "PUT", "/api/hub/settings", string(body), true)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", w.Code, w.Body.String())
	}

	// Reload from disk verifies persistence and patch preservation (theme stays dark).
	reloaded := s.loadHubSettings()
	if reloaded.Theme != "dark" || reloaded.DefaultMemoryGiB != initial.Limits.MinMemory || reloaded.DefaultCPUs != 1 || reloaded.DefaultDiskGiB != initial.Limits.MinDisk || reloaded.MCPPort != 18899 || !reloaded.MCPAutoStart || s.proxyAutoStartEnabled() {
		t.Fatalf("reloaded settings mismatch: %+v", reloaded)
	}

	// Instance create defaults reflect saved resource overrides.
	w = do(s, "GET", "/api/instance-defaults", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/instance-defaults = %d: %s", w.Code, w.Body.String())
	}
	var instDefaults struct {
		Automatic bool `json:"automatic"`
		MemoryGiB int  `json:"memory_gib"`
		CPUs      int  `json:"cpus"`
		DiskGiB   int  `json:"disk_gib"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &instDefaults); err != nil {
		t.Fatal(err)
	}
	if instDefaults.Automatic || instDefaults.MemoryGiB != initial.Limits.MinMemory || instDefaults.CPUs != 1 || instDefaults.DiskGiB != initial.Limits.MinDisk {
		t.Fatalf("instance defaults did not reflect overrides: %+v", instDefaults)
	}

	// MCP start receives configured custom port.
	var startedPort int
	s.MCPStart = func(_ context.Context, _ string, port int) (mcpservice.Record, error) {
		startedPort = port
		return mcpservice.Record{URL: "http://127.0.0.1:18899/mcp", AuthVersion: 1}, nil
	}
	s.MCPCurrent = func(context.Context, string) (mcpservice.Record, bool) { return mcpservice.Record{}, false }
	w = do(s, "POST", "/api/mcp", `{"action":"start"}`, true)
	if w.Code != http.StatusOK || startedPort != 18899 {
		t.Fatalf("mcp start port = %d (code %d: %s)", startedPort, w.Code, w.Body.String())
	}
}

func TestHubSettingsValidation(t *testing.T) {
	s, _ := testServer(t)
	cases := []string{
		`{"theme":"sepia"}`,
		`{"mcp_port":80}`,
		`{"mcp_port":70000}`,
		`{"default_memory_gib":-1}`,
		`{"default_cpus":9999}`,
		`{"default_disk_gib":1}`,
	}
	for _, tc := range cases {
		w := do(s, "PUT", "/api/hub/settings", tc, true)
		if w.Code != http.StatusBadRequest {
			t.Errorf("payload %s: got status %d, want 400 (%s)", tc, w.Code, w.Body.String())
		}
	}
}

func TestOpenHubDir(t *testing.T) {
	s, _ := testServer(t)
	var opened string
	s.OpenDir = func(dir string) error {
		opened = dir
		return nil
	}

	if w := do(s, "POST", "/api/hub/open-dir", `{"target":"etc"}`, true); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid target: got %d, want 400", w.Code)
	}

	// Base directory has not been created yet in testServer.
	if w := do(s, "POST", "/api/hub/open-dir", `{"target":"base"}`, true); w.Code != http.StatusNotFound {
		t.Fatalf("missing dir: got %d, want 404", w.Code)
	}

	if w := do(s, "POST", "/api/hub/open-dir", `{"target":"root"}`, true); w.Code != http.StatusOK {
		t.Fatalf("open root = %d: %s", w.Code, w.Body.String())
	}
	if opened != filepath.Clean(s.Root) {
		t.Fatalf("opened = %q, want %q", opened, filepath.Clean(s.Root))
	}

	// Base directory exists -> succeeds.
	if err := os.MkdirAll(s.Instances.BaseProfile(), 0o700); err != nil {
		t.Fatal(err)
	}
	if w := do(s, "POST", "/api/hub/open-dir", `{"target":"base"}`, true); w.Code != http.StatusOK {
		t.Fatalf("open base = %d: %s", w.Code, w.Body.String())
	}
	if opened != filepath.Clean(s.Instances.BaseProfile()) {
		t.Fatalf("opened base = %q, want %q", opened, filepath.Clean(s.Instances.BaseProfile()))
	}

	// resolve_only returns resolved path without invoking OpenDir.
	opened = ""
	w := do(s, "POST", "/api/hub/open-dir", `{"target":"root","resolve_only":true}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("resolve_only = %d: %s", w.Code, w.Body.String())
	}
	if opened != "" {
		t.Fatalf("resolve_only unexpectedly called OpenDir(%q)", opened)
	}
	var resolved struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resolved); err != nil {
		t.Fatal(err)
	}
	if !resolved.OK || resolved.Path != filepath.Clean(s.Root) {
		t.Fatalf("resolved = %+v, want path %q", resolved, filepath.Clean(s.Root))
	}
}
