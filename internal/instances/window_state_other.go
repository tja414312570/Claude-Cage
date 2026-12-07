//go:build !windows

package instances

func windowState(profile string) (WindowState, error) {
	if _, _, ok := windowRecord(profile); !ok {
		return WindowState{}, nil
	}
	return WindowState{}, ErrNoWindowSupport
}

func arrangeWindow(string, bool, bool) (WindowState, error) { return WindowState{}, ErrNoWindowSupport }

func raiseHubWindow() (WindowState, error) { return WindowState{}, ErrNoWindowSupport }
