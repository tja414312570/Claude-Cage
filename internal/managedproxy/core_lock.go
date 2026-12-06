package managedproxy

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// errCoreBusy is returned when another Cage process still holds the core.
var errCoreBusy = errors.New("另一个 Cage 进程正在操作代理核心，请稍后重试")

// coreLockWait is how long a second process waits for the first one before it
// gives up: long enough for a normal start or stop, short enough to fail with
// a clear message instead of hanging.
const coreLockWait = 20 * time.Second

// lockCore serialises the lifecycle of one profile's proxy core across
// processes. The Hub, an MCP service and a command-line Cage can all ask for
// the same shared core; without this they race on the same ports, the same
// record file and the same core process.
func lockCore(profile string) (func(), error) {
	dir := Dir(profile)
	if err := host.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "core.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(coreLockWait)
	for {
		locked, lockErr := tryLockFile(f)
		if lockErr != nil {
			f.Close()
			return nil, lockErr
		}
		if locked {
			return func() {
				unlockFile(f)
				f.Close()
			}, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errCoreBusy
		}
		time.Sleep(100 * time.Millisecond)
	}
}
