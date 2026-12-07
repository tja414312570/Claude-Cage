package hubserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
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
	return launchDesktopShell(root, profile, instanceName, false)
}

func launchDesktopShell(root, profile, instanceName string, browserView bool) error {
	shell, ok := DesktopShellPath()
	if !ok {
		if shell == "" {
			return errors.New("找不到 Cage 本机窗口")
		}
		return fmt.Errorf("找不到 Cage 本机窗口：%s", shell)
	}
	return startDesktopShell(shell, root, filepath.Join(profile, "config.json"), instanceName, browserView)
}

// LaunchHubShell opens the management window through the same native entry as
// an installed shortcut. The native window can obtain and renew its own ticket.
func LaunchHubShell(root string) error {
	shell, ok := DesktopShellPath()
	if !ok {
		return errors.New("找不到 Cage 管理中心窗口")
	}
	env := append(cleanShellEnv(vm.ChildEnv()), "CLAUDE_CAGE_CONFIG="+filepath.Join(root, "config.json"),
		"CLAUDE_CAGE_INSTANCES="+root, "CAGE_DESKTOP_HUB=1")
	return startShellProcess(shell, filepath.Dir(shell), env)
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
	env := settingsShellEnv(vm.ChildEnv(), root, instanceID, instanceName)
	if err := startShellProcess(shell, filepath.Dir(shell), env); err != nil {
		return fmt.Errorf("无法启动 Cage 设置窗口：%w", err)
	}
	return nil
}

func settingsShellEnv(base []string, root, instanceID, instanceName string) []string {
	return append(cleanShellEnv(base),
		// An independent native single-instance key for each settings window.
		"CLAUDE_CAGE_CONFIG="+filepath.Join(root, "hub", "settings-windows", instanceID, "config.json"),
		"CLAUDE_CAGE_INSTANCES="+root,
		"CAGE_DESKTOP_HUB=1",
		SettingsInstanceEnv+"="+instanceID,
		"CAGE_SETTINGS_NAME="+instanceName,
	)
}

func cleanShellEnv(base []string) []string {
	out := make([]string, 0, len(base)+5)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch {
		case strings.EqualFold(key, "CLAUDE_CAGE_CONFIG"),
			strings.EqualFold(key, "CLAUDE_CAGE_INSTANCES"),
			strings.EqualFold(key, "CAGE_DESKTOP_HUB"),
			strings.EqualFold(key, "CAGE_INSTANCE_NAME"),
			strings.EqualFold(key, "CAGE_INSTANCE_VIEW"),
			strings.EqualFold(key, SettingsInstanceEnv),
			strings.EqualFold(key, "CAGE_SETTINGS_NAME"):
			continue
		}
		out = append(out, entry)
	}
	return out
}

// desktopShellEnv is the environment for one instance's window. Profile
// selectors inherited from the Hub are replaced; everything else, including
// proxy and runtime locations, is passed through.
func desktopShellEnv(base []string, root, config, instanceName string) []string {
	return append(cleanShellEnv(base), "CLAUDE_CAGE_CONFIG="+config, "CLAUDE_CAGE_INSTANCES="+root,
		"CAGE_DESKTOP_HUB=0", "CAGE_INSTANCE_NAME="+instanceName)
}

func startDesktopShell(shell, root, config, instanceName string, browserView bool) error {
	env := desktopShellEnv(vm.ChildEnv(), root, config, instanceName)
	if browserView {
		env = append(env, "CAGE_INSTANCE_VIEW=browser")
	}
	if err := startShellProcess(shell, filepath.Dir(shell), env); err != nil {
		return fmt.Errorf("无法启动 Cage 本机窗口：%w", err)
	}
	return nil
}
