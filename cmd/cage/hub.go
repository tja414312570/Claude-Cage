package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

const hubHelp = `cage hub   Global management: every instance, proxy management and system
settings, before any instance's workbench. Instance workbenches open from it.

  cage hub              Open global management (native window when available)
  cage hub --json       Start it when needed and print its one-time entry address
  cage hub status       Whether it runs
  cage hub stop         Stop it; instances and the shared proxy core keep running
  cage hub serve        Run it in the foreground
`

func runHub(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(stdout, hubHelp)
		return 0
	}
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	if err = host.ConfigureWindowsRuntime(); err != nil {
		return fail(err)
	}
	switch {
	case len(args) == 1 && args[0] == "serve":
		if err := hubserver.Serve(root, ""); err != nil {
			return fail(err)
		}
		return 0
	case len(args) == 1 && args[0] == "stop":
		if err := hubserver.Stop(root); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "管理中心已停止。实例和代理核心保持原状。")
		return 0
	case len(args) == 1 && args[0] == "status":
		if hubserver.Running(root) {
			fmt.Fprintln(stdout, "管理中心正在运行。")
		} else {
			fmt.Fprintln(stdout, "管理中心没有运行。")
		}
		return 0
	case len(args) == 0 || len(args) == 1 && args[0] == "--json":
		if len(args) == 0 {
			if _, native := hubserver.DesktopShellPath(); native {
				if err := hubserver.LaunchHubShell(root); err != nil {
					return fail(err)
				}
				fmt.Fprintln(stdout, "已打开 Cage 管理中心。")
				return 0
			}
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		address, err := hubserver.EntryURL(ctx, root, "")
		if err != nil {
			return fail(err)
		}
		if len(args) == 1 {
			_ = json.NewEncoder(stdout).Encode(map[string]string{"status": "ready", "url": address})
			return 0
		}
		if err := openWorkbench(address); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "已在浏览器中打开管理中心。")
		return 0
	}
	fmt.Fprintln(stderr, "Usage: cage hub [--json | status | stop | serve]")
	return 2
}
