package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// AgentSocket carries the same WebSocket messages as the UI without exporting
// session cookies. One NDJSON line in/out is {type:"text"|"binary",data:...};
// binary data uses JSON's []byte base64 encoding.
func AgentSocket(ctx context.Context, configPath string, target AgentTarget, path string, input io.ReadCloser, output io.Writer) (returned error) {
	conn, err := DialAgentSocket(ctx, configPath, target, path)
	if err != nil {
		return err
	}
	defer conn.Close()
	return agentSocketMessages(ctx, conn.ws, input, output)
}

// AgentSocketConnection is an authenticated controller WebSocket. Callers
// use it for the same live protocols as cage agent socket, without receiving
// the controller's session cookies or launch token.
type AgentSocketConnection struct {
	ws     *websocket.Conn
	client *controllerClient
}

func (c *AgentSocketConnection) ReadMessage() (int, []byte, error) { return c.ws.ReadMessage() }
func (c *AgentSocketConnection) WriteMessage(kind int, data []byte) error {
	return c.ws.WriteMessage(kind, data)
}
func (c *AgentSocketConnection) Close() error {
	err := c.ws.Close()
	c.client.close()
	return err
}

// DialAgentSocket authenticates and opens one WebSocket on the pinned local
// controller. The caller must close the returned connection.
func DialAgentSocket(ctx context.Context, configPath string, target AgentTarget, path string) (*AgentSocketConnection, error) {
	if !strings.HasPrefix(path, "/api/") || strings.ContainsAny(path, "\r\n\\") || strings.Contains(path, "#") || strings.Contains(path, "://") {
		return nil, &AgentError{Code: "invalid_input", Message: "Use a relative /api/ WebSocket path", NextAction: "routes"}
	}
	c, err := agentConnectTarget(ctx, configPath, target)
	if err != nil {
		return nil, err
	}
	if target.Scope == "desktop" {
		c.close()
		return nil, &AgentError{Code: "invalid_input", Message: "Use local or selected scope for a workload WebSocket", NextAction: "client.context"}
	}
	if target.Scope == "client" && target.Connection == "" {
		c.close()
		return nil, &AgentError{Code: "invalid_input", Message: "Client sockets require an explicit connection generation", NextAction: "client.context"}
	}
	connection := "local"
	if target.Connection != "" {
		connection = target.Connection
	}
	req, _ := http.NewRequest("GET", c.origin, nil)
	headers := http.Header{"Origin": []string{c.origin}, connectionHeader: []string{connection}}
	for _, cookie := range c.client.Jar.Cookies(req.URL) {
		headers.Add("Cookie", cookie.String())
	}
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: 15 * time.Second}
	ws, response, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(c.origin, "http")+path, headers)
	if err != nil {
		c.close()
		if response != nil {
			return nil, agentResponseError(response.StatusCode, response.Header.Get("X-Cage-Recovery"))
		}
		return nil, &AgentError{Code: "connection_failed", Message: "WebSocket connection failed", NextAction: "status"}
	}
	return &AgentSocketConnection{ws: ws, client: c}, nil
}

func agentSocketMessages(ctx context.Context, ws *websocket.Conn, input io.ReadCloser, output io.Writer) (returned error) {
	defer ws.Close()
	ws.SetReadLimit(32 << 20)
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	type frame struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	var mutex sync.Mutex
	emit := func(value any) error {
		mutex.Lock()
		defer mutex.Unlock()
		return json.NewEncoder(output).Encode(value)
	}
	if err := emit(map[string]any{"protocol": AgentProtocol, "status": "connected"}); err != nil {
		return err
	}
	inputDone := make(chan error, 1)
	var closing, inputFailed atomic.Bool
	defer func() {
		closing.Store(true)
		input.Close()
		<-inputDone
		if inputFailed.Load() {
			returned = &AgentError{Code: "invalid_input", Message: "Invalid NDJSON WebSocket input; the failed input was not executed", NextAction: "capabilities"}
		}
	}()
	go func() {
		decoder := json.NewDecoder(input)
		for {
			var value frame
			if err := decoder.Decode(&value); err != nil {
				if !errors.Is(err, io.EOF) && !closing.Load() {
					inputFailed.Store(true)
					ws.Close()
				}
				inputDone <- err
				return
			}
			var body []byte
			kind := websocket.TextMessage
			switch value.Type {
			case "text":
				var text string
				if json.Unmarshal(value.Data, &text) != nil {
					inputFailed.Store(true)
					inputDone <- io.ErrUnexpectedEOF
					ws.Close()
					return
				}
				body = []byte(text)
			case "binary":
				kind = websocket.BinaryMessage
				if json.Unmarshal(value.Data, &body) != nil {
					inputFailed.Store(true)
					inputDone <- io.ErrUnexpectedEOF
					ws.Close()
					return
				}
			default:
				inputFailed.Store(true)
				inputDone <- io.ErrUnexpectedEOF
				ws.Close()
				return
			}
			ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if err := ws.WriteMessage(kind, body); err != nil {
				inputDone <- err
				ws.Close()
				return
			}
		}
	}()
	for {
		kind, body, err := ws.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				return nil
			}
			return &AgentError{Code: "connection_closed", Message: "WebSocket closed; inspect the original session before reconnecting", NextAction: "status"}
		}
		var value any
		switch kind {
		case websocket.TextMessage:
			value = map[string]any{"type": "text", "data": string(body)}
		case websocket.BinaryMessage:
			value = map[string]any{"type": "binary", "data": body}
		default:
			continue
		}
		if err := emit(value); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}
