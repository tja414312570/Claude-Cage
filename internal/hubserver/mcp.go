package hubserver

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

type mcpClientServer struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type mcpClientConfig struct {
	Servers map[string]mcpClientServer `json:"mcpServers"`
}

type mcpServiceView struct {
	Running   bool            `json:"running"`
	Transport string          `json:"transport"`
	URL       string          `json:"url"`
	Config    mcpClientConfig `json:"config"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
}

func (s *Server) mcpCurrent(ctx context.Context) (mcpservice.Record, bool) {
	if s.MCPCurrent != nil {
		return s.MCPCurrent(ctx, s.Root)
	}
	return mcpservice.Current(ctx, s.Root)
}

func (s *Server) mcpStart(ctx context.Context) (mcpservice.Record, error) {
	if s.MCPStart != nil {
		return s.MCPStart(ctx, s.Root, mcpservice.DefaultPort)
	}
	exe := s.MCPExe
	if exe == "" {
		exe = s.Exec.Exe
	}
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return mcpservice.Record{}, err
		}
	}
	return mcpservice.Start(ctx, s.Root, exe, mcpservice.DefaultPort)
}

func (s *Server) mcpStop(ctx context.Context) (bool, error) {
	if s.MCPStop != nil {
		return s.MCPStop(ctx, s.Root)
	}
	return mcpservice.Stop(ctx, s.Root)
}

func (s *Server) mcpView(ctx context.Context) mcpServiceView {
	url := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpservice.DefaultPort)
	view := mcpServiceView{Transport: "streamable_http", URL: url}
	record, running := s.mcpCurrent(ctx)
	if running {
		view.Running = true
		view.URL = record.URL
		started := record.Started
		view.StartedAt = &started
	}
	view.Config = mcpClientConfig{
		Servers: map[string]mcpClientServer{
			"Cage": {Type: "streamable_http", URL: view.URL},
		},
	}
	return view
}

func (s *Server) mcpStatus(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, s.mcpView(r.Context()))
}

func (s *Server) mcpAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !readJSON(w, r, &in, 4096) {
		return
	}
	switch in.Action {
	case "start":
		if _, running := s.mcpCurrent(r.Context()); !running {
			if _, err := s.mcpStart(r.Context()); err != nil {
				http.Error(w, "无法启动 MCP 服务："+err.Error(), http.StatusInternalServerError)
				return
			}
		}
	case "stop":
		if _, err := s.mcpStop(r.Context()); err != nil {
			http.Error(w, "无法停止 MCP 服务："+err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "MCP 操作必须是 start 或 stop", http.StatusBadRequest)
		return
	}
	jsonReply(w, s.mcpView(r.Context()))
}
