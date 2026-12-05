package instances

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func vaultPointer(t *testing.T, profile string) string {
	t.Helper()
	var pointer struct {
		Path string `json:"path"`
	}
	b, err := os.ReadFile(filepath.Join(profile, VaultPointerFile))
	if err != nil || json.Unmarshal(b, &pointer) != nil {
		t.Fatalf("vault pointer: %s, %v", b, err)
	}
	return pointer.Path
}

func TestNewInstanceUsesSharedVaultWithoutCopyingAccount(t *testing.T) {
	m, _ := newManager(t)
	account := testAccount("me", `,"devices":{"fingerprint":{}},"trusted_unlock":{}`)
	if err := os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(account), 0o600); err != nil {
		t.Fatal(err)
	}
	inst, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.Profile(inst), "account.json")); !os.IsNotExist(err) {
		t.Fatalf("new instance copied legacy account data: %v", err)
	}
	if got, want := vaultPointer(t, m.Profile(inst)), filepath.Join(m.Root, "password-vault.json"); got != want {
		t.Fatalf("vault pointer = %q, want %q", got, want)
	}
}

func TestEveryNewInstanceUsesTheRootVault(t *testing.T) {
	m, _ := newManager(t)
	first, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.Create("b", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(m.Root, "password-vault.json")
	for _, profile := range []string{m.Profile(first), m.Profile(second)} {
		if got := vaultPointer(t, profile); got != want {
			t.Errorf("vault pointer = %q, want %q", got, want)
		}
	}
}

func TestLegacyAccountSharingIsDisabled(t *testing.T) {
	m, _ := newManager(t)
	a, _ := m.Create("a", "Tokyo")
	if err := os.WriteFile(filepath.Join(m.Root, "account.json"), []byte(testAccount("hub", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := m.ShareAccount()
	if err != nil || n != 0 {
		t.Fatalf("legacy sharing copied %d accounts: %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(m.Profile(a), "account.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy sharing wrote an account: %v", err)
	}
}

func TestShareVaultLeavesProfilesWithTheirOwnVaultAlone(t *testing.T) {
	m, _ := newManager(t)
	inst, err := m.Create("a", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	profile := m.Profile(inst)
	if err := os.Remove(filepath.Join(profile, VaultPointerFile)); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(profile, "password-vault.json")
	if err := os.WriteFile(own, []byte(`{"entries":[],"blocked":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ShareVault(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, VaultPointerFile)); !os.IsNotExist(err) {
		t.Fatalf("existing instance vault was hidden by a pointer: %v", err)
	}
}

func testAccount(username, extra string) string {
	return `{"version":1,"username":"` + username + `","salt":"AAAAAAAAAAAAAAAAAAAAAA==","nonce":"AAAAAAAAAAAAAAAA","sealed_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"` + extra + `}`
}
