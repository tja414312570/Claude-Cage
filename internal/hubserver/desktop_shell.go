package hubserver

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DesktopShellEnv selects the native Cage window. The installed application
// keeps Cage.exe next to its resources directory, so the default is found
// without configuration there. Development builds pass the window built from
// desktop/windows explicitly: the Hub must never fall back to an installed
// copy that lacks the current source tree's changes.
const DesktopShellEnv = "CAGE_DESKTOP_SHELL"

// SettingsInstanceEnv tells a Hub-mode window to load one instance's settings
// instead of the instance list. The window still uses the Hub's one-time
// entry and session, so it can change settings while no workbench is open.
const SettingsInstanceEnv = "CAGE_SETTINGS_INSTANCE"

// DesktopShellPath returns the native window to launch, and whether it
// exists. An explicitly configured path is authoritative: when it is wrong
// the caller reports that instead of silently opening a browser.
func DesktopShellPath() (string, bool) {
	if configured := strings.TrimSpace(os.Getenv(DesktopShellEnv)); configured != "" {
		if absolute, err := filepath.Abs(configured); err == nil {
			configured = absolute
		}
		info, err := os.Stat(configured)
		return configured, err == nil && !info.IsDir()
	}
	if runtime.GOOS != "windows" {
		return "", false
	}
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	// Installed layout: <application>\resources\cage.exe and
	// <application>\Cage.exe.
	candidate := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Cage.exe")
	info, err := os.Stat(candidate)
	return candidate, err == nil && !info.IsDir()
}

// LaunchDesktopShell opens profile in the native Cage window. The window
// resolves its own one-time workbench entry, so the Hub does not spend an
// address only to hand it to another process.
func LaunchDesktopShell(root, profile, instanceName string) error {
	shell, ok := DesktopShellPath()
	if !ok {
		if shell == "" {
			return errors.New("找不到 Cage 本机窗口")
		}
		return fmt.Errorf("找不到 Cage 本机窗口：%s", shell)
	}
	return startDesktopShell(shell, root, filepath.Join(profile, "config.json"), instanceName)
}

// LaunchSettingsShell opens a separate native settings window. Only one
// window may hold the edit lease; that lease is enforced by the API.
func LaunchSettingsShell(root, instanceID, instanceName string) error {
	shell, ok := DesktopShellPath()
	if !ok {
		if shell == "" {
			return errors.New("找不到 Cage 本机窗口")
		}
		return fmt.Errorf("找不到 Cage 本机窗口：%s", shell)
	}
	cmd := exec.Command(shell)
	cmd.Dir = filepath.Dir(shell)
	cmd.Env = settingsShellEnv(os.Environ(), root, instanceID, instanceName)
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.SysProcAttr = detachedWindow()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动 Cage 设置窗口：%w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func settingsShellEnv(base []string, root, instanceID, instanceName string) []string {
	out := make([]string, 0, len(base)+5)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch {
		case strings.EqualFold(key, "CLAUDE_CAGE_CONFIG"),
			strings.EqualFold(key, "CLAUDE_CAGE_INSTANCES"),
			strings.EqualFold(key, "CAGE_DESKTOP_HUB"),
			strings.EqualFold(key, "CAGE_INSTANCE_NAME"),
			strings.EqualFold(key, SettingsInstanceEnv),
			strings.EqualFold(key, "CAGE_SETTINGS_NAME"):
			continue
		}
		out = append(out, entry)
	}
	return append(out,
		// A distinct profile root gives the settings window its own native
		// single-instance key and WebView2 state, so it can open beside the
		// Hub's main window. The Hub address and data root still come from
		// CLAUDE_CAGE_INSTANCES below.
		"CLAUDE_CAGE_CONFIG="+filepath.Join(root, "hub", "settings-windows", instanceID, "config.json"),
		"CLAUDE_CAGE_INSTANCES="+root,
		"CAGE_DESKTOP_HUB=1",
		SettingsInstanceEnv+"="+instanceID,
		"CAGE_SETTINGS_NAME="+instanceName,
	)
}

// desktopShellEnv is the environment for one instance's window. Profile
// selectors inherited from the Hub are replaced; everything else, including
// proxy and runtime locations, is passed through.
func desktopShellEnv(base []string, root, config, instanceName string) []string {
	out := make([]string, 0, len(base)+2)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "CLAUDE_CAGE_CONFIG") ||
			strings.EqualFold(key, "CLAUDE_CAGE_INSTANCES") ||
			strings.EqualFold(key, "CAGE_DESKTOP_HUB") ||
			strings.EqualFold(key, "CAGE_INSTANCE_NAME") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "CLAUDE_CAGE_CONFIG="+config, "CLAUDE_CAGE_INSTANCES="+root, "CAGE_INSTANCE_NAME="+instanceName)
}

func startDesktopShell(shell, root, config, instanceName string) error {
	cmd := exec.Command(shell)
	cmd.Dir = filepath.Dir(shell)
	cmd.Env = desktopShellEnv(os.Environ(), root, config, instanceName)
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.SysProcAttr = detachedWindow()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动 Cage 本机窗口：%w", err)
	}
	// The window is a long-lived GUI process. Releasing it here keeps the
	// Hub from owning its lifetime.
	_ = cmd.Process.Release()
	return nil
}
