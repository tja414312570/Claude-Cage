package cagemcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type fakeInstances struct {
	list    []instances.Instance
	deleted []string
	started []string
}

func (f *fakeInstances) List(context.Context) ([]instances.Info, error) {
	var out []instances.Info
	for _, inst := range f.list {
		out = append(out, instances.Info{Instance: inst})
	}
	return out, nil
}
func (f *fakeInstances) Resolve(selector string) (instances.Instance, error) {
	for _, inst := range f.list {
		if inst.ID == selector || inst.Name == selector {
			return inst, nil
		}
	}
	return instances.Instance{}, errors.New("no such instance")
}
func (f *fakeInstances) Select(selector string) ([]instances.Instance, error) {
	if !strings.HasPrefix(selector, "group:") && !strings.HasPrefix(selector, "tag:") {
		inst, err := f.Resolve(selector)
		if err != nil {
			return nil, err
		}
		return []instances.Instance{inst}, nil
	}
	kind, value, _ := strings.Cut(selector, ":")
	var out []instances.Instance
	for _, inst := range f.list {
		if kind == "group" && inst.Group == value {
			out = append(out, inst)
		}
		if kind == "tag" && slices.Contains(inst.Tags, value) {
			out = append(out, inst)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no such group or tag")
	}
	return out, nil
}
func (f *fakeInstances) SetTags(selector string, tags []string) (instances.Instance, error) {
	inst, err := f.Resolve(selector)
	if err != nil {
		return instances.Instance{}, err
	}
	inst.Tags = tags
	return inst, nil
}
func (f *fakeInstances) SetGroup(selector, group string) (instances.Instance, error) {
	inst, err := f.Resolve(selector)
	if err != nil {
		return instances.Instance{}, err
	}
	inst.Group = group
	return inst, nil
}
func (f *fakeInstances) Create(name, proxy string) (instances.Instance, error) {
	inst := instances.Instance{ID: "n1", Name: name, Proxy: proxy}
	f.list = append(f.list, inst)
	return inst, nil
}
func (f *fakeInstances) Rename(string, string) (instances.Instance, error) {
	return instances.Instance{}, nil
}
func (f *fakeInstances) Start(_ context.Context, sel string, out, _ io.Writer) error {
	f.started = append(f.started, sel)
	io.WriteString(out, "ready")
	return nil
}
func (f *fakeInstances) Stop(context.Context, string, io.Writer, io.Writer) error { return nil }
func (f *fakeInstances) Restart(_ context.Context, sel string, out, _ io.Writer) error {
	f.started = append(f.started, "restart:"+sel)
	io.WriteString(out, "restarted")
	return nil
}
func (f *fakeInstances) Reinitialize(_ context.Context, sel string, out, _ io.Writer) (instances.Instance, error) {
	inst, err := f.Resolve(sel)
	if err != nil {
		return instances.Instance{}, err
	}
	f.started = append(f.started, "reinitialize:"+sel)
	io.WriteString(out, "reinitialized")
	return inst, nil
}
func (f *fakeInstances) Open(context.Context, string, io.Writer, io.Writer) error { return nil }
func (f *fakeInstances) SetProxy(_ context.Context, sel, proxy string) (instances.Instance, error) {
	return instances.Instance{ID: sel, Proxy: proxy}, nil
}
func (f *fakeInstances) Clone(context.Context, string, string, string) (instances.Instance, error) {
	return instances.Instance{}, nil
}
func (f *fakeInstances) Delete(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *fakeInstances) ConfigPath(inst instances.Instance) string { return "/cfg/" + inst.ID }

type call struct {
	config, operation, input string
}

func connect(t *testing.T, reply func(call) (json.RawMessage, error)) (*mcp.ClientSession, *fakeInstances, *[]call) {
	t.Helper()
	fake := &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}}
	var calls []call
	server := &Server{Instances: fake, Call: func(_ context.Context, config, op string, input json.RawMessage) (json.RawMessage, error) {
		c := call{config, op, string(input)}
		calls = append(calls, c)
		return reply(c)
	}}
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session, fake, &calls
}

func run(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, error) {
	t.Helper()
	return s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
}

