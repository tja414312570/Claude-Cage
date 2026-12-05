package cage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// InstanceFeatures are the per-instance services and browser behaviours the
// user can switch without changing the network identity. They are kept apart
// from config.json so older readers of the network configuration stay
// compatible.
type InstanceFeatures struct {
	Version  int             `json:"version"`
	Preset   string          `json:"preset"`
	Browser  BrowserFeatures `json:"browser"`
	Services ServiceFeatures `json:"services"`
}

type BrowserFeatures struct {
	RestoreTabs   bool `json:"restore_tabs"`
	RendererLimit int  `json:"renderer_limit"`
}

type ServiceFeatures struct {
	Audio              bool `json:"audio"`
	UnattendedUpgrades bool `json:"unattended_upgrades"`
	ExtraTTYs          bool `json:"extra_ttys"`
	DisplayGovernor    bool `json:"display_governor"`
}

const (
	FeaturesVersion  = 1
	MaxRendererLimit = 8
)

func DefaultInstanceFeatures() InstanceFeatures {
	return InstanceFeatures{
		Version: FeaturesVersion,
		Preset:  "workbench",
		Browser: BrowserFeatures{RestoreTabs: true},
		Services: ServiceFeatures{
			Audio:              true,
			UnattendedUpgrades: true,
			ExtraTTYs:          true,
			DisplayGovernor:    true,
		},
	}
}

func InstanceFeaturesPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "features.json")
}

func LoadInstanceFeatures(configPath string) (InstanceFeatures, error) {
	f := DefaultInstanceFeatures()
	b, err := os.ReadFile(InstanceFeaturesPath(configPath))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err = json.Unmarshal(b, &f); err != nil {
		return DefaultInstanceFeatures(), err
	}
	f.ApplyDefaults()
	if err = f.Validate(); err != nil {
		return DefaultInstanceFeatures(), err
	}
	return f, nil
}

func (f *InstanceFeatures) ApplyDefaults() {
	if f.Version == 0 {
		f.Version = FeaturesVersion
	}
	if f.Preset == "" {
		f.Preset = "custom"
	}
}

func (f InstanceFeatures) Validate() error {
	if f.Version != FeaturesVersion {
		return fmt.Errorf("启动项配置版本不受支持：%d", f.Version)
	}
	switch f.Preset {
	case "workbench", "browser", "custom":
	default:
		return fmt.Errorf("启动项预设无效：%s", f.Preset)
	}
	if f.Browser.RendererLimit < 0 || f.Browser.RendererLimit > MaxRendererLimit {
		return fmt.Errorf("浏览器渲染进程上限须为 0–%d", MaxRendererLimit)
	}
	return nil
}

// Browser preset keeps the workbench and trims optional background services.
func BrowserPreset() InstanceFeatures {
	f := DefaultInstanceFeatures()
	f.Preset = "browser"
	f.Browser.RendererLimit = 4
	f.Services.Audio = false
	f.Services.UnattendedUpgrades = false
	f.Services.ExtraTTYs = false
	return f
}

func WorkbenchPreset() InstanceFeatures {
	return DefaultInstanceFeatures()
}
