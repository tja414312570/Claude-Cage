//go:build !windows

package hubserver

import "os/exec"

func startShellProcess(shell, dir string, env []string) error {
	cmd := exec.Command(shell)
	cmd.Dir = dir
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
