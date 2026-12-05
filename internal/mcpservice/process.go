package mcpservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

const (
	DefaultPort = 3001
	PortTries   = 10
)

// Start launches the local Streamable HTTP service when it is not already
// healthy and waits until its control record is ready. exe may be empty, in
// which case the running Cage executable is used.
func Start(ctx context.Context, root, exe string, preferred int) (Record, error) {
	if preferred < 1 || preferred > 65535 {
		return Record{}, errors.New("MCP HTTP port must be between 1 and 65535")
	}
	if record, ok := Current(ctx, root); ok {
		return record, nil
	}
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return Record{}, err
		}
	}
	logDir := filepath.Join(root, "hub", "logs")
	if err := host.EnsurePrivateDir(logDir); err != nil {
		return Record{}, err
	}
	logFile, err := os.OpenFile(filepath.Join(logDir, "mcp-http.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return Record{}, err
	}
	defer logFile.Close()

	command := exec.Command(exe, "mcp", "http", "--port", fmt.Sprintf("%d", preferred))
	command.Env = append(os.Environ(), "CLAUDE_CAGE_INSTANCES="+root)
	command.Stdout, command.Stderr = logFile, logFile
	host.HideCommandWindow(command)
	if err := command.Start(); err != nil {
		return Record{}, err
	}
	_ = command.Process.Release()

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return Record{}, ctx.Err()
		case <-deadline.C:
			return Record{}, errors.New("MCP HTTP service did not become ready; see hub/logs/mcp-http.log")
		case <-ticker.C:
			if record, ok := Current(ctx, root); ok {
				return record, nil
			}
		}
	}
}

// Current returns the healthy service record, if one is running.
func Current(ctx context.Context, root string) (Record, bool) {
	record, err := Read(root)
	if err != nil {
		return Record{}, false
	}
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if Healthy(check, record) != nil {
		return Record{}, false
	}
	return record, true
}

// Stop asks the service to shut down. A stale record is removed.
func Stop(ctx context.Context, root string) (bool, error) {
	record, err := Read(root)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if Healthy(ctx, record) != nil {
		_ = Remove(root, record.PID)
		return false, nil
	}
	if err := Shutdown(ctx, record); err != nil {
		return false, err
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			_ = Remove(root, record.PID)
			return true, nil
		case <-ticker.C:
			if Healthy(ctx, record) != nil {
				_ = Remove(root, record.PID)
				return true, nil
			}
		}
	}
}
