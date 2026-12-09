package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

func TestValidateHostProjectDataProtectsCustomStorageRoot(t *testing.T) {
	customRoot := t.TempDir()
	t.Setenv(instances.RootEnv, customRoot)

	instA := filepath.Join(customRoot, "inst", "aaaaaa")
	instB := filepath.Join(customRoot, "inst", "bbbbbb")
	hubDir := filepath.Join(customRoot, "hub")
	projDir := filepath.Join(t.TempDir(), "safe-project")
	for _, dir := range []string{instA, instB, hubDir, projDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := validateHostProjectData(instB, instA); err == nil {
		t.Fatal("allowed instance A to share sibling instance B directory under custom root")
	}
	if err := validateHostProjectData(hubDir, instA); err == nil {
		t.Fatal("allowed instance A to share custom root hub directory")
	}
	if err := validateHostProjectData(customRoot, instA); err == nil {
		t.Fatal("allowed instance A to share custom storage root itself")
	}
	if err := validateHostProjectData(projDir, instA); err != nil {
		t.Fatalf("rejected safe external project directory: %v", err)
	}
}
