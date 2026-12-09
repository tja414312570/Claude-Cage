package instances

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// RootEnv overrides the folder that holds the instance list and the default
// profile. Tests and unusual installs use it.
const RootEnv = "CLAUDE_CAGE_INSTANCES"

type storageRootRecord struct {
	Root string `json:"root"`
}

// StorageRootConfigPath returns the user-level pointer file storing a custom
// storage root when RootEnv is not set.
func StorageRootConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Claude-Cage", "storage-root.json"), nil
}

// LoadConfiguredRoot returns the persisted custom storage root, or "" if unset.
func LoadConfiguredRoot() string {
	path, err := StorageRootConfigPath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var rec storageRootRecord
	if json.Unmarshal(data, &rec) != nil {
		return ""
	}
	root := strings.TrimSpace(rec.Root)
	if root == "" || !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Clean(root)
}

// SaveConfiguredRoot persists the active custom storage root for future runs.
func SaveConfiguredRoot(root string) error {
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" || clean == "." || !filepath.IsAbs(clean) {
		return errors.New("存储路径必须是绝对路径")
	}
	path, err := StorageRootConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(storageRootRecord{Root: clean}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// DefaultRoot is the folder of the default profile, which also holds the
// instance list: ~/.claude-cage unless RootEnv or storage-root.json says otherwise.
func DefaultRoot() (string, error) {
	if root := os.Getenv(RootEnv); root != "" {
		return filepath.Abs(root)
	}
	if configured := LoadConfiguredRoot(); configured != "" {
		return configured, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude-cage"), nil
}

// RootFor is the root that profile belongs to: for an instance made by a
// Manager (<root>/inst/<id>) the folder above "inst", otherwise DefaultRoot.
// The Cage that serves an instance thereby manages the same list as the one
// that serves the default environment.
func RootFor(profile string) (string, error) {
	if root := os.Getenv(RootEnv); root != "" {
		return filepath.Abs(root)
	}
	profile = filepath.Clean(profile)
	if inst := filepath.Dir(profile); filepath.Base(inst) == instancesDir && validID(filepath.Base(profile)) {
		return filepath.Dir(inst), nil
	}
	return DefaultRoot()
}

// IDOf is the id of the instance whose profile is profile under root, ""
// for a profile that is not an instance.
func IDOf(root, profile string) string {
	profile = filepath.Clean(profile)
	if filepath.Dir(profile) == filepath.Join(filepath.Clean(root), instancesDir) && validID(filepath.Base(profile)) {
		return filepath.Base(profile)
	}
	return ""
}
