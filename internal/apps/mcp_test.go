package apps

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type echoInput struct {
	Text string `json:"text"`
}

func fakeMCP(t *testing.T) (MCPConnector, *int) {
	t.Helper()
	sessions := 0
	return func(ctx context.Context) (MCPClient, error) {
		sessions++
		server := mcp.NewServer(&mcp.Implementation{Name: "fake-cage", Version: "1"}, nil)
		destructive := true
		mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "echo", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(_ context.Context, _ *mcp.CallToolRequest, in echoInput) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"echo":"` + in.Text + `"}`}, &mcp.ImageContent{Data: []byte{1, 2, 3}, MIMEType: "image/png"}}}, nil, nil
			})
		mcp.AddTool(server, &mcp.Tool{Name: "refuse", Description: "always refuses", Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive}},
			func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return nil, nil, errorString("confirm_name must equal the instance name")
			})
		a, b := mcp.NewInMemoryTransports()
		go server.Run(ctx, a)
		return ConnectMCP(ctx, b)
	}, &sessions
}

type errorString string

func (e errorString) Error() string { return string(e) }

func TestAppsDriveCageThroughMCP(t *testing.T) {
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => {
  const tools = await cage.mcp.tools();
  const echo = await cage.mcp.call("echo", { text: "hi" });
  const refused = await cage.mcp.call("refuse", {});
  let unknown = "";
  try { const r = await cage.mcp.call("nope", {}); unknown = r.is_error ? "is_error" : "ok"; } catch (e) { unknown = "threw"; }
  return {
    tools: tools.map(t => t.name + (t.read_only ? ":ro" : "") + (t.destructive ? ":d" : "")).sort(),
    echo: echo.json().echo, images: echo.images.length, mime: echo.images[0].mime,
    refused: refused.is_error, message: refused.text, unknown,
  };
});`
	e, _, _ := newTestEngine(t, appFiles(strings.Replace(manifest("", "", 60), `"browser.control"`, `"browser.control", "mcp"`, 1), script))
	connect, sessions := fakeMCP(t)
	e.MCP = connect
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", r.State, r.Error, r.Stack)
	}
	var res struct {
		Tools   []string `json:"tools"`
		Echo    string   `json:"echo"`
		Images  int      `json:"images"`
		Mime    string   `json:"mime"`
		Refused bool     `json:"refused"`
		Message string   `json:"message"`
		Unknown string   `json:"unknown"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Tools, ",") != "echo:ro,refuse:d" || res.Echo != "hi" || res.Images != 1 || res.Mime != "image/png" {
		t.Fatalf("result %s", r.Result)
	}
	if !res.Refused || !strings.Contains(res.Message, "confirm_name") || res.Unknown == "ok" {
		t.Fatalf("errors not reported: %s", r.Result)
	}
	if *sessions != 1 {
		t.Fatalf("one run opened %d MCP sessions", *sessions)
	}
}

func TestMCPNeedsItsPermission(t *testing.T) {
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => { try { await cage.mcp.tools(); return "allowed"; } catch (e) { return e.message; } });`
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), script))
	connect, sessions := fakeMCP(t)
	e.MCP = connect
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded || !strings.Contains(string(r.Result), "mcp") || *sessions != 0 {
		t.Fatalf("run %s %s, sessions %d", r.State, r.Result, *sessions)
	}
}

func TestCatalogFolderMayBeNamedForPeople(t *testing.T) {
	cat := fstest.MapFS{
		"测试应用/app.json":    {Data: []byte(manifest("", "", 60))},
		"测试应用/src/main.ts": {Data: []byte("export default () => 1")},
	}
	e, _, _ := newTestEngine(t, cat)
	list, err := e.CatalogList()
	if err != nil || len(list) != 1 || list[0].Name != "demo" {
		t.Fatalf("catalog %+v %v", list, err)
	}
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
}

func TestWindowSizeIsChecked(t *testing.T) {
	good := strings.Replace(manifest("", "", 60), `"timeout_seconds": 60`, `"timeout_seconds": 60, "window": {"width": 560, "height": 780}`, 1)
	if _, err := ParseManifest([]byte(good)); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(good, `"width": 560`, `"width": 50`, 1)
	if _, err := ParseManifest([]byte(bad)); err == nil {
		t.Fatal("tiny window accepted")
	}
}
