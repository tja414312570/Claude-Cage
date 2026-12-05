package apps

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func TestLinkedAppsHotReloadTheirCode(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	src := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(filepath.Join(src, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("app.json", manifest("", "", 60))
	write("src/main.ts", "export default async () => 1;")
	write("src/util.ts", "export const x = 1;")
	v, err := e.InstallLink(src)
	if err != nil {
		t.Fatal(err)
	}
	if v.Linked != src || v.Source != "link" || v.Granted {
		t.Fatalf("linked view %+v", v)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	if r := runToEnd(t, e, nil); r.State != StateSucceeded || string(r.Result) != "1" {
		t.Fatalf("first run %s %s %s", r.State, r.Error, r.Result)
	}
	before, err := e.Revision("demo")
	if err != nil {
		t.Fatal(err)
	}
	// An edit takes effect on the next run, with no reinstall.
	time.Sleep(20 * time.Millisecond)
	write("src/main.ts", `import { x } from "./util"; export default async () => x + 41;`)
	after, err := e.Revision("demo")
	if err != nil || after == before {
		t.Fatalf("revision did not change: %s -> %s (%v)", before, after, err)
	}
	if r := runToEnd(t, e, nil); r.State != StateSucceeded || string(r.Result) != "42" {
		t.Fatalf("hot-reloaded run %s %s %s", r.State, r.Error, r.Result)
	}
	// A broken edit fails that run, not the app or Cage.
	write("src/main.ts", "export default ( =>")
	if _, err := e.StartRun("demo", "go", nil); err == nil {
		t.Fatal("a broken script started")
	}
	// Asking for more permissions in the folder needs a new grant.
	write("src/main.ts", "export default async () => 2;")
	write("app.json", manifest(`, "ai"`, "", 60))
	if _, err := e.StartRun("demo", "go", nil); err == nil {
		t.Fatal("ran with permissions the user never granted")
	}
	// Removing the app never touches the folder it was linked to.
	if err := e.Remove("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(src, "src", "main.ts")); err != nil {
		t.Fatalf("removing the app touched its folder: %v", err)
	}
}
