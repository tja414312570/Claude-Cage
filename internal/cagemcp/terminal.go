package cagemcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type SocketConn interface {
	ReadMessage() (int, []byte, error)
	WriteMessage(int, []byte) error
	Close() error
}

type SocketDialer func(ctx context.Context, configPath string, target workbench.AgentTarget, path string) (SocketConn, error)

func LocalSocketDialer(ctx context.Context, configPath string, target workbench.AgentTarget, path string) (SocketConn, error) {
	return workbench.DialAgentSocket(ctx, configPath, target, path)
}

type terminalCreateInput struct {
	Instance        string  `json:"instance" jsonschema:"instance id or name"`
	Workspace       string  `json:"workspace,omitempty" jsonschema:"absolute guest project directory; empty uses the instance default"`
	Kind            string  `json:"kind,omitempty" jsonschema:"shell or claude"`
	ClaudeAccountID string  `json:"claude_account_id,omitempty" jsonschema:"Claude account id from claude_accounts_list"`
	AutoHandoff     *bool   `json:"auto_handoff,omitempty"`
	BackgroundLogin bool    `json:"background_login,omitempty"`
	LoginProxyNode  *string `json:"login_proxy_node,omitempty"`
}

type terminalWriteInput struct {
	Instance string `json:"instance"`
	ID       string `json:"id" jsonschema:"terminal id returned by terminal_create"`
	Data     string `json:"data" jsonschema:"raw terminal input; control characters are preserved"`
	Enter    bool   `json:"enter,omitempty" jsonschema:"append a carriage return after data"`
	Cols     int    `json:"cols,omitempty" jsonschema:"resize columns, 2-599"`
	Rows     int    `json:"rows,omitempty" jsonschema:"resize rows, 2-399"`
}

type terminalReadInput struct {
	Instance string `json:"instance"`
	ID       string `json:"id"`
	WaitMS   int    `json:"wait_ms,omitempty" jsonschema:"wait up to this many milliseconds for new output; default 1000, maximum 10000"`
}

type terminalCloseInput struct {
	Instance string `json:"instance"`
	ID       string `json:"id"`
}

type terminalBridges struct {
	mu       sync.Mutex
	sessions map[string]*terminalBridge
	closed   bool
}

type terminalBridge struct {
	mu        sync.Mutex
	writeMu   sync.Mutex
	key       string
	id        string
	config    string
	conn      SocketConn
	cancel    context.CancelFunc
	output    bytes.Buffer
	events    []map[string]any
	notify    chan struct{}
	ended     bool
	truncated bool
	err       string
}

const terminalReadLimit = 1 << 20

var terminalIDPattern = regexp.MustCompile(`^[a-f0-9]{16}$`)

func terminalKey(inst instances.Instance, id string) string { return inst.ID + "\x00" + id }

