package apps

import (
	"archive/zip"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The offline catalog: apps that ship inside Cage. Nothing is downloaded.
//
//go:embed all:catalog
var catalogFS embed.FS

const (
	maxPackage     = 20 << 20
	maxUnpacked    = 50 << 20
	maxPackageFile = 10 << 20
	maxFiles       = 500
)

// CatalogEntry is one app of the offline catalog.
type CatalogEntry struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Author      string   `json:"author,omitempty"`
	Permissions []string `json:"permissions"`
	Network     []string `json:"network"`
	Installed   string   `json:"installed,omitempty"`
}

func (e *Engine) catalog() fs.FS {
	if e.Catalog != nil {
		return e.Catalog
	}
	sub, _ := fs.Sub(catalogFS, "catalog")
	return sub
}

// CatalogList lists the offline catalog with what is installed.
func (e *Engine) CatalogList() ([]CatalogEntry, error) {
	cat := e.catalog()
	entries, err := fs.ReadDir(cat, ".")
	if err != nil {
		return nil, err
	}
	out := []CatalogEntry{}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(cat, entry.Name()+"/"+ManifestFile)
		if err != nil {
			continue
		}
		m, err := ParseManifest(data)
		if err != nil || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		c := CatalogEntry{Name: m.Name, Title: m.Title(), Version: m.Version, Description: m.Description, Author: m.Author,
			Permissions: append([]string{}, m.Permissions...), Network: append([]string{}, m.Network...)}
		if have, err := LoadManifest(e.appDir(m.Name)); err == nil {
			c.Installed = have.Version
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out, nil
}

// InstallCatalog installs or updates an app from the offline catalog.
func (e *Engine) InstallCatalog(name string) (AppView, error) {
	if !appName.MatchString(name) {
		return AppView{}, errors.New("应用名称无效")
	}
	// A catalog folder may be named for people; the app
	// is found by the name in its app.json.
	cat := e.catalog()
	folder := ""
	entries, err := fs.ReadDir(cat, ".")
	if err != nil {
		return AppView{}, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(cat, entry.Name()+"/"+ManifestFile)
		if err != nil {
			continue
		}
		if m, err := ParseManifest(data); err == nil && m.Name == name {
			folder = entry.Name()
			break
		}
	}
	if folder == "" {
		return AppView{}, fmt.Errorf("离线市场没有应用“%s”", name)
	}
	sub, err := fs.Sub(cat, folder)
	if err != nil {
		return AppView{}, err
	}
	files := map[string][]byte{}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sub, p)
		files[p] = data
		return err
	})
	if err != nil {
		return AppView{}, err
	}
	return e.install(files, "catalog")
}

// InstallZip installs or updates an app from a zip package. The package
// holds app.json at its top, or inside a single top-level folder.
func (e *Engine) InstallZip(r io.Reader) (AppView, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPackage+1))
	if err != nil {
		return AppView{}, err
	}
	if len(data) > maxPackage {
		return AppView{}, errors.New("应用包超过 20 MB")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return AppView{}, errors.New("应用包不是有效的 zip 文件")
	}
	if len(zr.File) > maxFiles*2 {
		return AppView{}, fmt.Errorf("应用包最多 %d 个文件", maxFiles)
	}
	files := map[string][]byte{}
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasSuffix(name, "/") {
			continue
		}
		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 || !mode.IsRegular() && mode.Type() != 0 {
			return AppView{}, fmt.Errorf("应用包不能包含链接或特殊文件：%s", f.Name)
		}
		if err := checkRelative(name); err != nil {
			return AppView{}, fmt.Errorf("应用包里的路径无效：%s", f.Name)
		}
		if f.UncompressedSize64 > maxPackageFile {
			return AppView{}, fmt.Errorf("文件超过 10 MB：%s", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return AppView{}, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, maxPackageFile+1))
		rc.Close()
		if err != nil {
			return AppView{}, fmt.Errorf("应用包已损坏：%s", f.Name)
		}
		if len(body) > maxPackageFile {
			return AppView{}, fmt.Errorf("文件超过 10 MB：%s", f.Name)
		}
		if total += int64(len(body)); total > maxUnpacked {
			return AppView{}, errors.New("应用包解压后超过 50 MB")
		}
		if _, dup := files[name]; dup {
			return AppView{}, fmt.Errorf("应用包里有重复文件：%s", f.Name)
		}
		files[name] = body
	}
	if _, ok := files[ManifestFile]; !ok {
		// One top-level folder: strip it.
		prefix := ""
		for name := range files {
			top, _, found := strings.Cut(name, "/")
			if !found || prefix != "" && top != prefix {
				return AppView{}, errors.New("应用包需要在顶层或唯一的顶层目录里包含 app.json")
			}
			prefix = top
		}
		stripped := map[string][]byte{}
		for name, body := range files {
			stripped[strings.TrimPrefix(name, prefix+"/")] = body
		}
		files = stripped
	}
	return e.install(files, "file")
}

// InstallDir installs or updates an app from a folder on this computer.
func (e *Engine) InstallDir(dir string) (AppView, error) {
	files := map[string][]byte{}
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("应用目录不能包含链接：%s", p)
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if total += int64(len(data)); total > maxUnpacked || len(files) >= maxFiles {
			return errors.New("应用目录超过 50 MB 或 500 个文件")
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return AppView{}, err
	}
	return e.install(files, "folder")
}

