package hubserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDesktopShellEnvReplacesProfileSelectors(t *testing.T) {
	env := desktopShellEnv([]string{
		"PATH=C:\\Windows",
		"CLAUDE_CAGE_CONFIG=C:\\old\\config.json",
		"CLAUDE_CAGE_INSTANCES=C:\\old",
		"CAGE_INSTANCE_NAME=old-name",
		"CAGE_INSTANCE_VIEW=browser",
		"KEEP=1",
	}, `C:\root`, `C:\root\inst\a\config.json`, "cage-01")
	want := []string{
		"PATH=C:\\Windows",
		"KEEP=1",
		`CLAUDE_CAGE_CONFIG=C:\root\inst\a\config.json`,
		`CLAUDE_CAGE_INSTANCES=C:\root`,
		"CAGE_DESKTOP_HUB=0",
		`CAGE_INSTANCE_NAME=cage-01`,
	}
	if len(env) != len(want) {
		t.Fatalf("env=%q", env)
	}
	for i := range want {
		if env[i] != want[i] {
			t.Fatalf("env[%d]=%q, want %q", i, env[i], want[i])
		}
	}
}

func TestDesktopShellPathUsesConfiguredWindow(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "Cage.exe")
	if err := os.WriteFile(shell, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DesktopShellEnv, shell)
	got, ok := DesktopShellPath()
	if !ok {
		t.Fatalf("DesktopShellPath() did not find %s", shell)
	}
	if !strings.EqualFold(got, shell) {
		t.Fatalf("DesktopShellPath()=%q, want %q", got, shell)
	}
}

func TestDesktopShellPathReportsConfiguredMiss(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has a default window")
	}
	missing := filepath.Join(t.TempDir(), "missing", "Cage.exe")
	t.Setenv(DesktopShellEnv, missing)
	got, ok := DesktopShellPath()
	if ok {
		t.Fatalf("DesktopShellPath() found %q", got)
	}
	if !strings.EqualFold(got, missing) {
		t.Fatalf("DesktopShellPath()=%q, want %q", got, missing)
	}
}
