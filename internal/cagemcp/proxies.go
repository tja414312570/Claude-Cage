package cagemcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

// hopInput is one hop of an exit's chain: a node, or an automatic relay
// group of several nodes or of a whole source.
type hopInput struct {
	Node          string   `json:"node,omitempty" jsonschema:"node id or exact name; give node, or relay_nodes, or relay_source"`
	RelayStrategy string   `json:"relay_strategy,omitempty" jsonschema:"fallback (first working) or url-test (lowest latency); for a relay group"`
	RelayNodes    []string `json:"relay_nodes,omitempty" jsonschema:"two or more node ids for an automatic relay group"`
	RelaySource   string   `json:"relay_source,omitempty" jsonschema:"source id whose nodes form an automatic relay group"`
}

type proxyCreateInput struct {
	Name string     `json:"name" jsonschema:"name of the new proxy (exit)"`
	Node string     `json:"node,omitempty" jsonschema:"node id or exact name from proxy_nodes, for a single-node exit"`
	Hops []hopInput `json:"hops,omitempty" jsonschema:"a proxy chain from entry to exit instead of node; the last hop is a single node"`
}
type proxyRouteInput struct {
	Proxy string     `json:"proxy" jsonschema:"proxy id or name"`
	Node  string     `json:"node,omitempty" jsonschema:"node id or exact name, for a single-node exit"`
	Hops  []hopInput `json:"hops,omitempty" jsonschema:"a proxy chain from entry to exit instead of node"`
}
type proxyNodeInput struct {
	Proxy string `json:"proxy" jsonschema:"proxy id or name"`
	Node  string `json:"node" jsonschema:"node id or exact name from proxy_nodes"`
}
type proxyDeleteInput struct {
	Proxy       string `json:"proxy" jsonschema:"proxy id or name"`
	ConfirmName string `json:"confirm_name" jsonschema:"the proxy's exact name; deleting closes its port"`
}
type proxyInput struct {
	Proxy string `json:"proxy" jsonschema:"proxy id or name"`
}
type proxyRenameInput struct {
	Proxy string `json:"proxy" jsonschema:"proxy id or name"`
	Name  string `json:"name" jsonschema:"new proxy name"`
}
type connectionsInput struct {
	Proxy string `json:"proxy,omitempty" jsonschema:"only the connections of this proxy"`
}
type exitPolicyInput struct {
	Proxy       string `json:"proxy" jsonschema:"proxy id or name"`
	Mode        string `json:"mode" jsonschema:"static (one IPv4 address) or dynamic"`
	Scope       string `json:"scope,omitempty" jsonschema:"for dynamic: country, region, city or any (mainland China always refused)"`
	IP          string `json:"ip,omitempty" jsonschema:"for static: the public IPv4 address; empty binds at the next check"`
	CountryCode string `json:"country_code,omitempty" jsonschema:"two-letter code, for country, region and city scopes"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
}
type delayInput struct {
	Node  string `json:"node,omitempty" jsonschema:"node id or exact name; give node or proxy"`
	Proxy string `json:"proxy,omitempty" jsonschema:"proxy id or name: times its whole chain"`
}
type sourceAddInput struct {
	Name     string `json:"name" jsonschema:"name of the source"`
	URL      string `json:"url,omitempty" jsonschema:"HTTPS subscription; give url or content"`
	Content  string `json:"content,omitempty" jsonschema:"Clash/Mihomo configuration or share links"`
	Interval int    `json:"interval_hours,omitempty" jsonschema:"refresh interval, 0 for manual"`
	Via      string `json:"via,omitempty" jsonschema:"proxy to download the subscription through; empty uses this computer's network"`
}
type sourceRefreshInput struct {
	ID      string `json:"id" jsonschema:"source id from proxy_status"`
	Content string `json:"content,omitempty" jsonschema:"new configuration, for a local source"`
	Via     string `json:"via,omitempty" jsonschema:"proxy to download through; empty uses this computer's network"`
}
type sourceEditInput struct {
	ID       string `json:"id" jsonschema:"source id from proxy_status"`
	Name     string `json:"name"`
	URL      string `json:"url,omitempty" jsonschema:"new HTTPS subscription address; empty keeps it"`
	Interval int    `json:"interval_hours" jsonschema:"refresh interval, 0 for manual"`
}
type sourceInput struct {
	ID string `json:"id" jsonschema:"source id from proxy_status"`
}
type nodeEditInput struct {
	Source string `json:"source" jsonschema:"source id of a local source"`
	Node   string `json:"node" jsonschema:"node id"`
	Server string `json:"server" jsonschema:"new server address"`
	Port   int    `json:"port" jsonschema:"new server port"`
}
type localImportInput struct {
	ID string `json:"id" jsonschema:"id from proxy_local_configs"`
}
type coreInput struct {
	Action string `json:"action" jsonschema:"start, stop or restart"`
}

func hops(node string, in []hopInput) ([]managedproxy.RouteHop, error) {
	if node != "" && len(in) > 0 {
		return nil, errors.New("give node or hops, not both")
	}
	if node != "" {
		return proxyhub.NodeHops(node), nil
	}
	if len(in) == 0 {
		return nil, errors.New("give node or hops")
	}
	out := make([]managedproxy.RouteHop, len(in))
	for i, h := range in {
		switch {
		case h.Node != "" && h.RelayNodes == nil && h.RelaySource == "":
			out[i] = managedproxy.RouteHop{NodeID: h.Node}
		case h.Node == "" && (len(h.RelayNodes) > 0) != (h.RelaySource != ""):
			strategy := h.RelayStrategy
			if strategy == "" {
				strategy = managedproxy.RelayStrategyFallback
			}
			out[i] = managedproxy.RouteHop{Relay: &managedproxy.RelayGroup{Strategy: strategy, NodeIDs: h.RelayNodes, SourceID: h.RelaySource}}
		default:
			return nil, fmt.Errorf("hop %d: give node, relay_nodes or relay_source", i+1)
		}
	}
	return out, nil
}

func (s *Server) registerProxyTools(server *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name:        "proxy_status",
		Description: "Proxy management: whether the shared proxy core runs, every proxy (an exit: one local port leaving through one node or a proxy chain, shared by the instances bound to it, with its IP rule) and the node sources with their nodes. Passwords are never returned.",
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
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_create", Description: "Add a proxy (exit) on a node or a proxy chain: a new local port, and the shared core listening on it. It is not tied to any instance."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyCreateInput) (*mcp.CallToolResult, any, error) {
			route, err := hops(in.Node, in.Hops)
			if err != nil {
				return nil, nil, err
			}
			v, err := s.Proxies.CreateRoute(ctx, in.Name, route)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_set_route", Description: "Keep a proxy's port and change its node or proxy chain. Instances using it lose their network until each checks it again."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyRouteInput) (*mcp.CallToolResult, any, error) {
			route, err := hops(in.Node, in.Hops)
			if err != nil {
				return nil, nil, err
			}
			v, err := s.Proxies.SetRoute(ctx, in.Proxy, route)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_set_node", Description: "Keep a proxy's port and make it leave through one node. Instances using it lose their network until each checks it again."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyNodeInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.SetNode(ctx, in.Proxy, in.Node)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_rename", Description: "Rename a proxy while keeping its id, port, route and bound instances."},
		func(_ context.Context, _ *mcp.CallToolRequest, in proxyRenameInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.Rename(in.Proxy, in.Name)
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
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_exit_policy", Description: "Set a proxy's IP rule for its current exit node. Every instance on the proxy pauses its network when the exit leaves the rule; mainland China exits are always refused."},
		func(_ context.Context, _ *mcp.CallToolRequest, in exitPolicyInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.SetExitPolicy(in.Proxy, exitpolicy.Policy{Mode: in.Mode, Scope: in.Scope, IP: in.IP, CountryCode: in.CountryCode, Region: in.Region, City: in.City})
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_verify", Description: "Measure a proxy's public IPv4 address and location through the proxy itself, and check it against the proxy's IP rule. Changes no proxy setting; the result is kept for proxy_exits.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proxyInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.VerifyExit(ctx, in.Proxy)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{
		Name: "proxy_exits",
		Description: "Every proxy (exit) with what was last measured about it: its public IPv4 address, its location and when it was measured. Nothing is measured here, so this costs no network: an exit whose node, chain or node configuration changed is \"stale\", one whose last measurement failed is \"failed\", one that was never measured is \"missing\" and one that cannot be used now is \"unusable\"; measure those again with proxy_verify. Only a \"fresh\" exit's address may be trusted. Use it to find the proxy behind an IP address.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		v, err := s.Proxies.Exits(ctx)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(v)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_delay", Description: "Time a node, or a proxy's whole chain, through the running shared core.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in delayInput) (*mcp.CallToolResult, any, error) {
			var ms int
			var err error
			switch {
			case in.Proxy != "" && in.Node == "":
				ms, err = s.Proxies.DelayProxy(ctx, in.Proxy)
			case in.Node != "" && in.Proxy == "":
				ms, err = s.Proxies.Delay(ctx, in.Node)
			default:
				err = errors.New("give node or proxy")
			}
			if err != nil {
				return nil, nil, err
			}
			return text("%d ms", ms), nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_connections", Description: "The connections the shared core carries now, newest first, optionally of one proxy.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in connectionsInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.Connections(ctx, in.Proxy)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_diagnostics", Description: "Checks of the shared core, its network interface and every proxy.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.Diagnostics(ctx)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_add", Description: "Import nodes from an HTTPS subscription (url) or a configuration (content). The core checks every node first."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in sourceAddInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.AddSource(ctx, proxyhub.SourceInput{Name: in.Name, URL: in.URL, Content: []byte(in.Content), Interval: in.Interval, Via: in.Via})
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_refresh", Description: "Update a source: download a subscription again, or give a local source new content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in sourceRefreshInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.RefreshSource(ctx, in.ID, []byte(in.Content), in.Via)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_edit", Description: "Rename a source, change its refresh interval or subscription address."},
		func(_ context.Context, _ *mcp.CallToolRequest, in sourceEditInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.EditSource(in.ID, in.Name, in.URL, in.Interval)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_source_remove", Description: "Delete a source no proxy uses.", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}},
		func(_ context.Context, _ *mcp.CallToolRequest, in sourceInput) (*mcp.CallToolResult, any, error) {
			if err := s.Proxies.RemoveSource(in.ID); err != nil {
				return nil, nil, err
			}
			return text("removed"), nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_node_edit", Description: "Change the server address and port of a node of a local source."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in nodeEditInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.EditNode(ctx, in.Source, in.Node, in.Server, in.Port)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_local_configs", Description: "Proxy configurations other proxy programs (Clash, Mihomo and others) saved on this computer, which can be imported.", Annotations: readOnly},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.LocalConfigs()
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(v)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "proxy_import_local", Description: "Import the nodes of one configuration proxy_local_configs found. The other program's configuration is not changed."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in localImportInput) (*mcp.CallToolResult, any, error) {
			v, err := s.Proxies.ImportLocal(ctx, in.ID)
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
