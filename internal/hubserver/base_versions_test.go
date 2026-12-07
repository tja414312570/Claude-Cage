package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestBaseRevisionCanBeActivatedAndPinsNewInstances(t *testing.T) {
	s, _ := testServer(t)
	s.Instances.BaseSource = s.activeBasePath
	base := s.Instances.BaseProfile()
	home := filepath.Join(base, "state", "lima", "base")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "lima.yaml"), []byte("vmType: qemu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "disk"), []byte("template-disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "state", ".agent-vm-base-version"), []byte("1760000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "state", ".agent-vm-base-built-by"), []byte("test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	revision, err := s.snapshotBase("clean", "test")
	if err != nil {
		t.Fatal(err)
	}
	revisionDir, err := s.baseRevisionDir(revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !cage.SharedBaseReady(revisionDir) {
		t.Fatal("revision is not usable as a base")
	}
	data, err := os.ReadFile(filepath.Join(revisionDir, "state", "lima", "base", "disk"))
	if err != nil || string(data) != "template-disk" {
		t.Fatalf("revision disk = %q, %v", data, err)
	}
	if err := os.WriteFile(filepath.Join(home, "disk"), []byte("changed-builder"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(revisionDir, "state", "lima", "base", "disk"))
	if err != nil || string(data) != "template-disk" {
		t.Fatalf("published revision changed with the builder disk: %q %v", data, err)
	}
	versions, err := s.baseVersions()
	if err != nil || len(versions) != 1 || !versions[0].Ready || versions[0].Active {
		t.Fatalf("versions before activation = %+v, %v", versions, err)
	}

	w := do(s, "POST", "/api/base", `{"action":"activate","revision":"`+revision.ID+`"}`, true)
	if w.Code != 200 {
		t.Fatalf("activate: %d %s", w.Code, w.Body.String())
	}
	if s.activeBasePath() != revisionDir {
		t.Fatalf("active base = %q, want %q", s.activeBasePath(), revisionDir)
	}
	inst, err := s.Instances.CreateFrom("cage-01", "0000000a", revisionDir)
	if err != nil {
		t.Fatal(err)
	}
	pointer, shared, err := cage.SharedBase(s.Instances.Profile(inst))
	if err != nil || !shared || pointer != revisionDir {
		t.Fatalf("instance pointer = %q, %t, %v", pointer, shared, err)
	}

	w = do(s, "POST", "/api/base", `{"action":"delete-version","revision":"`+revision.ID+`"}`, true)
	if w.Code == 200 {
		t.Fatal("active revision was deleted")
	}
	var status map[string]any
	w = do(s, "GET", "/api/base", "", true)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil {
		t.Fatalf("base status: %d %s", w.Code, w.Body.String())
	}
	if status["active_revision"] != revision.ID {
		t.Fatalf("status active revision = %#v", status["active_revision"])
	}
}

func TestPinnedTemplateIsNotMovedByDefaultRollback(t *testing.T) {
	s, _ := testServer(t)
	s.Instances.BaseSource = s.activeBasePath
	base := s.Instances.BaseProfile()
	home := filepath.Join(base, "state", "lima", "base")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "lima.yaml"), []byte("vmType: qemu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "state", ".agent-vm-base-version"), []byte("1760000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := s.snapshotBase("first", "test")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.snapshotBase("second", "test")
	if err != nil {
		t.Fatal(err)
	}
	firstDir, _ := s.baseRevisionDir(first.ID)
	secondDir, _ := s.baseRevisionDir(second.ID)
	if w := do(s, "POST", "/api/base", `{"action":"activate","revision":"`+first.ID+`"}`, true); w.Code != 200 {
		t.Fatalf("activate first: %d %s", w.Code, w.Body.String())
	}
	pinned, err := s.Instances.CreateFrom("pinned", "0000000a", firstDir)
	if err != nil {
		t.Fatal(err)
	}
	defaulted, err := s.Instances.Create("defaulted", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	if w := do(s, "POST", "/api/base", `{"action":"activate","revision":"`+second.ID+`"}`, true); w.Code != 200 {
		t.Fatalf("activate second: %d %s", w.Code, w.Body.String())
	}
	pinnedPointer, _, _ := cage.SharedBase(s.Instances.Profile(pinned))
	defaultPointer, _, _ := cage.SharedBase(s.Instances.Profile(defaulted))
	future, err := s.Instances.Create("future", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	futurePointer, _, _ := cage.SharedBase(s.Instances.Profile(future))
	if pinnedPointer != firstDir || defaultPointer != firstDir || futurePointer != secondDir {
		t.Fatalf("rollback moved existing profiles or failed to change the new default: %q / %q / %q", pinnedPointer, defaultPointer, futurePointer)
	}
}
