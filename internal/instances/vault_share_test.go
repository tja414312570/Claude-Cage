package instances

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

func TestVaultPointerNameMatchesWorkbench(t *testing.T) {
	if vaultPointerFile != workbench.VaultPointerFile {
		t.Fatalf("%q != %q", vaultPointerFile, workbench.VaultPointerFile)
	}
}

func TestNewInstanceSharesAccountAndVault(t *testing.T) {
	m, _ := newManager(t)
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	account := `{"version":1,"username":"me","salt":"AA==","trusted_device":"abc","devices":{"fingerprint":{}},"trusted_unlock":{},"sealed_key":"AA=="}`
	// A trusted-device account cannot be unlocked by a password: no sharing.
	os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(account), 0o600)
	inst, err := m.Create("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(m.Profile(inst), "account.json")); err == nil {
		t.Fatal("a trusted-device account was copied")
	}
	account = `{"version":1,"username":"me","salt":"AA==","devices":{"fingerprint":{}},"trusted_unlock":{},"sealed_key":"AA=="}`
	os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(account), 0o600)
	inst, err = m.Create("b")
	if err != nil {
		t.Fatal(err)
	}
	var copied map[string]json.RawMessage
	b, err := os.ReadFile(filepath.Join(m.Profile(inst), "account.json"))
	if err != nil || json.Unmarshal(b, &copied) != nil {
		t.Fatalf("account not copied: %v", err)
	}
	for _, gone := range []string{"devices", "trusted_unlock", "trusted_device"} {
		if _, ok := copied[gone]; ok {
			t.Fatalf("%s was copied", gone)
		}
	}
	if string(copied["sealed_key"]) != `"AA=="` || string(copied["username"]) != `"me"` {
		t.Fatalf("record changed: %s", b)
	}
	var pointer struct{ Path string }
	b, err = os.ReadFile(filepath.Join(m.Profile(inst), vaultPointerFile))
	if err != nil || json.Unmarshal(b, &pointer) != nil || pointer.Path != filepath.Join(m.Root, "password-vault.json") {
		t.Fatalf("pointer = %s, %v", b, err)
	}
}

func TestNoAccountMeansNothingShared(t *testing.T) {
	m, _ := newManager(t)
	inst, err := m.Create("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(m.Profile(inst), vaultPointerFile)); err == nil {
		t.Fatal("pointer written without an account")
	}
}
