package cagemcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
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
	for _, name := range []string{"instance_list", "instance_create", "instance_start", "instance_stop", "instance_clone", "instance_rename", "instance_delete",
		"cage_operations", "cage_call", "browser_tabs", "browser_open", "browser_navigate", "browser_snapshot", "browser_screenshot", "browser_click", "browser_type", "browser_key", "browser_scroll"} {
		if !got[name] {
			t.Errorf("tool %s missing", name)
		}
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

func TestSensitiveOperationsAreRefused(t *testing.T) {
	s, _, calls := connect(t, func(call) (json.RawMessage, error) { return json.RawMessage(`{}`), nil })
	for _, name := range []string{"vault.get", "vault.change", "account.unlock", "browser.cookies", "mobile.pair", "native.submit", "client.hosts", "claude-accounts.get"} {
		r, err := run(t, s, "cage_call", map[string]any{"instance": "work", "operation": name})
		if err == nil && !r.IsError {
			t.Errorf("%s was run", name)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("controller was called: %+v", *calls)
	}
	r, err := run(t, s, "cage_call", map[string]any{"instance": "work", "operation": "status"})
	if err != nil || r.IsError || len(*calls) != 1 {
		t.Fatalf("status: %v %+v", err, r)
	}
}

func TestOperationListHidesSensitiveOnes(t *testing.T) {
	s, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	r, err := run(t, s, "cage_operations", nil)
	if err != nil {
		t.Fatal(err)
	}
	text := firstText(t, r)
	if !strings.Contains(text, `"status"`) || !strings.Contains(text, "browser.automate") {
		t.Fatal("expected operations missing")
	}
	for _, hidden := range []string{`"vault.`, `"account.`, `"browser.cookies"`, `"native.`} {
		if strings.Contains(text, hidden) {
			t.Errorf("%s is listed", hidden)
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
