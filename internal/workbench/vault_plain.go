package workbench

// The local password vault keeps the existing password-vault.json data shape
// but stores it without encryption. Cage has no account or unlock step.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func plainVaultTransaction(ctx context.Context, path string, mutate bool, fn func(*vaultData) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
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
		if len(raw) > vaultLimit*2 {
			return errors.New("密码保险箱损坏，请从备份恢复；现有文件未修改")
		}
		var probe map[string]json.RawMessage
		if json.Unmarshal(raw, &probe) != nil {
			return errors.New("密码保险箱不是明文格式；请先导出或备份原数据")
		}
		if _, ok := probe["entries"]; !ok {
			return errors.New("密码保险箱仍是旧加密格式；Cage 不会自动解密或覆盖，请先备份并迁移")
		}
		if err := json.Unmarshal(raw, &db); err != nil || len(raw) > vaultLimit {
			return errors.New("密码保险箱内容无效；现有文件未修改")
		}
	}
	if err := fn(&db); err != nil {
		return err
	}
	if !mutate {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("操作已取消")
	}
	plain, err := json.Marshal(db)
	if err != nil {
		return err
	}
	if len(plain) > vaultLimit {
		return errors.New("密码保险箱已满，请删除不再使用的记录")
	}
	if err := writePrivate(path, db); err != nil {
		return errors.New("密码保险箱未能保存，请检查磁盘空间与权限")
	}
	return nil
}

// ReadPlainVault reads the local unencrypted vault.
func ReadPlainVault(ctx context.Context, path string) ([]VaultEntry, error) {
	var out []VaultEntry
	err := plainVaultTransaction(ctx, path, false, func(db *vaultData) error {
		out = slices.Clone(db.Entries)
		return nil
	})
	if out == nil {
		out = []VaultEntry{}
	}
	return out, err
}

// SavePlainVaultEntry adds or edits an entry in the plaintext vault.
func SavePlainVaultEntry(ctx context.Context, path string, entry VaultEntry) error {
	return plainVaultTransaction(ctx, path, true, func(db *vaultData) error { return db.save(entry) })
}

// DeletePlainVaultEntry removes one entry from the plaintext vault.
func DeletePlainVaultEntry(ctx context.Context, path, id string) error {
	return plainVaultTransaction(ctx, path, true, func(db *vaultData) error {
		before := len(db.Entries)
		db.Entries = slices.DeleteFunc(db.Entries, func(e vaultEntry) bool { return e.ID == id })
		if len(db.Entries) == before {
			return errors.New("密码记录不存在")
		}
		return nil
	})
}
