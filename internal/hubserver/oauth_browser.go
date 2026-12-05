package hubserver

import (
	"errors"
	"os/exec"
	"runtime"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func openSystemBrowser(address string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", address)
	case "darwin":
		command = exec.Command("open", address)
	default:
		command = exec.Command("xdg-open", address)
	}
	host.HideCommandWindow(command)
	if err := command.Start(); err != nil {
		return errors.New("无法打开系统浏览器：" + err.Error())
	}
	return nil
}
