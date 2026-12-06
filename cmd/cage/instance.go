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
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

const instanceHelp = `cage instance COMMAND   Run several independent Cage environments at once.
Every instance has its own virtual machine, fingerprint and logins, and is
bound to one proxy of proxy management (see cage proxy): all of its traffic
leaves through it, and instances may share a proxy.

  cage instance list [--json]                   List instances, their proxy and what runs
  cage instance create NAME --proxy PROXY       Make an empty instance; start it to build the environment
  cage instance start SELECTOR                  Start it and wait until its environment is ready
  cage instance stop SELECTOR                   Stop its environment and background service
  cage instance restart SELECTOR                Stop, then start
  cage instance reinitialize SELECTOR           Rebuild a clean profile, keeping id, name and proxy
  cage instance open SELECTOR                   Open its workbench window
  cage instance set-proxy SELECTOR PROXY        Bind a stopped instance to another proxy
  cage instance clone SELECTOR NAME --proxy PROXY
                                                Copy a stopped instance's virtual machine, with a
                                                new machine identity, bound to PROXY
  cage instance rename SELECTOR NAME            Change its name
  cage instance tag SELECTOR --set a,b | --clear  Replace its tags (labels for batch work)
  cage instance group SELECTOR NAME | --clear    Put it in a group, or take it out
  cage instance delete SELECTOR [--yes]         Delete a stopped instance with its disk and data

SELECTOR is an instance's id, name, or a unique start of its id; PROXY a
proxy's id or name. CLAUDE_CAGE_INSTANCES overrides the data folder.
` + "`cage instance list --json`" + ` and every batch command of the Hub and MCP
also accept "group:<name>" and "tag:<name>" where a list of instances is taken.
`

// instanceRoot is the folder of global management, which holds the instance
// list and proxy management. It does not follow CLAUDE_CAGE_CONFIG: that
// names one instance, and the commands here manage all of them.
func instanceRoot() (string, error) { return instances.DefaultRoot() }

func newInstanceManager(root string) *instances.Manager {
	m, _ := hubserver.Managers(root, "")
	return m
}

