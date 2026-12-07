package apps

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type fakeInstances struct {
	mu      sync.Mutex
	list    []instances.Info
	started []string
}

func (f *fakeInstances) List(context.Context) ([]instances.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]instances.Info(nil), f.list...), nil
}

func (f *fakeInstances) Resolve(sel string) (instances.Instance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, i := range f.list {
		if i.ID == sel || i.Name == sel {
			return i.Instance, nil
		}
	}
	return instances.Instance{}, errors.New("没有这个实例")
}

func (f *fakeInstances) Start(_ context.Context, sel string, out, _ io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.list {
		if f.list[i].ID == sel {
			f.list[i].State = instances.State{Service: true, VM: true}
			f.started = append(f.started, sel)
		}
	}
	io.WriteString(out, "ready")
	return nil
}

func (f *fakeInstances) Stop(context.Context, string, io.Writer, io.Writer) error { return nil }
func (f *fakeInstances) ConfigPath(inst instances.Instance) string                { return "/cfg/" + inst.ID }

// fakeAgent plays a browser: one page with a "推荐" button.
type fakeAgent struct {
	mu    sync.Mutex
	calls []string
	delay time.Duration
}

func (a *fakeAgent) call(ctx context.Context, config, op string, input json.RawMessage) (json.RawMessage, error) {
	a.mu.Lock()
	a.calls = append(a.calls, strings.TrimPrefix(config, "/cfg/")+" "+op+" "+string(input))
	a.mu.Unlock()
	if a.delay > 0 {
		select {
		case <-time.After(a.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch op {
	case "browser.new":
		return json.RawMessage(`{"id":"tab-` + strings.TrimPrefix(config, "/cfg/") + `"}`), nil
	case "browser.tabs":
		return json.RawMessage(`{"active":"tab-1","tabs":[]}`), nil
	case "browser.automate":
		var in struct {
			Op string `json:"op"`
		}
		_ = json.Unmarshal(input, &in)
		switch in.Op {
		case "snapshot":
			return json.RawMessage(`{"url":"https://www.douyin.com/","title":"抖音-记录美好生活","text":"抖音 推荐 精选","elements":[{"index":0,"tag":"a","label":"精选","x":10,"y":20},{"index":1,"tag":"a","label":"推荐","x":30,"y":40}]}`), nil
		case "screenshot":
			return json.RawMessage(`{"mime":"image/jpeg","data":"/9j/2wBD"}`), nil
		}
		return json.RawMessage(`{"ok":true}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (a *fakeAgent) seen() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...)
}

func info(id, name string, running bool) instances.Info {
	return instances.Info{Instance: instances.Instance{ID: id, Name: name, Proxy: "p1"}, State: instances.State{Service: running, VM: running}}
}

func newTestEngine(t *testing.T, catalog fstest.MapFS) (*Engine, *fakeInstances, *fakeAgent) {
	t.Helper()
	inst := &fakeInstances{list: []instances.Info{info("aa11", "one", true), info("bb22", "two", true), info("cc33", "three", false)}}
	agent := &fakeAgent{}
	e := New(context.Background(), t.TempDir(), inst, agent.call, InProcessLauncher)
	e.Catalog = catalog
	return e, inst, agent
}

func appFiles(manifest, script string) fstest.MapFS {
	return fstest.MapFS{
		"demo/app.json":    {Data: []byte(manifest)},
		"demo/src/main.ts": {Data: []byte(script)},
		"demo/src/util.ts": {Data: []byte(`export const greet = (n: string) => "hi " + n;`)},
	}
}

const demoManifest = `{
  "name": "demo", "version": "1.0.0", "description": "test app",
  "permissions": ["instances.read", "browser.control"%s],
  %s
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts", "timeout_seconds": %d,
      "inputs": [{ "id": "targets", "title": "Targets", "type": "instances", "default": "running" },
                 { "id": "n", "title": "N", "type": "integer", "default": 2, "minimum": 1, "maximum": 5 }] }],
    "settings": [{ "id": "region", "title": "Region", "type": "string" }, { "id": "token", "title": "Token", "type": "secret" }]
  }
}`

func manifest(extraPerms, network string, timeout int) string {
	return strings.Replace(strings.Replace(strings.Replace(demoManifest, "%s", extraPerms, 1), "%s", network, 1), "%d", itoa(timeout), 1)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func installAndGrant(t *testing.T, e *Engine) {
	t.Helper()
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
}

func runToEnd(t *testing.T, e *Engine, inputs map[string]any) Run {
	t.Helper()
	r, err := e.StartRun("demo", "go", inputs)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	return done
}

func TestAppRunsAgainstInstancesBrowsersAndRecordsEverything(t *testing.T) {
	script := `
import { app } from "cage:app";
import { greet } from "./util";
export default app(async ({ inputs, cage, log }) => {
  const list = await cage.instances.select(inputs.targets);
  log.info(greet("cage"), list.length);
  await cage.store.set("count", 41);
  const results = await cage.parallel(list, inputs.n, async inst => {
    const tab = await cage.step(inst.name + " open", () => cage.browser(inst).open("https://www.douyin.com/"));
    await tab.waitFor({ text: "推荐", timeout: 2000 });
    const hit = await tab.click("推荐");
    await cage.sleep(10);
    await cage.artifact(inst.name + ".jpg", await tab.screenshot());
    if (inst.name === "two") throw new Error("boom on two");
    return hit.label;
  });
  const count = (await cage.store.get("count")) + 1;
  return { count, region: await cage.settings.get("region"), results: results.map(r => r.ok ? r.value : r.error) };
});`
	e, _, agent := newTestEngine(t, appFiles(manifest("", "", 60), script))
	installAndGrant(t, e)
	if _, err := e.SaveSettings("demo", map[string]string{"region": "cn", "token": "sekret-token"}, nil); err != nil {
		t.Fatal(err)
	}
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", r.State, r.Error, r.Stack)
	}
	var res struct {
		Count   int      `json:"count"`
		Region  string   `json:"region"`
		Results []string `json:"results"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Count != 42 || res.Region != "cn" || strings.Join(res.Results, "|") != "推荐|boom on two" {
		t.Fatalf("result %s", r.Result)
	}
	if len(r.Artifacts) != 2 || len(r.Steps) != 2 || r.Steps[0].State != StateSucceeded {
		t.Fatalf("artifacts %+v steps %+v", r.Artifacts, r.Steps)
	}
	clicked := false
	for _, c := range agent.seen() {
		if strings.Contains(c, `"op":"click"`) && strings.Contains(c, `"x":30`) && strings.Contains(c, `"y":40`) {
			clicked = true
		}
		if strings.HasPrefix(c, "cc33 ") {
			t.Fatalf("touched a stopped instance: %s", c)
		}
	}
	if !clicked {
		t.Fatalf("click by text did not click the element: %v", agent.seen())
	}
	d, err := e.Get(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for _, l := range d.LogLines {
		text = append(text, l.Level+":"+l.Text)
	}
	joined := strings.Join(text, "\n")
	if !strings.Contains(joined, "info:hi cage 2") || !strings.Contains(joined, "error:two: boom on two") {
		t.Fatalf("logs:\n%s", joined)
	}
	if p, mime, err := e.ArtifactPath(r.ID, "one.jpg"); err != nil || mime != "image/jpeg" {
		t.Fatalf("artifact %s %s %v", p, mime, err)
	}
	if len(e.Busy()) != 0 {
		t.Fatalf("instance locks left: %v", e.Busy())
	}
}

func TestUndeclaredPermissionsAndSecretsAreRefused(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const errors = [];
  for (const f of [
    () => cage.ai.chat({ messages: [{ role: "user", content: "x" }] }),
    () => cage.http.fetch("https://api.example.com/"),
    () => cage.instances.start("cc33"),
    () => cage.settings.get("token"),
  ]) {
    try { await f(); errors.push("allowed"); } catch (e) { errors.push(e.message); }
  }
  return errors;
});`
	e, inst, _ := newTestEngine(t, appFiles(manifest("", "", 60), script))
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s", r.State, r.Error)
	}
	var errs []string
	_ = json.Unmarshal(r.Result, &errs)
	if len(errs) != 4 || !strings.Contains(errs[0], "ai") || !strings.Contains(errs[1], "network") ||
		!strings.Contains(errs[2], "instances.manage") || !strings.Contains(errs[3], "{{secret:token}}") {
		t.Fatalf("errors %q", errs)
	}
	if len(inst.started) != 0 {
		t.Fatal("started an instance without permission")
	}
}

func TestRunNeedsGrantAndUpdatesAskingMoreLoseIt(t *testing.T) {
	cat := appFiles(manifest("", "", 60), `export default async () => 1;`)
	e, _, _ := newTestEngine(t, cat)
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartRun("demo", "go", nil); err == nil || !strings.Contains(err.Error(), "权限") {
		t.Fatalf("ran without a grant: %v", err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	if r := runToEnd(t, e, nil); r.State != StateSucceeded || string(r.Result) != "1" {
		t.Fatalf("run %+v", r)
	}
	cat["demo/app.json"] = &fstest.MapFile{Data: []byte(manifest(`, "network"`, `"network": ["api.example.com"],`, 60))}
	v, err := e.InstallCatalog("demo")
	if err != nil {
		t.Fatal(err)
	}
	if v.Granted || v.Enabled {
		t.Fatalf("update asking for more kept its grant: %+v", v)
	}
	if _, err := e.StartRun("demo", "go", map[string]any{"n": 9}); err == nil {
		t.Fatal("ran an update without a new grant")
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartRun("demo", "go", map[string]any{"n": 9}); err == nil || !strings.Contains(err.Error(), "范围") {
		t.Fatalf("input outside its range accepted: %v", err)
	}
	if _, err := e.StartRun("demo", "go", map[string]any{"nope": 1}); err == nil {
		t.Fatal("unknown input accepted")
	}
}

func TestCancelTimeoutAndBusyLoopsEndTheRun(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		timeout    int
		cancel     bool
		state      string
	}{
		{"cancel-await", `while (true) await cage.sleep(20);`, 60, true, StateCanceled},
		{"cancel-busy", `while (true) {}`, 60, true, StateCanceled},
		{"timeout", `await cage.sleep(60000);`, 1, false, StateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := `import { app } from "cage:app"; export default app(async ({ cage }) => { ` + tc.body + ` });`
			e, _, _ := newTestEngine(t, appFiles(manifest("", "", tc.timeout), script))
			installAndGrant(t, e)
			r, err := e.StartRun("demo", "go", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.cancel {
				time.Sleep(200 * time.Millisecond)
				if err := e.Cancel(r.ID); err != nil {
					t.Fatal(err)
				}
			}
			ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			defer stop()
			done, err := e.Wait(ctx, r.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if done.State != tc.state {
				t.Fatalf("state %s (%s), want %s", done.State, done.Error, tc.state)
			}
		})
	}
}

func TestScriptErrorsPointAtTheSource(t *testing.T) {
	script := "import { app } from \"cage:app\";\n\nexport default app(async () => {\n  const x: any = null;\n  return x.missing.field;\n});\n"
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), script))
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateFailed || !strings.Contains(r.Stack, "main.ts:5") {
		t.Fatalf("state %s error %q stack %q", r.State, r.Error, r.Stack)
	}
}

func TestInstanceIsControlledByOneRunAtATime(t *testing.T) {
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => { const t = await cage.browser("aa11").open(""); await cage.sleep(800); return t.id; });`
	e, _, agent := newTestEngine(t, appFiles(manifest("", "", 60), script))
	agent.delay = 50 * time.Millisecond
	installAndGrant(t, e)
	first, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	second := runToEnd(t, e, nil)
	if second.State != StateFailed || !strings.Contains(second.Error, "另一个运行") {
		t.Fatalf("second run %s: %s", second.State, second.Error)
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if r, _ := e.Wait(ctx, first.ID, nil); r.State != StateSucceeded {
		t.Fatalf("first run %s: %s", r.State, r.Error)
	}
}

func TestFetchUsesDeclaredHostsAndSecretHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sekret-token" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"echo":"`+r.URL.Path+`"}`)
	}))
	defer srv.Close()
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => {
  const r = await cage.http.fetch("http://api.example.com/hello", { headers: { Authorization: "Bearer {{secret:token}}" } });
  let other = "";
  try { await cage.http.fetch("https://evil.example.org/"); } catch (e) { other = e.message; }
  console.log("token is {{secret:token}}");
  return { status: r.status, echo: r.json().echo, other };
});`
	e, _, _ := newTestEngine(t, appFiles(manifest(`, "network"`, `"network": ["api.example.com"],`, 60), script))
	addr := srv.Listener.Addr().String()
	e.HTTP = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}
	installAndGrant(t, e)
	if _, err := e.SaveSettings("demo", map[string]string{"token": "sekret-token"}, nil); err != nil {
		t.Fatal(err)
	}
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s", r.State, r.Error)
	}
	var res struct {
		Status int    `json:"status"`
		Echo   string `json:"echo"`
		Other  string `json:"other"`
	}
	_ = json.Unmarshal(r.Result, &res)
	if res.Status != 200 || res.Echo != "/hello" || !strings.Contains(res.Other, "evil.example.org") {
		t.Fatalf("result %s", r.Result)
	}
	view, _ := e.App("demo")
	for _, s := range view.Settings {
		if s.ID == "token" && (s.Value != "" || !s.Set) {
			t.Fatalf("secret setting view %+v", s)
		}
	}
}

func TestPublicOnlyRefusesLocalAddresses(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "10.0.0.1:443", "192.168.1.2:80", "169.254.169.254:80", "[::1]:80", "100.100.1.1:80"} {
		if publicOnly("tcp", addr, nil) == nil {
			t.Errorf("%s allowed", addr)
		}
	}
	if err := publicOnly("tcp", "203.0.113.9:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}
}

func TestAIChatUsesTheConfiguredProviderAndHidesItsKey(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-test-123456" {
			http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"model":"deepseek-chat","choices":[{"message":{"content":"{\"playing\":true}"},"finish_reason":"stop"}],"usage":{"total_tokens":12}}`)
	}))
	defer srv.Close()
	script := `import { app } from "cage:app";
export default app(async ({ cage, log }) => {
  const r = await cage.ai.chat({ json: true, messages: [{ role: "user", content: "hi" }] });
  log.info("key sk-test-123456 should be hidden");
  return r.json;
});`
	e, _, _ := newTestEngine(t, appFiles(manifest(`, "ai"`, "", 60), script))
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateFailed || !strings.Contains(r.Error, "API Key") {
		t.Fatalf("ran without a key: %s %s", r.State, r.Error)
	}
	if _, err := e.SaveProvider(Provider{ID: "deepseek", Name: "DeepSeek", BaseURL: srv.URL, Model: "deepseek-chat", APIKey: "sk-test-123456"}); err != nil {
		t.Fatal(err)
	}
	views, _ := e.Providers()
	if len(views) != 1 || !views[0].HasKey {
		t.Fatalf("providers %+v", views)
	}
	if data, _ := json.Marshal(views); strings.Contains(string(data), "sk-test") {
		t.Fatal("provider view carries the key")
	}
	r = runToEnd(t, e, nil)
	if r.State != StateSucceeded || string(r.Result) != `{"playing":true}` {
		t.Fatalf("run %s %s %s", r.State, r.Error, r.Result)
	}
	if got["response_format"] == nil || got["model"] != "deepseek-chat" {
		t.Fatalf("request %v", got)
	}
	d, _ := e.Get(r.ID, 0)
	for _, l := range d.LogLines {
		if strings.Contains(l.Text, "sk-test-123456") {
			t.Fatalf("key leaked into the log: %s", l.Text)
		}
	}
}

