package cagemcp

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// windowInstances is the instance manager's window placement, which the
// production manager provides on this computer.
type windowInstances interface {
	InstanceWindowState(selector string) (instances.WindowState, error)
	ArrangeInstanceWindow(selector string, center, topmost bool) (instances.WindowState, error)
}

type hubWindowRaiser interface {
	RaiseHubWindow() (instances.WindowState, error)
}

type windowStateInput struct {
	Instance string `json:"instance" jsonschema:"instance id, name or unique id prefix"`
}

type arrangeInput struct {
	Instance string `json:"instance" jsonschema:"instance id, name or unique id prefix"`
	Center   *bool  `json:"center,omitempty" jsonschema:"move the window to the middle of its screen (default true)"`
	Topmost  *bool  `json:"topmost,omitempty" jsonschema:"true brings it to the front now without keeping it permanently on top, false releases it (default true)"`
}

func (s *Server) registerWindowTools(server *mcp.Server) {
	w, ok := s.Instances.(windowInstances)
	if !ok {
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name: "instance_window_state",
		Description: "Read whether the instance's native Cage window is open, and if so whether it is visible, minimized, kept on top and centred on its screen, " +
			"with its bounds and the screen's work area.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in windowStateInput) (*mcp.CallToolResult, any, error) {
		if in.Instance == "" {
			return nil, nil, errors.New("instance is required")
		}
		st, err := w.InstanceWindowState(in.Instance)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(st)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "instance_arrange",
		Description: "Restore the instance's open Cage window and move it to the middle of its screen and/or bring it to the front. " +
			"Bringing it to the front is momentary: the window does not stay permanently above other windows. " +
			"Open it first with instance_open. Returns the window state afterwards.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in arrangeInput) (*mcp.CallToolResult, any, error) {
		if in.Instance == "" {
			return nil, nil, errors.New("instance is required")
		}
		center, topmost := true, true
		if in.Center != nil {
			center = *in.Center
		}
		if in.Topmost != nil {
			topmost = *in.Topmost
		}
		st, err := w.ArrangeInstanceWindow(in.Instance, center, topmost)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(st)
	})
	if raiser, ok := w.(hubWindowRaiser); ok {
		mcp.AddTool(server, &mcp.Tool{
			Name: "hub_window_raise",
			Description: "Temporarily surface the Cage 管理中心 (Hub) desktop window to the top of the z-order so the user sees it " +
				"without locking permanent TopMost (other windows can still cover it).",
		}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			st, err := raiser.RaiseHubWindow()
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(st)
		})
	}
}
