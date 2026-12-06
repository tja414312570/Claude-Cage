package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

const appHelp = `cage app   Hub applications: scripts that drive instances and their browsers.
  cage app list                         Installed apps and the offline catalog
  cage app link <folder>                Run an app straight from a folder (hot reload)
  cage app run <name | folder> [options] Run an app and print its log
      --action ID         The action to run (needed when the app has several)
      --input KEY=VALUE   An input; VALUE is JSON when it parses, text otherwise.
                          Repeat for more, e.g. --input targets='["cage-01"]'
  cage app schedule COMMAND             Automations of the running Hub; see
                          cage app schedule help
  An installed app runs only after its permissions are confirmed in the Hub.
  A folder runs straight from disk for development, with the permissions its
  app.json declares. Runs appear in the Hub's run list after it restarts.
`

func runApp(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, appHelp)
		return 0
	}
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	if err = host.ConfigureWindowsRuntime(); err != nil {
		return fail(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	m, _ := hubserver.Managers(root, "")
	e := hubserver.NewApps(ctx, root, "", m)
	switch args[0] {
	case "schedule":
		return runAppSchedule(ctx, root, args[1:], stdout, stderr)
	case "link":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "Usage: cage app link <folder>")
			return 2
		}
		v, err := e.InstallLink(args[1])
		if err != nil {
			return fail(err)
		}
		state := "可用"
		if !v.Granted {
			state = "待在管理中心里确认权限"
		}
		fmt.Fprintf(stdout, "%s %s 从 %s 热加载，%s\n", v.Name, v.Version, v.Linked, state)
		return 0
	case "list":
		installed, err := e.List()
		if err != nil {
			return fail(err)
		}
		catalog, err := e.CatalogList()
		if err != nil {
			return fail(err)
		}
		for _, a := range installed {
			state := "停用"
			switch {
			case a.Error != "":
				state = "错误：" + a.Error
			case !a.Granted:
				state = "待确认权限"
			case a.Enabled:
				state = "可用"
			}
			fmt.Fprintf(stdout, "%-24s %-10s %s\n", a.Name, a.Version, state)
		}
		for _, c := range catalog {
			if c.Installed == "" {
				fmt.Fprintf(stdout, "%-24s %-10s 离线市场，未安装\n", c.Name, c.Version)
			}
		}
		return 0
	case "run":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "Usage: cage app run <name | folder> [--action ID] [--input KEY=VALUE]...")
			return 2
		}
		target := args[1]
		action := ""
		inputs := map[string]any{}
		for i := 2; i < len(args); i++ {
			switch args[i] {
			case "--action":
				if i+1 >= len(args) {
					return 2
				}
				action = args[i+1]
				i++
			case "--input":
				if i+1 >= len(args) {
					return 2
				}
				k, v, ok := strings.Cut(args[i+1], "=")
				if !ok || k == "" {
					fmt.Fprintln(stderr, "--input 需要 KEY=VALUE")
					return 2
				}
				var parsed any
				if json.Unmarshal([]byte(v), &parsed) == nil {
					inputs[k] = parsed
				} else {
					inputs[k] = v
				}
				i++
			default:
				fmt.Fprintf(stderr, "未知选项 %s\n", args[i])
				return 2
			}
		}
		var run apps.Run
		if st, statErr := os.Stat(filepath.Join(target, apps.ManifestFile)); statErr == nil && !st.IsDir() {
			mf, err := apps.LoadManifest(target)
			if err != nil {
				return fail(err)
			}
			fmt.Fprintf(stderr, "从目录运行 %s %s，权限：%s\n", mf.Name, mf.Version, strings.Join(mf.Permissions, "、"))
			run, err = e.RunFolder(target, action, inputs)
			if err != nil {
				return fail(err)
			}
		} else {
			run, err = e.StartRun(target, action, inputs)
			if err != nil {
				return fail(err)
			}
		}
		fmt.Fprintf(stderr, "运行 %s\n", run.ID)
		done, err := e.Wait(ctx, run.ID, func(l apps.LogEntry) {
			fmt.Fprintf(stderr, "%s %-5s %s\n", l.Time.Local().Format("15:04:05"), l.Level, l.Text)
		})
		if err != nil {
			return fail(err)
		}
		for _, st := range done.Steps {
			mark := "✓"
			if st.State != apps.StateSucceeded {
				mark = "✗"
			}
			fmt.Fprintf(stderr, "  %s %s %s\n", mark, st.Name, st.Error)
		}
		for _, a := range done.Artifacts {
			fmt.Fprintf(stderr, "  文件 %s\n", filepath.Join(root, "apps", "runs", done.ID, "artifacts", a.Name))
		}
		if len(done.Result) > 0 {
			fmt.Fprintln(stdout, string(done.Result))
		}
		if done.State != apps.StateSucceeded {
			fmt.Fprintf(stderr, "%s：%s\n", done.State, done.Error)
			if done.Stack != "" {
				fmt.Fprintln(stderr, done.Stack)
			}
			return 1
		}
		return 0
	}
	fmt.Fprint(stderr, appHelp)
	return 2
}
