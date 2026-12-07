package hubserver

// Building the base environment: the system and the preinstalled software
// every instance's environment is copied from. Global management drives the
// base profile's own workbench through the steps its first-run setup takes
// (Debian sources, install, network check), so the build is the one an
// instance used to make for itself, made once.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

const baseRecordFile = "base.json"
const baseBuildLogLimit = 512 << 10

// baseRecord is what global management keeps about the base environment.
type baseRecord struct {
	Proxy string `json:"proxy,omitempty"`
	// ActiveRevision is the template future instances copy. Empty means the
	// live base profile itself.
	ActiveRevision string `json:"active_revision,omitempty"`
	// Options are the device choices every instance's guest is made with;
	// identity values (host name, accounts) are random per instance.
	Options guestprofile.Options `json:"options"`
	Built   time.Time            `json:"built,omitempty"`
}

type baseRevision struct {
	ID        string    `json:"id"`
	Label     string    `json:"label,omitempty"`
	Created   time.Time `json:"created"`
	Built     time.Time `json:"built,omitempty"`
	Source    string    `json:"source,omitempty"`
	SizeBytes int64     `json:"size_bytes"`
}

type baseRevisionView struct {
	baseRevision
	Active bool `json:"active"`
	Ready  bool `json:"ready"`
}

