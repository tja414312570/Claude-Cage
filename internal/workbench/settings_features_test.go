package workbench

import (
	"encoding/json"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestSettingsPublishReadOnlyInstanceFeatures(t *testing.T) {
	cfg := cage.DefaultConfig()
	cfg.Features = cage.BrowserPreset()
	view := settingsView(cfg, Preferences{Keyboard: "native"})
	if view.InstanceFeatures != cfg.Features {
		t.Fatalf("instance features = %+v, want %+v", view.InstanceFeatures, cfg.Features)
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		InstanceFeatures cage.InstanceFeatures `json:"instance_features"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.InstanceFeatures.Preset != "browser" {
		t.Fatalf("published preset = %q, want browser", decoded.InstanceFeatures.Preset)
	}
}