func TestZipInstallRefusesEscapesAndAcceptsATopFolder(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	pack := func(files map[string]string) io.Reader {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, body := range files {
			w, _ := zw.Create(name)
			io.WriteString(w, body)
		}
		zw.Close()
		return &buf
	}
	m := manifest("", "", 60)
	if _, err := e.InstallZip(pack(map[string]string{"app.json": m, "src/main.ts": "export default () => 1", "../evil.txt": "x"})); err == nil {
		t.Fatal("accepted a path outside the app")
	}
	for _, escape := range []string{"C:/evil.txt", "//server/share/evil.txt", "src/a:b.ts"} {
		if _, err := e.InstallZip(pack(map[string]string{"app.json": m, "src/main.ts": "export default () => 1", escape: "x"})); err == nil {
			t.Fatalf("accepted an absolute package path: %s", escape)
		}
	}
	if _, err := e.InstallZip(pack(map[string]string{
		"app.json": m, "src/main.ts": "export default () => 1", "src/MAIN.ts": "export default () => 2",
	})); err == nil || !strings.Contains(err.Error(), "大小写") {
		t.Fatalf("accepted case-colliding files: %v", err)
	}
	if _, err := e.InstallZip(pack(map[string]string{
		"app.json": m, "src/main.ts": "export default () => 1", "CON.txt": "x",
	})); err == nil || !strings.Contains(err.Error(), "路径无效") {
		t.Fatalf("accepted a Windows device name: %v", err)
	}
	// Include the manifest and script so the symlink entry, rather than a
	// missing required file, is what rejects the package.
	var symlinkPackage bytes.Buffer
	zw := zip.NewWriter(&symlinkPackage)
	for name, body := range map[string]string{"app.json": m, "src/main.ts": "export default () => 1"} {
		w, _ := zw.Create(name)
		io.WriteString(w, body)
	}
	header := &zip.FileHeader{Name: "src/link.ts"}
	header.SetMode(fs.ModeSymlink | 0o777)
	w, _ := zw.CreateHeader(header)
	io.WriteString(w, "../main.ts")
	zw.Close()
	if _, err := e.InstallZip(&symlinkPackage); err == nil {
		t.Fatal("accepted a symbolic link")
	}
	if _, err := e.InstallZip(pack(map[string]string{"app.json": m})); err == nil || !strings.Contains(err.Error(), "src/main.ts") {
		t.Fatalf("accepted a missing script: %v", err)
	}
	if _, err := e.InstallZip(pack(map[string]string{"app.json": m, "src/main.ts": "export default ( =>"})); err == nil || !strings.Contains(err.Error(), "编译") {
		t.Fatalf("accepted a broken script: %v", err)
	}
	v, err := e.InstallZip(pack(map[string]string{"demo/app.json": m, "demo/src/main.ts": "export default () => 1"}))
	if err != nil || v.Name != "demo" || v.Source != "file" {
		t.Fatalf("install %+v %v", v, err)
	}
	if err := e.Remove("demo"); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.List(); len(list) != 0 {
		t.Fatalf("still installed: %+v", list)
	}
}

