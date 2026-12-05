package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProfileDiskUsageCountsFilesAndCaches(t *testing.T) {
	profile := t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(profile, "state", "disk")
	if err := os.WriteFile(path, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	if got := s.profileDiskUsage(profile); got != 4096 {
		t.Fatalf("disk=%d", got)
	}
	if err := os.WriteFile(path, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.profileDiskUsage(profile); got != 4096 {
		t.Fatalf("cached disk=%d, want 4096", got)
	}
}

func TestGuestUsageReadsFreshObservation(t *testing.T) {
	profile := t.TempDir()
	observation := map[string]any{
		"version":    1,
		"updated_at": time.Now().UTC(),
		"guest": map[string]any{
			"total_bytes":      uint64(4 << 30),
			"available_bytes":  uint64(1 << 30),
			"disk_total_bytes": uint64(20 << 30),
			"disk_used_bytes":  uint64(6 << 30),
		},
	}
	data, err := json.Marshal(observation)
	if err != nil {
		t.Fatal(err)
	}
	lima := filepath.Join(profile, "state", "lima", "instance-one")
	if err := os.MkdirAll(lima, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lima, "cage-resources.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	used, total, disk, _ := guestUsage(profile)
	if used != 3<<30 || total != 4<<30 || disk != 6<<30 {
		t.Fatalf("used=%d total=%d disk=%d", used, total, disk)
	}
}
