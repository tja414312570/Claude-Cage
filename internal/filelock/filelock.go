// Package filelock serialises work between Cage processes with advisory
// locks that the operating system releases with the process. A crashed
// holder therefore never leaves a lock that another command must break:
// unlike an exclusively created file, there is no age to guess and no
// owner record that can go stale.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Try takes an exclusive lock on f without waiting. The lock belongs to the
// open file, so keeping f open keeps it and closing f releases it.
func Try(f *os.File) (bool, error) { return try(f) }

// Acquire opens path and holds its exclusive lock. It waits until the lock
// is free, ctx ends, or wait elapses (zero waits as long as ctx allows).
// busy explains to the user what another process is doing.
func Acquire(ctx context.Context, path string, wait time.Duration, busy string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("锁文件必须是普通文件")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Time{}
	if wait > 0 {
		deadline = time.Now().Add(wait)
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		ok, err := try(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return func() { f.Close() }, nil
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			f.Close()
			if busy == "" {
				busy = "另一个 Cage 操作正在进行"
			}
			return nil, fmt.Errorf("%s，请稍后重试", busy)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}
