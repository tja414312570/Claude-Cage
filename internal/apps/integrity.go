package apps

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// hashFileLimit is the size up to which a file's content goes into the
// fingerprint. Larger files contribute their path and size only, so checking
// an app stays cheap while an edited script or manifest still changes it.
const hashFileLimit = 1 << 20

// fingerprint identifies the installed files of an app: every regular file's
// relative path and size, plus the content of the files small enough to hash.
// An app edited after the user granted it no longer matches, so the grant
// stops applying until the user confirms the new files. Development folders
// and their dependencies are left out, as Revision leaves them out.
func fingerprint(dir string) (string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if len(files) >= maxFiles {
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	hash := sha256.New()
	for _, rel := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", rel, info.Size())
		if info.Size() <= hashFileLimit {
			data, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			hash.Write(data)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
