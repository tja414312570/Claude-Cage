package workbench

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// Two instances share one vault file through a pointer. Each runs its own
// account object, as two controller processes would; none of their writes
// may be lost.
func TestSharedVaultKeepsEveryConcurrentWrite(t *testing.T) {
	first := newTestAccount(t)
	second := newTestAccount(t)
	second.key = append([]byte(nil), first.key...)
	shared := filepath.Join(filepath.Dir(first.path), "password-vault.json")
	pointer, _ := json.Marshal(map[string]string{"path": shared})
	if err := os.WriteFile(filepath.Join(filepath.Dir(second.path), VaultPointerFile), pointer, 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i, account := range []*localAccount{first, second} {
		for j := 0; j < 15; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				origin := "https://site" + strconv.Itoa(i) + "-" + strconv.Itoa(j) + ".example"
				err := account.withVault(context.Background(), true, func(db *vaultData) error {
					return db.save(vaultEntry{Origin: origin, Username: "u", Password: "p"})
				})
				if err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	for _, account := range []*localAccount{first, second} {
		count := 0
		if err := account.withVault(context.Background(), false, func(db *vaultData) error { count = len(db.Entries); return nil }); err != nil {
			t.Fatal(err)
		}
		if count != 30 {
			t.Fatalf("entries = %d, want 30", count)
		}
	}
	// Deleting in one instance shows in the other at once.
	if err := second.withVault(context.Background(), true, func(db *vaultData) error { db.Entries = db.Entries[:1]; return nil }); err != nil {
		t.Fatal(err)
	}
	count := 0
	first.withVault(context.Background(), false, func(db *vaultData) error { count = len(db.Entries); return nil })
	if count != 1 {
		t.Fatalf("after delete = %d, want 1", count)
	}
}

func TestVaultPointerMustBeValid(t *testing.T) {
	a := newTestAccount(t)
	for _, body := range []string{`{"path":"relative/password-vault.json"}`, `{"path":"/x/other.json"}`, `not json`} {
		os.WriteFile(filepath.Join(filepath.Dir(a.path), VaultPointerFile), []byte(body), 0o600)
		if err := a.withVault(context.Background(), false, func(*vaultData) error { return nil }); err == nil {
			t.Fatalf("pointer %q accepted", body)
		}
	}
}