func firstText(t *testing.T, r *mcp.CallToolResult) string {
	t.Helper()
	if len(r.Content) == 0 {
		t.Fatal("no content")
	}
	tc, ok := r.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T", r.Content[0])
	}
	return tc.Text
}

func TestToolsAreListed(t *testing.T) {
	s, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	got := map[string]bool{}
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[tool.Name] = true
	}
	for _, name := range []string{
		"instance_list", "instance_create", "instance_start", "instance_stop", "instance_restart", "instance_reinitialize", "instance_open",
		"instance_focus", "instance_topmost", "instance_close_window", "instance_clone", "instance_rename", "instance_delete",
		"cage_operations", "cage_call", "cage_request", "guest_exec",
		"browser_tabs", "browser_open", "browser_navigate", "browser_snapshot", "browser_screenshot", "browser_click", "browser_type", "browser_key", "browser_scroll",
		"terminal_create", "terminal_write", "terminal_read", "terminal_close",
		"app_list", "app_status", "app_open", "app_stop", "app_install", "app_update", "app_remove", "app_resize",
		"claude_desktop_status", "claude_desktop_action", "desktop_instance_list", "desktop_instance_open",
		"vault_list", "vault_change", "vault_browser", "account_status", "account_create", "account_unlock", "account_action",
		"mobile_list", "mobile_pair", "mobile_remove", "claude_accounts_list", "claude_accounts_change",
		"client_context", "client_hosts", "client_action", "native_submit", "desktop_screenshot", "desktop_input",
		"mail_accounts", "mail_search", "mail_read",
		"instance_set_proxy", "claude_desktop_resize", "desktop_instance_stop", "desktop_instance_resize",
		"desktop_instance_create", "desktop_instance_delete",
	} {
		if !got[name] {
			t.Errorf("tool %s missing", name)
		}
	}
}

