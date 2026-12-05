package cagemcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type nativeSubmitInput struct {
	Instance     string         `json:"instance"`
	Action       string         `json:"action,omitempty" jsonschema:"native bridge action, for example focusWindow, topmostWindow or quitNow"`
	Request      map[string]any `json:"request,omitempty" jsonschema:"a complete native request; action is merged when both are present"`
	ConnectionID string         `json:"connection_id,omitempty" jsonschema:"desktop connection generation; fetched from client.context when empty"`
	WaitSeconds  int            `json:"wait_seconds,omitempty" jsonschema:"wait for the native result, default 5 and maximum 30"`
}

type nativeWindowInput struct {
	Instance     string `json:"instance"`
	ConnectionID string `json:"connection_id,omitempty"`
	WaitSeconds  int    `json:"wait_seconds,omitempty"`
	Enabled      *bool  `json:"enabled,omitempty" jsonschema:"for topmost: true to pin or false to release; default true"`
}

type cageRequestInput struct {
	Instance       string `json:"instance"`
	Method         string `json:"method" jsonschema:"GET, POST, PUT, PATCH, DELETE or HEAD"`
	Path           string `json:"path" jsonschema:"relative /api/ path only; no host, fragment or traversal"`
	Body           any    `json:"body,omitempty" jsonschema:"JSON request body"`
	BodyBase64     string `json:"body_base64,omitempty" jsonschema:"binary request body; body and body_base64 are mutually exclusive"`
	ContentType    string `json:"content_type,omitempty"`
	OutputPath     string `json:"output_path,omitempty" jsonschema:"new absolute file path for a binary or large download"`
	MaxOutputBytes int    `json:"max_output_bytes,omitempty" jsonschema:"inline JSON body limit, default 1 MiB and maximum 8 MiB"`
	Scope          string `json:"scope,omitempty" jsonschema:"local, desktop, selected or client; default local"`
	ConnectionID   string `json:"connection_id,omitempty"`
	ConfirmPath    string `json:"confirm_path,omitempty" jsonschema:"must exactly repeat path for vault, account, mobile, client, Claude-account and native endpoints"`
}

func (s *Server) registerNativeAndRequestTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "native_submit",
		Description: "Submit an action to the specified instance's native Cage window and optionally wait for its result. " +
			"Supported examples include focusWindow, topmostWindow and quitNow. The request is queued only for that instance and connection generation.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in nativeSubmitInput) (*mcp.CallToolResult, any, error) {
		request := cloneMap(in.Request)
		if in.Action != "" {
			request["action"] = in.Action
		}
		data, err := s.submitNative(ctx, in.Instance, request, in.ConnectionID, in.WaitSeconds)
		if err != nil {
			return nil, nil, err
		}
		return rawJSONResult(data)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "instance_focus",
		Description: "Focus and raise the specified instance's native Cage window.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in nativeWindowInput) (*mcp.CallToolResult, any, error) {
		data, err := s.submitNative(ctx, in.Instance, map[string]any{"action": "focusWindow"}, in.ConnectionID, in.WaitSeconds)
		if err != nil {
			return nil, nil, err
		}
		return rawJSONResult(data)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "instance_topmost",
		Description: "Pin or release the specified instance's native Cage window above other windows.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in nativeWindowInput) (*mcp.CallToolResult, any, error) {
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		data, err := s.submitNative(ctx, in.Instance, map[string]any{"action": "topmostWindow", "enabled": enabled}, in.ConnectionID, in.WaitSeconds)
		if err != nil {
			return nil, nil, err
		}
		return rawJSONResult(data)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "instance_close_window",
		Description: "Close only the specified instance's native Cage window. The VM and its files keep running unless the user separately stops the instance.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in nativeWindowInput) (*mcp.CallToolResult, any, error) {
		data, err := s.submitNative(ctx, in.Instance, map[string]any{"action": "quitNow"}, in.ConnectionID, in.WaitSeconds)
		if err != nil {
			return nil, nil, err
		}
		return rawJSONResult(data)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "cage_request",
		Description: "Call a relative /api/ endpoint through the authenticated local controller or desktop after the same host, path and traversal checks as `cage agent request`. " +
			"Use cage_operations for named operations. Sensitive vault, account, mobile, client, Claude-account and native paths require confirm_path to exactly match path.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in cageRequestInput) (*mcp.CallToolResult, any, error) {
		return s.cageRequest(ctx, in)
	})
}

