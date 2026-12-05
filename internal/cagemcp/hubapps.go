package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

// The hub_app_* tools drive global management's app center through the
// running Hub's own API, so MCP sees the same installed apps, runs and
// instance locks as the Hub window.

// HubAPI is the running global management; tests replace it.
type HubAPI interface {
	Do(ctx context.Context, method, path string, body, reply any) error
}

func (s *Server) hub(ctx context.Context) (HubAPI, error) {
	if s.Hub != nil {
		return s.Hub(ctx)
	}
	if s.Root == "" {
		return nil, errors.New("没有 Cage 数据目录")
	}
	return hubserver.OpenHub(ctx, s.Root)
}

func (s *Server) hubJSON(ctx context.Context, method, path string, body any) (*mcp.CallToolResult, any, error) {
	h, err := s.hub(ctx)
	if err != nil {
		return nil, nil, err
	}
	var reply json.RawMessage
	if err := h.Do(ctx, method, path, body, &reply); err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(reply)}}}, nil, nil
}

type hubAppInput struct {
	Name string `json:"name" jsonschema:"app name from hub_app_list"`
}

type hubAppGrantInput struct {
	Name               string   `json:"name" jsonschema:"app name from hub_app_list"`
	ConfirmPermissions []string `json:"confirm_permissions" jsonschema:"exactly the app's declared permissions, in any order, as hub_app_list shows them"`
	ConfirmNetwork     []string `json:"confirm_network,omitempty" jsonschema:"exactly the app's declared network hosts, in any order"`
}

type hubAppLinkInput struct {
	Path string `json:"path" jsonschema:"absolute path of the app folder holding app.json"`
}

type hubAppEnableInput struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type hubAppRemoveInput struct {
	Name        string `json:"name"`
	ConfirmName string `json:"confirm_name" jsonschema:"the app's exact name; its settings and store are deleted, run records stay"`
}

type hubAppRunInput struct {
	Name        string         `json:"name"`
	Action      string         `json:"action,omitempty" jsonschema:"action id; may be empty when the app has one action"`
	Inputs      map[string]any `json:"inputs,omitempty" jsonschema:"the action's inputs; missing ones take their defaults"`
	WaitSeconds int            `json:"wait_seconds,omitempty" jsonschema:"wait up to this long for the run to end (0 returns at once, at most 3600)"`
}

type hubRunInput struct {
	Run   string `json:"run" jsonschema:"run id from hub_app_run or hub_app_runs"`
	After int    `json:"after,omitempty" jsonschema:"return only log lines after this sequence number"`
}

type hubRunsInput struct {
	App string `json:"app,omitempty" jsonschema:"only runs of this app"`
}

type hubAppMenuInput struct {
	App  string `json:"app" jsonschema:"enabled app name from hub_app_menus"`
	Menu string `json:"menu" jsonschema:"menu id from hub_app_menus"`
}

type hubAppMenuWriteInput struct {
	App      string         `json:"app" jsonschema:"enabled app name from hub_app_menus"`
	Menu     string         `json:"menu" jsonschema:"menu id from hub_app_menus"`
	Index    int            `json:"index,omitempty" jsonschema:"the record's index from hub_app_menu_data; not used by insert"`
	Revision string         `json:"revision" jsonschema:"revision from hub_app_menu_data; the write is refused when the store changed since"`
	Values   map[string]any `json:"values,omitempty" jsonschema:"declared columns to set; null or an empty string clears a column"`
	Confirm  bool           `json:"confirm,omitempty" jsonschema:"must be true to delete a record"`
}

// hubMenuWrite sends one record change of an app menu to the running Hub.
func (s *Server) hubMenuWrite(ctx context.Context, in hubAppMenuWriteInput, action string, needsConfirm bool) (*mcp.CallToolResult, any, error) {
	if in.App == "" || in.Menu == "" {
		return nil, nil, errors.New("app and menu are required")
	}
	if in.Revision == "" {
		return nil, nil, errors.New("revision is required: read hub_app_menu_data first")
	}
	if needsConfirm && !in.Confirm {
		return nil, nil, errors.New("confirm must be true to delete a record")
	}
	body := map[string]any{"action": action, "index": in.Index, "revision": in.Revision}
	if action != "delete" {
		body["values"] = in.Values
	}
	return s.hubJSON(ctx, http.MethodPost,
		"/api/apps/menus/"+url.PathEscape(in.App)+"/"+url.PathEscape(in.Menu), body)
}

