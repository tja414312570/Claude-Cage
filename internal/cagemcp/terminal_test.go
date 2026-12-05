package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type fakeSocketMessage struct {
	kind int
	data []byte
}

type fakeSocket struct {
	incoming chan fakeSocketMessage
	writes   chan fakeSocketMessage
	closed   chan struct{}
	once     sync.Once
}

func newFakeSocket() *fakeSocket {
	return &fakeSocket{incoming: make(chan fakeSocketMessage, 8), writes: make(chan fakeSocketMessage, 8), closed: make(chan struct{})}
}

func (f *fakeSocket) ReadMessage() (int, []byte, error) {
	select {
	case message := <-f.incoming:
		return message.kind, message.data, nil
	case <-f.closed:
		return 0, nil, errors.New("closed")
	}
}

func (f *fakeSocket) WriteMessage(kind int, data []byte) error {
	select {
	case f.writes <- fakeSocketMessage{kind: kind, data: append([]byte(nil), data...)}:
		return nil
	case <-f.closed:
		return errors.New("closed")
	}
}

func (f *fakeSocket) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func TestTerminalStreamsInputOutputAndClose(t *testing.T) {
	fake := newFakeSocket()
	server := &Server{
		Instances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}},
		Call: func(_ context.Context, _ string, operation string, _ json.RawMessage) (json.RawMessage, error) {
			if operation == "terminals.create" {
				return json.RawMessage(`{"id":"0011223344556677","title":"Terminal 1"}`), nil
			}
			return json.RawMessage(`{"ok":true}`), nil
		},
		Request: func(_ context.Context, _ string, _ workbench.AgentTarget, method, path string, _ io.Reader, _, _ string) (workbench.AgentResponse, error) {
			if method != "DELETE" || path != "/api/terminals/0011223344556677" {
				return workbench.AgentResponse{}, errors.New("unexpected close request")
			}
			return workbench.AgentResponse{HTTPStatus: 200, Data: json.RawMessage(`{"ok":true}`)}, nil
		},
		DialSocket: func(_ context.Context, _ string, _ workbench.AgentTarget, path string) (SocketConn, error) {
			if !strings.Contains(path, "/api/terminals/0011223344556677/stream") {
				return nil, errors.New("unexpected socket path")
			}
			return fake, nil
		},
	}
	s := connectServer(t, server)
	if r, err := run(t, s, "terminal_create", map[string]any{"instance": "work", "workspace": "/home/cage/project", "kind": "shell"}); err != nil || r.IsError {
		t.Fatalf("create: %v %+v", err, r)
	}
	if r, err := run(t, s, "terminal_write", map[string]any{"instance": "work", "id": "0011223344556677", "data": "printf hello", "enter": true}); err != nil || r.IsError {
		t.Fatalf("write: %v %+v", err, r)
	}
	select {
	case message := <-fake.writes:
		if message.kind != websocket.TextMessage || !strings.Contains(string(message.data), `"type":"input"`) || !strings.Contains(string(message.data), `printf hello\r`) {
			t.Fatalf("input frame = %d %s", message.kind, message.data)
		}
	case <-time.After(time.Second):
		t.Fatal("terminal input was not sent")
	}
	fake.incoming <- fakeSocketMessage{kind: websocket.BinaryMessage, data: []byte("hello\n")}
	if r, err := run(t, s, "terminal_read", map[string]any{"instance": "work", "id": "0011223344556677", "wait_ms": 2000}); err != nil || r.IsError {
		t.Fatalf("read: %v %+v", err, r)
	} else if !strings.Contains(firstText(t, r), `"output": "hello\n"`) {
		t.Fatalf("read did not return terminal output: %s", firstText(t, r))
	}
	if r, err := run(t, s, "terminal_close", map[string]any{"instance": "work", "id": "0011223344556677"}); err != nil || r.IsError {
		t.Fatalf("close: %v %+v", err, r)
	}
}
