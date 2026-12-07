//go:build !windows

package hubserver

import (
	"os/exec"
	"runtime"
)

func openLocalDirectory(dir string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", dir).Start()
	}
	return exec.Command("xdg-open", dir).Start()
}