var baseRevisionID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(?:-[0-9]+)?$`)

// baseBuild is the build running now, or the last one.
type baseBuild struct {
	mu        sync.Mutex
	running   bool
	phase     string
	message   string
	progress  json.RawMessage
	log       string
	jobID     string
	jobOffset int
	err       string
	cancel    context.CancelFunc
	started   time.Time
	updated   time.Time
}

func (s *Server) baseRecordPath() string  { return filepath.Join(Dir(s.Root), baseRecordFile) }
func (s *Server) baseVersionsDir() string { return filepath.Join(Dir(s.Root), "bases") }

func (s *Server) baseRevisionDir(id string) (string, error) {
	if !baseRevisionID.MatchString(id) {
		return "", errors.New("基础模板版本标识无效")
	}
	return filepath.Join(s.baseVersionsDir(), id), nil
}

func (s *Server) activeBasePath() string {
	rec := s.loadBaseRecord()
	if rec.ActiveRevision != "" {
		if dir, err := s.baseRevisionDir(rec.ActiveRevision); err == nil && cage.SharedBaseReady(dir) {
			return dir
		}
	}
	return s.Instances.BaseProfile()
}

func loadBaseRevision(dir string) (baseRevision, error) {
	var rev baseRevision
	data, err := os.ReadFile(filepath.Join(dir, "revision.json"))
	if err != nil {
		return rev, err
	}
	if len(data) > 64<<10 || json.Unmarshal(data, &rev) != nil || !baseRevisionID.MatchString(rev.ID) {
		return rev, errors.New("基础模板版本记录无效")
	}
	return rev, nil
}

func (s *Server) baseVersions() ([]baseRevisionView, error) {
	entries, err := os.ReadDir(s.baseVersionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return []baseRevisionView{}, nil
	}
	if err != nil {
		return nil, err
	}
	active := s.loadBaseRecord().ActiveRevision
	versions := []baseRevisionView{}
	for _, entry := range entries {
		if !entry.IsDir() || !baseRevisionID.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(s.baseVersionsDir(), entry.Name())
		rev, readErr := loadBaseRevision(dir)
		if readErr != nil {
			continue
		}
		versions = append(versions, baseRevisionView{
			baseRevision: rev,
			Active:       rev.ID == active,
			Ready:        cage.SharedBaseReady(dir),
		})
	}
	sort.Slice(versions, func(i, j int) bool {
		return versions[i].Created.After(versions[j].Created)
	})
	return versions, nil
}

func (s *Server) loadBaseRecord() baseRecord {
	var r baseRecord
	if data, err := os.ReadFile(s.baseRecordPath()); err == nil {
		_ = json.Unmarshal(data, &r)
	}
	return r
}

func (s *Server) saveBaseRecord(r baseRecord) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(s.baseRecordPath(), append(data, '\n'))
}

// ensureInitialBaseRevision gives an existing, pre-versioning installation a
// first immutable template version. The snapshot uses hard links where
// possible, so upgrading does not duplicate the base disk.
func (s *Server) ensureInitialBaseRevision() {
	rec := s.loadBaseRecord()
	if rec.ActiveRevision != "" {
		return
	}
	if versions, err := s.baseVersions(); err != nil || len(versions) > 0 {
		return
	}
	if !cage.SharedBaseReady(s.Instances.BaseProfile()) {
		return
	}
	revision, err := s.snapshotBase("现有基础环境", "migration")
	if err != nil {
		diagnostics.Log("warn", "hub", "为现有基础环境建立首个版本失败："+err.Error())
		return
	}
	rec.ActiveRevision = revision.ID
	if err := s.saveBaseRecord(rec); err != nil {
		diagnostics.Log("warn", "hub", "保存首个基础模板版本指针失败："+err.Error())
	}
}

// snapshotBase preserves the stopped base VM as an independent version. A
// published disk never shares a writable file identity with the builder.
func (s *Server) snapshotBase(label, source string) (baseRevision, error) {
	s.baseVersionMu.Lock()
	defer s.baseVersionMu.Unlock()
	base := s.Instances.BaseProfile()
	if !cage.SharedBaseReady(base) {
		return baseRevision{}, errors.New("基础环境尚未准备完成")
	}
	if state, err := s.Instances.Controller.State(s.context(), base); err != nil || state.VM {
		return baseRevision{}, errors.New("必须确认基础虚拟机停止后才能保存版本")
	}
	if err := os.MkdirAll(s.baseVersionsDir(), 0o700); err != nil {
		return baseRevision{}, err
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	id := stamp
	for suffix := 2; ; suffix++ {
		if _, err := os.Lstat(filepath.Join(s.baseVersionsDir(), id)); errors.Is(err, os.ErrNotExist) {
			break
		}
		id = fmt.Sprintf("%s-%d", stamp, suffix)
	}
	final := filepath.Join(s.baseVersionsDir(), id)
	tmp := filepath.Join(s.baseVersionsDir(), ".tmp-"+id)
	_ = os.RemoveAll(tmp)
	cleanup := func() { _ = os.RemoveAll(tmp) }
	baseHome, err := cage.SharedBaseHome(base)
	if err != nil {
		return baseRevision{}, err
	}
	home := filepath.Join(tmp, "state", "lima")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return baseRevision{}, err
	}
	size, err := copyTemplateTree(filepath.Join(baseHome, "base"), filepath.Join(home, "base"))
	if err != nil {
		cleanup()
		return baseRevision{}, fmt.Errorf("保存基础模板磁盘：%w", err)
	}
	if _, err := os.Stat(filepath.Join(baseHome, "_config")); err == nil {
		configSize, copyErr := copyTemplateTree(filepath.Join(baseHome, "_config"), filepath.Join(home, "_config"))
		if copyErr != nil {
			cleanup()
			return baseRevision{}, fmt.Errorf("保存基础模板 Lima 配置：%w", copyErr)
		}
		size += configSize
	}
	for _, name := range []string{"config.json", "guest-profile.json", "environment.json"} {
		if copyErr := copyRegularFile(filepath.Join(base, name), filepath.Join(tmp, name)); copyErr != nil && !errors.Is(copyErr, os.ErrNotExist) {
			cleanup()
			return baseRevision{}, copyErr
		}
	}
	for _, name := range []string{state.BaseVersion, state.BaseBuiltBy} {
		if copyErr := copyRegularFile(filepath.Join(base, "state", name), filepath.Join(tmp, "state", name)); copyErr != nil && !errors.Is(copyErr, os.ErrNotExist) {
			cleanup()
			return baseRevision{}, copyErr
		}
	}
	builtText := strings.TrimSpace(readSmallFile(filepath.Join(base, "state", state.BaseVersion)))
	var built time.Time
	if unix, parseErr := strconv.ParseInt(builtText, 10, 64); parseErr == nil {
		built = time.Unix(unix, 0).UTC()
	}
	revision := baseRevision{ID: id, Label: strings.TrimSpace(label), Created: time.Now().UTC(), Built: built, Source: source, SizeBytes: size}
	data, err := json.MarshalIndent(revision, "", "  ")
	if err != nil {
		cleanup()
		return baseRevision{}, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "revision.json"), append(data, '\n'), 0o600); err != nil {
		cleanup()
		return baseRevision{}, err
	}
	if err := host.ProtectFile(filepath.Join(tmp, "revision.json")); err != nil {
		cleanup()
		return baseRevision{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		cleanup()
		return baseRevision{}, err
	}
	diagnostics.Log("info", "hub", "已保存基础模板版本 "+id)
	return revision, nil
}

func readSmallFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 {
		return ""
	}
	return string(data)
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr == nil {
		// A template snapshot is copied by an elevated process, whose new
		// files are owned by BUILTIN\Administrators. The guest profile reader
		// correctly rejects that owner, so every copied private record must be
		// handed back to the current user.
		copyErr = host.ProtectFile(dst)
	}
	if copyErr != nil {
		_ = os.Remove(dst)
	}
	return copyErr
}

func copyTemplateTree(src, dst string) (int64, error) {
	var total int64
	err := filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if err := copyRegularFile(path, target); err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// Older versions used hard links. Detach any remaining aliases before the
// builder can write them, leaving the original version valid on copy failure.
func (s *Server) detachLegacyTemplates() error {
	s.baseVersionMu.Lock()
	defer s.baseVersionMu.Unlock()
	base := s.Instances.BaseProfile()
	home, err := cage.SharedBaseHome(base)
	if err != nil {
		return err
	}
	versions, err := os.ReadDir(s.baseVersionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, version := range versions {
		if !version.IsDir() || strings.HasPrefix(version.Name(), ".") {
			continue
		}
		root := filepath.Join(s.baseVersionsDir(), version.Name(), "state", "lima")
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			source, err := os.Stat(filepath.Join(home, rel))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil || !os.SameFile(info, source) {
				return err
			}
			scratch, err := os.MkdirTemp(filepath.Dir(root), ".detach-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(scratch)
			copy := filepath.Join(scratch, "file")
			if err := copyRegularFile(path, copy); err != nil {
				return err
			}
			return os.Rename(copy, path)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *baseBuild) set(phase, message string) {
	b.mu.Lock()
	changed := b.phase != phase || b.message != message
	b.phase, b.message, b.updated = phase, message, time.Now()
	if changed {
		b.appendLogLocked("[" + time.Now().Format("15:04:05") + "] [" + phase + "] " + message + "\n")
	}
	b.mu.Unlock()
}

func appendBuildLog(current, next string) string {
	next = strings.ReplaceAll(next, "\r\n", "\n")
	if next == "" {
		return current
	}
	if current != "" && !strings.HasSuffix(current, "\n") {
		current += "\n"
	}
	combined := current + next
	if len(combined) > baseBuildLogLimit {
		combined = combined[len(combined)-baseBuildLogLimit:]
	}
	return strings.ToValidUTF8(combined, "")
}

func (b *baseBuild) appendLog(text string) {
	b.mu.Lock()
	b.appendLogLocked(text)
	b.updated = time.Now()
	b.mu.Unlock()
}

func (b *baseBuild) appendLogLocked(text string) {
	b.log = appendBuildLog(b.log, text)
}

// observeJob copies only the new tail of a workbench job's rolling log. The
// workbench owns the per-job log; Hub keeps a build-wide timeline across
// start, network checks, stop and retries.
func (b *baseBuild) observeJob(job baseJob) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if job.ID != b.jobID {
		b.jobID, b.jobOffset = job.ID, 0
		if job.ID != "" {
			b.appendLogLocked("\n[" + time.Now().Format("15:04:05") + "] 任务 " + job.ID + "（" + job.Kind + "）\n")
		}
	}
	switch {
	case len(job.Log) > b.jobOffset:
		b.appendLogLocked(job.Log[b.jobOffset:])
	case len(job.Log) < b.jobOffset && job.Log != "":
		b.appendLogLocked("（工作台日志窗口已滚动）\n" + job.Log)
	}
	b.jobOffset = len(job.Log)
	b.updated = time.Now()
}

// baseStatus is the state of the base environment for the pages.
func (s *Server) baseStatus(w http.ResponseWriter, r *http.Request) {
	rec := s.loadBaseRecord()
	b := &s.base
	b.mu.Lock()
	defer b.mu.Unlock()
	reply := map[string]any{
		"ready": s.Instances.BaseReady(), "building": b.running, "phase": b.phase, "message": b.message,
		"error": b.err, "need_password": false, "proxy": rec.Proxy, "options": rec.Options, "log": b.log,
		"system": "debian-13", "storage": s.Root, "profile": s.Instances.BaseProfile(),
		"active_revision": rec.ActiveRevision, "build_ready": cage.SharedBaseReady(s.Instances.BaseProfile()),
	}
	if versions, err := s.baseVersions(); err != nil {
		reply["version_error"] = err.Error()
	} else {
		reply["versions"] = versions
	}
	if !rec.Built.IsZero() {
		reply["built"] = rec.Built
	}
	if len(b.progress) > 0 {
		reply["progress"] = b.progress
	}
	if !b.started.IsZero() {
		reply["started_at"] = b.started
		reply["updated_at"] = b.updated
		reply["elapsed_seconds"] = baseElapsedSeconds(b.started, rec.Built, b.running, time.Now())
	}
	jsonReply(w, reply)
}

func (s *Server) baseVersionsStatus(w http.ResponseWriter, r *http.Request) {
	versions, err := s.baseVersions()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{
		"active_revision": s.loadBaseRecord().ActiveRevision,
		"versions":        versions,
	})
}

func baseElapsedSeconds(started, built time.Time, running bool, now time.Time) float64 {
	if started.IsZero() {
		return 0
	}
	end := now
	if !running && !built.IsZero() && built.After(started) {
		end = built
	}
	if seconds := end.Sub(started).Seconds(); seconds > 0 {
		return seconds
	}
	return 0
}

func (s *Server) baseAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action   string                `json:"action"`
		Proxy    string                `json:"proxy"`
		Options  *guestprofile.Options `json:"options"`
		Revision string                `json:"revision"`
		Label    string                `json:"label"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	b := &s.base
	switch in.Action {
	case "options":
		if in.Options == nil {
			http.Error(w, "缺少设备选项", http.StatusBadRequest)
			return
		}
		o := *in.Options
		// Identity values stay random per instance.
		o.Hostname, o.Username, o.BrowserUsername, o.AudioName, o.AudioDescription, o.ExtensionName = "", "", "", "", "", ""
		if err := o.Validate(); err != nil {
			requestError(w, err)
			return
		}
		rec := s.loadBaseRecord()
		rec.Options = o
		if err := s.saveBaseRecord(rec); err != nil {
			requestError(w, err)
			return
		}
	case "build":
		if _, err := s.Proxies.Find(in.Proxy); err != nil {
			requestError(w, err)
			return
		}
		b.mu.Lock()
		if b.running {
			b.mu.Unlock()
			http.Error(w, "基础环境正在构建", http.StatusConflict)
			return
		}
		ctx, cancel := context.WithCancel(s.context())
		b.running, b.err, b.phase, b.message, b.progress = true, "", "prepare", "正在准备基础环境…", nil
		b.log, b.jobID, b.jobOffset = "", "", 0
		b.cancel, b.started, b.updated = cancel, time.Now(), time.Now()
		b.appendLogLocked("[" + b.started.Format("15:04:05") + "] 开始构建基础环境\n")
		b.mu.Unlock()
		rec := s.loadBaseRecord()
		rec.Proxy = in.Proxy
		_ = s.saveBaseRecord(rec)
		go s.buildBase(ctx, in.Proxy, rec.Options)
	case "stop":
		b.mu.Lock()
		cancel := b.cancel
		b.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	case "snapshot":
		b.mu.Lock()
		building := b.running
		b.mu.Unlock()
		if building {
			http.Error(w, "基础环境正在构建，完成后再保存版本", http.StatusConflict)
			return
		}
		revision, err := s.snapshotBase(in.Label, "manual")
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, revision)
		return
	case "activate":
		s.baseVersionMu.Lock()
		defer s.baseVersionMu.Unlock()
		b.mu.Lock()
		building := b.running
		b.mu.Unlock()
		if building {
			http.Error(w, "基础环境正在构建，完成后再切换版本", http.StatusConflict)
			return
		}
		dir, err := s.baseRevisionDir(in.Revision)
		if err != nil {
			requestError(w, err)
			return
		}
		if !cage.SharedBaseReady(dir) {
			requestError(w, errors.New("所选基础模板版本不完整"))
			return
		}
		rec := s.loadBaseRecord()
		rec.ActiveRevision = in.Revision
		if err := s.saveBaseRecord(rec); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "active_revision": in.Revision, "rebound_instances": 0})
		return
	case "delete-version":
		s.baseVersionMu.Lock()
		defer s.baseVersionMu.Unlock()
		dir, err := s.baseRevisionDir(in.Revision)
		if err != nil {
			requestError(w, err)
			return
		}
		rec := s.loadBaseRecord()
		if rec.ActiveRevision == in.Revision {
			requestError(w, errors.New("当前正在使用这个模板版本，请先切换到其他版本"))
			return
		}
		registered, err := s.Instances.Registered()
		if err != nil {
			requestError(w, err)
			return
		}
		for _, inst := range registered {
			if pointer, shared, pointerErr := cage.SharedBase(s.Instances.Profile(inst)); pointerErr == nil && shared && filepath.Clean(pointer) == filepath.Clean(dir) {
				requestError(w, fmt.Errorf("实例“%s”仍固定使用这个模板版本", inst.Name))
				return
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]bool{"ok": true})
		return
	default:
		http.Error(w, "基础环境操作无效", http.StatusBadRequest)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

