//go:build !windows

package instances

import "context"

func closeInstanceWindow(context.Context, string) error { return nil }

func closeStoppedInstanceWindow(context.Context, int, uint64) error { return nil }
