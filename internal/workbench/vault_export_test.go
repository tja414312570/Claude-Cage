package workbench

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func TestExportedVaultReadsWhatTheWorkbenchSaved(t *testing.T) {
	a := newTestAccount(t)
	profile := filepath.Dir(a.path)
	if err := a.withVault(context.Background(), true, func(db *vaultData) error {
		return db.save(vaultEntry{Origin: "https://mail.example", Username: "me", Password: "s3cret"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultKey(profile, "wrong-password"); err == nil {
		t.Fatal("a wrong password opened the vault")
	}
	key, err := OpenVaultKey(profile, "initial-test-password")
	if err != nil {
		t.Fatal(err)
	}
	path, err := VaultFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	entries, err := ReadVault(ctx, key, path)
	if err != nil || len(entries) != 1 || entries[0].Password != "s3cret" || entries[0].Username != "me" {
		t.Fatalf("read: %+v %v", entries, err)
	}
	if err := SaveVaultEntry(ctx, key, path, VaultEntry{Origin: "https://shop.example", Username: "buyer", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	// An edit without a password keeps the saved one.
	edit := entries[0]
	edit.Username, edit.Password = "me2", ""
	if err := SaveVaultEntry(ctx, key, path, edit); err != nil {
		t.Fatal(err)
	}
	var seen []vaultEntry
	_ = a.withVault(ctx, false, func(db *vaultData) error { seen = db.Entries; return nil })
	if len(seen) != 2 || seen[0].Username != "me2" || seen[0].Password != "s3cret" {
		t.Fatalf("the workbench sees %+v", seen)
	}
	if err := DeleteVaultEntry(ctx, key, path, seen[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := DeleteVaultEntry(ctx, key, path, "missing"); err == nil {
		t.Error("deleted a missing entry")
	}
	id, name, err := VaultAccount(profile)
	if err != nil || id == "" || name != "林间工作室" {
		t.Errorf("account: %q %q %v", id, name, err)
	}
	if _, _, err := VaultAccount(t.TempDir()); err != ErrNoVaultAccount {
		t.Errorf("a profile without an account: %v", err)
	}
}

func TestAdoptSharedVaultMovesTheOwnVault(t *testing.T) {
	a := newTestAccount(t)
	profile := filepath.Dir(a.path)
	ctx := context.Background()
	if err := a.withVault(ctx, true, func(db *vaultData) error {
		return db.save(vaultEntry{Origin: "https://a.example", Username: "u", Password: "p"})
	}); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "password-vault.json")
	if err := AdoptSharedVault(profile, shared); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, "password-vault.json")); !os.IsNotExist(err) {
		t.Error("the own vault stayed")
	}
	if path, _ := VaultFile(profile); path != shared {
		t.Errorf("vault file %q, want %q", path, shared)
	}
	count := 0
	if err := a.withVault(ctx, false, func(db *vaultData) error { count = len(db.Entries); return nil }); err != nil || count != 1 {
		t.Fatalf("after the move: %d entries, %v", count, err)
	}
	// Adopting again changes nothing.
	if err := AdoptSharedVault(profile, shared); err != nil {
		t.Error(err)
	}
}

func TestCreateAccountRemembersThisComputerForEveryCopy(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	root, copyProfile := t.TempDir(), t.TempDir()
	recovery, err := CreateAccount(root, "共享用户", "shared-password-1", true)
	if err != nil || recovery == "" {
		t.Fatalf("create: %q %v", recovery, err)
	}
	if _, err := CreateAccount(root, "again", "shared-password-2", false); err == nil {
		t.Error("an account was created twice")
	}
	// An instance gets a copy of the record, as the instance manager makes.
	data, err := os.ReadFile(filepath.Join(root, "account.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := host.CreatePrivateFile(filepath.Join(copyProfile, "account.json"), data); err != nil {
		t.Fatal(err)
	}
	a, err := loadLocalAccount(copyProfile)
	if err != nil {
		t.Fatal(err)
	}
	if a.record.TrustedUnlock == nil {
		t.Fatal("Remember me was not stored")
	}
	dir, _ := trustedDevicesDir()
	if err := a.trustedLogin("resume", "", dir); err != nil || len(a.key) != 32 {
		t.Fatalf("the copy does not open with Remember me: %v", err)
	}
	a.lock()
	if err := a.unlock("shared-password-1"); err != nil {
		t.Errorf("the copy does not open with the password: %v", err)
	}
	a.lock()
}
