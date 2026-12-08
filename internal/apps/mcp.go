package apps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// MCPTool is one tool of Cage's MCP server.
type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
	Destructive bool   `json:"destructive"`
	InputSchema any    `json:"input_schema,omitempty"`
}

// MCPImage is a picture a tool returned.
type MCPImage struct {
	Mime string `json:"mime"`
	Data string `json:"data"`
}

// MCPResult is what one tool call returned. A tool's own failure is
// IsError with its message in Text; it is not a Go error.
type MCPResult struct {
	IsError    bool       `json:"is_error"`
	Text       string     `json:"text"`
	Images     []MCPImage `json:"images,omitempty"`
	Structured any        `json:"structured,omitempty"`
	Truncated  bool       `json:"truncated,omitempty"`
	Ms         int64      `json:"ms"`
}

// MCPClient is a connected MCP session.
type MCPClient interface {
	Tools(ctx context.Context) ([]MCPTool, error)
	Call(ctx context.Context, name string, args json.RawMessage) (MCPResult, error)
	Close() error
}

// MCPConnector opens one MCP session for a run.
type MCPConnector func(ctx context.Context) (MCPClient, error)

// StdioMCP runs `exe mcp` for the root and talks to it over standard input
// and output, as Codex or any other local MCP client does.
func StdioMCP(exe, root string) MCPConnector {
	return func(ctx context.Context) (MCPClient, error) {
		cmd := exec.Command(exe, "mcp")
		env := []string{}
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(instances.RootEnv)+"=") {
				env = append(env, kv)
			}
		}
		cmd.Env = append(env, instances.RootEnv+"="+root)
		cmd.Stderr = io.Discard
		host.HideCommandWindow(cmd)
		return ConnectMCP(ctx, &mcp.CommandTransport{Command: cmd})
	}
}

// ConnectMCP opens an MCP client session over any transport.
func ConnectMCP(ctx context.Context, transport mcp.Transport) (MCPClient, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "cage-app", Version: "1"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Cage 的 MCP 服务：%w", err)
	}
	return &sdkSession{s: session}, nil
}

type sdkSession struct{ s *mcp.ClientSession }

func (c *sdkSession) Tools(ctx context.Context) ([]MCPTool, error) {
	out := []MCPTool{}
	for tool, err := range c.s.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		t := MCPTool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}
		if a := tool.Annotations; a != nil {
			t.ReadOnly = a.ReadOnlyHint
			t.Destructive = a.DestructiveHint != nil && *a.DestructiveHint
		}
		out = append(out, t)
	}
	return out, nil
}

const maxMCPReply = 8 << 20

func (c *sdkSession) Call(ctx context.Context, name string, args json.RawMessage) (MCPResult, error) {
	var arguments any = map[string]any{}
	if len(args) > 0 && string(args) != "null" {
		arguments = args
	}
	started := time.Now()
	res, err := c.s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return MCPResult{}, err
	}
	out := MCPResult{IsError: res.IsError, Structured: res.StructuredContent, Ms: time.Since(started).Milliseconds()}
	var text []string
	size := 0
	for _, content := range res.Content {
		switch v := content.(type) {
		case *mcp.TextContent:
			if size+len(v.Text) > maxMCPReply {
				out.Truncated = true
				continue
			}
			size += len(v.Text)
			text = append(text, v.Text)
		case *mcp.ImageContent:
			encoded := base64.StdEncoding.EncodeToString(v.Data)
			if size+len(encoded) > maxMCPReply {
				out.Truncated = true
				continue
			}
			size += len(encoded)
			out.Images = append(out.Images, MCPImage{Mime: v.MIMEType, Data: encoded})
		}
	}
	out.Text = strings.Join(text, "\n")
	return out, nil
}

func (c *sdkSession) Close() error { return c.s.Close() }

// mcpSession is the run's MCP session, opened on its first use.
type mcpSession struct {
	mu     sync.Mutex
	client MCPClient
}

func (rc *runCtx) mcpClient(ctx context.Context) (MCPClient, error) {
	rc.mcp.mu.Lock()
	defer rc.mcp.mu.Unlock()
	if rc.mcp.client != nil {
		return rc.mcp.client, nil
	}
	if rc.e.MCP == nil {
		return nil, errors.New("这个管理中心没有提供 MCP 服务")
	}
	client, err := rc.e.MCP(ctx)
	if err != nil {
		return nil, err
	}
	rc.mcp.client = client
	return client, nil
}

func (rc *runCtx) closeMCP() {
	rc.mcp.mu.Lock()
	defer rc.mcp.mu.Unlock()
	if rc.mcp.client != nil {
		_ = rc.mcp.client.Close()
		rc.mcp.client = nil
	}
}

func summarizeAppMCPArgs(raw json.RawMessage) string {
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

func (rc *runCtx) callMCP(ctx context.Context, op string, params json.RawMessage) (any, error) {
	client, err := rc.mcpClient(ctx)
	if err != nil {
		return nil, err
	}
	switch op {
	case "tools":
		tools, err := client.Tools(ctx)
		if err != nil {
			return nil, err
		}
		_, st, installed := rc.e.authzState(rc.m.Name)
		if !installed || st == nil || st.Trust.IsTrusted(time.Now().UTC()) {
			return tools, nil
		}
		policies := effectiveAppPolicies(rc.m, st)
		filtered := make([]MCPTool, 0, len(tools))
		for _, tool := range tools {
			if policies[authz.ToolPermission(tool.Name)] != authz.PolicyDeny {
				filtered = append(filtered, tool)
			}
		}
		return filtered, nil
	case "call":
		in, err := decode[struct {
			Name           string          `json:"name"`
			Arguments      json.RawMessage `json:"arguments,omitempty"`
			TimeoutSeconds int             `json:"timeout_seconds,omitempty"`
		}](params)
		if err != nil {
			return nil, err
		}
		if in.Name == "" || len(in.Name) > 120 {
			return nil, errors.New("需要工具名称")
		}
		finePerm := authz.ToolPermission(in.Name)
		if err := rc.authorizeFine(ctx, finePerm, PermMCP, in.Name, "", summarizeAppMCPArgs(in.Arguments)); err != nil {
			return nil, err
		}
		timeout := time.Duration(in.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		callCtx, cancel := context.WithTimeout(ctx, min(timeout, 2*time.Hour))
		defer cancel()
		res, err := client.Call(callCtx, in.Name, in.Arguments)
		if err != nil {
			return nil, fmt.Errorf("MCP 调用 %s 失败：%w", in.Name, err)
		}
		res.Text = rc.redact(res.Text)
		return res, nil
	}
	return nil, fmt.Errorf("没有接口 mcp.%s", op)
}
