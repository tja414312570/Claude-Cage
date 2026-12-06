package apps

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// The secret settings and the AI provider keys are sealed at rest. A file
// written before sealing is read once and sealed again; nothing is lost.
func TestSecretsAreSealedAtRestAndMigrated(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), `export default async () => 1;`))
	installAndGrant(t, e)
	if _, err := e.SaveSettings("demo", map[string]string{"token": "sekret-token"}, nil); err != nil {
		t.Fatal(err)
	}
	path := e.dir("secrets.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sekret-token") {
		t.Fatalf("the secret is readable on disk: %s", raw)
	}
	// A new engine reads the sealed file back.
	other := New(e.base, e.Root, e.Instances, e.Call, e.Launch)
	view, err := other.App("demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range view.Settings {
		if s.ID == "token" && !s.Set {
			t.Fatal("a sealed secret was not read back")
		}
	}

	// A file from before sealing is migrated, not lost.
	if err = os.WriteFile(path, []byte(`{"demo":{"token":"old-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets, err := other.loadSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if secrets["demo"]["token"] != "old-token" {
		t.Fatalf("migration lost the secret: %+v", secrets)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "old-token") {
		t.Fatalf("the migrated file is still plaintext: %s", raw)
	}
	var envelope map[string]any
	if json.Unmarshal(raw, &envelope) != nil || envelope["version"] == nil {
		t.Fatalf("the migrated file is not sealed: %s", raw)
	}

	// A file that cannot be decrypted is reported and left as it is.
	damaged := []byte(`{"version":1,"nonce":"AAAA","data":"AAAA"}`)
	if err = os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = other.loadSecrets(); err == nil {
		t.Fatal("a damaged secrets file was accepted")
	}
	raw, err = os.ReadFile(path)
	if err != nil || string(raw) != string(damaged) {
		t.Fatalf("the damaged file was changed: %s (%v)", raw, err)
	}
}

// Provider keys are sealed the same way.
func TestProviderKeysAreSealedAtRest(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	if _, err := e.SaveProvider(Provider{ID: "svc", Name: "Svc", BaseURL: "https://api.example.com", Model: "m", APIKey: "sk-provider-key"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(e.dir("providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-provider-key") {
		t.Fatalf("the provider key is readable on disk: %s", raw)
	}
	list, err := e.Providers()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range list {
		if p.ID == "svc" {
			found = p.HasKey
		}
	}
	if !found {
		t.Fatalf("the sealed provider key was not read back: %+v", list)
	}
}
