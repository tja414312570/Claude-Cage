package instances

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readAccount(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	var record map[string]json.RawMessage
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &record) != nil {
		t.Fatalf("account %s: %v", path, err)
	}
	return record
}

func TestNewInstanceSharesAccountAndVault(t *testing.T) {
	m, _ := newManager(t)
	account := `{"version":1,"username":"me","salt":"AA==","trusted_device":"abc","devices":{"fingerprint":{}},"trusted_unlock":{},"sealed_key":"AA=="}`
	// A trusted-device account cannot be unlocked by a password: no sharing.
	os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(account), 0o600)
	inst, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(m.Profile(inst), "account.json")); err == nil {
		t.Fatal("a trusted-device account was copied")
	}
	account = `{"version":1,"username":"me","salt":"AA==","devices":{"fingerprint":{}},"trusted_unlock":{},"sealed_key":"AA=="}`
	os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(account), 0o600)
	inst, err = m.Create("b", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	copied := readAccount(t, filepath.Join(m.Profile(inst), "account.json"))
	if _, ok := copied["trusted_unlock"]; !ok {
		t.Error("Remember me of this computer's user was not shared")
	}
	for _, gone := range []string{"devices", "trusted_device"} {
		if _, ok := copied[gone]; ok {
			t.Fatalf("%s was copied", gone)
		}
	}
	if string(copied["sealed_key"]) != `"AA=="` || string(copied["username"]) != `"me"` {
		t.Fatalf("record changed: %v", copied)
	}
	var pointer struct{ Path string }
	b, err := os.ReadFile(filepath.Join(m.Profile(inst), VaultPointerFile))
	if err != nil || json.Unmarshal(b, &pointer) != nil || pointer.Path != filepath.Join(m.Root, "password-vault.json") {
		t.Fatalf("pointer = %s, %v", b, err)
	}
}

// With no root account, the first instance's account is the one later
// instances share, and it becomes the root's.
func TestFirstInstanceAccountIsShared(t *testing.T) {
	m, _ := newManager(t)
	first, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	account := `{"version":1,"username":"first","salt":"AA==","sealed_key":"AQ=="}`
	if err := os.WriteFile(filepath.Join(m.Profile(first), "account.json"), []byte(account), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := m.Create("b", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	if got := readAccount(t, filepath.Join(m.Profile(second), "account.json")); string(got["username"]) != `"first"` {
		t.Errorf("second instance got %v", got)
	}
	if got := readAccount(t, filepath.Join(m.Root, "account.json")); string(got["sealed_key"]) != `"AQ=="` {
		t.Errorf("root account %v", got)
	}
}

// An account registered in global management after instances exist reaches
// all of them; an instance with its own keeps it.
func TestShareAccountReachesInstancesWithout(t *testing.T) {
	m, _ := newManager(t)
	a, _ := m.Create("a", "Tokyo")
	b, _ := m.Create("b", "Tokyo")
	own := `{"version":1,"username":"own","salt":"AA==","sealed_key":"Ag=="}`
	os.WriteFile(filepath.Join(m.Profile(b), "account.json"), []byte(own), 0o600)
	if exists, err := m.AccountExists(); err != nil || !exists {
		t.Fatalf("an instance's account is the shared one: %v %v", exists, err)
	}
	os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(`{"version":1,"username":"hub","salt":"AA==","sealed_key":"AQ=="}`), 0o600)
	n, err := m.ShareAccount()
	if err != nil || n != 1 {
		t.Fatalf("shared with %d: %v", n, err)
	}
	if got := readAccount(t, filepath.Join(m.Profile(a), "account.json")); string(got["username"]) != `"hub"` {
		t.Errorf("a got %v", got)
	}
	if got := readAccount(t, filepath.Join(m.Profile(b), "account.json")); string(got["username"]) != `"own"` {
		t.Errorf("b lost its own account: %v", got)
	}
	if _, err := os.Stat(filepath.Join(m.Profile(a), VaultPointerFile)); err != nil {
		t.Error("a does not share the vault")
	}
}

func TestNoAccountMeansNothingShared(t *testing.T) {
	m, _ := newManager(t)
	inst, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(m.Profile(inst), VaultPointerFile)); err == nil {
		t.Fatal("pointer written without an account")
	}
}
