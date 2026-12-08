package hubserver

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestInstanceSettingsRoundTripAndLease(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("cage-01", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	w := do(s, "GET", "/api/instances/"+inst.ID+"/settings", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings = %d: %s", w.Code, w.Body.String())
	}
	var reply instanceSettingsReply
	if err = json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Instance["name"] != "cage-01" || reply.Features != cage.DefaultInstanceFeatures() {
		t.Fatalf("settings reply = %+v", reply)
	}
	if reply.Limits["min_memory_gib"] != float64(cage.MinMemoryGiB) {
		t.Fatalf("min memory = %v, want %d", reply.Limits["min_memory_gib"], cage.MinMemoryGiB)
	}

	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"`+inst.ID+`","session":"a","dirty":true}`, true); w.Code != http.StatusOK {
		t.Fatalf("acquire lease = %d: %s", w.Code, w.Body.String())
	}
	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"`+inst.ID+`","session":"b"}`, true); w.Code != http.StatusConflict {
		t.Fatalf("second session = %d, want 409", w.Code)
	}
	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"`+inst.ID+`","session":"b","force":true}`, true); w.Code != http.StatusOK {
		t.Fatalf("forced lease = %d: %s", w.Code, w.Body.String())
	}
	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"","session":"b"}`, true); w.Code != http.StatusOK {
		t.Fatalf("release lease = %d: %s", w.Code, w.Body.String())
	}
	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"`+inst.ID+`","session":"c"}`, true); w.Code != http.StatusOK {
		t.Fatalf("clean lease = %d: %s", w.Code, w.Body.String())
	}
	if w = do(s, "POST", "/api/instance-settings/lease", `{"instance":"`+inst.ID+`","session":"d"}`, true); w.Code != http.StatusOK {
		t.Fatalf("clean takeover = %d: %s", w.Code, w.Body.String())
	}

	browser := cage.BrowserPreset()
	body := map[string]any{
		"features": browser,
		"resources": cage.ResourceAllocation{
			Automatic: false, MemoryGiB: 2, CPUs: 2,
		},
	}
	raw, _ := json.Marshal(body)
	if w = do(s, "PUT", "/api/instances/"+inst.ID+"/settings", string(raw), true); w.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", w.Code, w.Body.String())
	}
	features, err := cage.LoadInstanceFeatures(s.Instances.ConfigPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if features != browser {
		t.Fatalf("saved features = %+v, want %+v", features, browser)
	}
	allocation, err := cage.LoadResourceAllocation(s.Instances.ConfigPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if allocation.Automatic || allocation.MemoryGiB != 2 || allocation.CPUs != 2 {
		t.Fatalf("saved allocation = %+v", allocation)
	}
}

func TestAutomaticSettingsShowEffectiveValuesButStoreZero(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("cage-auto", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	w := do(s, "GET", "/api/instances/"+inst.ID+"/settings", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", w.Code, w.Body.String())
	}
	var reply instanceSettingsReply
	if err = json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if !reply.Resources.Automatic || reply.Resources.MemoryGiB <= 0 || reply.Resources.CPUs <= 0 {
		t.Fatalf("automatic display = %+v, want resolved positive values", reply.Resources)
	}
	body, _ := json.Marshal(map[string]any{
		"resources": cage.ResourceAllocation{Automatic: true, MemoryGiB: reply.Resources.MemoryGiB, CPUs: reply.Resources.CPUs},
	})
	if w = do(s, "PUT", "/api/instances/"+inst.ID+"/settings", string(body), true); w.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", w.Code, w.Body.String())
	}
	stored, err := cage.LoadResourceAllocation(s.Instances.ConfigPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if !stored.Automatic || stored.MemoryGiB != 0 || stored.CPUs != 0 {
		t.Fatalf("stored automatic allocation = %+v, want automatic with zero placeholders", stored)
	}
}

func TestInstanceCreateDefaults(t *testing.T) {
	s, _ := testServer(t)
	w := do(s, "GET", "/api/instance-defaults", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET defaults = %d: %s", w.Code, w.Body.String())
	}
	var reply struct {
		MemoryGiB int                   `json:"memory_gib"`
		MaxMemory int                   `json:"max_memory_gib"`
		MinMemory int                   `json:"min_memory_gib"`
		CPUs      int                   `json:"cpus"`
		DiskGiB   int                   `json:"disk_gib"`
		Features  cage.InstanceFeatures `json:"features"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.MemoryGiB < reply.MinMemory || reply.MaxMemory < reply.MemoryGiB || reply.CPUs < 1 {
		t.Fatalf("unexpected create resource defaults: %+v", reply)
	}
	if reply.DiskGiB != cage.DefaultDiskGiB {
		t.Fatalf("default disk = %d, want %d", reply.DiskGiB, cage.DefaultDiskGiB)
	}
	if reply.Features != cage.DefaultInstanceFeatures() {
		t.Fatalf("default features = %+v", reply.Features)
	}
}

func TestSettingsWindowOpenBrowserModeReturnsNewTabURL(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("cage-browser-settings", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	// Even when a desktop shell executable is configured, client_mode="browser"
	// must return the browser tab route instead of launching a native window.
	shell := t.TempDir() + `\Cage.exe`
	if err := writeFile(shell, "stub"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DesktopShellEnv, shell)

	w := do(s, "POST", "/api/instances/"+inst.ID+"/settings/window", `{"client_mode":"browser"}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("POST settings/window = %d: %s", w.Code, w.Body.String())
	}
	var reply struct {
		OK      bool   `json:"ok"`
		Desktop bool   `json:"desktop"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if !reply.OK || reply.Desktop || reply.URL != "/#instance-settings/"+inst.ID {
		t.Fatalf("unexpected settings/window reply: %+v", reply)
	}
}
