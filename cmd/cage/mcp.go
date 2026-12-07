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

const mcpHelp = `cage mcp   Serve Cage to a local AI tool over MCP.
Instances: list/create/start/stop/restart/open/focus/topmost/close_window/
clone/rename/set_proxy/delete, batch_create/batch_delete.
Proxies: proxy_* tools including proxy_batch_create/proxy_batch_delete.
Management: cage_operations/cage_call/cage_request, proxy_* tools, guest_exec,
terminal_create/write/read/close, app_* tools, Claude Desktop and account
desktop tools, vault/account/mobile/Claude-account/client/native tools.
GUI: browser automation plus desktop_screenshot/desktop_input over the
existing authenticated VNC gateway.

Sensitive and destructive tools are labelled. Vault reveal, account actions,
native control and raw sensitive endpoints return only what the caller asked
for and must be used with the user's explicit intent. Arbitrary guest commands
are supported; review destructive apt, systemctl, network and file commands
with the user first.

Add it to an MCP client, for example Codex (~/.codex/config.toml):

  [mcp_servers.cage]
  command = "cage"
  args = ["mcp"]

Without arguments Cage reads MCP from standard input and answers on standard
output, so nothing else may write there. It opens no network port.

Optional Streamable HTTP service, for clients that accept a URL:

  cage mcp start [--port 3001]   Start it in the background
  cage mcp status                Show the current URL
  cage mcp stop                  Stop it
  cage mcp http [--port 3001]    Run it in the foreground

It listens only on 127.0.0.1. The same setting is available in Cage global
management under System settings, with a ready-to-copy JSON configuration.
`

func runMCP(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "help", "--help", "-h":
			fmt.Fprint(stdout, mcpHelp)
			return 0
		case "http":
			return runMCPHTTP(args[1:], stdout, stderr)
		case "start":
			return runMCPHTTPStart(args[1:], stdout, stderr)
		case "status":
			if len(args) != 1 {
				fmt.Fprintln(stderr, "Usage: cage mcp status")
				return 2
			}
			return runMCPHTTPStatus(nil, stdout, stderr)
		case "stop":
			if len(args) != 1 {
				fmt.Fprintln(stderr, "Usage: cage mcp stop")
				return 2
			}
			return runMCPHTTPStop(nil, stdout, stderr)
		}
		fmt.Fprintln(stderr, "Usage: cage mcp [http|start|status|stop] [--port 3001]")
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
	server := &cagemcp.Server{
		Instances: m, Proxies: hub, Root: root,
		UseHubCommands: true,
		Call:           cagemcp.LocalCaller, TargetCall: cagemcp.LocalTargetCaller,
		Request: cagemcp.LocalRequester, DialSocket: cagemcp.LocalSocketDialer,
	}
	if err = server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		return fail(err)
	}
	return 0
}
