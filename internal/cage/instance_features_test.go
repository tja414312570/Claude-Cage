package cage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstanceFeaturesDefaultsAndBrowserPreset(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	features, err := LoadInstanceFeatures(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if features != DefaultInstanceFeatures() {
		t.Fatalf("missing features.json = %+v, want the existing workbench defaults", features)
	}
	browser := BrowserPreset()
	if err = browser.Validate(); err != nil {
		t.Fatal(err)
	}
	if browser.Services.Audio || browser.Services.UnattendedUpgrades || browser.Services.ExtraTTYs {
		t.Fatalf("browser preset kept optional services on: %+v", browser)
	}
	if browser.Browser.RendererLimit != 4 {
		t.Fatalf("browser preset renderer limit = %d, want 4", browser.Browser.RendererLimit)
	}
}

func TestInstanceFeaturesRejectInvalidRendererLimit(t *testing.T) {
	f := DefaultInstanceFeatures()
	f.Browser.RendererLimit = MaxRendererLimit + 1
	if err := f.Validate(); err == nil {
		t.Fatal("an out-of-range renderer limit was accepted")
	}
}

func TestLoadInstanceFeaturesFromProfile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	raw := `{"version":1,"preset":"browser","browser":{"restore_tabs":false,"renderer_limit":3},"services":{"audio":false,"unattended_upgrades":false,"extra_ttys":false,"display_governor":true}}`
	if err := os.WriteFile(InstanceFeaturesPath(configPath), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	features, err := LoadInstanceFeatures(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if features.Browser.RestoreTabs || features.Browser.RendererLimit != 3 || features.Services.Audio {
		t.Fatalf("loaded features = %+v", features)
	}
}

func TestStartScriptExportsInstanceFeatures(t *testing.T) {
	c := DefaultConfig()
	c.Features = BrowserPreset()
	script := c.StartScript()
	for _, want := range []string{
		"export CAGE_FEATURE_AUDIO=0",
		"export CAGE_FEATURE_UNATTENDED=0",
		"export CAGE_FEATURE_EXTRA_TTYS=0",
		"export CAGE_FEATURE_DISPLAY_GOVERNOR=1",
		"export CAGE_RESTORE_TABS=1",
		"export CAGE_RENDERER_LIMIT=4",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("start script does not contain %q", want)
		}
	}
}