func TestExportZipRoundTrip(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	m := strings.Replace(manifest("", "", 60), `"demo"`, `"roundtrip"`, 1)
	var src bytes.Buffer
	zw := zip.NewWriter(&src)
	for name, body := range map[string]string{
		"app.json":    m,
		"src/main.ts": "export default () => 42",
	} {
		w, _ := zw.Create(name)
		io.WriteString(w, body)
	}
	zw.Close()
	if _, err := e.InstallZip(&src); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	filename, err := e.ExportZip("roundtrip", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if filename != "roundtrip-1.0.0.zip" {
		t.Fatalf("unexpected filename %q", filename)
	}

	e2, _, _ := newTestEngine(t, fstest.MapFS{})
	v, err := e2.InstallZip(&buf)
	if err != nil || v.Name != "roundtrip" || v.Source != "file" {
		t.Fatalf("re-install from ExportZip failed: %+v %v", v, err)
	}
}

func TestCompileStaysInsideTheAppFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	os.MkdirAll(filepath.Join(dir, "src"), 0o700)
	os.WriteFile(filepath.Join(root, "outside.ts"), []byte("export const x = 1;"), 0o600)
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte(`import { x } from "../../outside"; export default () => x;`), 0o600)
	os.WriteFile(filepath.Join(dir, "src", "b.ts"), []byte(`import fs from "cage:fs"; export default () => fs;`), 0o600)
	if _, err := Compile(dir, "src/a.ts"); err == nil || !strings.Contains(err.Error(), "应用目录") {
		t.Fatalf("imported a file outside the app: %v", err)
	}
	if _, err := Compile(dir, "src/b.ts"); err == nil {
		t.Fatal("imported an unknown cage module")
	}
	if _, err := Compile(dir, "../outside.ts"); err == nil {
		t.Fatal("compiled a script outside the app")
	}
}

