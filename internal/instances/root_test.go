package instances

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfiguredStorageRootPrecedence(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)
	t.Setenv(RootEnv, "")

	custom := filepath.Join(t.TempDir(), "custom-cage")
	if err := SaveConfiguredRoot(custom); err != nil {
		t.Fatalf("SaveConfiguredRoot: %v", err)
	}
	if got := LoadConfiguredRoot(); got != filepath.Clean(custom) {
		t.Fatalf("LoadConfiguredRoot = %q, want %q", got, custom)
	}
	gotDefault, err := DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if gotDefault != filepath.Clean(custom) {
		t.Fatalf("DefaultRoot = %q, want %q", gotDefault, custom)
	}

	// Explicit RootEnv must still override persisted storage-root.json.
	envRoot := filepath.Join(t.TempDir(), "env-cage")
	t.Setenv(RootEnv, envRoot)
	gotEnv, err := DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if gotEnv != filepath.Clean(envRoot) {
		t.Fatalf("DefaultRoot with env = %q, want %q", gotEnv, envRoot)
	}
	_ = os.RemoveAll(cfgDir)
}
