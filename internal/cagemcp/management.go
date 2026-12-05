package cagemcp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type guestExecInput struct {
	Instance       string            `json:"instance" jsonschema:"instance id or name"`
	Command        string            `json:"command" jsonschema:"complete command interpreted by the guest bash; supports apt, dpkg, systemctl, ps, sudo -n and file operations"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"clean absolute guest directory; empty uses the guest home"`
	Env            map[string]string `json:"env,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty" jsonschema:"1-3600; the command and its process group are killed at the deadline"`
	MaxOutputBytes int               `json:"max_output_bytes,omitempty" jsonschema:"combined stdout and stderr cap, default 1 MiB, maximum 4 MiB"`
}

type desktopAppInput struct {
	Instance string  `json:"instance"`
	Plugin   string  `json:"plugin" jsonschema:"plugin id from app_list"`
	App      string  `json:"app" jsonschema:"desktop app id from app_list"`
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Scale    float64 `json:"scale,omitempty"`
}

type claudeDesktopActionInput struct {
	Instance string `json:"instance"`
	Action   string `json:"action" jsonschema:"install, update, start or stop"`
}

type displayInput struct {
	Instance string  `json:"instance"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Scale    float64 `json:"scale,omitempty"`
}

type desktopInstanceInput struct {
	Instance       string `json:"instance"`
	ID             string `json:"id" jsonschema:"desktop id from desktop_instance_list"`
	AccountID      string `json:"account_id,omitempty"`
	Label          string `json:"label,omitempty"`
	BrowserProfile bool   `json:"browser_profile,omitempty"`
}

type desktopInstanceCreateInput struct {
	Instance       string `json:"instance"`
	AccountID      string `json:"account_id,omitempty"`
	Label          string `json:"label,omitempty"`
	BrowserProfile bool   `json:"browser_profile,omitempty"`
}

type desktopInstanceResizeInput struct {
	Instance string  `json:"instance"`
	ID       string  `json:"id"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Scale    float64 `json:"scale,omitempty"`
}

