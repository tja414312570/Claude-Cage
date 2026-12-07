package apps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A linked app runs straight from a folder on this computer instead of a
// copy. Every run compiles the folder's current code, and Revision changes
// whenever a file in it changes, so editing an app needs no reinstall and no
// restart of Cage: hot reload for app development.
//
// installed/<name>/ then holds only linkFile, which names the folder.
const linkFile = ".cage-link"

type appLink struct {
	Path   string    `json:"path"`
	Linked time.Time `json:"linked"`
}

// appDir is where an installed app's files are: its copy, or the folder it
// is linked to.
func (e *Engine) appDir(name string) string {
	dir := e.dir("installed", name)
	if l, ok := readLink(dir); ok {
		return l.Path
	}
	return dir
}

func readLink(dir string) (appLink, bool) {
	var l appLink
	data, err := os.ReadFile(filepath.Join(dir, linkFile))
	if err != nil || json.Unmarshal(data, &l) != nil || !filepath.IsAbs(l.Path) {
		return appLink{}, false
	}
	return l, true
}

// LinkedPath is the folder a linked app runs from, or "" for a copy.
func (e *Engine) LinkedPath(name string) string {
	if l, ok := readLink(e.dir("installed", name)); ok {
		return l.Path
	}
	return ""
}

// InstallLink installs an app that runs from folder dir. Its scripts must
// compile now; later edits take effect on the next run.
func (e *Engine) InstallLink(dir string) (AppView, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return AppView{}, err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return AppView{}, fmt.Errorf("找不到应用目录 %s", dir)
	}
	m, err := LoadManifest(abs)
	if err != nil {
		return AppView{}, err
	}
	for _, a := range m.Contributes.Actions {
		if _, err := Compile(abs, a.Script); err != nil {
			return AppView{}, fmt.Errorf("操作“%s”：%w", a.ID, err)
		}
	}
	for _, p := range m.ReferencedPages() {
		if _, err := resolveAppFile(abs, p); err != nil {
			return AppView{}, fmt.Errorf("页面 %s 不存在", p)
		}
	}
	if m.Readme != "" {
		if _, err := resolveAppFile(abs, m.Readme); err != nil {
			return AppView{}, fmt.Errorf("说明文档 %s 不存在", m.Readme)
		}
	}
	staging := e.dir("staging", fmt.Sprintf("%s-%d", m.Name, time.Now().UnixNano()))
	defer os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return AppView{}, err
	}
	data, _ := json.Marshal(appLink{Path: abs, Linked: time.Now().UTC()})
	if err := os.WriteFile(filepath.Join(staging, linkFile), data, 0o600); err != nil {
		return AppView{}, err
	}
	return e.commit(m, staging, "link")
}

// Revision fingerprints an installed app's files: names, sizes and change
// times. It changes when the app's code or manifest changes.
func (e *Engine) Revision(name string) (string, error) {
	if !appName.MatchString(name) {
		return "", errors.New("应用名称无效")
	}
	dir := e.appDir(name)
	var lines []string
	count := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if count++; count > maxFiles {
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		lines = append(lines, fmt.Sprintf("%s|%d|%d", filepath.ToSlash(rel), info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("无法读取应用目录：%w", err)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8]), nil
}