// buildBase runs one build to its end.
func (s *Server) buildBase(ctx context.Context, proxy string, options guestprofile.Options) {
	b := &s.base
	err := s.detachLegacyTemplates()
	if err == nil {
		err = s.runBaseBuild(ctx, proxy, options)
	}
	if err != nil {
		// A failed or cancelled build must not leave its VM or control
		// service behind. The downloaded disk is kept so the build can be
		// continued, and the shared proxy core is left alone: every other
		// instance uses it.
		s.stopBaseAfterBuild(err)
	}
	var snapshotRevision baseRevision
	var snapshotErr error
	if err == nil {
		snapshotRevision, snapshotErr = s.snapshotBase("基础环境构建完成", "build")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running, b.cancel = false, nil
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("已停止构建；已下载的文件和磁盘会保留，可以继续构建")
		}
		b.appendLogLocked("[" + time.Now().Format("15:04:05") + "] [failed] " + err.Error() + "\n")
		b.err, b.phase = err.Error(), "failed"
		diagnostics.Log("error", "hub", "基础环境构建失败："+err.Error())
		return
	}
	b.phase, b.message, b.progress = "ready", "基础环境已就绪", nil
	b.appendLogLocked("[" + time.Now().Format("15:04:05") + "] [ready] 基础环境已就绪，用时 " + time.Since(b.started).Round(time.Second).String() + "\n")
	rec := s.loadBaseRecord()
	rec.Built = time.Now().UTC()
	if snapshotErr != nil {
		b.appendLogLocked("[" + time.Now().Format("15:04:05") + "] [warn] 基础环境可用，但保存模板版本失败：" + snapshotErr.Error() + "\n")
		diagnostics.Log("warn", "hub", "保存基础模板版本失败："+snapshotErr.Error())
	} else {
		rec.ActiveRevision = snapshotRevision.ID
		b.appendLogLocked("[" + time.Now().Format("15:04:05") + "] [version] 已保存模板版本 " + snapshotRevision.ID + "\n")
	}
	_ = s.saveBaseRecord(rec)
	diagnostics.Log("info", "hub", fmt.Sprintf("基础环境构建完成，用时 %s", time.Since(b.started).Round(time.Second)))
	// Instances made before the base existed take it now.
	if n, err := s.Instances.PointToBase(); err == nil && n > 0 {
		diagnostics.Log("info", "hub", fmt.Sprintf("%d 个实例改为使用基础环境", n))
	}
}

