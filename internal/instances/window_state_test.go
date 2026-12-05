package instances

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCenteredAndCenteredIn(t *testing.T) {
	area := Rect{X: 0, Y: 0, Width: 2560, Height: 1400}
	win := Rect{X: 40, Y: 30, Width: 1782, Height: 1183}
	if centered(win, area) {
		t.Fatal("an off-centre window counted as centred")
	}
	if !centered(Rect{X: 389, Y: 104, Width: 1782, Height: 1183}, area) {
		t.Fatal("a window a few pixels from the middle counted as off-centre")
	}
	c := centeredIn(win, area)
	if c != (Rect{X: 389, Y: 108, Width: 1782, Height: 1183}) || !centered(c, area) {
		t.Fatalf("centred %+v", c)
	}
	// A window larger than the work area shrinks to fit it.
	big := centeredIn(Rect{Width: 3000, Height: 2000}, area)
	if big != (Rect{X: 0, Y: 0, Width: 2560, Height: 1400}) {
		t.Fatalf("oversized %+v", big)
	}
	// A second screen to the left has negative coordinates.
	left := Rect{X: -1920, Y: 0, Width: 1920, Height: 1040}
	if got := centeredIn(Rect{Width: 800, Height: 600}, left); !centered(got, left) || got.X != -1360 {
		t.Fatalf("left screen %+v", got)
	}
}

func TestNoWindowRecordMeansClosed(t *testing.T) {
	profile := t.TempDir()
	if s, err := windowState(profile); err != nil || s.Open {
		t.Fatalf("no record: %+v %v", s, err)
	}
	// A record naming a process that is not a live Cage window is closed too.
	if err := os.WriteFile(filepath.Join(profile, "window.pid"), []byte(`{"pid":2,"started_utc_ticks":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := windowState(profile); err != nil || s.Open {
		t.Fatalf("stale record: %+v %v", s, err)
	}
	if _, err := arrangeWindow(profile, true, true); err == nil {
		t.Fatal("arranged a window that is not open")
	}
}