func TestManifestRules(t *testing.T) {
	good := manifest("", "", 60)
	if _, err := ParseManifest([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"unknown field":      strings.Replace(good, `"version"`, `"extra": 1, "version"`, 1),
		"unknown permission": strings.Replace(good, `"browser.control"`, `"vault"`, 1),
		"network without":    strings.Replace(good, `"contributes"`, `"network": ["a.example.com"], "contributes"`, 1),
		"bad name":           strings.Replace(good, `"demo"`, `"Demo App"`, 1),
		"reserved name":      strings.Replace(good, `"demo"`, `"con"`, 1),
		"script escape":      strings.Replace(good, `src/main.ts`, `../main.ts`, 1),
		"bad default":        strings.Replace(good, `"default": 2`, `"default": 9`, 1),
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestInterruptedRunsAreMarkedOnLoad(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	r := Run{ID: "20260101-000000-abc", App: "demo", State: StateRunning, Started: time.Now().UTC()}
	if err := writeJSONFile(e.dir("runs", r.ID, "run.json"), &r); err != nil {
		t.Fatal(err)
	}
	runs := e.Runs("")
	if len(runs) != 1 || runs[0].State != StateInterrupted {
		t.Fatalf("runs %+v", runs)
	}
}

func TestLogsAfterTheInMemoryLimitRemainReadable(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	id := "20260101-000000-live"
	if err := os.MkdirAll(e.dir("runs", id), 0o700); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(e.dir("runs", id, "log.jsonl"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	r := &Run{
		ID: id, App: "demo", State: StateRunning, Started: time.Now().UTC(),
		Steps: []Step{}, Artifacts: []Artifact{}, Instances: []string{}, logs: []LogEntry{}, logFile: logFile,
	}
	e.mu.Lock()
	e.load()
	e.runs[id] = r
	e.mu.Unlock()
	for i := 1; i <= maxLogsInMemory+100; i++ {
		e.log(r, "info", "line "+itoa(i))
	}
	_ = logFile.Close()

	d, err := e.Get(id, maxLogsInMemory)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.LogLines) != 100 || d.LogLines[0].Seq != maxLogsInMemory+1 || d.LogLines[99].Seq != maxLogsInMemory+100 {
		t.Fatalf("tail logs %+v", d.LogLines)
	}
	d, err = e.Get(id, maxLogsInMemory-5)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.LogLines) != 105 || d.LogLines[0].Seq != maxLogsInMemory-4 || d.LogLines[104].Seq != maxLogsInMemory+100 {
		t.Fatalf("bridged logs first=%+v last=%+v", d.LogLines[0], d.LogLines[len(d.LogLines)-1])
	}
}

func TestRunLogFileHasAByteLimit(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	if err := os.MkdirAll(e.dir("runs", "limited"), 0o700); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.OpenFile(e.dir("runs", "limited", "log.jsonl"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	r := &Run{ID: "limited", State: StateRunning, logs: []LogEntry{}, logFile: logFile, logBytes: maxLogBytes}
	e.log(r, "info", "this line must not be persisted")
	if !r.LogTruncated || r.Logs != 0 || len(r.logs) != 0 {
		t.Fatalf("log limit state: truncated=%v logs=%d memory=%d", r.LogTruncated, r.Logs, len(r.logs))
	}
}

func TestMalformedRunnerFramesFailTheRun(t *testing.T) {
	direct := newWire(strings.NewReader("{\"t\":\"call\",\"id\":1}\nnot-json\n"), io.Discard)
	if m, err := direct.read(); err != nil || m.T != "call" {
		t.Fatalf("first frame: %+v %v", m, err)
	}
	if _, err := direct.read(); err == nil || !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("malformed frame was accepted: %v", err)
	}

	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), `export default async () => 1;`))
	installAndGrant(t, e)
	e.Launch = func() (*Process, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		waited := make(chan error, 1)
		go func() {
			line, _ := bufio.NewReader(inR).ReadString('\n')
			if line == "" {
				waited <- errors.New("the Hub did not send a start frame")
				return
			}
			_, _ = io.WriteString(outW, "not-json\n")
			_ = outW.Close()
			waited <- nil
		}()
		return &Process{
			Stdin: inW, Stdout: outR,
			Wait: func() error { return <-waited },
			Kill: func() { _ = inW.Close(); _ = outR.Close() },
		}, nil
	}
	r, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateFailed || !strings.Contains(done.Error, "协议消息") {
		t.Fatalf("state %s error %q", done.State, done.Error)
	}
}

func TestRunnerExitCancelsInFlightCapabilityCalls(t *testing.T) {
	e, _, agent := newTestEngine(t, appFiles(manifest("", "", 60), `export default async () => 1;`))
	agent.delay = time.Minute
	installAndGrant(t, e)
	e.Launch = func() (*Process, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		waited := make(chan error, 1)
		go func() {
			line, _ := bufio.NewReader(inR).ReadString('\n')
			if line == "" {
				waited <- errors.New("the Hub did not send a start frame")
				return
			}
			_, _ = io.WriteString(outW, `{"t":"call","id":1,"method":"browser.snapshot","params":{"instance":"aa11"}}`+"\n")
			_ = outW.Close()
			waited <- nil
		}()
		return &Process{
			Stdin: inW, Stdout: outR,
			Wait: func() error { return <-waited },
			Kill: func() { _ = inW.Close(); _ = outR.Close() },
		}, nil
	}
	r, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateFailed || !strings.Contains(done.Error, "通信失败") {
		t.Fatalf("state %s error %q", done.State, done.Error)
	}
}

func TestStartingAppCannotBeReplacedOrRemoved(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), `export default async () => 1;`))
	installAndGrant(t, e)
	if err := e.reserveStart("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InstallCatalog("demo"); err == nil || !strings.Contains(err.Error(), "运行") {
		t.Fatalf("replaced an app while it was starting: %v", err)
	}
	if err := e.Remove("demo"); err == nil || !strings.Contains(err.Error(), "运行") {
		t.Fatalf("removed an app while it was starting: %v", err)
	}
	e.releaseStart("demo")
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatalf("app stayed blocked after the start reservation ended: %v", err)
	}
}

