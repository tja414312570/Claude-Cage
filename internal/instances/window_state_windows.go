//go:build windows

package instances

import (
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procShowWindow               = user32.NewProc("ShowWindow")
)

const (
	gwlExStyle            = -20
	wsExTopmost           = 0x00000008
	gwOwner               = 4
	monitorDefaultNearest = 2
	swRestore             = 9
	swpNoSize             = 0x0001
	swpNoMove             = 0x0002
	swpNoActivate         = 0x0010
	swpShowWindow         = 0x0040
	hwndTopmost           = ^uintptr(0)     // (HWND)-1
	hwndNoTopmost         = ^uintptr(0) - 1 // (HWND)-2
	ticksFrom1601To0001   = 504911232000000000
)

type winRect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

func (r winRect) rect() Rect {
	return Rect{X: int(r.Left), Y: int(r.Top), Width: int(r.Right - r.Left), Height: int(r.Bottom - r.Top)}
}

// liveWindowPID is the recorded window process, if it is still that Cage
// process (same start time and image), so a recycled PID is never used.
func liveWindowPID(profile string) (int, bool) {
	pid, started, ok := windowRecord(profile)
	if !ok {
		return 0, false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(handle)
	if !matchesWindowProcess(handle, started) {
		return 0, false
	}
	return pid, true
}

func matchesWindowProcess(handle windows.Handle, started uint64) bool {
	var code uint32
	if windows.GetExitCodeProcess(handle, &code) != nil || code != 259 { // STILL_ACTIVE
		return false
	}
	name := make([]uint16, 32768)
	size := uint32(len(name))
	if windows.QueryFullProcessImageName(handle, 0, &name[0], &size) != nil ||
		!strings.EqualFold(filepath.Base(windows.UTF16ToString(name[:size])), "Cage.exe") {
		return false
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(handle, &created, &exited, &kernel, &user) != nil {
		return false
	}
	filetime := (uint64(created.HighDateTime) << 32) | uint64(created.LowDateTime)
	return started == 0 || filetime+ticksFrom1601To0001 == started
}

// mainWindow is the process's largest visible, unowned top-level window:
// the instance window rather than its tray or helper windows.
func mainWindow(pid int) (uintptr, bool) {
	var best uintptr
	bestArea := int64(-1)
	callback := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var owner uint32
		procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if int(owner) != pid {
			return 1
		}
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		if parent, _, _ := procGetWindow.Call(hwnd, gwOwner); parent != 0 {
			return 1
		}
		var r winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		area := int64(r.Right-r.Left) * int64(r.Bottom-r.Top)
		if area > bestArea {
			best, bestArea = hwnd, area
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)
	return best, best != 0
}

func readWindow(hwnd uintptr, pid int) WindowState {
	s := WindowState{Open: true, PID: pid, Visible: true}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		s.Minimized = true
	}
	index := int32(gwlExStyle)
	style, _, _ := procGetWindowLongW.Call(hwnd, uintptr(index))
	s.Topmost = uint32(style)&wsExTopmost != 0
	var r winRect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	bounds := r.rect()
	s.Bounds = &bounds
	monitor, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultNearest)
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, _ := procGetMonitorInfoW.Call(monitor, uintptr(unsafe.Pointer(&info))); ok != 0 {
		work := info.Work.rect()
		s.WorkArea = &work
		s.Centered = !s.Minimized && centered(bounds, work)
	}
	title := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	s.Title = windows.UTF16ToString(title[:n])
	return s
}

func windowState(profile string) (WindowState, error) {
	pid, ok := liveWindowPID(profile)
	if !ok {
		return WindowState{}, nil
	}
	hwnd, ok := mainWindow(pid)
	if !ok {
		// The process runs but shows no window (starting, or hidden to the tray).
		return WindowState{Open: true, PID: pid}, nil
	}
	return readWindow(hwnd, pid), nil
}

func arrangeWindow(profile string, center, topmost bool) (WindowState, error) {
	pid, ok := liveWindowPID(profile)
	if !ok {
		return WindowState{}, errors.New("实例窗口没有打开：请先用 instance_open 打开")
	}
	hwnd, ok := mainWindow(pid)
	if !ok {
		return WindowState{Open: true, PID: pid}, errors.New("实例窗口还没有显示出来，请稍候再试")
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	insertAfter := hwndNoTopmost
	if topmost {
		insertAfter = hwndTopmost
	}
	flags := uintptr(swpNoActivate | swpShowWindow)
	x, y, w, h := 0, 0, 0, 0
	if center {
		s := readWindow(hwnd, pid)
		if s.Bounds != nil && s.WorkArea != nil {
			target := centeredIn(*s.Bounds, *s.WorkArea)
			x, y, w, h = target.X, target.Y, target.Width, target.Height
		} else {
			flags |= swpNoMove | swpNoSize
		}
	} else {
		flags |= swpNoMove | swpNoSize
	}
	if ok, _, err := procSetWindowPos.Call(hwnd, insertAfter, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags); ok == 0 {
		return readWindow(hwnd, pid), err
	}
	// A lasting topmost style would keep the instance above every other
	// window forever, hiding the Hub and the desktop. Like the shell's
	// ForceForeground, pass through the topmost band to become the visible
	// result now, then hand the window back to normal z-order so other
	// windows can cover it again.
	if topmost {
		procSetWindowPos.Call(hwnd, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}
	return readWindow(hwnd, pid), nil
}

func findHubWindow() (uintptr, int, bool) {
	var foundHwnd uintptr
	var foundPID int
	callback := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		if parent, _, _ := procGetWindow.Call(hwnd, gwOwner); parent != 0 {
			return 1
		}
		titleBuf := make([]uint16, 128)
		n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
		title := windows.UTF16ToString(titleBuf[:n])
		if title != "Cage 管理中心" && title != "Cage Hub" {
			return 1
		}
		var owner uint32
		procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner == 0 {
			return 1
		}
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, owner)
		if err != nil {
			return 1
		}
		isCage := matchesWindowProcess(handle, 0)
		_ = windows.CloseHandle(handle)
		if !isCage {
			return 1
		}
		foundHwnd = hwnd
		foundPID = int(owner)
		return 0
	})
	procEnumWindows.Call(callback, 0)
	return foundHwnd, foundPID, foundHwnd != 0
}

// raiseHubWindow temporarily surfaces the Hub management center window so the
// user sees it without pinning permanent TopMost (other windows can cover it).
func raiseHubWindow() (WindowState, error) {
	hwnd, pid, ok := findHubWindow()
	if !ok {
		return WindowState{}, errors.New("Cage 管理中心窗口没有打开")
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	}
	flags := uintptr(swpNoMove | swpNoSize | swpNoActivate | swpShowWindow)
	if res, _, err := procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, flags); res == 0 {
		return readWindow(hwnd, pid), err
	}
	procSetWindowPos.Call(hwnd, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	return readWindow(hwnd, pid), nil
}
