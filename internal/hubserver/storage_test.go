package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

func TestUpdateStorageRootSwitchAndMove(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("HOME", cfgDir)
	t.Setenv(instances.RootEnv, "")

	s, ctrl := testServer(t)

	created := do(s, "POST", "/api/instances", `{"action":"create","name":"demo","proxy":"Tokyo"}`, true)
	if created.Code != 200 {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	inst := decode[instances.Instance](t, created.Body.Bytes())

	// Refuse move when an instance is running.
	ctrl.running[s.Instances.Profile(inst)] = true
	dstBlocked := filepath.Join(t.TempDir(), "moved-blocked")
	resBlocked := do(s, "POST", "/api/hub/storage", `{"action":"move","root":"`+filepath.ToSlash(dstBlocked)+`","desktop":true}`, true)
	if resBlocked.Code != 400 {
		t.Fatalf("expected 400 while instance running, got %d %s", resBlocked.Code, resBlocked.Body.String())
	}
	ctrl.running[s.Instances.Profile(inst)] = false

	// Move when stopped copies instances.json and updates configured root.
	dstMove := filepath.Join(t.TempDir(), "moved-cage")
	resMove := do(s, "POST", "/api/hub/storage", `{"action":"move","root":"`+filepath.ToSlash(dstMove)+`","desktop":true}`, true)
	if resMove.Code != 200 {
		t.Fatalf("move failed: %d %s", resMove.Code, resMove.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dstMove, "instances.json")); err != nil {
		t.Fatalf("expected instances.json in moved target: %v", err)
	}
	if got := instances.LoadConfiguredRoot(); got != filepath.Clean(dstMove) {
		t.Fatalf("LoadConfiguredRoot = %q, want %q", got, dstMove)
	}

	// Switch updates configured root without copying.
	dstSwitch := filepath.Join(t.TempDir(), "switched-cage")
	resSwitch := do(s, "POST", "/api/hub/storage", `{"action":"switch","root":"`+filepath.ToSlash(dstSwitch)+`","desktop":true}`, true)
	if resSwitch.Code != 200 {
		t.Fatalf("switch failed: %d %s", resSwitch.Code, resSwitch.Body.String())
	}
	if got := instances.LoadConfiguredRoot(); got != filepath.Clean(dstSwitch) {
		t.Fatalf("LoadConfiguredRoot after switch = %q, want %q", got, dstSwitch)
	}
	if _, err := os.Stat(filepath.Join(dstSwitch, "instances.json")); !os.IsNotExist(err) {
		t.Fatalf("switch should not copy instances.json, stat err = %v", err)
	}

	// Refuse moving into a non-empty target directory.
	nonEmpty := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	resNonEmpty := do(s, "POST", "/api/hub/storage", `{"action":"move","root":"`+filepath.ToSlash(nonEmpty)+`","desktop":true}`, true)
	if resNonEmpty.Code != 400 {
		t.Fatalf("expected 400 for non-empty target, got %d %s", resNonEmpty.Code, resNonEmpty.Body.String())
	}

	// Rewrite moved storage path pointers under targetRoot.
	oldRoot := t.TempDir()
	newRoot := filepath.Join(t.TempDir(), "new-root")
	for rel, content := range map[string]string{
		"vault-path.json":           `{"vault":"` + filepath.ToSlash(filepath.Join(oldRoot, "vault.enc")) + `"}`,
		"base-path.json":            `{"path":"` + filepath.ToSlash(filepath.Join(oldRoot, "base")) + `"}`,
		"hub/base.json":             `{"dir":"` + filepath.ToSlash(filepath.Join(oldRoot, "hub", "bases")) + `"}`,
		"inst/a1b2c3/vault-path.json": `{"vault":"` + filepath.ToSlash(oldRoot) + `"}`,
	} {
		p := filepath.Join(newRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := rewriteMovedStoragePaths(oldRoot, newRoot); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"vault-path.json", "base-path.json", "hub/base.json", "inst/a1b2c3/vault-path.json"} {
		if _, err := os.ReadFile(filepath.Join(newRoot, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(newRoot, "vault-path.json")); !containsMovedPath(string(data), newRoot) {
		t.Fatalf("vault-path.json not rewritten: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(newRoot, "base-path.json")); !containsMovedPath(string(data), newRoot) {
		t.Fatalf("base-path.json not rewritten: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(newRoot, "hub", "base.json")); !containsMovedPath(string(data), newRoot) {
		t.Fatalf("hub/base.json not rewritten: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(newRoot, "inst", "a1b2c3", "vault-path.json")); !containsMovedPath(string(data), newRoot) {
		t.Fatalf("inst/a1b2c3/vault-path.json not rewritten: %s", data)
	}
}

func containsMovedPath(body, root string) bool {
	var parsed map[string]string
	if err := json.Unmarshal([]byte(body), &parsed); err == nil {
		for _, v := range parsed {
			if containsFold(filepath.Clean(v), filepath.Clean(root)) {
				return true
			}
		}
	}
	norm := filepath.ToSlash(filepath.Clean(root))
	cleanBody := filepath.ToSlash(body)
	return len(norm) > 0 && (containsFold(cleanBody, norm) || containsFold(body, filepath.Clean(root)))
}

func containsFold(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if equalFoldASCII(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