// takeFlag removes "--name VALUE" from args.
func takeFlag(args []string, name string) (rest []string, value string, ok bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == name {
			if i+1 >= len(args) {
				return nil, "", false
			}
			value = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	return rest, value, true
}

// runInstanceAction runs one long instance action and writes the same durable
// operation record the Hub writes, so a command-line start, stop or delete
// shows up in the Hub's operations page. The output still goes to the
// terminal; a record that cannot be written never fails the action.
func runInstanceAction(ctx context.Context, root, kind, selector string, m *instances.Manager, stdout, stderr io.Writer,
	run func(context.Context, string, io.Writer, io.Writer) error) error {
	inst, err := m.Resolve(selector)
	if err != nil {
		return err
	}
	var captured strings.Builder
	out, errOut := io.MultiWriter(stdout, &captured), io.MultiWriter(stderr, &captured)
	var finish func(error, string)
	if _, done, beginErr := operations.NewRecorder(root).Begin(kind, inst.ID, inst.Name, operations.OriginCLI); beginErr == nil {
		finish = done
	}
	runErr := run(ctx, inst.ID, out, errOut)
	if finish != nil {
		finish(runErr, captured.String())
	}
	return runErr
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
		names, proxy, ok := takeFlag(rest, "--proxy")
		if !ok || len(names) != 1 || proxy == "" {
			return usage("create NAME --proxy PROXY")
		}
		var inst instances.Instance
		if inst, runErr = m.Create(names[0], proxy); runErr == nil {
			fmt.Fprintf(stdout, "已创建实例“%s”（%s）。运行 cage instance start %s 构建并启动它。\n", inst.Name, inst.ID, inst.ID)
		}
	case "start":
		if len(rest) != 1 {
			return usage("start SELECTOR")
		}
		runErr = runInstanceAction(ctx, root, "start", rest[0], m, stdout, stderr, func(ctx context.Context, id string, out, errOut io.Writer) error {
			return m.Start(ctx, id, out, errOut)
		})
	case "stop":
		if len(rest) != 1 {
			return usage("stop SELECTOR")
		}
		runErr = runInstanceAction(ctx, root, "stop", rest[0], m, stdout, stderr, func(ctx context.Context, id string, out, errOut io.Writer) error {
			return m.Stop(ctx, id, out, errOut)
		})
	case "restart":
		if len(rest) != 1 {
			return usage("restart SELECTOR")
		}
		runErr = runInstanceAction(ctx, root, "restart", rest[0], m, stdout, stderr, func(ctx context.Context, id string, out, errOut io.Writer) error {
			if err := m.Stop(ctx, id, out, errOut); err != nil {
				return err
			}
			return m.Start(ctx, id, out, errOut)
		})
	case "reinitialize":
		if len(rest) != 1 {
			return usage("reinitialize SELECTOR")
		}
		var inst instances.Instance
		runErr = runInstanceAction(ctx, root, "reinitialize", rest[0], m, stdout, stderr, func(ctx context.Context, id string, out, errOut io.Writer) (err error) {
			inst, err = m.Reinitialize(ctx, id, out, errOut)
			return err
		})
		if runErr == nil {
			fmt.Fprintf(stdout, "实例“%s”（%s）已重新初始化，代理保持不变；启动后使用当前基础环境。\n", inst.Name, inst.ID)
		}
	case "open":
		if len(rest) != 1 {
			return usage("open SELECTOR")
		}
		runErr = m.Open(ctx, rest[0], stdout, stderr)
	case "set-proxy":
		if len(rest) != 2 {
			return usage("set-proxy SELECTOR PROXY")
		}
		var inst instances.Instance
		if inst, runErr = m.SetProxy(ctx, rest[0], rest[1]); runErr == nil {
			fmt.Fprintf(stdout, "实例“%s”已改用新的代理；下次启动时会重新检查网络。\n", inst.Name)
		}
	case "clone":
		names, proxy, ok := takeFlag(rest, "--proxy")
		if !ok || len(names) != 2 || proxy == "" {
			return usage("clone SELECTOR NAME --proxy PROXY")
		}
		var inst instances.Instance
		runErr = runInstanceAction(ctx, root, "clone", names[0], m, stdout, stderr, func(ctx context.Context, id string, out, errOut io.Writer) (err error) {
			inst, err = m.Clone(ctx, id, names[1], proxy)
			return err
		})
		if runErr == nil {
			fmt.Fprintf(stdout, "已复制为实例“%s”（%s），它有新的机器标识，经所选代理联网。\n", inst.Name, inst.ID)
		}
	case "clone-vm":
		// Internal: `clone` runs it in a child process, because it changes
		// this process's Lima home. Both profiles are directories.
		if len(rest) != 2 {
			return usage("clone-vm SOURCE_PROFILE NEW_PROFILE")
		}
		runErr = instances.CloneVM(ctx, rest[0], rest[1])
	case "rename":
		if len(rest) != 2 {
			return usage("rename SELECTOR NAME")
		}
		var inst instances.Instance
		if inst, runErr = m.Rename(rest[0], rest[1]); runErr == nil {
			fmt.Fprintf(stdout, "实例 %s 现在叫“%s”。\n", inst.ID, inst.Name)
		}
	case "tag":
		// cage instance tag SELECTOR --set a,b | --clear
		if len(rest) < 1 {
			return usage("tag SELECTOR --set a,b | --clear")
		}
		if len(rest) == 2 && rest[1] == "--clear" {
			var inst instances.Instance
			if inst, runErr = m.SetTags(rest[0], nil); runErr == nil {
				fmt.Fprintf(stdout, "实例“%s”已没有标签。\n", inst.Name)
			}
			break
		}
		args, value, ok := takeFlag(rest[1:], "--set")
		if !ok || len(args) != 0 || value == "" {
			return usage("tag SELECTOR --set a,b | --clear")
		}
		var inst instances.Instance
		if inst, runErr = m.SetTags(rest[0], strings.Split(value, ",")); runErr == nil {
			fmt.Fprintf(stdout, "实例“%s”的标签：%s\n", inst.Name, strings.Join(inst.Tags, "、"))
		}
	case "group":
		if len(rest) != 2 {
			return usage("group SELECTOR NAME | --clear")
		}
		group := rest[1]
		if group == "--clear" {
			group = ""
		}
		var inst instances.Instance
		if inst, runErr = m.SetGroup(rest[0], group); runErr == nil {
			if inst.Group == "" {
				fmt.Fprintf(stdout, "实例“%s”已不在任何分组。\n", inst.Name)
			} else {
				fmt.Fprintf(stdout, "实例“%s”已加入分组“%s”。\n", inst.Name, inst.Group)
			}
		}
	case "delete", "rm":
		runErr = deleteInstance(ctx, root, m, rest, in, stdout, stderr)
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
		if list == nil {
			list = []instances.Info{}
		}
		return json.NewEncoder(out).Encode(list)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tSTATE\tPROXY\tFROM")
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
		if info.Cloning {
			state = "cloning"
		}
		if info.Deleting {
			state = "deleting"
		}
		proxy := info.ProxyName
		if info.ProxyPort != 0 {
			proxy = fmt.Sprintf("%s (:%d)", info.ProxyName, info.ProxyPort)
		}
		if info.ProxyProblem != "" {
			proxy = strings.TrimSpace(proxy + " — " + info.ProxyProblem)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", info.ID, info.Name, state, proxy, info.ClonedFrom)
	}
	return table.Flush()
}

// deleteInstance asks for the instance's name on a terminal; elsewhere it
// needs --yes, since the disk and its logins cannot be recovered.
func deleteInstance(ctx context.Context, root string, m *instances.Manager, args []string, in *os.File, out, errOut io.Writer) error {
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
	var captured strings.Builder
	var finish func(error, string)
	if _, done, beginErr := operations.NewRecorder(root).Begin("delete", inst.ID, inst.Name, operations.OriginCLI); beginErr == nil {
		finish = done
	}
	deleteErr := m.Delete(ctx, inst.ID)
	if finish != nil {
		finish(deleteErr, captured.String())
	}
	if deleteErr != nil {
		return deleteErr
	}
	fmt.Fprintf(out, "已删除实例“%s”。\n", inst.Name)
	return nil
}
