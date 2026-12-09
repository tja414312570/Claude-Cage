package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

// Rules are explicit so a new tool never inherits read-only access from its
// name or an advisory tool annotation. Generic forwarding is admin-only.
var scopedTools = map[string][]string{
	"read": {
		"instance_list", "instance_window_state", "host_memory", "proxy_status", "proxy_nodes", "proxy_exits",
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

func summarizeToolArgs(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return ""
	}
	parts := make([]string, 0, len(m))
	for _, k := range []string{"instance", "instances", "name", "app", "id", "query", "q", "url", "proxy"} {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	out := strings.Join(parts, ", ")
	runes := []rune(out)
	if len(runes) > 120 {
		out = string(runes[:120]) + "…"
	}
	return out
}

func authorizeMiddleware(root string, loadClient func() (mcpservice.Client, bool)) mcp.Middleware {
	var sessionMu sync.Mutex
	sessionAllow := map[string]bool{}
	var askMu sync.Mutex

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			client, ok := loadClient()
			if !ok {
				return nil, errors.New("MCP 客户端凭证无效或已撤销")
			}

			if method == "tools/call" {
				call, isCall := req.(*mcp.CallToolRequest)
				if !isCall || call.Params == nil {
					return nil, errors.New("MCP 工具调用参数无效")
				}
				toolName := call.Params.Name
				perm := authz.ToolPermission(toolName)
				def := authz.Lookup(perm)
				resource := summarizeToolArgs(call.Params.Arguments)

				audit := func(decision string) {
					_ = authz.AppendAudit(root, authz.AuditEntry{
						PrincipalType: "mcp",
						PrincipalID:   client.ID,
						PrincipalName: client.Name,
						Permission:    perm,
						PermTitle:     def.Title,
						Tier:          def.Tier,
						Tool:          toolName,
						Resource:      resource,
						Decision:      decision,
					})
				}

				if client.Trust.IsTrusted(time.Now().UTC()) {
					audit("trusted")
					return next(ctx, method, req)
				}

				policy := mcpservice.EffectivePolicy(client, perm)
				switch policy {
				case authz.PolicyDeny:
					sessionMu.Lock()
					delete(sessionAllow, perm)
					sessionMu.Unlock()
					audit("policy_deny")
					return nil, errors.New("MCP 客户端没有执行此工具的权限")
				case authz.PolicyAllow:
					audit("policy_allow")
					return next(ctx, method, req)
				case authz.PolicyAsk:
					sessionMu.Lock()
					hasSession := sessionAllow[perm]
					sessionMu.Unlock()
					if hasSession {
						audit("session")
						return next(ctx, method, req)
					}
					askMu.Lock()
					// Re-check in case another concurrent tool call granted session/always/trust while waiting.
					if fresh, exists := loadClient(); exists {
						client = fresh
						if client.Trust.IsTrusted(time.Now().UTC()) {
							askMu.Unlock()
							audit("trusted")
							return next(ctx, method, req)
						}
						if pol := mcpservice.EffectivePolicy(client, perm); pol == authz.PolicyAllow {
							askMu.Unlock()
							audit("policy_allow")
							return next(ctx, method, req)
						} else if pol == authz.PolicyDeny {
							askMu.Unlock()
							sessionMu.Lock()
							delete(sessionAllow, perm)
							sessionMu.Unlock()
							audit("policy_deny")
							return nil, errors.New("MCP 客户端没有执行此工具的权限")
						}
					}
					sessionMu.Lock()
					hasSessionNow := sessionAllow[perm]
					sessionMu.Unlock()
					if hasSessionNow {
						askMu.Unlock()
						audit("session")
						return next(ctx, method, req)
					}

					summary := fmt.Sprintf("MCP 客户端“%s”请求调用 %s（%s · %s）", client.Name, toolName, def.Title, def.Tier)
					if resource != "" {
						summary += "：" + resource
					}
					dec, err := authz.NewBroker(root).RequestApproval(ctx, authz.PendingRequest{
						PrincipalType: "mcp",
						PrincipalID:   client.ID,
						PrincipalName: client.Name,
						Permission:    perm,
						PermTitle:     def.Title,
						Group:         def.Group,
						Tier:          def.Tier,
						Tool:          toolName,
						Resource:      resource,
						Summary:       summary,
					}, authz.DefaultApprovalTimeout)
					askMu.Unlock()
					if err != nil {
						if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "超时") {
							audit("timeout")
						} else {
							audit("deny")
						}
						return nil, err
					}
					switch dec.Action {
					case authz.DecisionOnce:
						audit("once")
						return next(ctx, method, req)
					case authz.DecisionSession:
						sessionMu.Lock()
						sessionAllow[perm] = true
						sessionMu.Unlock()
						audit("session")
						return next(ctx, method, req)
					case authz.DecisionAlways:
						_ = mcpservice.SetClientPermission(context.Background(), root, client.ID, perm, authz.PolicyAllow)
						sessionMu.Lock()
						sessionAllow[perm] = true
						sessionMu.Unlock()
						audit("always")
						return next(ctx, method, req)
					case authz.DecisionTrust24h:
						_ = mcpservice.SetClientTrust(context.Background(), root, client.ID, authz.TrustConfig{Mode: authz.Trust24h})
						audit("trusted")
						return next(ctx, method, req)
					case authz.DecisionTrustAlways:
						_ = mcpservice.SetClientTrust(context.Background(), root, client.ID, authz.TrustConfig{Mode: authz.TrustAlways})
						audit("trusted")
						return next(ctx, method, req)
					case authz.DecisionDenyAlways:
						_ = mcpservice.SetClientPermission(context.Background(), root, client.ID, perm, authz.PolicyDeny)
						audit("deny_always")
						return nil, errors.New("用户始终拒绝执行此工具")
					default:
						audit("deny")
						return nil, errors.New("用户拒绝执行此工具")
					}
				}
			}

			result, err := next(ctx, method, req)
			if list, ok := result.(*mcp.ListToolsResult); ok {
				if client.Trust.IsTrusted(time.Now().UTC()) {
					return list, err
				}
				filtered := *list
				filtered.Tools = nil
				for _, tool := range list.Tools {
					if mcpservice.EffectivePolicy(client, authz.ToolPermission(tool.Name)) != authz.PolicyDeny {
						filtered.Tools = append(filtered.Tools, tool)
					}
				}
				return &filtered, err
			}
			return result, err
		}
	}
}