func TestDesktopInstanceCreateDoesNotNeedAnExistingDesktopID(t *testing.T) {
	s, _, calls := connect(t, func(call) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	r, err := run(t, s, "desktop_instance_create", map[string]any{
		"instance": "work", "account_id": "account-one", "label": "work desktop",
	})
	if err != nil || r.IsError {
		t.Fatalf("desktop_instance_create was rejected before its handler: %v %+v", err, r)
	}
	if len(*calls) != 1 || (*calls)[0].operation != "desktop-instances.create" {
		t.Fatalf("calls=%+v", *calls)
	}
}

func TestDeleteNeedsTheExactName(t *testing.T) {
	s, fake, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	r, err := run(t, s, "instance_delete", map[string]any{"instance": "work", "confirm_name": "wrong"})
	if err == nil && !r.IsError {
		t.Fatal("delete accepted a wrong name")
	}
	if len(fake.deleted) != 0 {
		t.Fatal("deleted anyway")
	}
	r, err = run(t, s, "instance_delete", map[string]any{"instance": "ab12", "confirm_name": "work"})
	if err != nil || r.IsError {
		// "ab12" is not a selector the fake knows; use the id.
		r, err = run(t, s, "instance_delete", map[string]any{"instance": "ab12cd", "confirm_name": "work"})
	}
	if err != nil || r.IsError || len(fake.deleted) != 1 || fake.deleted[0] != "ab12cd" {
		t.Fatalf("delete: %v %+v %v", err, r, fake.deleted)
	}
}

func TestReinitializeKeepsTheSelectedInstance(t *testing.T) {
	s, fake, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	r, err := run(t, s, "instance_reinitialize", map[string]any{"instance": "ab12cd"})
	if err != nil || r.IsError {
		t.Fatalf("instance_reinitialize: %v %+v", err, r)
	}
	if len(fake.started) != 1 || fake.started[0] != "reinitialize:ab12cd" {
		t.Fatalf("reinitialize calls: %v", fake.started)
	}
}

func TestBrowserToolsRunOnTheNamedInstance(t *testing.T) {
	s, _, calls := connect(t, func(c call) (json.RawMessage, error) { return json.RawMessage(`{"ok":true}`), nil })
	if _, err := run(t, s, "browser_click", map[string]any{"instance": "work", "x": 12, "y": 34, "double": true}); err != nil {
		t.Fatal(err)
	}
	if r, err := run(t, s, "browser_navigate", map[string]any{"url": "https://example.com"}); err == nil && !r.IsError {
		t.Fatal("a call without an instance ran: there is no default instance")
	}
	if _, err := run(t, s, "browser_navigate", map[string]any{"instance": "ab12cd", "url": "https://example.com"}); err != nil {
		t.Fatal(err)
	}
	c := *calls
	if len(c) != 2 || c[0].config != "/cfg/ab12cd" || c[0].operation != "browser.automate" {
		t.Fatalf("calls = %+v", c)
	}
	var body map[string]any
	json.Unmarshal([]byte(c[0].input), &body)
	if body["op"] != "click" || body["x"] != float64(12) || body["clickCount"] != float64(2) {
		t.Fatalf("body = %v", body)
	}
	if c[1].config != "/cfg/ab12cd" || c[1].operation != "browser.navigate" || !strings.Contains(c[1].input, "example.com") {
		t.Fatalf("navigate = %+v", c[1])
	}
}

func TestScreenshotIsReturnedAsAnImage(t *testing.T) {
	raw := []byte{0xff, 0xd8, 1, 2, 3}
	s, _, _ := connect(t, func(call) (json.RawMessage, error) {
		return json.Marshal(map[string]string{"mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString(raw)})
	})
	r, err := run(t, s, "browser_screenshot", map[string]any{"instance": "work"})
	if err != nil || r.IsError {
		t.Fatal(err, r)
	}
	image, ok := r.Content[0].(*mcp.ImageContent)
	if !ok || image.MIMEType != "image/jpeg" || string(image.Data) != string(raw) {
		t.Fatalf("content = %#v", r.Content[0])
	}
}

func TestSensitiveNamedOperationsAreAvailable(t *testing.T) {
	s, _, calls := connect(t, func(call) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	for _, name := range []string{"vault.get", "vault.change", "account.unlock", "browser.cookies", "mobile.pair", "claude-accounts.get"} {
		r, err := run(t, s, "cage_call", map[string]any{"instance": "work", "operation": name})
		if err != nil || r.IsError {
			t.Errorf("%s was refused: %v %+v", name, err, r)
		}
	}
	if len(*calls) != 6 {
		t.Fatalf("controller calls = %+v", *calls)
	}
}

func TestOperationListIncludesSensitiveAndManagementOperations(t *testing.T) {
	s, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	r, err := run(t, s, "cage_operations", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := firstText(t, r)
	if !strings.Contains(text, `"status"`) || !strings.Contains(text, "browser.automate") {
		t.Fatal("expected operations missing")
	}
	for _, visible := range []string{`"vault.`, `"account.`, `"browser.cookies"`, `"native.`, `"guest.exec"`, `"desktop-apps.start"`, `"terminals.close"`} {
		if !strings.Contains(text, visible) {
			t.Errorf("%s is missing", visible)
		}
	}
}

func TestControllerErrorsReachTheClient(t *testing.T) {
	s, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, errors.New("not running") })
	r, err := run(t, s, "browser_snapshot", map[string]any{"instance": "work"})
	if err == nil && !r.IsError {
		t.Fatal("error was swallowed")
	}
}

func connectServer(t *testing.T, server *Server) *mcp.ClientSession {
	t.Helper()
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestDesktopOperationsUseTheDesktopTarget(t *testing.T) {
	fake := &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}}
	var mu sync.Mutex
	var calls []struct {
		target workbench.AgentTarget
		op     string
	}
	server := &Server{
		Instances: fake,
		TargetCall: func(_ context.Context, _ string, target workbench.AgentTarget, op string, _ json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			calls = append(calls, struct {
				target workbench.AgentTarget
				op     string
			}{target, op})
			mu.Unlock()
			if op == "client.context" {
				return json.RawMessage(`{"connection_id":"local"}`), nil
			}
			return json.RawMessage(`{"id":"native1","status":"pending"}`), nil
		},
	}
	s := connectServer(t, server)
	if r, err := run(t, s, "instance_focus", map[string]any{"instance": "work", "wait_seconds": 0}); err != nil || r.IsError {
		t.Fatalf("focus: %v %+v", err, r)
	}
	if r, err := run(t, s, "cage_call", map[string]any{"instance": "work", "operation": "native.submit", "input": map[string]any{"request": map[string]any{"action": "quitNow"}, "connection_id": "local"}}); err != nil || r.IsError {
		t.Fatalf("cage_call native: %v %+v %s", err, r, firstText(t, r))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("calls = %+v", calls)
	}
	for _, call := range calls {
		if call.target.Scope != "desktop" {
			t.Fatalf("%s used %+v", call.op, call.target)
		}
	}
	if calls[0].op != "client.context" || calls[1].op != "native.submit" || calls[2].op != "native.submit" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestCageRequestUsesValidatedRawRequestAndSensitiveConfirmation(t *testing.T) {
	fake := &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}}
	var paths []string
	server := &Server{
		Instances: fake,
		Call: func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		},
		Request: func(_ context.Context, _ string, _ workbench.AgentTarget, method, path string, input io.Reader, contentType, output string) (workbench.AgentResponse, error) {
			body, _ := io.ReadAll(input)
			if method == "" || contentType == "" && len(body) > 0 {
				t.Fatalf("method/content type = %q/%q", method, contentType)
			}
			paths = append(paths, path)
			return workbench.AgentResponse{HTTPStatus: 200, ContentType: "application/json", Data: json.RawMessage(`{"ok":true}`)}, nil
		},
	}
	s := connectServer(t, server)
	if r, err := run(t, s, "cage_request", map[string]any{"instance": "work", "method": "GET", "path": "/api/vault"}); err == nil && !r.IsError {
		t.Fatal("sensitive request ran without confirm_path")
	}
	if len(paths) != 0 {
		t.Fatalf("sensitive request reached controller: %v", paths)
	}
	r, err := run(t, s, "cage_request", map[string]any{
		"instance": "work", "method": "POST", "path": "/api/vault",
		"body": map[string]any{"action": "reveal", "id": "entry"}, "confirm_path": "/api/vault",
	})
	if err != nil || r.IsError {
		t.Fatalf("confirmed request: %v %+v %s", err, r, firstText(t, r))
	}
	if len(paths) != 1 || paths[0] != "/api/vault" {
		t.Fatalf("paths = %v", paths)
	}
	if r, err = run(t, s, "cage_request", map[string]any{"instance": "work", "method": "GET", "path": "/api/../secret"}); err == nil && !r.IsError {
		t.Fatal("traversal path was accepted")
	}
}