// ExportZip packages an installed (or hot-reloaded) app directory into a zip
// archive whose format matches InstallZip, returning the suggested file name.
func (e *Engine) ExportZip(name string, w io.Writer) (string, error) {
	view, err := e.App(name)
	if err != nil {
		return "", err
	}
	dir := e.appDir(view.Name)
	m, err := LoadManifest(dir)
	if err != nil {
		return "", err
	}
	files := map[string][]byte{}
	var total int64
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		if base == ".DS_Store" || strings.EqualFold(base, "Thumbs.db") {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if err := checkRelative(slash); err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if len(data) > maxPackageFile {
			return fmt.Errorf("文件超过 10 MB：%s", slash)
		}
		if total += int64(len(data)); total > maxUnpacked || len(files) >= maxFiles {
			return errors.New("应用目录超过 50 MB 或 500 个文件")
		}
		files[slash] = data
		return nil
	})
	if err != nil {
		return "", err
	}
	if _, ok := files[ManifestFile]; !ok {
		return "", errors.New("缺少 app.json")
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)

	zw := zip.NewWriter(w)
	for _, k := range names {
		hdr := &zip.FileHeader{
			Name:     k,
			Method:   zip.Deflate,
			Modified: time.Now().UTC(),
		}
		entry, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return "", err
		}
		if _, err := entry.Write(files[k]); err != nil {
			_ = zw.Close()
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s.zip", m.Name, m.Version), nil
}

// install writes files as an app. The previous version moves to removed/;
// its grant stays only if the new version asks for nothing more.
func (e *Engine) install(files map[string][]byte, source string) (AppView, error) {
	if len(files) > maxFiles {
		return AppView{}, fmt.Errorf("应用最多 %d 个文件", maxFiles)
	}
	raw, ok := files[ManifestFile]
	if !ok {
		return AppView{}, errors.New("缺少 app.json")
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return AppView{}, err
	}
	for _, a := range m.Contributes.Actions {
		if _, ok := files[a.Script]; !ok {
			return AppView{}, fmt.Errorf("操作“%s”的脚本 %s 不存在", a.ID, a.Script)
		}
	}
	for _, p := range m.ReferencedPages() {
		if _, ok := files[p]; !ok {
			return AppView{}, fmt.Errorf("页面 %s 不存在", p)
		}
	}
	if m.Readme != "" {
		if _, ok := files[m.Readme]; !ok {
			return AppView{}, fmt.Errorf("说明文档 %s 不存在", m.Readme)
		}
	}
	portableNames := map[string]string{}
	for name := range files {
		if err := checkRelative(name); err != nil {
			return AppView{}, err
		}
		key := strings.ToLower(name)
		if previous, ok := portableNames[key]; ok && previous != name {
			return AppView{}, fmt.Errorf("应用包里的文件仅大小写不同：%s 和 %s", previous, name)
		}
		portableNames[key] = name
	}
	e.mu.Lock()
	e.load()
	if e.appBusyLocked(m.Name) {
		e.mu.Unlock()
		return AppView{}, errors.New("应用正在运行，请先停止再更新")
	}
	e.mu.Unlock()
	staging := e.dir("staging", fmt.Sprintf("%s-%d", m.Name, time.Now().UnixNano()))
	defer os.RemoveAll(staging)
	for name, data := range files {
		p := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return AppView{}, err
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return AppView{}, err
		}
	}
	// Every script must compile before anything replaces the old version.
	for _, a := range m.Contributes.Actions {
		if _, err := Compile(staging, a.Script); err != nil {
			return AppView{}, fmt.Errorf("操作“%s”：%w", a.ID, err)
		}
	}
	return e.commit(m, staging, source)
}

// commit replaces installed/<name> with staging and records the source. The
// previous version moves to removed/ and comes back if anything fails.
func (e *Engine) commit(m Manifest, staging, source string) (AppView, error) {
	e.mu.Lock()
	e.load()
	if e.appBusyLocked(m.Name) {
		e.mu.Unlock()
		return AppView{}, errors.New("应用正在运行，请先停止再更新")
	}
	if err := os.MkdirAll(e.dir("installed"), 0o700); err != nil {
		e.mu.Unlock()
		return AppView{}, err
	}
	retired, err := e.retire(m.Name)
	if err != nil {
		e.mu.Unlock()
		return AppView{}, err
	}
	if err := os.Rename(staging, e.dir("installed", m.Name)); err != nil {
		if retired != "" {
			_ = os.Rename(retired, e.dir("installed", m.Name))
		}
		e.mu.Unlock()
		return AppView{}, err
	}
	s, err := e.loadState()
	if err == nil {
		st := s.Apps[m.Name]
		if st == nil {
			st = &appState{}
			s.Apps[m.Name] = st
		}
		st.Source = source
		now := time.Now().UTC()
		if st.InstalledAt.IsZero() {
			st.InstalledAt = now
		}
		st.Updated = now
		if !granted(m, st) {
			st.Enabled = false
			st.Fingerprint = ""
		} else if current, ferr := fingerprint(e.dir("installed", m.Name)); ferr == nil {
			// The user installed this version on purpose, so the grant
			// follows the files they just chose.
			st.Fingerprint = current
		}
		err = e.saveState(s)
	}
	if err != nil {
		_ = os.MkdirAll(e.dir("removed"), 0o700)
		failed := e.uniqueRetiredPath(m.Name + "-failed")
		if moveErr := os.Rename(e.dir("installed", m.Name), failed); moveErr == nil && retired != "" {
			_ = os.Rename(retired, e.dir("installed", m.Name))
		}
	}
	e.mu.Unlock()
	if err != nil {
		return AppView{}, err
	}
	return e.App(m.Name)
}
