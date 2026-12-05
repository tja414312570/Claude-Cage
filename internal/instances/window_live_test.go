//go:build windows

package instances

import (
	"context"
	"os"
	"testing"
)

func TestCloseInstanceWindowLive(t *testing.T) {
	profile := os.Getenv("CAGE_WINDOW_TEST_PROFILE")
	if profile == "" {
		t.Skip("CAGE_WINDOW_TEST_PROFILE is not set")
	}
	if err := closeInstanceWindow(context.Background(), profile); err != nil {
		t.Fatal(err)
	}
}
