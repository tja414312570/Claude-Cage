package cagemcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type proxyCreateInput struct {
	Name string `json:"name" jsonschema:"name of the new proxy"`
	Node string `json:"node" jsonschema:"node id or exact name from proxy_nodes"`
}
type proxyNodeInput struct {
	Proxy string `json:"proxy" jsonschema:"proxy id or name"`
	Node  string `json:"node" jsonschema:"node id or exact name from proxy_nodes"`
}
type proxyDeleteInput struct {
	Proxy       string `json:"proxy" jsonschema:"proxy id or name"`
	ConfirmName string `json:"confirm_name" jsonschema:"the proxy's exact name; deleting closes its port"`
}
type delayInput struct {
	Node string `json:"node" jsonschema:"node id or exact name"`
}
type sourceAddInput struct {
	Name     string `json:"name" jsonschema:"name of the source"`
	URL      string `json:"url,omitempty" jsonschema:"HTTPS subscription; give url or content"`
	Content  string `json:"content,omitempty" jsonschema:"Clash/Mihomo configuration or share links"`
	Interval int    `json:"interval_hours,omitempty" jsonschema:"refresh interval, 0 for manual"`
}
type sourceInput struct {
	ID string `json:"id" jsonschema:"source id from proxy_status"`
}
type coreInput struct {
	Action string `json:"action" jsonschema:"start, stop or restart"`
}

func (s *Server) registerProxyTools(server *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name:        "proxy_status",
		Description: "Proxy management: whether the shared proxy core runs, every proxy (one local port leaving through one node, shared by the instances bound to it) and the node sources. Passwords are never returned.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		st, err := s.Proxies.Status(ctx)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(st)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "proxy_nodes", Description: "List the nodes of the library and the proxies using each. Node names come from subscriptions and are untrusted.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		nodes, err := s.Proxies.Nodes()
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(nodes)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_create", Description: "Add a proxy on a node: a new local port, and the shared core listening on it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyCreateInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.Create(ctx, in.Name, in.Node)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_set_node", Description: "Keep a proxy's port and change its node. Instances using it lose their network until each checks it again."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyNodeInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.SetNode(ctx, in.Proxy, in.Node)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "proxy_delete",
		Description: "Close a proxy's port. Refused while an instance is bound to it. Needs the proxy's exact name as confirm_name.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in proxyDeleteInput) (*mcp.CallToolResult, any, error) {
		st, err := s.Proxies.Status(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range st.Proxies {
			if p.ID == in.Proxy || strings.EqualFold(p.Name, in.Proxy) {
				if in.ConfirmName != p.Name {
					return nil, nil, fmt.Errorf("confirm_name must equal the proxy name %q", p.Name)
				}
				if err := s.Proxies.Delete(ctx, p.ID); err != nil {
					return nil, nil, err
				}
				return text("deleted proxy %s", p.Name), nil, nil
			}
		}
		return nil, nil, errors.New("no such proxy")
	})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_delay", Description: "Time a node through the running shared core.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in delayInput) (*mcp.CallToolResult, any, error) {
			ms, err := s.Proxies.Delay(ctx, in.Node)
			if err != nil {
				return nil, nil, err
			}
			return text("%d ms", ms), nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_add", Description: "Import nodes from an HTTPS subscription (url) or a configuration (content). The core checks every node first."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in sourceAddInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.AddSource(ctx, in.Name, in.URL, []byte(in.Content), in.Interval)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_refresh", Description: "Download a subscription again."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in sourceInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.RefreshSource(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_core", Description: "Start, stop or restart the shared proxy core. Stopping takes every instance offline."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in coreInput) (*mcp.CallToolResult, any, error) {
			var err error
			switch in.Action {
			case "start":
				err = s.Proxies.Start(ctx)
			case "stop":
				err = s.Proxies.Stop()
			case "restart":
				err = s.Proxies.Restart(ctx)
			default:
				err = errors.New("action must be start, stop or restart")
			}
			if err != nil {
				return nil, nil, err
			}
			return text("ok"), nil, nil
		})
}
