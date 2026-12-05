//go:build windows

package instances

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

// closeInstanceWindow ends the native window that owns this profile. It is
// deliberately conservative: the recorded creation time must match the live
// process, and the image must be Cage.exe, so a recycled PID is never killed.
func closeInstanceWindow(ctx context.Context, profile string) error {
	path := filepath.Join(profile, "window.pid")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var record struct {
		PID     int    `json:"pid"`
		Started uint64 `json:"started_utc_ticks"`
	}
	if json.Unmarshal(data, &record) != nil || record.PID < 2 {
		return os.Remove(path)
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(record.PID))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return os.Remove(path)
		}
		return fmt.Errorf("打开实例窗口进程 %d：%w", record.PID, err)
	}
	defer windows.CloseHandle(handle)
	name := make([]uint16, 32768)
	size := uint32(len(name))
	if err = windows.QueryFullProcessImageName(handle, 0, &name[0], &size); err != nil {
		return fmt.Errorf("读取实例窗口程序路径：%w", err)
	}
	if !strings.EqualFold(filepath.Base(windows.UTF16ToString(name[:size])), "Cage.exe") {
		return fmt.Errorf("窗口进程不是 Cage.exe：%s", windows.UTF16ToString(name[:size]))
	}
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return fmt.Errorf("读取实例窗口启动时间：%w", err)
	}
	filetime := (uint64(created.HighDateTime) << 32) | uint64(created.LowDateTime)
	// .NET DateTime ticks start at 0001-01-01, not at the Unix epoch.
	const ticksFrom1601To0001 = 504911232000000000
	if record.Started != 0 && filetime+ticksFrom1601To0001 != record.Started {
		return errors.New("实例窗口进程已被系统复用，未结束新进程")
	}
	// /T also ends the WebView2 children that hold the profile's cache files.
	taskkill := exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(record.PID), "/T", "/F")
	if err = taskkill.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("结束实例窗口进程：%w", err)
	}
	_, _ = windows.WaitForSingleObject(handle, 5000)
	_ = os.Remove(path)
	return nil
}
