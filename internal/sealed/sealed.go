// Package sealed keeps a file's contents encrypted at rest with a key that
// belongs to this machine, so a data directory that is copied, backed up or
// shared does not carry readable secrets. The key file sits next to the data
// it protects, so this is protection against accidental disclosure, not
// against someone who can already read the user's files.
package sealed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// KeyFile is the machine key inside the directory it protects.
const KeyFile = "local-secret.key"

// KeySize is the length of the machine key.
const KeySize = 32

// Envelope is the sealed file: the version, the nonce and the ciphertext.
type Envelope struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Data    []byte `json:"data"`
}

// ErrNotSealed says the file exists but was never sealed, so the caller may
// read it as its own format and seal it. A file that claims to be sealed and
// cannot be opened is a different, real error.
var ErrNotSealed = errors.New("文件没有加密")

// LocalKey reads dir/local-secret.key, creating it when it is missing. A key
// that exists but is not a private regular file of the right size is refused.
func LocalKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, KeyFile)
	key, err := os.ReadFile(path)
	if err == nil {
		if err = host.CheckPrivateFile(path); err != nil {
			return nil, errors.New("本机密钥文件权限不安全")
		}
		if len(key) != KeySize {
			return nil, errors.New("本机密钥文件损坏；现有文件未修改")
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, KeySize)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	if err = host.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	if err = host.CreatePrivateFile(path, key); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	// Another process may have created it first; its key is the one to use.
	if err == nil {
		return key, nil
	}
	key, err = os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(key) != KeySize {
		return nil, errors.New("本机密钥文件损坏；现有文件未修改")
	}
	return key, nil
}

// aead derives the sealing key of one domain from the machine key.
func aead(key []byte, domain string) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, errors.New("本机密钥无效")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(domain))
	derived := mac.Sum(nil)
	defer clear(derived)
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Open reads a sealed file into v. A missing file reports found=false and
// leaves v untouched; a damaged file or one that does not decrypt is an error
// and the file is left exactly as it is.
func Open(path string, key []byte, domain string, limit int, v any) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = host.CheckPrivateFile(path); err != nil {
		return false, fmt.Errorf("%s 权限不安全", filepath.Base(path))
	}
	aead, err := aead(key, domain)
	if err != nil {
		return false, err
	}
	var envelope Envelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.Version == 0 {
		return false, ErrNotSealed
	}
	if envelope.Version != 1 || len(raw) > limit*2 || len(envelope.Nonce) != aead.NonceSize() {
		return false, fmt.Errorf("%s 损坏；现有文件未修改", filepath.Base(path))
	}
	plain, err := aead.Open(nil, envelope.Nonce, envelope.Data, []byte(domain))
	if err != nil {
		return false, fmt.Errorf("%s 无法解密；现有文件未修改", filepath.Base(path))
	}
	defer clear(plain)
	if len(plain) > limit || json.Unmarshal(plain, v) != nil {
		return false, fmt.Errorf("%s 内容无效；现有文件未修改", filepath.Base(path))
	}
	return true, nil
}

// Seal writes v as a sealed file, replacing what is there. The plaintext is
// never written to disk.
func Seal(path string, key []byte, domain string, limit int, v any) error {
	aead, err := aead(key, domain)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(v)
	if err != nil {
		return err
	}
	defer clear(plain)
	if len(plain) > limit {
		return fmt.Errorf("%s 内容过多", filepath.Base(path))
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	envelope, err := json.Marshal(Envelope{
		Version: 1,
		Nonce:   nonce,
		Data:    aead.Seal(nil, nonce, plain, []byte(domain)),
	})
	if err != nil {
		return err
	}
	return writePrivate(path, envelope)
}

// writePrivate replaces path with data through a private temporary file, so a
// crash never leaves a partly written file under the final name.
func writePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := host.EnsurePrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sealed-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
