package cagemcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// hub_extension_list reads the Hub's unified extension list through the Hub's
// own API, so MCP sees the same apps and instance plugins as the Hub window.

func (s *Server) registerHubExtensionTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_extension_list",
		Description: "List everything that extends Cage in one place: the Hub's own apps (kind \"app\", scope \"hub\") and the plugins inside each instance (kind \"plugin\", scope \"instance:<id>\"). Read-only: each entry says whether it is enabled, how many secrets it holds, whether a required setting is still missing, and what could not be read. \"unreadable\" counts the instances whose plugins could not be read, because the instance is not running or its controller is unavailable; they are not listed as extensions. Install and configure extensions where they live.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, "GET", "/api/extensions", nil)
	})
}