func TestRemovedSecretSettingIsNotAvailableAfterUpdate(t *testing.T) {
	const withSecret = `{
  "name": "demo", "version": "1.0.0", "description": "secret lifecycle",
  "permissions": ["network"], "network": ["api.example.com"],
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts", "timeout_seconds": 60 }],
    "settings": [{ "id": "token", "title": "Token", "type": "secret" }]
  }
}`
	const withoutSecret = `{
  "name": "demo", "version": "1.0.1", "description": "secret lifecycle",
  "permissions": ["network"], "network": ["api.example.com"],
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts", "timeout_seconds": 60 }]
  }
}`
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => {
  try {
    await cage.http.fetch("http://api.example.com/", { headers: { Authorization: "Bearer {{secret:token}}" } });
    return "allowed";
  } catch (e) {
    return e.message;
  }
});`
	catalog := fstest.MapFS{
		"demo/app.json":    {Data: []byte(withSecret)},
		"demo/src/main.ts": {Data: []byte(script)},
	}
	serverHits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		serverHits++
		io.WriteString(w, "ok")
	}))
	defer server.Close()
	e, _, _ := newTestEngine(t, catalog)
	e.HTTP = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}}
	installAndGrant(t, e)
	if _, err := e.SaveSettings("demo", map[string]string{"token": "old-secret-token"}, nil); err != nil {
		t.Fatal(err)
	}
	catalog["demo/app.json"] = &fstest.MapFile{Data: []byte(withoutSecret)}
	view, err := e.InstallCatalog("demo")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Granted || !view.Enabled {
		t.Fatalf("compatible update lost its grant: %+v", view)
	}
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s", r.State, r.Error)
	}
	var result string
	if err := json.Unmarshal(r.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result != "密钥设置“token”没有填写" || serverHits != 0 {
		t.Fatalf("removed secret was available: result %q, server hits %d", result, serverHits)
	}
}

func TestBuiltInCatalogAppsCompile(t *testing.T) {
	e := New(context.Background(), t.TempDir(), &fakeInstances{}, (&fakeAgent{}).call, InProcessLauncher)
	list, err := e.CatalogList()
	if err != nil || len(list) == 0 {
		t.Fatalf("catalog %+v %v", list, err)
	}
	for _, c := range list {
		if _, err := e.InstallCatalog(c.Name); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}

func TestDouyinAppRunsEndToEndOnFakeBrowsers(t *testing.T) {
	agent := &fakeAgent{}
	inst := &fakeInstances{list: []instances.Info{info("aa11", "one", true), info("bb22", "two", true)}}
	e := New(context.Background(), t.TempDir(), inst, agent.call, InProcessLauncher)
	if _, err := e.InstallCatalog("douyin-browse"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("douyin-browse"); err != nil {
		t.Fatal(err)
	}
	r, err := e.StartRun("douyin-browse", "", map[string]any{"seconds": 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded || !strings.Contains(string(done.Result), `"ok":2`) || len(done.Artifacts) != 2 {
		t.Fatalf("run %s %s %s %+v", done.State, done.Error, done.Result, done.Artifacts)
	}
	closed := 0
	for _, c := range agent.seen() {
		if strings.Contains(c, "browser.close") {
			closed++
		}
	}
	if closed != 2 {
		t.Fatalf("tabs closed %d: %v", closed, agent.seen())
	}
}
