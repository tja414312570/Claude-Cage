package instances

import (
	"os"
	"path/filepath"
)

// RootEnv overrides the folder that holds the instance list and the default
// profile. Tests and unusual installs use it.
const RootEnv = "CLAUDE_CAGE_INSTANCES"

// DefaultRoot is the folder of the default profile, which also holds the
// instance list: ~/.claude-cage unless RootEnv says otherwise.
func DefaultRoot() (string, error) {
	if root := os.Getenv(RootEnv); root != "" {
		return filepath.Abs(root)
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

// IDOf is the id of the instance whose profile is profile under root: the
// default instance's for the root itself, "" for a profile that is neither.
func IDOf(root, profile string) string {
	profile = filepath.Clean(profile)
	if profile == filepath.Clean(root) {
		return DefaultID
	}
	if filepath.Dir(profile) == filepath.Join(filepath.Clean(root), instancesDir) && validID(filepath.Base(profile)) {
		return filepath.Base(profile)
	}
	return ""
}
