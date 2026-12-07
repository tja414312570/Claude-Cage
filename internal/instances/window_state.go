package instances

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Rect is a window or screen rectangle in screen pixels.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// WindowState is where an instance's native window is on this computer.
type WindowState struct {
	Open      bool `json:"open"`
	PID       int  `json:"pid,omitempty"`
	Visible   bool `json:"visible"`
	Minimized bool `json:"minimized"`
	Topmost   bool `json:"topmost"`
	// Centered is true when the window's middle is within a few pixels of
	// the middle of the work area of the screen it is on.
	Centered bool   `json:"centered"`
	Bounds   *Rect  `json:"bounds,omitempty"`
	WorkArea *Rect  `json:"work_area,omitempty"`
	Title    string `json:"title,omitempty"`
}

// ErrNoWindowSupport is returned where native windows cannot be inspected.
var ErrNoWindowSupport = errors.New("这个系统上无法读取或调整实例窗口的位置")

// centerTolerance is how far, in pixels, a window's middle may be from the
// work area's middle and still count as centered.
const centerTolerance = 24

// centered reports whether window sits in the middle of area.
func centered(window, area Rect) bool {
	dx := (window.X + window.Width/2) - (area.X + area.Width/2)
	dy := (window.Y + window.Height/2) - (area.Y + area.Height/2)
	return abs(dx) <= centerTolerance && abs(dy) <= centerTolerance
}

// centeredIn is window moved into the middle of area, shrunk to fit it.
func centeredIn(window, area Rect) Rect {
	w, h := min(window.Width, area.Width), min(window.Height, area.Height)
	return Rect{X: area.X + (area.Width-w)/2, Y: area.Y + (area.Height-h)/2, Width: w, Height: h}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// windowRecord reads the profile's window.pid, written by the Cage window
// that owns this profile while it is open.
func windowRecord(profile string) (pid int, started uint64, ok bool) {
	data, err := os.ReadFile(filepath.Join(profile, "window.pid"))
	if err != nil {
		return 0, 0, false
	}
	var record struct {
		PID     int    `json:"pid"`
		Started uint64 `json:"started_utc_ticks"`
	}
	if json.Unmarshal(data, &record) != nil || record.PID < 2 {
		return 0, 0, false
	}
	return record.PID, record.Started, true
}

// InstanceWindowState reads the state of the instance's native window.
func (m *Manager) InstanceWindowState(selector string) (WindowState, error) {
	inst, err := m.Resolve(selector)
	if err != nil {
		return WindowState{}, err
	}
	return windowState(m.Profile(inst))
}

// ArrangeInstanceWindow restores the instance's native window and, as asked,
// moves it to the middle of its screen and keeps it above other windows.
func (m *Manager) ArrangeInstanceWindow(selector string, center, topmost bool) (WindowState, error) {
	inst, err := m.Resolve(selector)
	if err != nil {
		return WindowState{}, err
	}
	return arrangeWindow(m.Profile(inst), center, topmost)
}

// RaiseHubWindow temporarily surfaces the desktop Cage Hub window without
// leaving permanent TopMost enabled so other windows can still cover it.
func (m *Manager) RaiseHubWindow() (WindowState, error) {
	return raiseHubWindow()
}
