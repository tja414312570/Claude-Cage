package apps

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
)

func TestGrantPinsTheFilesAndAnEditEndsIt(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), "export default () => 1"))
	installAndGrant(t, e)
	view, err := e.App("demo")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Granted || view.Integrity != "" {
		t.Fatalf("granted view: %+v", view)
	}

	// Someone edits an installed file behind the Hub's back.
	script := filepath.Join(e.appDir("demo"), "src", "main.ts")
	if err := os.WriteFile(script, []byte("export default () => 2"), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err = e.App("demo")
	if err != nil {
		t.Fatal(err)
	}
	if view.Granted || view.Integrity == "" {
		t.Fatalf("an edited app must lose its grant: %+v", view)
	}
	if _, err := e.StartRun("demo", "go", nil); err == nil {
		t.Fatal("an edited app must not run")
	}

	// Granting again pins the files as they are now.
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	if view, _ = e.App("demo"); !view.Granted || view.Integrity != "" {
		t.Fatalf("regranted view: %+v", view)
	}
}

func TestRevokeTakesTheGrantBack(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), "export default () => 1"))
	installAndGrant(t, e)
	if _, err := e.SetAppTrust("demo", authz.TrustConfig{Mode: authz.TrustAlways}); err != nil {
		t.Fatal(err)
	}
	view, err := e.Revoke("demo")
	if err != nil {
		t.Fatal(err)
	}
	if view.Granted || view.Enabled || (view.Trust.Mode != "" && view.Trust.Mode != authz.TrustNone) || view.PermissionPolicies["instances.read"] != authz.PolicyAsk {
		t.Fatalf("revoked view: %+v", view)
	}
	if _, err := e.StartRun("demo", "go", nil); err == nil {
		t.Fatal("a revoked app must not run")
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	if view, _ := e.App("demo"); !view.Granted || !view.Enabled || (view.Trust.Mode != "" && view.Trust.Mode != authz.TrustNone) {
		t.Fatalf("granted again: %+v", view)
	}
	if _, err := e.Revoke("nope"); err == nil {
		t.Fatal("revoking an app that is not installed must fail")
	}
}

func TestRevokeClearsPermissionPoliciesAndTrust(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(permManifest, "export default () => 1"))
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
	trustAlways := authz.TrustConfig{Mode: authz.TrustAlways}
	if _, err := e.SetPermissionsPolicy("demo", map[string]string{
		"instances.read": authz.PolicyAllow,
		"network.fetch":  authz.PolicyDeny,
	}, []string{}, &trustAlways); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Revoke("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	view, err := e.App("demo")
	if err != nil {
		t.Fatal(err)
	}
	if view.Trust.Mode == authz.TrustAlways {
		t.Fatalf("expected Trust cleared on Revoke, got %+v", view.Trust)
	}
	if view.PermissionPolicies["network.fetch"] == authz.PolicyDeny {
		t.Fatalf("expected old PermissionPolicies cleared on Revoke, got %+v", view.PermissionPolicies)
	}
}

func TestFingerprintFollowsContentAndNames(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("app.json", `{"name":"demo"}`)
	write("src/main.ts", "one")
	first, err := fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatal("the same files must give the same fingerprint")
	}
	write("src/main.ts", "two")
	changed, err := fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatal("edited content must change the fingerprint")
	}
	write("src/other.ts", "three")
	renamed, err := fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if renamed == changed {
		t.Fatal("an added file must change the fingerprint")
	}
}