// stopBaseAfterBuild stops what a failed build left running. Every step is
// best effort: the error the user sees must stay the build's own error, and
// a retry can finish whatever this could not stop.
func (s *Server) stopBaseAfterBuild(cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.context()), 90*time.Second)
	defer cancel()
	var job struct {
		ID string `json:"id"`
	}
	if accepted, err := s.baseCall(ctx, "environment.stop", map[string]any{}); err == nil {
		_ = json.Unmarshal(accepted, &job)
		if _, err := s.waitJob(ctx, job.ID); err != nil {
			diagnostics.Log("warn", "hub", "停止失败的基础环境："+err.Error())
		}
	} else if !errors.Is(cause, context.Canceled) {
		diagnostics.Log("warn", "hub", "停止失败的基础环境："+err.Error())
	}
}

// baseCall runs one operation of the base profile's workbench.
func (s *Server) baseCall(ctx context.Context, op string, input any) (json.RawMessage, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return workbench.AgentCallTarget(ctx, s.Instances.BaseConfigPath(), workbench.AgentTarget{Scope: "local"}, op, data)
}

// baseRequest reads or posts a workbench endpoint of the base profile.
func (s *Server) baseRequest(ctx context.Context, method, path string, input, reply any) error {
	var body *bytes.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	} else {
		body = bytes.NewReader(nil)
	}
	res, err := workbench.AgentRequest(ctx, s.Instances.BaseConfigPath(), workbench.AgentTarget{Scope: "local"}, method, path, body, "application/json", "")
	if err != nil {
		return err
	}
	if res.HTTPStatus >= 400 {
		var message string
		if json.Unmarshal(res.Data, &message) != nil {
			message = strings.TrimSpace(string(res.Data))
		}
		return fmt.Errorf("%s", message)
	}
	if reply != nil && len(res.Data) > 0 {
		return json.Unmarshal(res.Data, reply)
	}
	return nil
}