func sameStrings(a, b []string) bool {
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func (s *Server) registerHubAppTools(server *mcp.Server) {
	destructive := true
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_app_list",
		Description: "List global management's installed apps (scripts that drive instances, browsers and AI) with their actions, inputs, permissions and state, and the offline catalog.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, http.MethodGet, "/api/apps", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_app_install",
		Description: "Install or update an app from the offline catalog. It runs only after its permissions are granted.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppInput) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, http.MethodPost, "/api/apps", map[string]string{"action": "install", "name": in.Name})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_link",
		Description: "Install an app that runs straight from a folder on this computer (hot reload): every run compiles the folder's current code, " +
			"and an open app window reruns it when a file changes. Needs a grant like any app.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppLinkInput) (*mcp.CallToolResult, any, error) {
		if in.Path == "" {
			return nil, nil, errors.New("path is required")
		}
		return s.hubJSON(ctx, http.MethodPost, "/api/apps", map[string]string{"action": "link", "path": in.Path})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_grant",
		Description: "Grant an app its declared permissions and enable it, as the user does in global management. " +
			"confirm_permissions (and confirm_network) must repeat exactly what the app declares. Ask the user first: apps act with these permissions.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppGrantInput) (*mcp.CallToolResult, any, error) {
		h, err := s.hub(ctx)
		if err != nil {
			return nil, nil, err
		}
		var list struct {
			Apps []struct {
				Name        string   `json:"name"`
				Permissions []string `json:"permissions"`
				Network     []string `json:"network"`
			} `json:"apps"`
		}
		if err := h.Do(ctx, http.MethodGet, "/api/apps", nil, &list); err != nil {
			return nil, nil, err
		}
		for _, a := range list.Apps {
			if a.Name != in.Name {
				continue
			}
			if !sameStrings(a.Permissions, in.ConfirmPermissions) || !sameStrings(a.Network, in.ConfirmNetwork) {
				return nil, nil, fmt.Errorf("confirm_permissions must be exactly %q and confirm_network exactly %q", a.Permissions, a.Network)
			}
			return s.hubJSON(ctx, http.MethodPost, "/api/apps", map[string]string{"action": "grant", "name": in.Name})
		}
		return nil, nil, fmt.Errorf("no installed app %q", in.Name)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "hub_app_enable", Description: "Enable or disable an installed app. Enabling needs a current grant."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppEnableInput) (*mcp.CallToolResult, any, error) {
			action := "disable"
			if in.Enabled {
				action = "enable"
			}
			return s.hubJSON(ctx, http.MethodPost, "/api/apps", map[string]string{"action": action, "name": in.Name})
		})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_app_remove",
		Description: "Remove an installed app with its settings and store. Run records stay. Needs the app's exact name as confirm_name.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppRemoveInput) (*mcp.CallToolResult, any, error) {
		if in.ConfirmName != in.Name || in.Name == "" {
			return nil, nil, errors.New("confirm_name must equal the app name")
		}
		return s.hubJSON(ctx, http.MethodPost, "/api/apps", map[string]string{"action": "remove", "name": in.Name})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_run",
		Description: "Start an app action in global management, with its inputs. Returns the run; with wait_seconds it waits for the run to end " +
			"and returns its state, steps, result and the last log lines. The app acts with its granted permissions.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppRunInput) (*mcp.CallToolResult, any, error) {
		h, err := s.hub(ctx)
		if err != nil {
			return nil, nil, err
		}
		inputs := in.Inputs
		if inputs == nil {
			inputs = map[string]any{}
		}
		var run struct {
			ID    string `json:"id"`
			State string `json:"state"`
		}
		if err := h.Do(ctx, http.MethodPost, "/api/apps/run", map[string]any{"name": in.Name, "action": in.Action, "inputs": inputs}, &run); err != nil {
			return nil, nil, err
		}
		wait := time.Duration(min(max(in.WaitSeconds, 0), 3600)) * time.Second
		deadline := time.Now().Add(wait)
		for {
			var detail map[string]any
			if err := h.Do(ctx, http.MethodGet, "/api/apps/runs/"+url.PathEscape(run.ID)+"?after=0", nil, &detail); err != nil {
				return nil, nil, err
			}
			if detail["state"] != "running" || !time.Now().Before(deadline) {
				if lines, ok := detail["log_lines"].([]any); ok && len(lines) > 200 {
					detail["log_lines"] = lines[len(lines)-200:]
				}
				return jsonResult(detail)
			}
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_app_run_status",
		Description: "Read one run: state, steps, artifacts, result, error and the log lines after a sequence number.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubRunInput) (*mcp.CallToolResult, any, error) {
		if in.Run == "" {
			return nil, nil, errors.New("run is required")
		}
		return s.hubJSON(ctx, http.MethodGet, "/api/apps/runs/"+url.PathEscape(in.Run)+"?after="+strconv.Itoa(in.After), nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "hub_app_runs", Description: "List app runs, newest first, optionally for one app.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, in hubRunsInput) (*mcp.CallToolResult, any, error) {
			return s.hubJSON(ctx, http.MethodGet, "/api/apps/runs?app="+url.QueryEscape(in.App), nil)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "hub_app_cancel", Description: "Stop a running app run."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in hubRunInput) (*mcp.CallToolResult, any, error) {
			if in.Run == "" {
				return nil, nil, errors.New("run is required")
			}
			return s.hubJSON(ctx, http.MethodPost, "/api/apps/runs/"+url.PathEscape(in.Run)+"/cancel", map[string]string{})
		})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_app_menus",
		Description: "List menus contributed by enabled Hub apps. Menus appear when their app is enabled and disappear when it is disabled or removed.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, http.MethodGet, "/api/apps/menus", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_menu_data",
		Description: "Read one enabled app menu's records from the app's own store, limited to its declared columns. " +
			"A secret column can be returned in plain text after the app declares it; treat passwords and session keys as sensitive data. " +
			"Also returns each record's index in the store and a revision, which the hub_app_menu_* write tools need.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppMenuInput) (*mcp.CallToolResult, any, error) {
		if in.App == "" || in.Menu == "" {
			return nil, nil, errors.New("app and menu are required")
		}
		return s.hubJSON(ctx, http.MethodGet,
			"/api/apps/menus/"+url.PathEscape(in.App)+"/"+url.PathEscape(in.Menu), nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_menu_insert",
		Description: "Append one record to an enabled app menu's store. Read hub_app_menu_data first and pass its revision. " +
			"Only declared columns are written; null or an empty string leaves a column unset. The write is refused while the app is running.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppMenuWriteInput) (*mcp.CallToolResult, any, error) {
		return s.hubMenuWrite(ctx, in, "insert", false)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_menu_update",
		Description: "Change the declared columns of one record of an enabled app menu's store; fields the menu does not declare are kept. " +
			"Read hub_app_menu_data first and pass the record's index and the revision. Secret columns are written in plain text. " +
			"The write is refused while the app is running.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppMenuWriteInput) (*mcp.CallToolResult, any, error) {
		return s.hubMenuWrite(ctx, in, "update", false)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "hub_app_menu_delete",
		Description: "Delete one record of an enabled app menu's store. Read hub_app_menu_data first and pass the record's index and the revision. " +
			"Needs confirm: true. The write is refused while the app is running.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAppMenuWriteInput) (*mcp.CallToolResult, any, error) {
		return s.hubMenuWrite(ctx, in, "delete", true)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_ai_providers",
		Description: "List the AI services apps may use, with whether each has a key. Keys are never returned.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, http.MethodGet, "/api/apps/providers", nil)
	})
}