func (s *Server) registerTerminalTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "terminal_create",
		Description: "Create a shell or Claude terminal and attach an MCP stream to it. Use terminal_write to type, terminal_read for output, and terminal_close when done.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in terminalCreateInput) (*mcp.CallToolResult, any, error) {
		body := map[string]any{
			"workspace": in.Workspace, "kind": in.Kind, "claude_account_id": in.ClaudeAccountID,
			"background_login": in.BackgroundLogin,
		}
		if in.AutoHandoff != nil {
			body["auto_handoff"] = *in.AutoHandoff
		}
		if in.LoginProxyNode != nil {
			body["login_proxy_node"] = *in.LoginProxyNode
		}
		data, err := s.call(ctx, in.Instance, "terminals.create", body)
		if err != nil {
			return nil, nil, err
		}
		var summary map[string]any
		if err = json.Unmarshal(data, &summary); err != nil {
			return nil, nil, fmt.Errorf("terminal controller returned invalid JSON: %w", err)
		}
		id, _ := summary["id"].(string)
		if !terminalIDPattern.MatchString(id) {
			return nil, nil, errors.New("terminal controller returned an invalid id")
		}
		inst, err := s.resolve(in.Instance)
		if err != nil {
			return nil, nil, err
		}
		bridge, openErr := s.openTerminal(inst, id)
		result := map[string]any{"terminal": summary, "stream": "connected"}
		if openErr != nil {
			result["stream"] = "unavailable"
			result["stream_error"] = openErr.Error()
		} else {
			result["stream_id"] = bridge.key
		}
		return jsonResult(result)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "terminal_write",
		Description: "Write raw text to a terminal, optionally followed by Enter. This can run any command the interactive shell accepts, including apt, dpkg, systemctl and file operations.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in terminalWriteInput) (*mcp.CallToolResult, any, error) {
		bridge, err := s.terminalBridge(in.Instance, in.ID, true)
		if err != nil {
			return nil, nil, err
		}
		if in.Cols != 0 || in.Rows != 0 {
			if in.Cols < 2 || in.Cols > 599 || in.Rows < 2 || in.Rows > 399 {
				return nil, nil, errors.New("terminal size must be cols 2-599 and rows 2-399")
			}
			if err = bridge.writeJSON(map[string]any{"type": "resize", "cols": in.Cols, "rows": in.Rows}); err != nil {
				return nil, nil, err
			}
		}
		text := in.Data
		if in.Enter {
			text += "\r"
		}
		if err = bridge.writeJSON(map[string]string{"type": "input", "data": text}); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"written": len(text), "terminal": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "terminal_read",
		Description: "Read terminal output received since the previous read, waiting briefly for new output. Binary terminal bytes are returned as text and as base64 frames.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in terminalReadInput) (*mcp.CallToolResult, any, error) {
		bridge, err := s.terminalBridge(in.Instance, in.ID, true)
		if err != nil {
			return nil, nil, err
		}
		wait := in.WaitMS
		if wait == 0 {
			wait = 1000
		}
		if wait < 0 || wait > 10000 {
			return nil, nil, errors.New("wait_ms must be between 0 and 10000")
		}
		return jsonResult(bridge.read(ctx, time.Duration(wait)*time.Millisecond))
	})
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name:        "terminal_close",
		Description: "Close a terminal session and its MCP stream. Running programs in that terminal are interrupted.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in terminalCloseInput) (*mcp.CallToolResult, any, error) {
		if !terminalIDPattern.MatchString(in.ID) {
			return nil, nil, errors.New("invalid terminal id")
		}
		inst, err := s.resolve(in.Instance)
		if err != nil {
			return nil, nil, err
		}
		s.terminals.close(terminalKey(inst, in.ID))
		response, err := s.request(ctx, in.Instance, workbench.AgentTarget{Scope: "local"}, httpMethodDelete, "/api/terminals/"+in.ID, nil, "", "")
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"closed": true, "http_status": response.HTTPStatus})
	})
}

const httpMethodDelete = "DELETE"

func (s *Server) openTerminal(inst instances.Instance, id string) (*terminalBridge, error) {
	if s.DialSocket == nil {
		return nil, errors.New("terminal streaming requires the local workbench connector")
	}
	key := terminalKey(inst, id)
	s.terminals.mu.Lock()
	if s.terminals.closed {
		s.terminals.mu.Unlock()
		return nil, errors.New("MCP server is closing")
	}
	if bridge := s.terminals.sessions[key]; bridge != nil {
		s.terminals.mu.Unlock()
		return bridge, nil
	}
	if s.terminals.sessions == nil {
		s.terminals.sessions = map[string]*terminalBridge{}
	}
	s.terminals.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := s.DialSocket(ctx, s.Instances.ConfigPath(inst), workbench.AgentTarget{Scope: "local"}, "/api/terminals/"+id+"/stream?replay=1")
	if err != nil {
		return nil, err
	}
	bridge := &terminalBridge{key: key, id: id, config: s.Instances.ConfigPath(inst), conn: conn, notify: make(chan struct{}, 1), cancel: func() { _ = conn.Close() }}
	s.terminals.mu.Lock()
	if existing := s.terminals.sessions[key]; existing != nil {
		s.terminals.mu.Unlock()
		_ = conn.Close()
		return existing, nil
	}
	s.terminals.sessions[key] = bridge
	s.terminals.mu.Unlock()
	go bridge.readLoop()
	return bridge, nil
}