func (s *Server) registerManagementTools(server *mcp.Server) {
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name: "guest_exec",
		Description: "Run one non-interactive command in the Debian guest and return exit_code, stdout, stderr, truncated and timed_out. " +
			"This is an arbitrary command interface: apt, dpkg, systemctl, process and file operations are all allowed. " +
			"Passwords and secrets are not logged. Ask before commands that delete data, change the network, stop services or install software.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in guestExecInput) (*mcp.CallToolResult, any, error) {
		data, err := s.call(ctx, in.Instance, "guest.exec", map[string]any{
			"command": in.Command, "cwd": in.Cwd, "env": in.Env,
			"timeout_seconds": in.TimeoutSeconds, "max_output_bytes": in.MaxOutputBytes,
		})
		if err != nil {
			return nil, nil, err
		}
		return rawJSONResult(data)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "app_list",
		Description: "List enabled host plugins and their contributed desktop applications. Use each plugin id and app id with app_open, app_stop, app_install and app_resize.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-apps.list", nil)
	})
	for _, action := range []struct {
		name, operation, description string
		destructive                  bool
	}{
		{"app_status", "desktop-apps.get", "Read whether a plugin desktop app is installed, running or busy.", false},
		{"app_open", "desktop-apps.start", "Open a plugin desktop app using its production session handler.", false},
		{"app_stop", "desktop-apps.stop", "Close a plugin desktop app; its installed files remain.", false},
		{"app_install", "desktop-apps.install", "Install a plugin desktop app and its reviewed dependencies. May download software.", false},
		{"app_update", "desktop-apps.update", "Update a plugin desktop app to the version provided by its plugin.", false},
		{"app_remove", "desktop-apps.remove", "Uninstall a plugin desktop app. Ask first.", true},
	} {
		action := action
		tool := &mcp.Tool{Name: action.name, Description: action.description}
		if action.destructive {
			tool.Annotations = &mcp.ToolAnnotations{DestructiveHint: &destructive}
		}
		mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopAppInput) (*mcp.CallToolResult, any, error) {
			return s.callResult(ctx, in.Instance, action.operation, map[string]any{"plugin": in.Plugin, "app": in.App})
		})
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "app_resize",
		Description: "Resize a running plugin desktop app display.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopAppInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-apps.resize", map[string]any{
			"plugin": in.Plugin, "app": in.App, "width": in.Width, "height": in.Height, "scale": in.Scale,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "claude_desktop_status",
		Description: "Read Claude Desktop installation, version and running state.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "claude-desktop.get", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "claude_desktop_action",
		Description: "Install, update, start or stop Claude Desktop using the production handler. Install and update may download software.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in claudeDesktopActionInput) (*mcp.CallToolResult, any, error) {
		switch in.Action {
		case "install", "update", "start", "stop":
		default:
			return nil, nil, errors.New("action must be install, update, start or stop")
		}
		return s.callResult(ctx, in.Instance, "claude-desktop."+in.Action, nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "claude_desktop_resize",
		Description: "Resize the Claude Desktop display.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in displayInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "claude-desktop.resize", map[string]any{"width": in.Width, "height": in.Height, "scale": in.Scale})
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_list",
		Description: "List independent account desktops in the instance.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.get", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_open",
		Description: "Start an independent account desktop from desktop_instance_list.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInstanceInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.start", map[string]any{"id": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_stop",
		Description: "Stop an independent account desktop without deleting its files.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInstanceInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.stop", map[string]any{"id": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_resize",
		Description: "Resize an independent account desktop display.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInstanceResizeInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.resize", map[string]any{
			"id": in.ID, "width": in.Width, "height": in.Height, "scale": in.Scale,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_create",
		Description: "Create an independent account desktop using the production catalog handler.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInstanceCreateInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.create", map[string]any{
			"account_id": in.AccountID, "label": in.Label, "browser_profile": in.BrowserProfile,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_instance_delete",
		Description: "Delete an independent account desktop record. Ask first; this is irreversible.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInstanceInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "desktop-instances.delete", map[string]any{"id": in.ID})
	})
}

func rawJSONResult(data json.RawMessage) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil, nil
}

func (s *Server) callResult(ctx context.Context, instance, operation string, input any) (*mcp.CallToolResult, any, error) {
	data, err := s.call(ctx, instance, operation, input)
	if err != nil {
		return nil, nil, err
	}
	return rawJSONResult(data)
}

type vaultChangeInput struct {
	Instance        string         `json:"instance"`
	Action          string         `json:"action" jsonschema:"save, delete, unblock or reveal"`
	Entry           map[string]any `json:"entry,omitempty"`
	ID              string         `json:"id,omitempty"`
	Origin          string         `json:"origin,omitempty"`
	AccountPassword string         `json:"account_password,omitempty" jsonschema:"sensitive; required by the existing vault handler for reveal"`
}

type vaultBrowserToolInput struct {
	Instance  string   `json:"instance"`
	Action    string   `json:"action" jsonschema:"status, fill, save, never or block"`
	Tab       string   `json:"tab,omitempty"`
	ID        string   `json:"id,omitempty"`
	Origin    string   `json:"origin,omitempty"`
	Candidate string   `json:"candidate,omitempty"`
	Document  string   `json:"document,omitempty"`
	Blocked   []string `json:"blocked,omitempty"`
}

type accountActionInput struct {
	Instance        string `json:"instance"`
	Action          string `json:"action" jsonschema:"profile, password, lock, logout or suspend"`
	Username        string `json:"username,omitempty"`
	Avatar          string `json:"avatar,omitempty"`
	OldPassword     string `json:"old_password,omitempty"`
	Password        string `json:"password,omitempty"`
	ConfirmPassword string `json:"confirm_password,omitempty"`
}

type accountCreateInput struct {
	Instance        string `json:"instance"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
	Avatar          string `json:"avatar,omitempty"`
}

type mobilePairInput struct {
	Instance string `json:"instance"`
	Admin    string `json:"admin,omitempty"`
	Relay    string `json:"relay,omitempty"`
}

type mobileRemoveInput struct {
	Instance string `json:"instance"`
	ID       string `json:"id,omitempty" jsonschema:"omit to remove all paired devices after asking the user"`
}

type clientActionInput struct {
	Instance     string         `json:"instance"`
	Action       string         `json:"action" jsonschema:"candidate, commit, cancel, disconnect, local-stop or trusted-login"`
	ConnectionID string         `json:"connection_id,omitempty"`
	Input        map[string]any `json:"input,omitempty"`
}

type rawNamedInput struct {
	Instance string `json:"instance"`
	Input    any    `json:"input,omitempty" jsonschema:"JSON object matching the operation schema from cage_operations"`
}

func (s *Server) registerSensitiveTools(server *mcp.Server) {
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name:        "vault_list",
		Description: "List password-vault metadata. Passwords are hidden exactly as in the Cage UI.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "vault.get", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "vault_change",
		Description: "Save, delete or unblock a password-vault entry, or reveal one after the same account-password reauthentication as the UI. " +
			"Passwords are sensitive; reveal only when the user explicitly asked and never echo them into logs.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in vaultChangeInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "vault.change", map[string]any{
			"action": in.Action, "entry": in.Entry, "id": in.ID, "origin": in.Origin, "account_password": in.AccountPassword,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "vault_browser",
		Description: "Use the browser vault's existing status, fill, save, never or block action. Credentials are taken from the local vault, not from MCP input.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in vaultBrowserToolInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "vault.browser", map[string]any{
			"action": in.Action, "tab": in.Tab, "id": in.ID, "origin": in.Origin,
			"candidate": in.Candidate, "document": in.Document, "blocked": in.Blocked,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "account_status",
		Description: "Read account presence and lock state. Credentials are not returned.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "account.status", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "account_create",
		Description: "Create the Cage account on an empty profile using a user-provided password. Returns a one-time recovery key; deliver it privately.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in accountCreateInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "account.create", map[string]any{
			"username": in.Username, "password": in.Password, "confirm_password": in.ConfirmPassword, "avatar": in.Avatar,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "account_unlock",
		Description: "Unlock the Cage account with a user-provided password. The password is sensitive and is not logged.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in accountActionInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "account.unlock", map[string]any{"password": in.Password})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "account_action",
		Description: "Update profile or password, or lock, log out or suspend the local account using the same verification as the Cage UI.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in accountActionInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "account."+in.Action, map[string]any{
			"username": in.Username, "avatar": in.Avatar, "old_password": in.OldPassword,
			"password": in.Password, "confirm_password": in.ConfirmPassword,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mobile_list",
		Description: "Inspect paired mobile devices.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "mobile.get", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mobile_pair",
		Description: "Generate a phone pairing invitation through the production pairing flow.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mobilePairInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "mobile.pair", map[string]any{"admin": in.Admin, "relay": in.Relay})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mobile_remove",
		Description: "Remove one paired device, or every paired device when id is empty. Ask the user first.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mobileRemoveInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "mobile.remove", map[string]any{"id": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "claude_accounts_list",
		Description: "Read the Claude account roster, quotas, scheduling and notices.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "claude-accounts.get", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "claude_accounts_change",
		Description: "Apply the same Claude account join, cancel, update, scheduling, refresh or removal action as the UI. Inspect the cage_operations schema and ask before removal.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in rawNamedInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "claude-accounts.change", in.Input)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "client_context",
		Description: "Read the desktop connection generation; use it with selected or client scopes.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "client.context", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "client_hosts",
		Description: "Read SSH hosts saved by the desktop client.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in selectorInput) (*mcp.CallToolResult, any, error) {
		return s.callResult(ctx, in.Instance, "client.hosts", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "client_action",
		Description: "Use the desktop client's candidate, commit, cancel, disconnect, local-stop or trusted-login protocol. A trusted-login password is sensitive.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in clientActionInput) (*mcp.CallToolResult, any, error) {
		body := cloneMap(in.Input)
		if in.ConnectionID != "" {
			body["connection_id"] = in.ConnectionID
		}
		return s.callResult(ctx, in.Instance, "client."+in.Action, body)
	})
}

func cloneMap(input map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range input {
		out[key] = value
	}
	return out
}