// runCLI runs a cage command for the base profile.
func (s *Server) runCLI(ctx context.Context, args ...string) error {
	exe := s.Exec.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	host.HideCommandWindow(cmd)
	cmd.Env = append(vm.ChildEnv(), cage.ConfigEnv+"="+s.Instances.BaseConfigPath())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		text := strings.TrimSpace(out.String())
		if len(text) > 600 {
			text = text[len(text)-600:]
		}
		return fmt.Errorf("%s：%w %s", strings.Join(args, " "), err, text)
	}
	return nil
}

type baseJob struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	Running       bool            `json:"running"`
	Message       string          `json:"message"`
	Error         string          `json:"error"`
	SetupProgress json.RawMessage `json:"setup_progress"`
	Log           string          `json:"log"`
}

type baseEnvironmentStatus struct {
	Ready     bool    `json:"ready"`
	VMRunning bool    `json:"vm_running"`
	Job       baseJob `json:"job"`
	Safety    struct {
		Gate *struct {
			Mode  string    `json:"mode"`
			Until time.Time `json:"until"`
		} `json:"gate"`
		Error string `json:"error"`
	} `json:"safety"`
	NetworkError string `json:"network_error"`
}

func (st baseEnvironmentStatus) networkOpen() bool {
	g := st.Safety.Gate
	return st.VMRunning && g != nil && g.Mode == "open" && g.Until.After(time.Now())
}

