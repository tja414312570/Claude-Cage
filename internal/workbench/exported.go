package workbench

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
)

// ErrLocked is returned by LockFile while another process holds the lock.
var ErrLocked = errors.New("另一个 Cage 服务正在使用这个目录")

// LockFile takes the exclusive lock of path, as the workbench service holds
// its control lock: for the life of the returned file. It never waits.
func LockFile(path string) (*os.File, error) {
	f, err := openControlLockFile(path, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err := lockController(f); err != nil {
		f.Close()
		if controllerLockContended(err) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return f, nil
}

// LockHeld reports whether a process holds the lock of path now.
func LockHeld(path string) bool {
	f, err := LockFile(path)
	if errors.Is(err, ErrLocked) {
		return true
	}
	if err == nil {
		_ = unlockController(f)
		f.Close()
	}
	return false
}

// StartDetached starts a background process that outlives this one, with no
// window, as the workbench starts its service.
func StartDetached(newCommand func() *exec.Cmd) error {
	return startDetached(windowHidden, newCommand)
}

// WebAssets is the built interface embedded in this executable.
func WebAssets() (fs.FS, error) { return fs.Sub(assets, "web") }
