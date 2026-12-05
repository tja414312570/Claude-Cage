package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/rfb"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type desktopTargetInput struct {
	Instance string `json:"instance"`
	Target   string `json:"target,omitempty" jsonschema:"browser (default), claude, account or app"`
	ID       string `json:"id,omitempty" jsonschema:"account desktop id for target=account"`
	Plugin   string `json:"plugin,omitempty" jsonschema:"plugin id for target=app"`
	App      string `json:"app,omitempty" jsonschema:"desktop app id for target=app"`
}

type desktopInputInput struct {
	desktopTargetInput
	Action     string   `json:"action" jsonschema:"click, pointer, scroll, key or text"`
	X          int      `json:"x,omitempty"`
	Y          int      `json:"y,omitempty"`
	ButtonMask int      `json:"button_mask,omitempty" jsonschema:"1 left, 2 middle, 4 right"`
	DeltaY     int      `json:"delta_y,omitempty"`
	Key        string   `json:"key,omitempty" jsonschema:"a character or Enter, Tab, Escape, Backspace, Delete, Home, End, PageUp, PageDown or an arrow key"`
	Text       string   `json:"text,omitempty"`
	Modifiers  []string `json:"modifiers,omitempty" jsonschema:"ctrl, shift or alt"`
}

type desktopCredentials struct {
	Password string  `json:"password"`
	Scale    float64 `json:"display_scale,omitempty"`
}

var desktopPathPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (s *Server) registerDesktopTools(server *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "desktop_screenshot",
		Description: "Capture the current framebuffer of the browser desktop, Claude Desktop, an independent account desktop, or a plugin desktop app through the existing authenticated VNC gateway.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopTargetInput) (*mcp.CallToolResult, any, error) {
		shot, err := s.captureDesktop(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: shot, MIMEType: "image/png"}}}, nil, nil
	})
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name: "desktop_input",
		Description: "Send pointer, click, scroll, key or text input to a Cage graphical desktop through the existing VNC gateway. " +
			"This can operate applications and submit data; ask before destructive or irreversible UI actions.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in desktopInputInput) (*mcp.CallToolResult, any, error) {
		if err := s.sendDesktopInput(ctx, in); err != nil {
			return nil, nil, err
		}
		return text("ok"), nil, nil
	})
}

func (s *Server) desktopEndpoint(in desktopTargetInput) (string, error) {
	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target == "" || target == "browser" {
		return "", nil
	}
	switch target {
	case "claude":
		return "/api/claude-desktop", nil
	case "account":
		if !desktopPathPart.MatchString(in.ID) {
			return "", errors.New("account desktop id is invalid")
		}
		return "/api/desktop-instances/" + url.PathEscape(in.ID), nil
	case "app":
		if !desktopPathPart.MatchString(in.Plugin) || !desktopPathPart.MatchString(in.App) {
			return "", errors.New("plugin and app ids are required and must be simple identifiers")
		}
		return "/api/desktop-apps/" + url.PathEscape(in.Plugin) + "/" + url.PathEscape(in.App), nil
	default:
		return "", errors.New("target must be browser, claude, account or app")
	}
}

func (s *Server) desktopVNC(ctx context.Context, in desktopTargetInput) (string, desktopCredentials, error) {
	base, err := s.desktopEndpoint(in)
	if err != nil {
		return "", desktopCredentials{}, err
	}
	credentialsPath := "/api/vnc-credentials"
	vncPath := "/api/vnc"
	if base != "" {
		credentialsPath = base + "/vnc-credentials"
		vncPath = base + "/vnc"
	}
	response, err := s.request(ctx, in.Instance, workbench.AgentTarget{Scope: "local"}, http.MethodGet, credentialsPath, nil, "", "")
	if err != nil {
		return "", desktopCredentials{}, err
	}
	var credentials desktopCredentials
	if json.Unmarshal(response.Data, &credentials) != nil || credentials.Password == "" {
		return "", desktopCredentials{}, errors.New("desktop did not return VNC credentials")
	}
	return vncPath, credentials, nil
}

func (s *Server) dialDesktopVNC(ctx context.Context, instance, vncPath string) (SocketConn, error) {
	if s.DialSocket == nil {
		return nil, errors.New("desktop display requires the local workbench connector")
	}
	inst, err := s.resolve(instance)
	if err != nil {
		return nil, err
	}
	return s.DialSocket(ctx, s.Instances.ConfigPath(inst), workbench.AgentTarget{Scope: "local"}, vncPath)
}

func (s *Server) captureDesktop(ctx context.Context, in desktopTargetInput) ([]byte, error) {
	vncPath, credentials, err := s.desktopVNC(ctx, in)
	if err != nil {
		return nil, err
	}
	conn, err := s.dialDesktopVNC(ctx, in.Instance, vncPath)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return rfb.Capture(ctx, rfb.NewSocket(conn), credentials.Password)
}

func (s *Server) sendDesktopInput(ctx context.Context, in desktopInputInput) error {
	vncPath, credentials, err := s.desktopVNC(ctx, in.desktopTargetInput)
	if err != nil {
		return err
	}
	conn, err := s.dialDesktopVNC(ctx, in.Instance, vncPath)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return rfb.Input(rfb.NewSocket(conn), credentials.Password, rfb.Request{
		Action: in.Action, X: in.X, Y: in.Y, ButtonMask: in.ButtonMask,
		DeltaY: in.DeltaY, Key: in.Key, Text: in.Text, Modifiers: in.Modifiers,
	})
}

// rfbScreenshot and keySym retain the small test seams the MCP desktop tests
// used before the protocol moved to the shared package.
func rfbScreenshot(ctx context.Context, rw io.ReadWriter, password string) ([]byte, error) {
	return rfb.Capture(ctx, rw, password)
}

func keySym(key string) (uint32, bool, error) { return rfb.KeySym(key) }