func TestManagementToolsCallProductionNamedOperations(t *testing.T) {
	s, _, calls := connect(t, func(c call) (json.RawMessage, error) {
		switch c.operation {
		case "terminals.create":
			return json.RawMessage(`{"id":"0011223344556677"}`), nil
		default:
			return json.RawMessage(`{"ok":true}`), nil
		}
	})
	for _, tc := range []struct {
		tool string
		args map[string]any
		op   string
	}{
		{"guest_exec", map[string]any{"instance": "work", "command": "dpkg -l", "timeout_seconds": 5, "max_output_bytes": 1024}, "guest.exec"},
		{"app_open", map[string]any{"instance": "work", "plugin": "workshop", "app": "draw"}, "desktop-apps.start"},
		{"app_resize", map[string]any{"instance": "work", "plugin": "workshop", "app": "draw", "width": 1200, "height": 800}, "desktop-apps.resize"},
		{"claude_desktop_action", map[string]any{"instance": "work", "action": "start"}, "claude-desktop.start"},
		{"vault_list", map[string]any{"instance": "work"}, "vault.get"},
		{"mobile_list", map[string]any{"instance": "work"}, "mobile.get"},
	} {
		if r, err := run(t, s, tc.tool, tc.args); err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", tc.tool, err, r)
		}
		found := false
		for _, call := range *calls {
			if call.operation == tc.op {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s did not call %s: %+v", tc.tool, tc.op, *calls)
		}
	}
}

func TestStdoutStaysCleanWhileToolsRun(t *testing.T) {
	old := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = write
	t.Cleanup(func() { os.Stdout = old; read.Close(); write.Close() })
	s, _, _ := connect(t, func(call) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	})
	if r, err := run(t, s, "account_status", map[string]any{"instance": "work"}); err != nil || r.IsError {
		t.Fatalf("account_status: %v %+v", err, r)
	}
	_ = write.Close()
	data, _ := io.ReadAll(read)
	if len(data) != 0 {
		t.Fatalf("stdout polluted: %q", data)
	}
}
