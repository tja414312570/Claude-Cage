package hubserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

func TestMCPSettingsExposeAReadyToCopyConfigurationWithoutTheStopToken(t *testing.T) {
	s, _ := testServer(t)
	running := false
	record := mcpservice.Record{
		Port: 3007, PID: 42, Token: strings.Repeat("secret", 10),
		URL: "http://127.0.0.1:3007/mcp", HealthURL: "http://127.0.0.1:3007/health",
		Started: time.Now().UTC(),
	}
	s.MCPCurrent = func(context.Context, string) (mcpservice.Record, bool) {
		return record, running
	}
	s.MCPStart = func(context.Context, string, int) (mcpservice.Record, error) {
		running = true
		return record, nil
	}
	s.MCPStop = func(context.Context, string) (bool, error) {
		wasRunning := running
		running = false
		return wasRunning, nil
	}

	w := do(s, "GET", "/api/mcp", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), record.Token) {
		t.Fatalf("stopped status: %d %s", w.Code, w.Body.String())
	}
	var stopped struct {
		Running bool `json:"running"`
		URL     string
		Config  struct {
			Servers map[string]struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"mcpServers"`
		} `json:"config"`
	}
	if json.Unmarshal(w.Body.Bytes(), &stopped) != nil || stopped.Running || stopped.URL != "http://127.0.0.1:3001/mcp" {
		t.Fatalf("stopped status: %s", w.Body.String())
	}

	w = do(s, "POST", "/api/mcp", `{"action":"start"}`, true)
	if w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	var started struct {
		Running bool `json:"running"`
		Config  struct {
			Servers map[string]struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"mcpServers"`
		} `json:"config"`
	}
	if json.Unmarshal(w.Body.Bytes(), &started) != nil || !started.Running {
		t.Fatalf("started status: %s", w.Body.String())
	}
	cage := started.Config.Servers["Cage"]
	if cage.Type != "streamable_http" || cage.URL != record.URL {
		t.Fatalf("client config = %+v", cage)
	}
	if strings.Contains(w.Body.String(), record.Token) {
		t.Fatal("the MCP settings leak the internal shutdown token")
	}

	w = do(s, "POST", "/api/mcp", `{"action":"stop"}`, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatalf("stop: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPActionRejectsUnknownOperations(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/mcp", `{"action":"delete"}`, true); w.Code != 400 {
		t.Fatalf("unknown action: %d %s", w.Code, w.Body.String())
	}
}
