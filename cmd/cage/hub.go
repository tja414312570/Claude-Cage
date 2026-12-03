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

  cage hub              Start global management when needed and open it in the browser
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
		fmt.Fprintln(stdout, "全局管理已停止。实例和代理核心保持原状。")
		return 0
	case len(args) == 1 && args[0] == "status":
		if hubserver.Running(root) {
			fmt.Fprintln(stdout, "全局管理正在运行。")
		} else {
			fmt.Fprintln(stdout, "全局管理没有运行。")
		}
		return 0
	case len(args) == 0 || len(args) == 1 && args[0] == "--json":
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
		fmt.Fprintln(stdout, "已在浏览器中打开全局管理。")
		return 0
	}
	fmt.Fprintln(stderr, "Usage: cage hub [--json | status | stop | serve]")
	return 2
}
