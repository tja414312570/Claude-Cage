package hubserver

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type storageRootRequest struct {
	Action  string `json:"action"`
	Root    string `json:"root"`
	Desktop bool   `json:"desktop,omitempty"`
}

var storageRootMu sync.Mutex

func (s *Server) updateStorageRoot(w http.ResponseWriter, r *http.Request) {
	storageRootMu.Lock()
	defer storageRootMu.Unlock()
	var in storageRootRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		requestError(w, errors.New("请求格式无效"))
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		action = "switch"
	}
	if action != "switch" && action != "move" {
		requestError(w, errors.New("不支持的存储操作"))
		return
	}

	rawRoot := strings.TrimSpace(in.Root)
	if rawRoot == "" || !filepath.IsAbs(rawRoot) {
		requestError(w, errors.New("请输入有效的绝对目录路径"))
		return
	}
	targetRoot := filepath.Clean(rawRoot)
	currentRoot := filepath.Clean(s.Root)

	if info, err := os.Stat(targetRoot); err == nil && !info.IsDir() {
		requestError(w, errors.New("目标路径已存在同名文件，请选择目录"))
		return
	}

	if strings.EqualFold(targetRoot, currentRoot) {
		_ = instances.SaveConfiguredRoot(targetRoot)
		jsonReply(w, map[string]any{
			"ok":        true,
			"root":      targetRoot,
			"action":    action,
			"unchanged": true,
		})
		return
	}

	if action == "move" {
		if isSubPath(currentRoot, targetRoot) {
			requestError(w, errors.New("目标目录不能位于当前存储目录内部"))
			return
		}
		if entries, readErr := os.ReadDir(targetRoot); readErr == nil && len(entries) > 0 {
			requestError(w, errors.New("目标目录不为空，请选择空目录或新建目录"))
			return
		}
		list, err := s.Instances.List(r.Context())
		if err != nil {
			requestError(w, err)
			return
		}
		for _, info := range list {
			if info.State.Running() {
				requestError(w, errors.New("请先停止所有运行中的实例，再迁移存储目录"))
				return
			}
		}
		if ops, err := s.operations().list(); err == nil {
			for _, op := range ops {
				if op.Running() {
					requestError(w, errors.New("当前有后台操作正在进行，请稍后再迁移存储目录"))
					return
				}
			}
		}
		if s.Proxies != nil {
			_ = s.Proxies.Stop()
		}
		_, statErr := os.Stat(targetRoot)
		createdTarget := os.IsNotExist(statErr)
		if err := copyStorageTree(currentRoot, targetRoot); err != nil {
			if createdTarget {
				_ = os.RemoveAll(targetRoot)
			}
			requestError(w, err)
			return
		}
		if err := rewriteMovedStoragePaths(currentRoot, targetRoot); err != nil {
			if createdTarget {
				_ = os.RemoveAll(targetRoot)
			}
			requestError(w, err)
			return
		}
	}

	if err := os.MkdirAll(targetRoot, 0o700); err != nil {
		requestError(w, err)
		return
	}
	if err := instances.SaveConfiguredRoot(targetRoot); err != nil {
		requestError(w, err)
		return
	}

	jsonReply(w, map[string]any{
		"ok":            true,
		"root":          targetRoot,
		"previous_root": currentRoot,
		"action":        action,
	})

	if !in.Desktop {
		s.scheduleRootRestart(targetRoot)
	}
}

func isSubPath(parent, child string) bool {
	p := filepath.Clean(parent)
	c := filepath.Clean(child)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
		c = strings.ToLower(c)
	}
	rel, err := filepath.Rel(p, c)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && rel != "")
}

func shouldSkipStorageEntry(rel string, d fs.DirEntry) bool {
	slash := filepath.ToSlash(rel)
	name := d.Name()
	if d.IsDir() {
		return name == "webview2" || name == "locks"
	}
	if strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".sock") {
		return true
	}
	return slash == "control.json" ||
		slash == "control-port.json" ||
		slash == "hub/hub-control.json" ||
		slash == "hub/hub.lock"
}

func copyStorageTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		if shouldSkipStorageEntry(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		return copyFilePreserveMode(path, target)
	})
}

func copyFilePreserveMode(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func rewriteMovedStoragePaths(oldRoot, newRoot string) error {
	patterns := []string{
		filepath.Join(newRoot, "vault-path.json"),
		filepath.Join(newRoot, "base-path.json"),
		filepath.Join(newRoot, "hub", "base.json"),
		filepath.Join(newRoot, "inst", "*", "vault-path.json"),
		filepath.Join(newRoot, "inst", "*", "base-path.json"),
	}
	var candidates []string
	for _, p := range patterns {
		matches, _ := filepath.Glob(p)
		candidates = append(candidates, matches...)
	}
	oldClean := filepath.Clean(oldRoot)
	newClean := filepath.Clean(newRoot)
	for _, file := range candidates {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		changed := false
		for k, v := range doc {
			str, ok := v.(string)
			if !ok || strings.TrimSpace(str) == "" {
				continue
			}
			cleanVal := filepath.Clean(str)
			if !isSubPath(oldClean, cleanVal) {
				continue
			}
			rel, relErr := filepath.Rel(oldClean, cleanVal)
			if relErr != nil {
				continue
			}
			if runtime.GOOS == "windows" && strings.EqualFold(cleanVal, oldClean) {
				rel = "."
			}
			var updated string
			if rel == "." {
				updated = newClean
			} else {
				updated = filepath.Join(newClean, rel)
			}
			if updated != str {
				doc[k] = updated
				changed = true
			}
		}
		if !changed {
			continue
		}
		encoded, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, append(encoded, '\n'), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) scheduleRootRestart(targetRoot string) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		cmd := exec.Command(exe, "hub", "serve")
		env := make([]string, 0, len(os.Environ())+1)
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if strings.EqualFold(k, instances.RootEnv) || strings.EqualFold(k, "CLAUDE_CAGE_CONFIG") {
				continue
			}
			env = append(env, kv)
		}
		env = append(env, instances.RootEnv+"="+targetRoot)
		cmd.Env = env
		host.HideCommandWindow(cmd)
		_ = cmd.Start()
		_ = Stop(s.Root)
	}()
}
