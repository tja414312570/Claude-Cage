package hubserver

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// When a passphrase is set, vault-lock.json guards Hub access AND derives an
// encryption key so password-vault.json stays encrypted on disk while active.
// Without a passphrase, vaults remain plain JSON for direct local use.

const (
	vaultLockFile    = "vault-lock.json"
	vaultUnlockFor   = 15 * time.Minute
	vaultKDFRounds   = 210_000
	vaultMinLength   = 6
	vaultLockVersion = 2
)

var (
	errVaultLocked     = errors.New("密码保险箱已锁定，请先解锁")
	errVaultPassphrase = errors.New("口令不正确")
	errVaultTooShort   = errors.New("口令至少需要 6 个字符")
)

type vaultLockRecord struct {
	Version int    `json:"version"`
	Salt    string `json:"salt"`
	EncSalt string `json:"enc_salt,omitempty"`
	Hash    string `json:"hash"`
	Updated string `json:"updated"`
}

func (s *Server) vaultLockPath() string { return filepath.Join(Dir(s.Root), vaultLockFile) }

// readVaultLock returns the stored passphrase hash, or nil when none is set.
func (s *Server) readVaultLock() (*vaultLockRecord, error) {
	data, err := os.ReadFile(s.vaultLockPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec vaultLockRecord
	if err := json.Unmarshal(data, &rec); err != nil || rec.Salt == "" || rec.Hash == "" {
		return nil, errors.New("保险箱口令记录已损坏，请删除 hub/vault-lock.json 后重设口令")
	}
	return &rec, nil
}

func (s *Server) writeVaultLock(rec *vaultLockRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(s.vaultLockPath(), append(data, '\n'))
}

// pbkdf2 derives a key from a passphrase with HMAC-SHA256, as RFC 8018
// describes it. It is slow on purpose.
func pbkdf2(passphrase, salt []byte, rounds int) []byte {
	mac := hmac.New(sha256.New, passphrase)
	var block [4]byte
	var out, u []byte
	for block[3] = 1; len(out) < sha256.Size; {
		mac.Reset()
		mac.Write(salt)
		mac.Write(block[:])
		u = mac.Sum(u[:0])
		out = append(out, u...)
		for i := 1; i < rounds; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for j := range u {
				out[len(out)-sha256.Size+j] ^= u[j]
			}
		}
		for i := 3; i >= 0; i-- {
			block[i]++
			if block[i] != 0 {
				break
			}
		}
	}
	return out[:sha256.Size]
}

func vaultHash(passphrase string, salt []byte) string {
	return hex.EncodeToString(pbkdf2([]byte(passphrase), salt, vaultKDFRounds))
}

// vaultOpen reports whether the Hub may read or change the vault now: no
// passphrase is set, or the last unlock has not expired.
func vaultDeriveKey(passphrase, encSalt string) ([]byte, error) {
	salt, err := hex.DecodeString(encSalt)
	if err != nil || len(salt) < 16 {
		return nil, errors.New("口令加密盐值无效")
	}
	return pbkdf2([]byte(passphrase), salt, vaultKDFRounds), nil
}

type vaultSnapshot struct {
	path    string
	entries []workbench.VaultEntry
}

func (s *Server) readVaultsForRewrite(ctx context.Context, encrypted bool, key []byte) ([]vaultSnapshot, error) {
	places, err := s.vaultPlaces()
	if err != nil {
		return nil, err
	}
	var snaps []vaultSnapshot
	for _, p := range places {
		if p.err != "" {
			continue
		}
		if _, statErr := os.Stat(p.path); errors.Is(statErr, os.ErrNotExist) {
			continue
		} else if statErr != nil {
			return nil, statErr
		}
		var entries []workbench.VaultEntry
		if encrypted {
			entries, err = workbench.ReadVault(ctx, key, p.path)
		} else {
			entries, err = workbench.ReadPlainVault(ctx, p.path)
		}
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, vaultSnapshot{path: p.path, entries: entries})
	}
	return snaps, nil
}

// vaultActiveKey returns a copy of the derived disk-encryption key while the
// vault is unlocked. When no passphrase is configured, it returns (nil, true).
func (s *Server) vaultActiveKey() ([]byte, bool) {
	s.vaultMu.Lock()
	defer s.vaultMu.Unlock()
	rec, err := s.readVaultLock()
	if err != nil || rec == nil {
		return nil, true
	}
	if !time.Now().Before(s.vaultUnlockedUntil) || len(s.vaultKey) != 32 {
		clear(s.vaultKey)
		s.vaultKey = nil
		s.vaultUnlockedUntil = time.Time{}
		return nil, false
	}
	key := make([]byte, len(s.vaultKey))
	copy(key, s.vaultKey)
	return key, true
}

func (s *Server) vaultOpen() bool {
	key, open := s.vaultActiveKey()
	clear(key)
	return open
}

func (s *Server) vaultHasPassphrase() bool {
	rec, err := s.readVaultLock()
	return err == nil && rec != nil
}

