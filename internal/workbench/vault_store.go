package workbench

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

const vaultDomain = "Cage password vault v1"
const vaultLimit = 4 << 20

type vaultEntry struct {
	ID       string `json:"id"`
	Origin   string `json:"origin"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Updated  string `json:"updated"`
}
type vaultData struct {
	Entries        []vaultEntry      `json:"entries"`
	Blocked        []string          `json:"blocked"`
	GuestPasswords map[string]string `json:"guest_passwords,omitempty"`
}
type vaultEnvelope struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Data    []byte `json:"data"`
}

// VaultPointerFile names, inside a profile, the vault file that profile
// shares with other instances. Without it the profile keeps its own.
const VaultPointerFile = instances.VaultPointerFile

// vaultFilePath is the vault file of a profile: its own, or the shared one
// its pointer file names. A damaged pointer is an error, never a silent
// fall back to a private vault, which would hide the user's passwords.
func vaultFilePath(profile string) (string, error) {
	own := filepath.Join(profile, "password-vault.json")
	b, err := os.ReadFile(filepath.Join(profile, VaultPointerFile))
	if os.IsNotExist(err) {
		return own, nil
	}
	var pointer struct {
		Path string `json:"path"`
	}
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &pointer) != nil || !filepath.IsAbs(pointer.Path) ||
		filepath.Base(pointer.Path) != "password-vault.json" || filepath.Clean(pointer.Path) != pointer.Path {
		return "", errors.New("共享密码保险箱的位置记录无效；现有文件未修改")
	}
	return pointer.Path, nil
}

// lockVaultFile takes the exclusive lock of a vault file, waiting for other
// Cage processes that hold it. The lock lives in a sibling file, because the
// vault itself is replaced by rename on every save.
func lockVaultFile(ctx context.Context, vault string) (func(), error) {
	if err := host.EnsurePrivateDir(filepath.Dir(vault)); err != nil {
		return nil, errors.New("无法使用密码保险箱所在目录")
	}
	f, err := openControlLockFile(vault+".lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, errors.New("无法锁定密码保险箱")
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		err = lockController(f)
		if err == nil {
			return func() { unlockController(f); f.Close() }, nil
		}
		if !controllerLockContended(err) || !time.Now().Before(deadline) || ctx.Err() != nil {
			f.Close()
			return nil, errors.New("密码保险箱正被其他环境使用，请稍后再试")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func vaultOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "\x00\r\n") || len(raw) > 4096 {
		return "", errors.New("密码保险箱只支持 HTTPS 网站地址")
	}
	host := strings.ToLower(u.Host)
	if u.Port() == "443" {
		host = strings.TrimSuffix(host, ":443")
	}
	return "https://" + host, nil
}

// withVault reads and writes the local plaintext vault. The vault file lock
// serializes Cage processes, so no account key or unlock step is involved.
func (a *localAccount) withVault(ctx context.Context, mutate bool, fn func(*vaultData) error) error {
	if a == nil {
		return errors.New("密码保险箱不可用")
	}
	path, err := vaultFilePath(filepath.Dir(a.path))
	if err != nil {
		return err
	}
	return plainVaultTransaction(ctx, path, mutate, fn)
}

func vaultAEAD(accountKey []byte) (cipher.AEAD, error) {
	if len(accountKey) != 32 {
		return nil, errors.New("请先解锁 Cage")
	}
	mac := hmac.New(sha256.New, accountKey)
	mac.Write([]byte(vaultDomain))
	key := mac.Sum(nil)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealVaultData(aead cipher.AEAD, path string, db vaultData) error {
	plain, err := json.Marshal(db)
	if err != nil {
		return err
	}
	defer clear(plain)
	if len(plain) > vaultLimit {
		return errors.New("密码保险箱已满，请删除不再使用的记录")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	if err = writePrivate(path, vaultEnvelope{1, nonce, aead.Seal(nil, nonce, plain, []byte(vaultDomain))}); err != nil {
		return errors.New("密码保险箱未能保存，请检查磁盘空间与权限")
	}
	return nil
}

// vaultTransaction reads the vault file at path, sealed with the vault key
// of an account's master key, runs fn on it and, when mutate is set, seals
// and saves the result. It holds the vault's file lock throughout.
func vaultTransaction(ctx context.Context, accountKey []byte, path string, mutate bool, fn func(*vaultData) error) error {
	if ctx.Err() != nil {
		return errors.New("请先解锁 Cage")
	}
	aead, err := vaultAEAD(accountKey)
	if err != nil {
		return err
	}
	// Other Cage instances may share this file. The in-process mutex above
	// does not cover them, so the whole read-modify-write holds a file lock.
	unlock, err := lockVaultFile(ctx, path)
	if err != nil {
		return err
	}
	defer unlock()
	db := vaultData{Entries: []vaultEntry{}, Blocked: []string{}}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("无法读取密码保险箱")
	}
	if err == nil {
		if host.CheckPrivateFile(path) != nil {
			return errors.New("密码保险箱文件权限不安全")
		}
		var sealed vaultEnvelope
		if len(raw) > vaultLimit*2 || json.Unmarshal(raw, &sealed) != nil || sealed.Version != 1 || len(sealed.Nonce) != aead.NonceSize() {
			return errors.New("密码保险箱损坏，请从备份恢复；现有文件未修改")
		}
		plain, err := aead.Open(nil, sealed.Nonce, sealed.Data, []byte(vaultDomain))
		if err != nil {
			return errors.New("密码保险箱无法解密；现有文件未修改")
		}
		defer clear(plain)
		if len(plain) > vaultLimit || json.Unmarshal(plain, &db) != nil {
			return errors.New("密码保险箱内容无效；现有文件未修改")
		}
	}
	if err = fn(&db); err != nil {
		return err
	}
	if !mutate {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("操作已取消")
	}
	return sealVaultData(aead, path, db)
}

func (db *vaultData) save(entry vaultEntry) error {
	origin, err := vaultOrigin(entry.Origin)
	if err != nil {
		return err
	}
	entry.Origin = origin
	if len(entry.Username) > 1024 || len(entry.Password) > 8192 || strings.ContainsAny(entry.Username, "\x00\r\n") {
		return errors.New("账号或密码过长或无效")
	}
	index := -1
	for i, old := range db.Entries {
		if old.ID == entry.ID && entry.ID != "" {
			index = i
		}
		if old.Origin == origin && old.Username == entry.Username && old.ID != entry.ID {
			return errors.New("此网站已有同名账号，请编辑已有记录")
		}
	}
	if entry.ID != "" && index < 0 {
		return errors.New("密码记录不存在，请刷新后重试")
	}
	if index >= 0 && entry.Password == "" {
		entry.Password = db.Entries[index].Password
	}
	if entry.Password == "" {
		return errors.New("请输入密码")
	}
	entry.Updated = time.Now().UTC().Format(time.RFC3339)
	if index >= 0 {
		db.Entries[index] = entry
	} else {
		entry.ID = randomToken()
		db.Entries = append(db.Entries, entry)
	}
	db.Blocked = slices.DeleteFunc(db.Blocked, func(s string) bool { return s == origin })
	return nil
}

// Reauthentication does not rotate the access epoch or enable automatic login.
func (a *localAccount) verifyVaultPassword(password string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record != nil && a.record.TrustedDevice != "" {
		return errors.New("查看或复制密码前，请在本机的「设置 → 账户」设置密码")
	}
	if len(a.key) != 32 {
		return errors.New("请先解锁 Cage")
	}
	if time.Now().Before(a.nextAttempt) {
		return errors.New("请稍后再试")
	}
	key, err := openAccountKey(a.record, password)
	defer clear(key)
	if err != nil {
		a.nextAttempt = time.Now().Add(time.Second)
		return err
	}
	a.nextAttempt = time.Time{}
	return nil
}
