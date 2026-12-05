//go:build !windows

package instances

import "context"

func closeInstanceWindow(context.Context, string) error { return nil }