func (s *Server) submitNative(ctx context.Context, selector string, request map[string]any, connection string, waitSeconds int) (json.RawMessage, error) {
	if len(request) == 0 || request["action"] == "" {
		return nil, errors.New("native request action is required")
	}
	if connection == "" {
		data, err := s.call(ctx, selector, "client.context", nil)
		if err != nil {
			return nil, fmt.Errorf("read desktop connection: %w", err)
		}
		var contextView struct {
			ConnectionID string `json:"connection_id"`
		}
		if json.Unmarshal(data, &contextView) != nil || contextView.ConnectionID == "" {
			return nil, errors.New("desktop did not report a connection generation")
		}
		connection = contextView.ConnectionID
	}
	submitted, err := s.call(ctx, selector, "native.submit", map[string]any{"request": request, "connection_id": connection})
	if err != nil {
		return nil, err
	}
	var item struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(submitted, &item) != nil || item.ID == "" {
		return submitted, nil
	}
	if waitSeconds == 0 {
		waitSeconds = 5
	}
	if waitSeconds < 0 || waitSeconds > 30 {
		return nil, errors.New("wait_seconds must be between 0 and 30")
	}
	if s.Request == nil || item.Status == "completed" || item.Status == "failed" {
		return submitted, nil
	}
	deadline := time.Now().Add(time.Duration(waitSeconds) * time.Second)
	for {
		response, err := s.request(ctx, selector, workbench.AgentTarget{Scope: "desktop"}, http.MethodGet, "/api/agent/native/"+item.ID, nil, "", "")
		if err == nil && len(response.Data) > 0 {
			var current struct {
				Status string `json:"status"`
			}
			_ = json.Unmarshal(response.Data, &current)
			if current.Status == "completed" || current.Status == "failed" {
				return response.Data, nil
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return submitted, nil
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return submitted, nil
		case <-timer.C:
		}
	}
}

func (s *Server) cageRequest(ctx context.Context, in cageRequestInput) (*mcp.CallToolResult, any, error) {
	path := strings.TrimSpace(in.Path)
	if path == "" || !strings.HasPrefix(path, "/api/") || strings.ContainsAny(path, "\\\r\n#") ||
		strings.Contains(path, "://") || strings.Contains(path, "//") || strings.Contains(path, "/../") {
		return nil, nil, errors.New("path must be a relative /api/ path")
	}
	if sensitiveRequestPath(path) && in.ConfirmPath != path {
		return nil, nil, fmt.Errorf("confirm_path must exactly repeat %s for this sensitive endpoint", path)
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	var body []byte
	contentType := in.ContentType
	switch {
	case in.Body != nil && in.BodyBase64 != "":
		return nil, nil, errors.New("give body or body_base64, not both")
	case in.Body != nil:
		var err error
		body, err = json.Marshal(in.Body)
		if err != nil {
			return nil, nil, err
		}
		if contentType == "" {
			contentType = "application/json"
		}
	case in.BodyBase64 != "":
		var err error
		body, err = base64.StdEncoding.DecodeString(in.BodyBase64)
		if err != nil {
			return nil, nil, errors.New("body_base64 is invalid")
		}
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}
	if method == http.MethodGet || method == http.MethodHead {
		body = nil
		contentType = ""
	}
	if in.MaxOutputBytes == 0 {
		in.MaxOutputBytes = 1 << 20
	}
	if in.MaxOutputBytes < 1 || in.MaxOutputBytes > 8<<20 {
		return nil, nil, errors.New("max_output_bytes must be between 1 and 8388608")
	}
	target := workbench.AgentTarget{Scope: in.Scope, Connection: in.ConnectionID}
	response, err := s.request(ctx, in.Instance, target, method, path, body, contentType, in.OutputPath)
	if err != nil {
		return nil, nil, err
	}
	result := map[string]any{
		"http_status": response.HTTPStatus, "content_type": response.ContentType, "recovery": response.Recovery,
	}
	if response.Path != "" {
		result["path"] = response.Path
	}
	if len(response.Data) > 0 {
		if len(response.Data) > in.MaxOutputBytes {
			result["body_bytes"] = len(response.Data)
			result["truncated"] = true
			result["message"] = "Response exceeded max_output_bytes; repeat with output_path to preserve it."
		} else if json.Valid(response.Data) {
			result["body"] = json.RawMessage(response.Data)
			result["truncated"] = false
		} else {
			return nil, nil, errors.New("controller returned a non-JSON body; use output_path")
		}
	}
	return jsonResult(result)
}

func sensitiveRequestPath(path string) bool {
	for _, prefix := range []string{
		"/api/vault", "/api/account", "/api/mobile", "/api/client", "/api/claude-accounts",
		"/api/agent/native", "/api/desktop-instances", "/api/desktop-apps", "/api/claude-desktop",
	} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") || strings.HasPrefix(path, prefix+"?") {
			return true
		}
	}
	return false
}
