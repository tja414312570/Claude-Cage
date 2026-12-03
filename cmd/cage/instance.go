package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

const instanceHelp = `cage instance COMMAND   Run several independent Cage environments at once.
Every instance has its own virtual machine, proxy, network egress, fingerprint
and logins. The default profile (~/.claude-cage) is the instance "default".

  cage instance list [--json]            List instances and what runs
  cage instance create NAME              Make an empty instance; start it to build the environment
  cage instance start SELECTOR           Start it and wait until its environment is ready
  cage instance stop SELECTOR            Stop its environment and background service
  cage instance restart SELECTOR         Stop, then start
  cage instance open SELECTOR            Bring its workbench window forward
  cage instance clone SELECTOR NAME      Copy a stopped instance's virtual machine; configure
                                         the copy's network egress before it can go online
  cage instance rename SELECTOR NAME     Change its name
  cage instance delete SELECTOR [--yes]  Delete a stopped instance with its disk and data

SELECTOR is an instance's id, name, or a unique start of its id.
CLAUDE_CAGE_INSTANCES overrides the folder that holds the instance list.
`

// instanceRoot is the folder of the default profile, which also holds the
// instance list. It does not follow CLAUDE_CAGE_CONFIG: that names one
// instance, and the commands here manage all of them.
func instanceRoot() (string, error) { return instances.DefaultRoot() }

func newInstanceManager(root string) *instances.Manager {
	return &instances.Manager{
		Root: root,
		Controller: instances.ExecController{Probe: func(profile string) (instances.State, error) {
			state, err := workbench.ProfileState(profile)
			return instances.State{Service: state.Service, VM: state.VM}, err
		}},
		Cloner: instances.ExecCloner(""),
	}
}

func runInstance(args []string, in *os.File, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, instanceHelp)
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
	m := newInstanceManager(root)
	command, rest := args[0], args[1:]
	usage := func(text string) int {
		fmt.Fprintln(stderr, "Usage: cage instance "+text)
		return 2
	}
	var runErr error
	switch command {
	case "list":
		asJSON := len(rest) == 1 && rest[0] == "--json"
		if len(rest) > 1 || len(rest) == 1 && !asJSON {
			return usage("list [--json]")
		}
		runErr = listInstances(ctx, m, stdout, asJSON)
	case "create":
		if len(rest) != 1 {
			return usage("create NAME")
		}
		var inst instances.Instance
		if inst, runErr = m.Create(rest[0]); runErr == nil {
			fmt.Fprintf(stdout, "已创建实例“%s”（%s）。运行 cage instance start %s 构建并启动它。\n", inst.Name, inst.ID, inst.ID)
		}
	case "start":
		if len(rest) != 1 {
			return usage("start SELECTOR")
		}
		runErr = m.Start(ctx, rest[0], stdout, stderr)
	case "stop":
		if len(rest) != 1 {
			return usage("stop SELECTOR")
		}
		runErr = m.Stop(ctx, rest[0], stdout, stderr)
	case "restart":
		if len(rest) != 1 {
			return usage("restart SELECTOR")
		}
		if runErr = m.Stop(ctx, rest[0], stdout, stderr); runErr == nil {
			runErr = m.Start(ctx, rest[0], stdout, stderr)
		}
	case "open":
		if len(rest) != 1 {
			return usage("open SELECTOR")
		}
		runErr = m.Open(ctx, rest[0], stdout, stderr)
	case "clone":
		if len(rest) != 2 {
			return usage("clone SELECTOR NAME")
		}
		var inst instances.Instance
		if inst, runErr = m.Clone(ctx, rest[0], rest[1]); runErr == nil {
			fmt.Fprintf(stdout, "已复制为实例“%s”（%s）。它还没有网络出口：启动前请为它单独配置代理。\n", inst.Name, inst.ID)
		}
	case "rename":
		if len(rest) != 2 {
			return usage("rename SELECTOR NAME")
		}
		var inst instances.Instance
		if inst, runErr = m.Rename(rest[0], rest[1]); runErr == nil {
			fmt.Fprintf(stdout, "实例 %s 现在叫“%s”。\n", inst.ID, inst.Name)
		}
	case "clone-vm":
		// Internal: `clone` runs it in a child process, because it changes
		// this process's Lima home. Both profiles are directories.
		if len(rest) != 2 {
			return usage("clone-vm SOURCE_PROFILE NEW_PROFILE")
		}
		runErr = instances.CloneVM(ctx, rest[0], rest[1])
	case "delete", "rm":
		runErr = deleteInstance(ctx, m, rest, in, stdout, stderr)
		if errors.Is(runErr, errInstanceUsage) {
			return usage("delete SELECTOR [--yes]")
		}
	default:
		fmt.Fprintf(stderr, "Unknown instance command %q. Run 'cage instance help'.\n", command)
		return 2
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return 130
		}
		return fail(runErr)
	}
	return 0
}

var errInstanceUsage = errors.New("usage")

func listInstances(ctx context.Context, m *instances.Manager, out io.Writer, asJSON bool) error {
	list, err := m.List(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(list)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tSTATE\tPROXY PORT\tFROM")
	for _, info := range list {
		state := "stopped"
		switch {
		case info.StateError != "":
			state = "unknown"
		case info.State.VM && info.State.Service:
			state = "running"
		case info.State.VM:
			state = "running (no service)"
		case info.State.Service:
			state = "service only"
		}
		if info.Deleting {
			state = "deleting"
		}
		port := ""
		if info.ProxyPort != 0 {
			port = fmt.Sprint(info.ProxyPort)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", info.ID, info.Name, state, port, info.ClonedFrom)
	}
	return table.Flush()
}

// deleteInstance asks for the instance's name on a terminal; elsewhere it
// needs --yes, since the disk and its logins cannot be recovered.
func deleteInstance(ctx context.Context, m *instances.Manager, args []string, in *os.File, out, errOut io.Writer) error {
	yes := false
	var selectors []string
	for _, arg := range args {
		if arg == "--yes" || arg == "-y" {
			yes = true
		} else {
			selectors = append(selectors, arg)
		}
	}
	if len(selectors) != 1 {
		return errInstanceUsage
	}
	inst, err := m.Resolve(selectors[0])
	if err != nil {
		return err
	}
	if !yes {
		if !term.IsTerminal(int(in.Fd())) {
			return errors.New("删除会永久清除实例的虚拟机磁盘和登录状态；非交互环境请加 --yes 确认")
		}
		fmt.Fprintf(errOut, "将永久删除实例“%s”（%s）的虚拟机磁盘、登录状态和配置。\n输入实例名称以确认：", inst.Name, inst.ID)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(answer) != inst.Name {
			return errors.New("名称不符，已取消")
		}
	}
	if err = m.Delete(ctx, inst.ID); err != nil {
		return err
	}
	fmt.Fprintf(out, "已删除实例“%s”。\n", inst.Name)
	return nil
}
