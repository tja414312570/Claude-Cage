package managedproxy

import (
	"os"
	"path/filepath"
	"testing"
)

// The lock is per open handle, so a second holder in this same process is a
// faithful stand-in for another Cage process.
func TestCoreLockIsExclusive(t *testing.T) {
	profile := t.TempDir()
	release, err := lockCore(profile)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(Dir(profile), "core.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		release()
		t.Fatal(err)
	}
	locked, err := tryLockFile(f)
	if err != nil {
		f.Close()
		release()
		t.Fatal(err)
	}
	if locked {
		f.Close()
		release()
		t.Fatal("a second holder got the core lock")
	}
	f.Close()
	release()

	again, err := lockCore(profile)
	if err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	again()
}
