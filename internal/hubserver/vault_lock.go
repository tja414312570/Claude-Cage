package hubserver

import (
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
)

// The vault itself stays plain JSON, because the instances' browsers read it
// directly. What this lock protects is the Hub's own access to it: with a
// passphrase set, showing, copying, changing and deleting records all need an
// unlock first, and the unlock expires.

const (
	vaultLockFile    = "vault-lock.json"
	vaultUnlockFor   = 15 * time.Minute
	vaultKDFRounds   = 210_000
	vaultMinLength   = 6
	vaultLockVersion = 1
)

var (
	errVaultLocked     = errors.New("密码保险箱已锁定，请先解锁")
	errVaultPassphrase = errors.New("口令不正确")
	errVaultTooShort   = errors.New("口令至少需要 6 个字符")
)

type vaultLockRecord struct {
	Version int    `json:"version"`
	Salt    string `json:"salt"`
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
func (s *Server) vaultOpen() bool {
	s.vaultMu.Lock()
	defer s.vaultMu.Unlock()
	rec, err := s.readVaultLock()
	if err != nil || rec == nil {
		return true
	}
	return time.Now().Before(s.vaultUnlockedUntil)
}

func (s *Server) vaultHasPassphrase() bool {
	rec, err := s.readVaultLock()
	return err == nil && rec != nil
}

// vaultUnlock opens the vault for vaultUnlockFor when the passphrase matches.
func (s *Server) vaultUnlock(passphrase string) error {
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
	s.vaultMu.Lock()
	s.vaultUnlockedUntil = time.Now().Add(vaultUnlockFor)
	s.vaultMu.Unlock()
	return nil
}

func (s *Server) vaultRelock() {
	s.vaultMu.Lock()
	s.vaultUnlockedUntil = time.Time{}
	s.vaultMu.Unlock()
}

// vaultSetPassphrase sets or changes the passphrase. Changing it needs the
// current one; the vault stays open afterwards.
func (s *Server) vaultSetPassphrase(current, next string) error {
	if len([]rune(next)) < vaultMinLength {
		return errVaultTooShort
	}
	rec, err := s.readVaultLock()
	if err != nil {
		return err
	}
	if rec != nil {
		salt, decodeErr := hex.DecodeString(rec.Salt)
		if decodeErr != nil {
			return decodeErr
		}
		if subtle.ConstantTimeCompare([]byte(vaultHash(current, salt)), []byte(rec.Hash)) != 1 {
			return errVaultPassphrase
		}
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	if err := s.writeVaultLock(&vaultLockRecord{
		Version: vaultLockVersion, Salt: hex.EncodeToString(salt),
		Hash: vaultHash(next, salt), Updated: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	s.vaultMu.Lock()
	s.vaultUnlockedUntil = time.Now().Add(vaultUnlockFor)
	s.vaultMu.Unlock()
	return nil
}

func (s *Server) vaultRemovePassphrase(current string) error {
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
	if err := os.Remove(s.vaultLockPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.vaultRelock()
	return nil
}
