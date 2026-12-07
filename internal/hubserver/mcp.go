package hubserver

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

type mcpClientServer struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

type mcpClientConfig struct {
	Servers map[string]mcpClientServer `json:"mcpServers"`
}

type mcpServiceView struct {
	Running        bool            `json:"running"`
	Secured        bool            `json:"secured"`
	Transport      string          `json:"transport"`
	URL            string          `json:"url"`
	ConfiguredPort int             `json:"configured_port"`
	AutoStart      bool            `json:"auto_start"`
	Config         mcpClientConfig `json:"config"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
}

func (s *Server) mcpCurrent(ctx context.Context) (mcpservice.Record, bool) {
	if s.MCPCurrent != nil {
		return s.MCPCurrent(ctx, s.Root)
	}
	return mcpservice.Current(ctx, s.Root)
}

func (s *Server) mcpStart(ctx context.Context) (mcpservice.Record, error) {
	port := s.effectiveMCPPort()
	if s.MCPStart != nil {
		return s.MCPStart(ctx, s.Root, port)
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
	return mcpservice.Start(ctx, s.Root, exe, port)
}

func (s *Server) mcpStop(ctx context.Context) (bool, error) {
	if s.MCPStop != nil {
		return s.MCPStop(ctx, s.Root)
	}
	return mcpservice.Stop(ctx, s.Root)
}

func (s *Server) mcpView(ctx context.Context) mcpServiceView {
	settings := s.loadHubSettings()
	port := s.effectiveMCPPort()
	url := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	view := mcpServiceView{
		Transport:      "streamable_http",
		URL:            url,
		ConfiguredPort: port,
		AutoStart:      settings.MCPAutoStart,
	}
	record, running := s.mcpCurrent(ctx)
	if running {
		view.Running = true
		view.Secured = record.AuthVersion == 1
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

func (s *Server) mcpClients(w http.ResponseWriter, r *http.Request) {
	clients, err := mcpservice.Clients(s.Root)
	if err != nil {
		requestError(w, err)
		return
	}
	for i := range clients {
		clients[i].Permissions = mcpservice.EffectivePolicies(clients[i])
	}
	jsonReply(w, map[string]any{"clients": clients})
}

func (s *Server) mcpClientAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action      string             `json:"action"`
		ID          string             `json:"id"`
		Name        string             `json:"name"`
		Scopes      []string           `json:"scopes"`
		Permissions map[string]string  `json:"permissions"`
		Trust       *authz.TrustConfig `json:"trust"`
	}
	if !readJSON(w, r, &in, 32<<10) {
		return
	}
	switch in.Action {
	case "issue":
		record, running := s.mcpCurrent(r.Context())
		if !running {
			http.Error(w, "请先启动 MCP 服务", http.StatusConflict)
			return
		}
		if record.AuthVersion != 1 {
			http.Error(w, "请重启旧版 MCP 服务后再授权客户端", http.StatusConflict)
			return
		}
		var (
			client     mcpservice.Client
			credential string
			err        error
		)
		if len(in.Permissions) > 0 || in.Trust != nil {
			trust := authz.TrustConfig{}
			if in.Trust != nil {
				trust = *in.Trust
			}
			perms := in.Permissions
			if len(perms) == 0 {
				perms = authz.DefaultMCPPolicies()
			}
			client, credential, err = mcpservice.IssueClientWithPolicy(r.Context(), s.Root, in.Name, in.Scopes, perms, trust)
		} else {
			client, credential, err = mcpservice.IssueClient(r.Context(), s.Root, in.Name, in.Scopes)
		}
		if err != nil {
			requestError(w, err)
			return
		}
		client.Permissions = mcpservice.EffectivePolicies(client)
		config := mcpClientConfig{Servers: map[string]mcpClientServer{
			"Cage": {Type: "streamable_http", URL: record.URL, Headers: map[string]string{"Authorization": "Bearer " + credential}},
		}}
		jsonReply(w, map[string]any{"client": client, "config": config})
	case "update":
		if in.ID == "" {
			requestError(w, fmt.Errorf("缺少 MCP 客户端编号"))
			return
		}
		updated, err := mcpservice.UpdateClientPermissions(r.Context(), s.Root, in.ID, in.Permissions, in.Trust)
		if err != nil {
			requestError(w, err)
			return
		}
		updated.Permissions = mcpservice.EffectivePolicies(updated)
		jsonReply(w, map[string]any{"client": updated})
	case "revoke":
		if in.ID == "" {
			requestError(w, fmt.Errorf("缺少 MCP 客户端编号"))
			return
		}
		if err := mcpservice.RevokeClient(r.Context(), s.Root, in.ID); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]bool{"revoked": true})
	default:
		requestError(w, fmt.Errorf("MCP 客户端操作无效"))
	}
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
