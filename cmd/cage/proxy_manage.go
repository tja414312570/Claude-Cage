package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"text/tabwriter"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

const proxyHelp = `cage proxy COMMAND   Proxy management: one node library and one shared proxy core
for every instance. A proxy is one local port that leaves through one node;
every instance using that proxy shares its port.

  cage proxy status [--json]                     The core and every proxy
  cage proxy list [--json]                       Proxies with their node and port
  cage proxy nodes [--json]                      Nodes of the library
  cage proxy add NAME NODE [NODE...]             New proxy on a node, or a chain of nodes
                                                 from entry to exit (ids or exact names)
  cage proxy set-node PROXY NODE [NODE...]       Keep the port, change the node or chain
  cage proxy rename PROXY NAME
  cage proxy rm PROXY                            Close its port; instances using it go offline
  cage proxy endpoint PROXY                      Print its proxy URL, with its password
  cage proxy delay NODE | --proxy PROXY          Time a node, or a proxy's whole chain
  cage proxy verify PROXY                        Exit IP and location, checked against its IP rule
  cage proxy diagnostics                         Checks of the core and every proxy
  cage proxy start | stop | restart              The shared core
  cage proxy source add NAME (--url URL | --file PATH) [--interval HOURS] [--via PROXY]
  cage proxy source refresh SOURCE_ID [--via PROXY | --file PATH]
  cage proxy source rm SOURCE_ID
  cage proxy source list [--json]
  cage proxy local [--json]                      Configurations of other proxy programs here
  cage proxy local import ID                     Import one of them

PROXY is a proxy's id, name, or a unique start of its id. Subscriptions are
downloaded through the host network unless --via names a proxy. Automatic
relay groups and IP rules are set in global management (cage hub) or MCP.
`

func newProxyHub() (*proxyhub.Hub, error) {
	root, err := instances.DefaultRoot()
	if err != nil {
		return nil, err
	}
	// Wired to the instances, so a proxy one of them uses cannot be deleted.
	_, hub := hubserver.Managers(root, "")
	return hub, nil
}

