package instances

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// ExecController drives an instance by running this program's own commands
// (`cage start`, `cage stop`, `cage up`) with the instance's profile.
type ExecController struct {
	// Exe is the cage executable; empty means the running one.
	Exe string
	// Probe reads what runs for a profile (workbench.ProfileState).
	Probe func(profile string) (State, error)
}

// profileEnv are the variables that select a profile or storage location. A
// child must not inherit another instance's values.
var profileEnv = []string{
	"CLAUDE_CAGE_CONFIG",
	"CLAUDE_CAGE_JOB_ID",
	"CAGE_LIMA_CACHE_DIR",
	"CAGE_LOGICAL_LIMA_HOME",
}

// envFor is env with the profile variables replaced for config.
func envFor(env []string, config string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		drop := false
		for _, name := range profileEnv {
			if key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name) {
				drop = true
			}
		}
		if !drop {
			out = append(out, entry)
		}
	}
	return append(out, "CLAUDE_CAGE_CONFIG="+config)
}

func (c ExecController) run(ctx context.Context, profile string, out, errOut io.Writer, args ...string) error {
	exe := c.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	workdir := instanceWorkdir(profile)
	if err := host.EnsurePrivateDir(workdir); err != nil {
		return err
	}
	cmd.Dir = workdir
	cmd.Env = envFor(os.Environ(), filepath.Join(profile, "config.json"))
	cmd.Stdout, cmd.Stderr = out, errOut
	return cmd.Run()
}

// instanceWorkdir keeps Hub-driven commands out of the Cage source tree.
// Starting from the repository makes the VM safety check refuse to share a
// project that contains Cage itself. Each profile gets a neutral empty folder
// next to its profile; projects are mounted explicitly after startup.
func instanceWorkdir(profile string) string {
	profile = filepath.Clean(profile)
	exe, err := os.Executable()
	if err != nil {
		return filepath.Join(filepath.Dir(profile), "workspaces", filepath.Base(profile))
	}
	return instanceWorkdirFor(profile, exe)
}

func instanceWorkdirFor(profile, exe string) string {
	profile = filepath.Clean(profile)
	primary := filepath.Join(filepath.Dir(profile), "workspaces", filepath.Base(profile))
	exeDir := filepath.Clean(filepath.Dir(exe))
	rel, err := filepath.Rel(exeDir, primary)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// Development builds often keep the demo root under _output next to
		// cage.exe. That directory is an executable safety reference, so use
		// the user's cache directory instead.
		if cache, cacheErr := os.UserCacheDir(); cacheErr == nil {
			sum := sha256.Sum256([]byte(profile))
			return filepath.Join(cache, "Cage", "instance-workspaces", fmt.Sprintf("%x", sum[:6]))
		}
	}
	return primary
}

func (c ExecController) State(_ context.Context, profile string) (State, error) {
	return c.Probe(profile)
}

func (c ExecController) Start(ctx context.Context, profile string, out, errOut io.Writer) error {
	return c.run(ctx, profile, out, errOut, "start")
}

func (c ExecController) Stop(ctx context.Context, profile string, out, errOut io.Writer) error {
	if err := c.run(ctx, profile, out, errOut, "stop"); err != nil {
		return err
	}
	// An open desktop window treats a missing workbench as a connection
	// failure. Record that global management stopped this instance so the
	// window can show a stopped state instead of asking the user to retry a
	// connection that was closed on purpose. The window removes this marker
	// when it reconnects or starts the instance again.
	if err := os.MkdirAll(profile, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(profile, "desktop-stopped"), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
	}
	return c.Release(ctx, profile)
}

// Release ends the connection service a workbench window (`cage desktop`)
// keeps for a stopped instance; it holds files of the profile open. It does
// nothing while the instance runs or when no window was opened.
func (c ExecController) Release(ctx context.Context, profile string) error {
	if _, err := os.Stat(filepath.Join(profile, "desktop-entry", "control.json")); err != nil {
		return nil
	}
	errOut := &Tail{Max: 2000}
	if err := c.run(ctx, profile, io.Discard, errOut, "prepare-update", "--json"); err != nil {
		if message := strings.TrimSpace(errOut.String()); message != "" {
			return errors.New(message)
		}
		return err
	}
	return nil
}

func (c ExecController) Open(ctx context.Context, profile string, out, errOut io.Writer) error {
	return c.run(ctx, profile, out, errOut, "up")
}

// ExecCloner copies a virtual machine in a child process, `cage instance
// clone-vm`. CloneVM sets this process's Lima home and profile variables,
// which a process that keeps running (the workbench, the MCP server) must
// not have changed under it.
func ExecCloner(exe string) Cloner {
	return func(ctx context.Context, src, dst string) error {
		if exe == "" {
			var err error
			if exe, err = os.Executable(); err != nil {
				return err
			}
		}
		out := &Tail{Max: 2000}
		cmd := exec.CommandContext(ctx, exe, "instance", "clone-vm", src, dst)
		cmd.Env = envFor(os.Environ(), filepath.Join(dst, "config.json"))
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			message := strings.TrimSpace(out.String())
			switch {
			case strings.Contains(message, ErrNoVM.Error()):
				return ErrNoVM
			case message != "":
				return errors.New(message)
			}
			return err
		}
		return nil
	}
}

// Tail keeps the last Max bytes written to it, for the end of a long command
// output that explains how it failed.
type Tail struct {
	Max int

	mu  sync.Mutex
	buf []byte
}

func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - t.Max; extra > 0 {
		t.buf = append(t.buf[:0], t.buf[extra:]...)
	}
	return len(p), nil
}

func (t *Tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// WorkbenchURL starts the instance's workbench service when needed and
// returns its one-time entry address, as `cage desktop --json` prints it.
func (c ExecController) WorkbenchURL(ctx context.Context, profile string) (string, error) {
	var out bytes.Buffer
	errOut := &Tail{Max: 2000}
	runErr := c.run(ctx, profile, &out, errOut, "desktop", "--json")
	var reply struct {
		Status  string `json:"status"`
		URL     string `json:"url"`
		Message string `json:"message"`
	}
	if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &reply) != nil {
		if message := strings.TrimSpace(errOut.String()); message != "" {
			return "", errors.New(message)
		}
		if runErr != nil {
			return "", runErr
		}
		return "", errors.New("实例工作台没有返回入口地址")
	}
	if reply.URL == "" {
		if reply.Message != "" {
			return "", errors.New(reply.Message)
		}
		return "", errors.New("实例工作台没有返回入口地址")
	}
	u, err := url.Parse(reply.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "localhost" || u.User != nil {
		return "", errors.New("实例工作台返回了无效的入口地址")
	}
	return reply.URL, nil
}