// vaultUnlock opens the vault for vaultUnlockFor when the passphrase matches.
func (s *Server) vaultUnlock(ctx context.Context, passphrase string) error {
	rec, err := s.readVaultLock()
	if err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	salt, err := hex.DecodeString(rec.Salt)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(vaultHash(passphrase, salt)), []byte(rec.Hash)) != 1 {
		return errVaultPassphrase
	}
	var key []byte
	if rec.Version < 2 || rec.EncSalt == "" {
		snaps, snapErr := s.readVaultsForRewrite(ctx, false, nil)
		if snapErr != nil {
			return snapErr
		}
		encSalt := make([]byte, 16)
		if _, randErr := rand.Read(encSalt); randErr != nil {
			return randErr
		}
		encSaltHex := hex.EncodeToString(encSalt)
		key, err = vaultDeriveKey(passphrase, encSaltHex)
		if err != nil {
			return err
		}
		for _, snap := range snaps {
			if err := workbench.RewriteVaultEncrypted(ctx, key, snap.path, snap.entries); err != nil {
				clear(key)
				return err
			}
		}
		rec.Version = vaultLockVersion
		rec.EncSalt = encSaltHex
		rec.Updated = time.Now().UTC().Format(time.RFC3339)
		if err := s.writeVaultLock(rec); err != nil {
			clear(key)
			return err
		}
	} else {
		key, err = vaultDeriveKey(passphrase, rec.EncSalt)
		if err != nil {
			return err
		}
	}
	s.vaultMu.Lock()
	clear(s.vaultKey)
	s.vaultKey = key
	s.vaultUnlockedUntil = time.Now().Add(vaultUnlockFor)
	s.vaultMu.Unlock()
	return nil
}

func (s *Server) vaultRelock() {
	s.vaultMu.Lock()
	clear(s.vaultKey)
	s.vaultKey = nil
	s.vaultUnlockedUntil = time.Time{}
	s.vaultMu.Unlock()
}

// vaultSetPassphrase sets or changes the passphrase, encrypting or re-encrypting
// all local vaults on disk and leaving the derived key cached while unlocked.
func (s *Server) vaultSetPassphrase(ctx context.Context, current, next string) error {
	if len([]rune(next)) < vaultMinLength {
		return errVaultTooShort
	}
	rec, err := s.readVaultLock()
	if err != nil {
		return err
	}
	var oldKey []byte
	oldEncrypted := false
	if rec != nil {
		salt, decodeErr := hex.DecodeString(rec.Salt)
		if decodeErr != nil {
			return decodeErr
		}
		if subtle.ConstantTimeCompare([]byte(vaultHash(current, salt)), []byte(rec.Hash)) != 1 {
			return errVaultPassphrase
		}
		if rec.Version >= 2 && rec.EncSalt != "" {
			oldKey, decodeErr = vaultDeriveKey(current, rec.EncSalt)
			if decodeErr != nil {
				return decodeErr
			}
			defer clear(oldKey)
			oldEncrypted = true
		}
	}
	snaps, err := s.readVaultsForRewrite(ctx, oldEncrypted, oldKey)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	encSalt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if _, err := rand.Read(encSalt); err != nil {
		return err
	}
	encSaltHex := hex.EncodeToString(encSalt)
	newKey, err := vaultDeriveKey(next, encSaltHex)
	if err != nil {
		return err
	}
	for _, snap := range snaps {
		if err := workbench.RewriteVaultEncrypted(ctx, newKey, snap.path, snap.entries); err != nil {
			clear(newKey)
			return err
		}
	}
	if err := s.writeVaultLock(&vaultLockRecord{
		Version: vaultLockVersion,
		Salt:    hex.EncodeToString(salt),
		EncSalt: encSaltHex,
		Hash:    vaultHash(next, salt),
		Updated: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		clear(newKey)
		return err
	}
	s.vaultMu.Lock()
	clear(s.vaultKey)
	s.vaultKey = newKey
	s.vaultUnlockedUntil = time.Now().Add(vaultUnlockFor)
	s.vaultMu.Unlock()
	return nil
}

func (s *Server) vaultRemovePassphrase(ctx context.Context, current string) error {
	rec, err := s.readVaultLock()
	if err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	salt, err := hex.DecodeString(rec.Salt)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(vaultHash(current, salt)), []byte(rec.Hash)) != 1 {
		return errVaultPassphrase
	}
	if rec.Version >= 2 && rec.EncSalt != "" {
		oldKey, err := vaultDeriveKey(current, rec.EncSalt)
		if err != nil {
			return err
		}
		defer clear(oldKey)
		snaps, err := s.readVaultsForRewrite(ctx, true, oldKey)
		if err != nil {
			return err
		}
		for _, snap := range snaps {
			if err := workbench.RewriteVaultPlain(ctx, snap.path, snap.entries); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(s.vaultLockPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.vaultRelock()
	return nil
}
