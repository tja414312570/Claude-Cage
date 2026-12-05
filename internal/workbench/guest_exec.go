package workbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
)

const (
	defaultGuestExecTimeout = 30
	maxGuestExecTimeout     = 3600
	defaultGuestExecOutput  = 1 << 20
	maxGuestExecOutput      = 4 << 20
	maxGuestExecCommand     = 1 << 20
)

var guestEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type guestExecRequest struct {
	Command        string            `json:"command"`
	Cwd            string            `json:"cwd,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	MaxOutputBytes int               `json:"max_output_bytes,omitempty"`
}

type guestExecResult struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

func normalizeGuestExec(input guestExecRequest) (guestExecRequest, error) {
	if strings.TrimSpace(input.Command) == "" {
		return input, errors.New("command is required")
	}
	if len(input.Command) > maxGuestExecCommand || strings.ContainsRune(input.Command, '\x00') {
		return input, errors.New("command is empty, too large or contains NUL")
	}
	if input.Cwd != "" {
		if strings.ContainsRune(input.Cwd, '\x00') || !strings.HasPrefix(input.Cwd, "/") || path.Clean(input.Cwd) != input.Cwd {
			return input, errors.New("cwd must be a clean absolute guest path")
		}
	}
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = defaultGuestExecTimeout
	}
	if input.TimeoutSeconds < 1 || input.TimeoutSeconds > maxGuestExecTimeout {
		return input, fmt.Errorf("timeout_seconds must be between 1 and %d", maxGuestExecTimeout)
	}
	if input.MaxOutputBytes == 0 {
		input.MaxOutputBytes = defaultGuestExecOutput
	}
	if input.MaxOutputBytes < 1 || input.MaxOutputBytes > maxGuestExecOutput {
		return input, fmt.Errorf("max_output_bytes must be between 1 and %d", maxGuestExecOutput)
	}
	if len(input.Env) > 128 {
		return input, errors.New("env has too many entries")
	}
	for name, value := range input.Env {
		if !guestEnvName.MatchString(name) || len(value) > 64<<10 || strings.ContainsRune(value, '\x00') {
			return input, fmt.Errorf("invalid environment entry %q", name)
		}
	}
	return input, nil
}

// guestExecScript quotes cwd and environment entries before embedding them in
// the remote control script. command remains the user's complete shell command
// and is passed as one quoted argument to bash, not concatenated with setup.
func guestExecScript(input guestExecRequest) (string, error) {
	input, err := normalizeGuestExec(input)
	if err != nil {
		return "", err
	}
	var script strings.Builder
	script.WriteString("set -u\n")
	if input.Cwd != "" {
		script.WriteString("cd -- " + shellescape.Quote(input.Cwd) + " || exit 125\n")
	}
	script.WriteString("exec ")
	if len(input.Env) > 0 {
		script.WriteString("env")
		for name, value := range input.Env {
			script.WriteString(" " + shellescape.Quote(name+"="+value))
		}
		script.WriteString(" ")
	}
	script.WriteString("timeout --signal=TERM --kill-after=2s " +
		shellescape.Quote(strconv.Itoa(input.TimeoutSeconds)+"s") +
		" /bin/bash --noprofile --norc -c " + shellescape.Quote(input.Command))
	return script.String(), nil
}

type guestExecCapture struct {
	mu        sync.Mutex
	remaining int
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	truncated bool
}

func (c *guestExecCapture) writer(stderr bool) *guestExecStream {
	return &guestExecStream{capture: c, stderr: stderr}
}

func (c *guestExecCapture) write(data []byte, stderr bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remaining <= 0 {
		if len(data) > 0 {
			c.truncated = true
		}
		return
	}
	take := min(len(data), c.remaining)
	target := &c.stdout
	if stderr {
		target = &c.stderr
	}
	_, _ = target.Write(data[:take])
	c.remaining -= take
	if take < len(data) {
		c.truncated = true
	}
}

type guestExecStream struct {
	capture *guestExecCapture
	stderr  bool
}

func (w *guestExecStream) Write(data []byte) (int, error) {
	w.capture.write(data, w.stderr)
	return len(data), nil
}

func runGuestExecCommand(ctx context.Context, cmd *exec.Cmd, script string, timeout int, maxOutput int) (guestExecResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second+3*time.Second)
	defer cancel()
	cmd = commandWithContext(cmd, runCtx)
	capture := &guestExecCapture{remaining: maxOutput}
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = capture.writer(false)
	cmd.Stderr = capture.writer(true)
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			exitCode = exit.ExitCode()
		} else {
			exitCode = -1
		}
	}
	capture.mu.Lock()
	result := guestExecResult{
		ExitCode:  exitCode,
		Stdout:    capture.stdout.String(),
		Stderr:    capture.stderr.String(),
		Truncated: capture.truncated,
		TimedOut:  exitCode == 124 || errors.Is(runCtx.Err(), context.DeadlineExceeded),
	}
	capture.mu.Unlock()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

func commandWithContext(cmd *exec.Cmd, ctx context.Context) *exec.Cmd {
	// The SSH command was created by guestLink.Command. Replace only its
	// context without altering the pinned SSH configuration or environment.
	replacement := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	replacement.Dir = cmd.Dir
	replacement.Env = cmd.Env
	replacement.SysProcAttr = cmd.SysProcAttr
	return replacement
}

func (s *Server) guestExec(w http.ResponseWriter, r *http.Request) {
	var input guestExecRequest
	if !readJSON(w, r, &input, 2<<20) {
		return
	}
	normalized, err := normalizeGuestExec(input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	script, err := guestExecScript(normalized)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cmd := s.link().Command(r.Context(), "exec /bin/bash --noprofile --norc -s")
	result, err := runGuestExecCommand(r.Context(), cmd, script, normalized.TimeoutSeconds, normalized.MaxOutputBytes)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, result)
}
