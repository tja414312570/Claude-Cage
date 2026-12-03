package instances

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	cmd.Env = envFor(os.Environ(), filepath.Join(profile, "config.json"))
	cmd.Stdout, cmd.Stderr = out, errOut
	return cmd.Run()
}

func (c ExecController) State(_ context.Context, profile string) (State, error) {
	return c.Probe(profile)
}

func (c ExecController) Start(ctx context.Context, profile string, out, errOut io.Writer) error {
	return c.run(ctx, profile, out, errOut, "start")
}

func (c ExecController) Stop(ctx context.Context, profile string, out, errOut io.Writer) error {
	return c.run(ctx, profile, out, errOut, "stop")
}

func (c ExecController) Open(ctx context.Context, profile string, out, errOut io.Writer) error {
	return c.run(ctx, profile, out, errOut, "up")
}