// waitJob follows the base workbench's operation until it ends.
func (s *Server) waitJob(ctx context.Context, id string) (baseEnvironmentStatus, error) {
	b := &s.base
	for {
		var st baseEnvironmentStatus
		if err := s.baseRequest(ctx, "GET", "/api/status", nil, &st); err != nil {
			return st, err
		}
		b.observeJob(st.Job)
		b.mu.Lock()
		if st.Job.Message != "" {
			b.message = st.Job.Message
		}
		b.progress = st.Job.SetupProgress
		b.mu.Unlock()
		if id != "" && st.Job.ID != id && !st.Job.Running {
			return st, nil
		}
		if !st.Job.Running {
			if st.Job.Error != "" {
				return st, errors.New(st.Job.Error)
			}
			return st, nil
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Server) runBaseBuild(ctx context.Context, proxy string, options guestprofile.Options) error {
	b := &s.base
	if err := s.Instances.EnsureBase(proxy); err != nil {
		return err
	}
	if err := s.Proxies.Start(ctx); err != nil && !strings.Contains(err.Error(), "还没有代理") {
		// It may already run; the base's own start checks it again.
		diagnostics.Log("warn", "hub", "代理核心："+err.Error())
	}
	b.set("service", "正在启动基础环境的后台服务…")
	if err := s.runCLI(ctx, "agent", "service.start"); err != nil {
		return err
	}
	b.set("mirror", "正在经所选代理测量 Debian 软件源…")
	var mirrors struct {
		Decided     bool   `json:"decided"`
		Recommended string `json:"recommended"`
	}
	if err := s.baseRequest(ctx, "GET", "/api/host/debian-mirrors", nil, &mirrors); err != nil {
		return fmt.Errorf("测量 Debian 软件源失败：%w", err)
	}
	if !mirrors.Decided {
		choice := mirrors.Recommended
		if choice == "" {
			choice = "auto"
		}
		if err := s.baseRequest(ctx, "POST", "/api/host/debian-mirrors", map[string]string{"preference": choice}, nil); err != nil {
			return fmt.Errorf("保存 Debian 软件源失败：%w", err)
		}
	}
	if _, err := s.baseCall(ctx, "initialization.set", map[string]string{"action": "install"}); err != nil {
		return err
	}
	b.set("install", "正在下载系统并安装软件，首次可能需要十几分钟…")
	start := map[string]any{}
	if guest, _ := guestprofile.Load(s.Instances.BaseProfile()); guest == nil {
		start["guest_profile"] = options
	}
	accepted, err := s.baseCall(ctx, "environment.start", start)
	if err != nil {
		return err
	}
	var job struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(accepted, &job)
	st, err := s.waitJob(ctx, job.ID)
	if err != nil {
		return err
	}
	for attempt := 0; !st.networkOpen(); attempt++ {
		if attempt >= 2 {
			reason := st.Safety.Error
			if reason == "" {
				reason = st.NetworkError
			}
			return fmt.Errorf("基础环境已安装，但网络检查没有通过：%s", reason)
		}
		b.set("check", "正在检查代理出口和环境隔离…")
		accepted, err := s.baseCall(ctx, "network.check", map[string]any{})
		if err != nil {
			return err
		}
		_ = json.Unmarshal(accepted, &job)
		if st, err = s.waitJob(ctx, job.ID); err != nil {
			return err
		}
	}
	if _, err := s.baseCall(ctx, "initialization.set", map[string]string{"action": "complete"}); err != nil {
		return err
	}
	b.set("stop", "检查通过，正在停止基础环境…")
	accepted, err = s.baseCall(ctx, "environment.stop", map[string]any{})
	if err != nil {
		return err
	}
	_ = json.Unmarshal(accepted, &job)
	if _, err := s.waitJob(ctx, job.ID); err != nil {
		return err
	}
	if !cage.SharedBaseReady(s.Instances.BaseProfile()) {
		return errors.New("基础环境构建结束，但没有找到可复制的基础模板")
	}
	return nil
}
