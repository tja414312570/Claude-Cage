//go:build windows

package hubserver

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startShellProcess launches the native Cage GUI process with SW_SHOWNORMAL so
// background Hub daemons (started with SW_HIDE) never pass hidden window state
// into WebView2 / WinForms, which otherwise triggers 0x80070578.
func startShellProcess(shell, dir string, env []string) error {
	appPtr, err := windows.UTF16PtrFromString(shell)
	if err != nil {
		return err
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(`"` + shell + `"`)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}

	var block []uint16
	for _, entry := range env {
		if strings.IndexByte(entry, 0) >= 0 {
			continue
		}
		block = append(block, utf16.Encode([]rune(entry))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	if len(block) == 1 {
		block = append(block, 0)
	}

	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_SHOWNORMAL

	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(appPtr, cmdLinePtr, nil, nil, false, flags, &block[0], dirPtr, &si, &pi); err != nil {
		return fmt.Errorf("CreateProcess(%s): %w", shell, err)
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return nil
}