func runProxy(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, proxyHelp)
		return 0
	}
	if err := host.ConfigureWindowsRuntime(); err != nil {
		return fail(err)
	}
	hub, err := newProxyHub()
	if err != nil {
		return fail(err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	usage := func(text string) int {
		fmt.Fprintln(stderr, "Usage: cage proxy "+text)
		return 2
	}
	asJSON := func(rest []string) (bool, bool) {
		switch {
		case len(rest) == 0:
			return false, true
		case len(rest) == 1 && rest[0] == "--json":
			return true, true
		}
		return false, false
	}
	command, rest := args[0], args[1:]
	var runErr error
	switch command {
	case "status":
		j, ok := asJSON(rest)
		if !ok {
			return usage("status [--json]")
		}
		runErr = proxyStatus(ctx, hub, stdout, j)
	case "list":
		j, ok := asJSON(rest)
		if !ok {
			return usage("list [--json]")
		}
		runErr = proxyList(ctx, hub, stdout, j)
	case "nodes":
		j, ok := asJSON(rest)
		if !ok {
			return usage("nodes [--json]")
		}
		runErr = proxyNodes(hub, stdout, j)
	case "add":
		if len(rest) < 2 {
			return usage("add NAME NODE [NODE...]")
		}
		var v proxyhub.ProxyView
		if v, runErr = hub.CreateRoute(ctx, rest[0], proxyhub.NodeHops(rest[1:]...)); runErr == nil {
			fmt.Fprintf(stdout, "已新建代理“%s”（%s）：127.0.0.1:%d，%s。\n", v.Name, v.ID, v.Port, routeText(v))
		}
	case "set-node", "set-route":
		if len(rest) < 2 {
			return usage("set-node PROXY NODE [NODE...]")
		}
		var v proxyhub.ProxyView
		if v, runErr = hub.SetRoute(ctx, rest[0], proxyhub.NodeHops(rest[1:]...)); runErr == nil {
			fmt.Fprintf(stdout, "代理“%s”现在%s，端口 %d 不变。\n", v.Name, routeText(v), v.Port)
		}
	case "verify":
		if len(rest) != 1 {
			return usage("verify PROXY")
		}
		var v proxyhub.Verification
		if v, runErr = hub.VerifyExit(ctx, rest[0]); runErr == nil {
			fmt.Fprintf(stdout, "出口 %s · %s %s %s\n国家检查：%s %s\n出口规则：%s %s\n", v.IP, v.CountryCode, v.Region, v.City, v.CountryState, v.CountryMessage, v.PolicyState, v.PolicyMessage)
		}
	case "diagnostics":
		var d proxyhub.Diagnostics
		if d, runErr = hub.Diagnostics(ctx); runErr == nil {
			for _, line := range d.Lines {
				fmt.Fprintln(stdout, line)
			}
			for _, line := range d.Problems {
				fmt.Fprintln(stdout, "问题："+line)
			}
		}
	case "local":
		if len(rest) == 2 && rest[0] == "import" {
			var src proxyhub.SourceView
			if src, runErr = hub.ImportLocal(ctx, rest[1]); runErr == nil {
				fmt.Fprintf(stdout, "已导入来源“%s”（%s），%d 个节点。\n", src.Name, src.ID, src.NodeCount)
			}
			break
		}
		j, ok := asJSON(rest)
		if !ok {
			return usage("local [--json] | local import ID")
		}
		configs, err := hub.LocalConfigs()
		if runErr = err; err == nil {
			if j {
				runErr = json.NewEncoder(stdout).Encode(configs)
				break
			}
			table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(table, "ID\tPROGRAM\tNAME\tNODES\tPROBLEM")
			for _, c := range configs {
				fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\n", c.ID, c.Client, c.Name, c.Nodes, c.Error)
			}
			runErr = table.Flush()
		}
	case "rename":
		if len(rest) != 2 {
			return usage("rename PROXY NAME")
		}
		var v proxyhub.ProxyView
		if v, runErr = hub.Rename(rest[0], rest[1]); runErr == nil {
			fmt.Fprintf(stdout, "代理 %s 现在叫“%s”。\n", v.ID, v.Name)
		}
	case "rm", "delete":
		if len(rest) != 1 {
			return usage("rm PROXY")
		}
		if runErr = hub.Delete(ctx, rest[0]); runErr == nil {
			fmt.Fprintln(stdout, "已删除代理，它的端口已关闭。")
		}
	case "endpoint":
		if len(rest) != 1 {
			return usage("endpoint PROXY")
		}
		var l interface{ Endpoint() string }
		found, err := hub.Find(rest[0])
		if runErr = err; err == nil {
			l = found
			fmt.Fprintln(stdout, l.Endpoint())
		}
	case "delay":
		var ms int
		switch {
		case len(rest) == 1:
			ms, runErr = hub.Delay(ctx, rest[0])
		case len(rest) == 2 && rest[0] == "--proxy":
			ms, runErr = hub.DelayProxy(ctx, rest[1])
		default:
			return usage("delay NODE | delay --proxy PROXY")
		}
		if runErr == nil {
			fmt.Fprintf(stdout, "%d ms\n", ms)
		}
	case "start":
		if len(rest) != 0 {
			return usage("start")
		}
		if runErr = hub.Start(ctx); runErr == nil {
			fmt.Fprintln(stdout, "代理核心正在运行。")
		}
	case "stop":
		if len(rest) != 0 {
			return usage("stop")
		}
		if runErr = hub.Stop(); runErr == nil {
			fmt.Fprintln(stdout, "代理核心已停止，所有代理端口已关闭。")
		}
	case "restart":
		if len(rest) != 0 {
			return usage("restart")
		}
		if runErr = hub.Restart(ctx); runErr == nil {
			fmt.Fprintln(stdout, "代理核心已重启。")
		}
	case "source":
		code, err := proxySource(ctx, hub, rest, stdout, stderr)
		if code != 0 && err == nil {
			return code
		}
		runErr = err
	default:
		fmt.Fprintf(stderr, "Unknown proxy command %q. Run 'cage proxy help'.\n", command)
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

func proxySource(ctx context.Context, hub *proxyhub.Hub, args []string, stdout, stderr io.Writer) (int, error) {
	usage := func(text string) (int, error) {
		fmt.Fprintln(stderr, "Usage: cage proxy source "+text)
		return 2, nil
	}
	if len(args) == 0 {
		return usage("add | refresh | rm | list")
	}
	switch args[0] {
	case "list":
		asJSON := len(args) == 2 && args[1] == "--json"
		if len(args) > 2 || len(args) == 2 && !asJSON {
			return usage("list [--json]")
		}
		st, err := hub.Status(ctx)
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, json.NewEncoder(stdout).Encode(st.Sources)
		}
		table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tNAME\tNODES\tSUBSCRIPTION\tUPDATED\tERROR")
		for _, src := range st.Sources {
			fmt.Fprintf(table, "%s\t%s\t%d\t%v\t%s\t%s\n", src.ID, src.Name, src.NodeCount, src.Remote, src.Updated.Local().Format("2006-01-02 15:04"), src.Error)
		}
		return 0, table.Flush()
	case "add", "refresh":
		addUsage := "add NAME (--url URL | --file PATH) [--interval HOURS] [--via PROXY]"
		if args[0] == "refresh" {
			addUsage = "refresh SOURCE_ID [--via PROXY | --file PATH]"
		}
		if len(args) < 2 || args[0] == "add" && len(args) < 4 {
			return usage(addUsage)
		}
		name, url, file, via, interval := args[1], "", "", "", 0
		for i := 2; i < len(args); i++ {
			if i+1 >= len(args) {
				return usage(addUsage)
			}
			switch args[i] {
			case "--url":
				url = args[i+1]
			case "--file":
				file = args[i+1]
			case "--via":
				via = args[i+1]
			case "--interval":
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return usage(addUsage)
				}
				interval = n
			default:
				return usage(addUsage)
			}
			i++
		}
		var content []byte
		if file != "" {
			if url != "" || via != "" {
				return 1, errors.New("--file 不能与 --url 或 --via 一起使用")
			}
			abs, err := filepath.Abs(file)
			if err != nil {
				return 1, err
			}
			if content, err = os.ReadFile(abs); err != nil {
				return 1, fmt.Errorf("无法读取配置文件：%w", err)
			}
		}
		if args[0] == "refresh" {
			if url != "" || interval != 0 {
				return usage(addUsage)
			}
			src, err := hub.RefreshSource(ctx, name, content, via)
			if err != nil {
				return 1, err
			}
			fmt.Fprintf(stdout, "已更新来源“%s”，%d 个节点。\n", src.Name, src.NodeCount)
			return 0, nil
		}
		src, err := hub.AddSource(ctx, proxyhub.SourceInput{Name: name, URL: url, Content: content, Interval: interval, Via: via})
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(stdout, "已导入来源“%s”（%s），%d 个节点。用 cage proxy nodes 查看。\n", src.Name, src.ID, src.NodeCount)
		return 0, nil
	case "rm", "delete":
		if len(args) != 2 {
			return usage("rm SOURCE_ID")
		}
		if err := hub.RemoveSource(args[1]); err != nil {
			return 1, err
		}
		fmt.Fprintln(stdout, "已删除来源。")
		return 0, nil
	}
	return usage("add | refresh | rm | list")
}

// routeText describes an exit's chain, entry first.
func routeText(v proxyhub.ProxyView) string {
	if len(v.Route) <= 1 {
		return "经节点“" + v.NodeName + "”"
	}
	text := "经代理链 "
	for i, hop := range v.Route {
		if i > 0 {
			text += " → "
		}
		if hop.Relay != nil {
			text += fmt.Sprintf("自动切换组（%d 个节点）", hop.Candidates)
		} else {
			text += hop.NodeName
		}
	}
	return text
}

func proxyStatus(ctx context.Context, hub *proxyhub.Hub, out io.Writer, asJSON bool) error {
	st, err := hub.Status(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(st)
	}
	switch {
	case !st.CoreAvailable:
		fmt.Fprintln(out, "代理核心：缺失 —", st.CoreError)
	case len(st.Proxies) == 0:
		fmt.Fprintln(out, "代理核心：未运行（还没有代理）")
	case st.Running:
		fmt.Fprintln(out, "代理核心：运行中")
	default:
		fmt.Fprintf(out, "代理核心：未运行（%s）。运行 cage proxy start 或 cage proxy restart。\n", st.Stage)
	}
	fmt.Fprintf(out, "节点库：%d 个来源，%d 个节点；代理：%d 个\n", len(st.Sources), st.NodeCount, len(st.Proxies))
	return nil
}

func proxyList(ctx context.Context, hub *proxyhub.Hub, out io.Writer, asJSON bool) error {
	st, err := hub.Status(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(st.Proxies)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tPORT\tROUTE\tPROBLEM")
	for _, p := range st.Proxies {
		fmt.Fprintf(table, "%s\t%s\t%d\t%s\t%s\n", p.ID, p.Name, p.Port, routeText(p), p.Problem)
	}
	return table.Flush()
}

func proxyNodes(hub *proxyhub.Hub, out io.Writer, asJSON bool) error {
	nodes, err := hub.Nodes()
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(nodes)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tTYPE\tSOURCE\tUSED BY\tPROBLEM")
	for _, n := range nodes {
		used := ""
		for i, name := range n.UsedBy {
			if i > 0 {
				used += ", "
			}
			used += name
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", n.ID, n.Name, n.Type, n.Source, used, n.Problem)
	}
	return table.Flush()
}
