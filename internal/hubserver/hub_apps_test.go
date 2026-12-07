package hubserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
)

func TestAppsAPIInstallsGrantsAndRunsFromTheOfflineCatalog(t *testing.T) {
	s, _ := testServer(t)
	called := 0
	s.Apps = apps.New(context.Background(), s.Root, s.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		called++
		return json.RawMessage(`{}`), nil
	}, apps.InProcessLauncher)
	if w := do(s, "GET", "/api/apps", "", false); w.Code != 401 {
		t.Fatalf("apps without a session: %d", w.Code)
	}
	w := do(s, "GET", "/api/apps", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"douyin-browse"`) {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps", `{"action":"install","name":"douyin-browse"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"granted":false`) {
		t.Fatalf("install %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps/run", `{"name":"douyin-browse","action":"browse","inputs":{}}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), "权限") {
		t.Fatalf("ran before the grant: %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps", `{"action":"grant","name":"douyin-browse"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"granted":true`) {
		t.Fatalf("grant %d %s", w.Code, w.Body)
	}
	w = do(s, "POST", "/api/apps/run", `{"name":"douyin-browse","action":"browse","inputs":{"seconds":1}}`, true)
	if w.Code != 200 {
		t.Fatalf("run %d %s", w.Code, w.Body)
	}
	var run apps.Run
	_ = json.Unmarshal(w.Body.Bytes(), &run)
	deadline := time.Now().Add(20 * time.Second)
	var detail apps.RunDetail
	for {
		w = do(s, "GET", "/api/apps/runs/"+run.ID+"?after=0", "", true)
		_ = json.Unmarshal(w.Body.Bytes(), &detail)
		if detail.State != apps.StateRunning || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The test root has no running instance: the app stops with its own
	// message instead of touching anything.
	if detail.State != apps.StateFailed || !strings.Contains(detail.Error, "没有运行中的实例") || called != 0 {
		t.Fatalf("run %s %q, agent calls %d", detail.State, detail.Error, called)
	}
	if w = do(s, "GET", "/api/apps/runs", "", true); !strings.Contains(w.Body.String(), run.ID) {
		t.Fatalf("runs %s", w.Body)
	}
	if w = do(s, "GET", "/api/apps/runs/"+run.ID+"/artifacts/none.jpg", "", true); w.Code != 404 {
		t.Fatalf("missing artifact %d", w.Code)
	}
	w = do(s, "POST", "/api/apps/providers", `{"action":"save","provider":{"id":"deepseek","name":"DeepSeek","base_url":"https://api.deepseek.com","model":"deepseek-chat","api_key":"sk-hidden-1234"}}`, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "sk-hidden") || !strings.Contains(w.Body.String(), `"has_key":true`) {
		t.Fatalf("providers %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps", `{"action":"remove","name":"douyin-browse"}`, true); w.Code != 200 {
		t.Fatalf("remove %d %s", w.Code, w.Body)
	}
}

func TestAppsAPIIsOffWithoutAnEngine(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "GET", "/api/apps", "", true); w.Code != 503 {
		t.Fatalf("apps without engine: %d", w.Code)
	}
}

func TestAppMenusAPIFollowsEnableAndStore(t *testing.T) {
	s, _ := testServer(t)
	s.Apps = apps.New(context.Background(), s.Root, s.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	}, apps.InProcessLauncher)
	src := t.TempDir()
	must(t, writeFile(src+"/app.json", `{
  "name": "demo", "version": "1.0.0", "description": "test app", "permissions": [],
  "contributes": { "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts" }],
    "menus": [{ "id": "accounts", "title": "账号管理", "icon": "users",
      "view": { "type": "records", "store": "accounts", "sort": { "key": "created", "order": "desc" },
        "columns": [ { "key": "username", "title": "用户名" }, { "key": "password", "title": "密码", "secret": true },
                     { "key": "created", "title": "保存时间", "kind": "datetime" } ] } }] } }`))
	must(t, writeFile(src+"/src/main.ts", "export default async () => 1;"))

	if w := do(s, "GET", "/api/apps/menus", "", false); w.Code != 401 {
		t.Fatalf("menus without a session: %d", w.Code)
	}
	if w := do(s, "GET", "/api/apps/menus", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"menus":[]`) {
		t.Fatalf("menus before install: %d %s", w.Code, w.Body)
	}

	w := do(s, "POST", "/api/apps", `{"action":"link","path":"`+jsonEscape(src)+`"}`, true)
	if w.Code != 200 {
		t.Fatalf("link %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps", `{"action":"grant","name":"demo"}`, true); w.Code != 200 {
		t.Fatalf("grant %d %s", w.Code, w.Body)
	}
	// Installed but disabled: no menu yet.
	if w = do(s, "POST", "/api/apps", `{"action":"disable","name":"demo"}`, true); w.Code != 200 {
		t.Fatalf("disable %d %s", w.Code, w.Body)
	}
	if w = do(s, "GET", "/api/apps/menus", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"menus":[]`) {
		t.Fatalf("menus while disabled: %d %s", w.Code, w.Body)
	}
	if w = do(s, "GET", "/api/apps/menus/demo/accounts", "", true); w.Code == 200 {
		t.Fatalf("a disabled app's menu data was readable: %s", w.Body)
	}

	if w = do(s, "POST", "/api/apps", `{"action":"enable","name":"demo"}`, true); w.Code != 200 {
		t.Fatalf("enable %d %s", w.Code, w.Body)
	}
	w = do(s, "GET", "/api/apps/menus", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"accounts"`) || !strings.Contains(w.Body.String(), `"账号管理"`) {
		t.Fatalf("menus while enabled: %d %s", w.Code, w.Body)
	}

	// The store is seeded straight on disk, the way an app run would leave it.
	must(t, writeFile(s.Root+"/apps/store/demo.json",
		`{"accounts":[{"username":"a","password":"secret1","created":"2026-01-01T00:00:00Z","exit_ip":"1.1.1.1"},`+
			`{"username":"b","password":"secret2","created":"2026-01-02T00:00:00Z","exit_ip":"2.2.2.2"}]}`))
	w = do(s, "GET", "/api/apps/menus/demo/accounts", "", true)
	if w.Code != 200 {
		t.Fatalf("menu data %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	if strings.Contains(body, "1.1.1.1") || strings.Contains(body, "2.2.2.2") {
		t.Fatalf("an undeclared column (exit_ip) leaked: %s", body)
	}
	if !strings.Contains(body, "secret1") || !strings.Contains(body, "secret2") {
		t.Fatalf("declared secret columns are missing: %s", body)
	}
	// Newest record first (sort.order desc on "created").
	if strings.Index(body, "secret2") > strings.Index(body, "secret1") {
		t.Fatalf("sort order wrong: %s", body)
	}

	if w = do(s, "GET", "/api/apps/menus/demo/no-such-menu", "", true); w.Code == 200 {
		t.Fatalf("a nonexistent menu returned data: %s", w.Body)
	}
}

func TestAppMenuRecordsAPICanBeWritten(t *testing.T) {
	s, _ := testServer(t)
	s.Apps = apps.New(context.Background(), s.Root, s.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	}, apps.InProcessLauncher)
	src := t.TempDir()
	must(t, writeFile(src+"/app.json", `{
  "name": "demo", "version": "1.0.0", "description": "test app", "permissions": [],
  "contributes": { "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts" }],
    "menus": [{ "id": "accounts", "title": "账号管理", "icon": "users",
      "view": { "type": "records", "store": "accounts", "sort": { "key": "created", "order": "desc" },
        "columns": [ { "key": "username", "title": "用户名" }, { "key": "password", "title": "密码", "secret": true },
                     { "key": "created", "title": "保存时间", "kind": "datetime" } ] } }] } }`))
	must(t, writeFile(src+"/src/main.ts", "export default async () => 1;"))
	if w := do(s, "POST", "/api/apps", `{"action":"link","path":"`+jsonEscape(src)+`"}`, true); w.Code != 200 {
		t.Fatalf("link %d %s", w.Code, w.Body)
	}
	if w := do(s, "POST", "/api/apps", `{"action":"grant","name":"demo"}`, true); w.Code != 200 {
		t.Fatalf("grant %d %s", w.Code, w.Body)
	}
	must(t, writeFile(s.Root+"/apps/store/demo.json",
		`{"accounts":[{"username":"a","password":"secret1","created":"2026-01-01T00:00:00Z","exit_ip":"1.1.1.1"}]}`))

	w := do(s, "GET", "/api/apps/menus/demo/accounts", "", true)
	if w.Code != 200 {
		t.Fatalf("menu data %d %s", w.Code, w.Body)
	}
	var d apps.MenuData
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Revision == "" || len(d.Indexes) != 1 || d.Indexes[0] != 0 {
		t.Fatalf("indexes and revision: %+v %q", d.Indexes, d.Revision)
	}

	// A write needs a session.
	if w = do(s, "POST", "/api/apps/menus/demo/accounts", `{"action":"delete","index":0,"revision":"`+d.Revision+`"}`, false); w.Code != 401 {
		t.Fatalf("write without a session: %d", w.Code)
	}

	w = do(s, "POST", "/api/apps/menus/demo/accounts",
		`{"action":"update","index":0,"revision":"`+d.Revision+`","values":{"username":"a2"}}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "a2") {
		t.Fatalf("update %d %s", w.Code, w.Body)
	}
	var updated apps.MenuData
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision == d.Revision {
		t.Fatal("the revision did not change after a write")
	}

	// A write from an older read, an unknown field and a non-JSON body.
	if w = do(s, "POST", "/api/apps/menus/demo/accounts", `{"action":"delete","index":0,"revision":"`+d.Revision+`"}`, true); w.Code != 409 {
		t.Fatalf("stale write %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps/menus/demo/accounts", `{"action":"delete","index":0,"revision":"`+updated.Revision+`","extra":1}`, true); w.Code != 400 {
		t.Fatalf("unknown field %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps/menus/demo/accounts", `{}`, true, "Content-Type", "text/plain"); w.Code != 415 {
		t.Fatalf("non-JSON body %d %s", w.Code, w.Body)
	}

	// The undeclared field survived the update.
	stored, err := os.ReadFile(s.Root + "/apps/store/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored), "1.1.1.1") || !strings.Contains(string(stored), "a2") {
		t.Fatalf("store after update: %s", stored)
	}

	if w = do(s, "POST", "/api/apps/menus/demo/accounts", `{"action":"delete","index":0,"revision":"`+updated.Revision+`"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"records":[]`) {
		t.Fatalf("delete %d %s", w.Code, w.Body)
	}
}

func writeFile(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(body), 0o600)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func TestAppsPermissionsAndRunCleanupEndpoints(t *testing.T) {
	s, _ := testServer(t)
	s.Apps = apps.New(context.Background(), s.Root, s.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	}, apps.InProcessLauncher)

	w := do(s, "POST", "/api/apps", `{"action":"install","name":"douyin-browse"}`, true)
	if w.Code != 200 {
		t.Fatalf("install %d %s", w.Code, w.Body)
	}
	// Grant only instances.read out of [instances.read, browser.control, ai]
	w = do(s, "POST", "/api/apps", `{"action":"permissions","name":"douyin-browse","permissions":["instances.read"],"network":[]}`, true)
	if w.Code != 200 {
		t.Fatalf("permissions %d %s", w.Code, w.Body)
	}
	var view apps.AppView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Granted || !view.Enabled || len(view.GrantedPermissions) != 1 || view.GrantedPermissions[0] != "instances.read" {
		t.Fatalf("unexpected permissions view: %+v", view)
	}

	// Run once and verify delete & clear run endpoints.
	w = do(s, "POST", "/api/apps/run", `{"name":"douyin-browse","action":"browse","inputs":{"seconds":1}}`, true)
	if w.Code != 200 {
		t.Fatalf("run %d %s", w.Code, w.Body)
	}
	var run apps.Run
	_ = json.Unmarshal(w.Body.Bytes(), &run)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		wd := do(s, "GET", "/api/apps/runs/"+run.ID+"?after=0", "", true)
		var detail apps.RunDetail
		_ = json.Unmarshal(wd.Body.Bytes(), &detail)
		if detail.State != apps.StateRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if w = do(s, "DELETE", "/api/apps/runs/"+run.ID, "", true); w.Code != 200 {
		t.Fatalf("delete run %d %s", w.Code, w.Body)
	}
	if w = do(s, "POST", "/api/apps/runs/clear", `{}`, true); w.Code != 200 {
		t.Fatalf("clear runs %d %s", w.Code, w.Body)
	}
	// Scope & status-bar endpoints
	if w = do(s, "POST", "/api/apps", `{"action":"scope","name":"douyin-browse","scope":{"mode":"selected","instances":["inst-1"]}}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"selected"`) {
		t.Fatalf("scope %d %s", w.Code, w.Body)
	}
	if w = do(s, "GET", "/api/apps/status-bar", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"items"`) {
		t.Fatalf("status-bar %d %s", w.Code, w.Body)
	}
}