func (s *Server) terminalBridge(selector, id string, open bool) (*terminalBridge, error) {
	if !terminalIDPattern.MatchString(id) {
		return nil, errors.New("invalid terminal id")
	}
	inst, err := s.resolve(selector)
	if err != nil {
		return nil, err
	}
	key := terminalKey(inst, id)
	s.terminals.mu.Lock()
	bridge := s.terminals.sessions[key]
	s.terminals.mu.Unlock()
	if bridge != nil {
		return bridge, nil
	}
	if !open {
		return nil, errors.New("terminal stream is not attached")
	}
	return s.openTerminal(inst, id)
}

func (b *terminalBridge) readLoop() {
	for {
		kind, data, err := b.conn.ReadMessage()
		if err != nil {
			b.mu.Lock()
			b.ended = true
			b.err = err.Error()
			b.mu.Unlock()
			b.signal()
			return
		}
		b.mu.Lock()
		switch kind {
		case websocket.BinaryMessage:
			room := terminalReadLimit - b.output.Len()
			if room > 0 {
				_, _ = b.output.Write(data[:min(len(data), room)])
			}
			if len(data) > room {
				b.truncated = true
			}
			b.events = appendTerminalEvent(b.events, map[string]any{"type": "binary", "data": base64.StdEncoding.EncodeToString(data)})
		case websocket.TextMessage:
			var event map[string]any
			if json.Unmarshal(data, &event) == nil {
				b.events = appendTerminalEvent(b.events, event)
				if event["type"] == "terminal-end" {
					b.ended = true
				}
			}
		}
		b.mu.Unlock()
		b.signal()
	}
}

func appendTerminalEvent(events []map[string]any, event map[string]any) []map[string]any {
	if len(events) >= 128 {
		return append(events[1:], event)
	}
	return append(events, event)
}

func (b *terminalBridge) signal() {
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

func (b *terminalBridge) writeJSON(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	b.mu.Lock()
	if b.ended {
		err = errors.New("terminal stream has ended")
	}
	b.mu.Unlock()
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return b.conn.WriteMessage(websocket.TextMessage, data)
}

func (b *terminalBridge) read(ctx context.Context, wait time.Duration) map[string]any {
	deadline := time.Now().Add(wait)
	for {
		b.mu.Lock()
		if b.output.Len() > 0 || len(b.events) > 0 || b.ended {
			result := map[string]any{
				"terminal": b.id, "output": b.output.String(), "events": b.events,
				"closed": b.ended, "truncated": b.truncated,
			}
			if b.err != "" {
				result["error"] = b.err
			}
			b.output.Reset()
			b.events = nil
			b.truncated = false
			b.mu.Unlock()
			return result
		}
		b.mu.Unlock()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return map[string]any{"terminal": b.id, "output": "", "events": []any{}, "closed": false}
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return map[string]any{"terminal": b.id, "output": "", "events": []any{}, "closed": false}
		case <-b.notify:
			timer.Stop()
		case <-timer.C:
			return map[string]any{"terminal": b.id, "output": "", "events": []any{}, "closed": false}
		}
	}
}

func (b *terminalBridge) close() {
	b.cancel()
	b.signal()
}

func (t *terminalBridges) close(key string) {
	t.mu.Lock()
	bridge := t.sessions[key]
	delete(t.sessions, key)
	t.mu.Unlock()
	if bridge != nil {
		bridge.close()
	}
}

func (t *terminalBridges) closeAll() {
	t.mu.Lock()
	t.closed = true
	sessions := t.sessions
	t.sessions = nil
	t.mu.Unlock()
	for _, bridge := range sessions {
		bridge.close()
	}
}
