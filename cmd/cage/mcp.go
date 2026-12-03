package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/cagemcp"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

const mcpHelp = `cage mcp   Let a local AI tool manage Cage over MCP (stdio).
Tools: instance_list/create/start/stop/clone/rename/delete, cage_operations,
cage_call, and browser_tabs/open/navigate/snapshot/screenshot/click/type/key/scroll.
Passwords, the password vault, cookies and account sign-in are not available.

Add it to an MCP client, for example Codex (~/.codex/config.toml):

  [mcp_servers.cage]
  command = "cage"
  args = ["mcp"]

The program reads requests from standard input and answers on standard
output, so nothing else may write there. It opens no network port.
`

func runMCP(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
			fmt.Fprint(stdout, mcpHelp)
			return 0
		}
		fmt.Fprintln(stderr, "Usage: cage mcp")
		return 2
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
	m, hub := hubserver.Managers(root, "")
	server := &cagemcp.Server{Instances: m, Proxies: hub, Call: cagemcp.LocalCaller}
	if err = server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		return fail(err)
	}
	return 0
}
