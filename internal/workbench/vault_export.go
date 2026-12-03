package workbench

// The global management reads and edits the password vaults of every
// instance with these, after the user entered the Cage account password. It
// never keeps the vault contents; it keeps the master key only while the
// vault page is unlocked.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// VaultEntry is one saved website login.
type VaultEntry = vaultEntry

// ErrNoVaultAccount is returned for a profile without a Cage account: it has
// no password vault yet.
var ErrNoVaultAccount = errors.New("这个实例还没有创建 Cage 账户，没有密码保险箱")

// VaultFile is the vault file a profile uses: its own, or the shared one.
func VaultFile(profile string) (string, error) { return vaultFilePath(profile) }

// VaultAccount names the account that seals a profile's vault. Copies of one
// account (the instances share one) have the same id, and one password opens
// them all.
func VaultAccount(profile string) (id, username string, err error) {
	a, err := loadLocalAccount(profile)
	if err != nil {
		return "", "", err
	}
	if a.record == nil {
		return "", "", ErrNoVaultAccount
	}
	sum := sha256.New()
	sum.Write(a.record.Salt)
	sum.Write(a.record.Nonce)
	sum.Write(a.record.SealedKey)
	return hex.EncodeToString(sum.Sum(nil)[:8]), a.record.Username, nil
}

// OpenVaultKey checks the account password of a profile and returns the
// account's master key, which opens its vault. The caller clears it.
func OpenVaultKey(profile, password string) ([]byte, error) {
	a, err := loadLocalAccount(profile)
	if err != nil {
		return nil, err
	}
	if a.record == nil {
		return nil, ErrNoVaultAccount
	}
	if a.record.TrustedDevice != "" {
		return nil, errors.New("这个账户只能用本机信任登录解锁，请先在实例的「设置 → 账户」中设置密码")
	}
	return openAccountKey(a.record, password)
}

// ReadVault returns the saved logins of the vault at path, with passwords.
func ReadVault(ctx context.Context, key []byte, path string) ([]VaultEntry, error) {
	var out []VaultEntry
	err := vaultTransaction(ctx, key, path, false, func(db *vaultData) error {
		out = slices.Clone(db.Entries)
		return nil
	})
	if out == nil {
		out = []VaultEntry{}
	}
	return out, err
}

// SaveVaultEntry adds a login, or changes the one with the entry's id. An
// empty password keeps the saved one.
func SaveVaultEntry(ctx context.Context, key []byte, path string, entry VaultEntry) error {
	return vaultTransaction(ctx, key, path, true, func(db *vaultData) error { return db.save(entry) })
}

// DeleteVaultEntry removes one login.
func DeleteVaultEntry(ctx context.Context, key []byte, path, id string) error {
	return vaultTransaction(ctx, key, path, true, func(db *vaultData) error {
		before := len(db.Entries)
		db.Entries = slices.DeleteFunc(db.Entries, func(e vaultEntry) bool { return e.ID == id })
		if len(db.Entries) == before {
			return errors.New("密码记录不存在")
		}
		return nil
	})
}

// AdoptSharedVault makes a profile that kept its own vault use the shared
// one at shared: its file moves there when the shared one does not exist
// yet, and the profile points at it. It runs when other instances start
// sharing this profile's account, so that they all see one vault.
func AdoptSharedVault(profile, shared string) error {
	pointer := filepath.Join(profile, VaultPointerFile)
	if _, err := os.Stat(pointer); err == nil {
		return nil
	}
	own := filepath.Join(profile, "password-vault.json")
	unlock, err := lockVaultFile(context.Background(), own)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Stat(own); err == nil {
		if _, err := os.Stat(shared); err == nil {
			return errors.New("共享密码保险箱已经存在，这个实例的保险箱保持独立")
		}
		if err := host.EnsurePrivateDir(filepath.Dir(shared)); err != nil {
			return err
		}
		if err := os.Rename(own, shared); err != nil {
			return err
		}
	}
	data, err := json.Marshal(map[string]string{"path": shared})
	if err != nil {
		return err
	}
	return host.CreatePrivateFile(pointer, data)
}
