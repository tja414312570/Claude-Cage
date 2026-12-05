package filelock

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockIsExclusiveAndReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	release, err := Acquire(context.Background(), path, time.Second, "busy")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := Acquire(ctx, path, 0, "busy"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second lock did not wait for the first: %v", err)
	}
	release()
	again, err := Acquire(context.Background(), path, time.Second, "busy")
	if err != nil {
		t.Fatalf("the released lock was not reusable: %v", err)
	}
	again()
}

func TestLockReportsWhoHeldIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	release, err := Acquire(context.Background(), path, time.Second, "busy")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = Acquire(context.Background(), path, 60*time.Millisecond, "代理管理正被另一个操作使用")
	if err == nil || !strings.Contains(err.Error(), "代理管理") {
		t.Fatalf("wait timeout: %v", err)
	}
}
