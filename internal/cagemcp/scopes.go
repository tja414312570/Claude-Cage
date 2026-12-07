package cagemcp

import (
	"context"
	"errors"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Rules are explicit so a new tool never inherits read-only access from its
// name or an advisory tool annotation. Generic forwarding is admin-only.
var scopedTools = map[string][]string{
	"read": {
		"instance_list", "instance_window_state", "proxy_status", "proxy_nodes", "proxy_exits",
		"hub_app_list", "hub_extension_list", "hub_automation_list", "app_list", "claude_desktop_status", "desktop_instance_list",
	},
	"operate": {
		"instance_create", "instance_batch_create", "instance_start", "instance_stop", "instance_restart",
		"instance_batch_start", "instance_batch_stop", "instance_batch_restart", "instance_rename",
		"instance_set_proxy", "instance_batch_set_proxy", "instance_set_group", "instance_set_tags", "instance_clone",
	},
	"desktop": {
		"instance_open", "instance_focus", "instance_topmost", "instance_arrange", "instance_close_window", "hub_window_raise",
		"browser_tabs", "browser_snapshot", "browser_screenshot", "browser_activate", "browser_click",
		"browser_key", "browser_open", "browser_navigate", "browser_scroll", "browser_type",
		"desktop_input", "desktop_screenshot", "desktop_instance_open", "desktop_instance_stop",
		"desktop_instance_resize", "claude_desktop_action", "claude_desktop_resize",
	},
	"guest": {"guest_exec", "terminal_create", "terminal_write", "terminal_read", "terminal_close"},
	"mail":  {"mail_accounts", "mail_search", "mail_read"},
	"vault": {"vault_list", "vault_change", "vault_browser"},
}

func scopeMiddleware(scopes []string) mcp.Middleware {
	admin := slices.Contains(scopes, "admin")
	allowed := make(map[string]bool)
	for _, scope := range scopes {
		for _, tool := range scopedTools[scope] {
			allowed[tool] = true
		}
	}
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" && !admin {
				call, ok := req.(*mcp.CallToolRequest)
				if !ok || call.Params == nil || !allowed[call.Params.Name] {
					return nil, errors.New("MCP 客户端没有执行此工具的权限")
				}
			}
			result, err := next(ctx, method, req)
			if list, ok := result.(*mcp.ListToolsResult); ok && !admin {
				filtered := *list
				filtered.Tools = nil
				for _, tool := range list.Tools {
					if allowed[tool.Name] {
						filtered.Tools = append(filtered.Tools, tool)
					}
				}
				return &filtered, err
			}
			return result, err
		}
	}
}
