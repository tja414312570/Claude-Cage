package cage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

func TestSharedBasePointerIsValidated(t *testing.T) {
	root := t.TempDir()
	profile, base := filepath.Join(root, "inst"), filepath.Join(root, "base")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, shared, err := SharedBase(profile); err != nil || shared {
		t.Fatalf("a profile without a pointer: %v %v", shared, err)
	}
	if err := WriteSharedBase(profile, base); err != nil {
		t.Fatal(err)
	}
	if got, shared, err := SharedBase(profile); err != nil || !shared || got != base {
		t.Fatalf("pointer: %q %v %v", got, shared, err)
	}
	if err := WriteSharedBase(profile, "relative/base"); err == nil {
		t.Error("a relative base was accepted")
	}
	data, _ := json.Marshal(map[string]string{"path": profile})
	raw := string(data)
	if err := os.WriteFile(filepath.Join(profile, BasePointerFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SharedBase(profile); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Errorf("a self-referencing base: %v", err)
	}
}

func TestSharedBaseIsReadyOnlyWithABuiltTemplate(t *testing.T) {
	base := filepath.Join(t.TempDir(), "base")
	if SharedBaseReady(base) {
		t.Fatal("an unbuilt base was ready")
	}
	home, err := SharedBaseHome(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, vmname.Template), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, vmname.Template, "lima.yaml"), []byte("vmType: vz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(SharedBaseState(base), 0o700); err != nil {
		t.Fatal(err)
	}
	if SharedBaseReady(base) {
		t.Fatal("a base without its version marker was ready")
	}
	if err := os.WriteFile(filepath.Join(SharedBaseState(base), baseVersionMarker), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !SharedBaseReady(base) {
		t.Fatal("a built base was not ready")
	}
}
