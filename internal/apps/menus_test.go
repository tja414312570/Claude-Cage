package apps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const menuManifest = `{
  "name": "demo", "version": "1.0.0", "description": "test app",
  "permissions": [],
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts" }],
    "menus": [%s]
  }
}`

const accountsMenu = `{ "id": "accounts", "title": "账号管理", "icon": "users",
  "view": { "type": "records", "store": "accounts",
    "sort": { "key": "created", "order": "desc" },
    "columns": [ { "key": "username", "title": "用户名", "suffix": "@proton.me" },
                 { "key": "password", "title": "密码", "secret": true },
                 { "key": "created", "title": "保存时间", "kind": "datetime" } ] } }`

func linkedMenuApp(t *testing.T, e *Engine, menus string) (write func(string)) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(src, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	write = func(menus string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, "app.json"), []byte(strings.Replace(menuManifest, "%s", menus, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(menus)
	if err := os.WriteFile(filepath.Join(src, "src", "main.ts"), []byte("export default async () => 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InstallLink(src); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}
	return write
}

func seedStore(t *testing.T, e *Engine, key string, value any) {
	t.Helper()
	raw, _ := json.Marshal(value)
	data, _ := json.Marshal(map[string]json.RawMessage{key: raw})
	if err := writePrivate(e.dir("store", "demo.json"), data); err != nil {
		t.Fatal(err)
	}
}

func TestMenusFollowTheAppBeingEnabledAndEdited(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	write := linkedMenuApp(t, e, accountsMenu)

	if _, err := e.SetEnabled("demo", false); err != nil {
		t.Fatal(err)
	}
	if l, err := e.Menus(); err != nil || len(l.Menus) != 0 {
		t.Fatalf("a disabled app registered menus: %+v %v", l, err)
	}
	if _, err := e.MenuData("demo", "accounts"); err == nil {
		t.Fatal("a disabled app's data was readable")
	}

	if _, err := e.SetEnabled("demo", true); err != nil {
		t.Fatal(err)
	}
	l, err := e.Menus()
	if err != nil || len(l.Menus) != 1 || l.Menus[0].App != "demo" || l.Menus[0].ID != "accounts" || l.Menus[0].Title != "账号管理" {
		t.Fatalf("enabled menus: %+v %v", l, err)
	}
	first := l.Revision

	// Hot reload: editing app.json changes the menus without restarting.
	write(accountsMenu + `, { "id": "more", "title": "更多", "view": { "type": "records", "store": "x", "columns": [ { "key": "a", "title": "A" } ] } }`)
	l, err = e.Menus()
	if err != nil || len(l.Menus) != 2 || l.Revision == first {
		t.Fatalf("edited menus: %+v %v (revision %s -> %s)", l, err, first, l.Revision)
	}
	// A broken edit leaves the app with no menus rather than breaking the Hub.
	write(`{ "id": "bad id", "title": "x" }`)
	if l, err = e.Menus(); err != nil || len(l.Menus) != 0 {
		t.Fatalf("a broken manifest still registered menus: %+v %v", l, err)
	}

	// Removing the app unregisters its menus.
	write(accountsMenu)
	if l, err = e.Menus(); err != nil || len(l.Menus) != 1 {
		t.Fatalf("menus did not come back: %+v %v", l, err)
	}
	if err := e.Remove("demo"); err != nil {
		t.Fatal(err)
	}
	if l, err = e.Menus(); err != nil || len(l.Menus) != 0 {
		t.Fatalf("a removed app still has menus: %+v %v", l, err)
	}
}

func TestMenuToolbarActionsRunTheAppsOwnActions(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	toolbar := `{ "id": "accounts", "title": "账号管理",
	  "view": { "type": "records", "store": "accounts",
	    "columns": [ { "key": "username", "title": "用户名" } ],
	    "actions": [ { "id": "import", "title": "导入", "action": "go" } ] } }`
	write := linkedMenuApp(t, e, toolbar)

	l, err := e.Menus()
	if err != nil || len(l.Menus) != 1 || len(l.Menus[0].View.Actions) != 1 {
		t.Fatalf("toolbar: %+v %v", l, err)
	}
	button := l.Menus[0].View.Actions[0]
	if button.ID != "import" || button.Title != "导入" || button.Action != "go" {
		t.Fatalf("button %+v", button)
	}

	// An action the app does not have, and a field the action would refuse,
	// both leave the app without menus.
	write(strings.Replace(toolbar, `"action": "go"`, `"action": "nowhere"`, 1))
	if l, err = e.Menus(); err != nil || len(l.Menus) != 0 {
		t.Fatalf("an unknown action was accepted: %+v %v", l, err)
	}
	write(strings.Replace(toolbar, `"action": "go"`, `"action": "go", "inputs": [ { "id": "n", "title": "N", "type": "string" } ]`, 1))
	if l, err = e.Menus(); err != nil || len(l.Menus) != 0 {
		t.Fatalf("a field the action does not take was accepted: %+v %v", l, err)
	}
}

func TestMenuDataReadsOnlyItsOwnColumnsFromTheAppStore(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	linkedMenuApp(t, e, accountsMenu)
	seedStore(t, e, "accounts", []map[string]any{
		{"username": "a", "password": "secret1", "created": "2026-01-01T00:00:00Z", "exit_ip": "1.1.1.1"},
		{"username": "b", "password": "secret2", "created": "2026-01-02T00:00:00Z", "exit_ip": "2.2.2.2"},
	})
	d, err := e.MenuData("demo", "accounts")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 2 {
		t.Fatalf("records = %+v", d.Records)
	}
	// Newest first (sort.order "desc" on "created").
	if d.Records[0]["username"] != "b" || d.Records[1]["username"] != "a" {
		t.Fatalf("sort order wrong: %+v", d.Records)
	}
	// Only declared columns come back; exit_ip was never asked for.
	for _, r := range d.Records {
		if _, ok := r["exit_ip"]; ok {
			t.Fatalf("an undeclared column leaked: %+v", r)
		}
		if _, ok := r["password"]; !ok {
			t.Fatalf("a declared secret column is missing: %+v", r)
		}
	}
	if _, err := e.MenuData("demo", "no-such-menu"); err == nil {
		t.Fatal("a nonexistent menu returned data")
	}
	if _, err := e.MenuData("no-such-app", "accounts"); err == nil {
		t.Fatal("a nonexistent app returned data")
	}
}

func TestMenuHiddenColumnsAndDetailFields(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	detail := `{ "id": "accounts", "title": "账号管理",
	  "view": { "type": "records", "store": "accounts", "detail": true,
	    "columns": [ { "key": "username", "title": "账号" },
	                 { "key": "password", "title": "密码", "secret": true, "hidden": true } ] } }`
	write := linkedMenuApp(t, e, detail)
	seedStore(t, e, "accounts", []map[string]any{
		{"username": "a", "password": "secret1", "exit_ip": "1.1.1.1"},
	})
	d, err := e.MenuData("demo", "accounts")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 1 {
		t.Fatalf("records = %+v", d.Records)
	}
	// A hidden column still describes its field, and detail sends the fields
	// the menu never declared, so a details dialog can list them all.
	if d.Records[0]["password"] != "secret1" || d.Records[0]["exit_ip"] != "1.1.1.1" {
		t.Fatalf("hidden and undeclared fields are missing: %+v", d.Records[0])
	}
	// Without detail only the declared columns come back.
	write(strings.Replace(detail, `"detail": true,`, "", 1))
	if d, err = e.MenuData("demo", "accounts"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Records[0]["exit_ip"]; ok {
		t.Fatalf("an undeclared column leaked without detail: %+v", d.Records[0])
	}
	if d.Records[0]["password"] != "secret1" {
		t.Fatalf("a hidden column was dropped: %+v", d.Records[0])
	}
}

func TestMenuRefreshRunsItsActionUntilTheRecordsAreFresh(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	appJSON := `{
	  "name": "demo", "version": "1.0.0", "description": "test app", "permissions": [],
	  "contributes": {
	    "actions": [{ "id": "sync", "title": "Sync", "script": "src/sync.ts" }],
	    "menus": [{ "id": "accounts", "title": "账号管理", "view": { "type": "records", "store": "accounts",
	      "refresh": { "action": "sync", "max_age_seconds": 600 },
	      "columns": [{ "key": "username", "title": "账号" }] } }] } }`
	if err := os.WriteFile(filepath.Join(dir, "app.json"), []byte(appJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => { await cage.store.set("accounts", [{ username: "fresh" }]); });`
	if err := os.WriteFile(filepath.Join(dir, "src", "sync.ts"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InstallLink(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}

	// A menu without a refresh action never starts anything.
	if state, err := e.MenuRefresh("demo", "no-such-menu"); err == nil || state.RunID != "" {
		t.Fatalf("an unknown menu refreshed: %+v %v", state, err)
	}

	state, err := e.MenuRefresh("demo", "accounts")
	if err != nil || state.RunID == "" {
		t.Fatalf("the first read did not refresh: %+v %v", state, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, state.RunID, nil)
	if err != nil || done.State != StateSucceeded {
		t.Fatalf("refresh run: %+v %v", done, err)
	}

	// The records the action wrote are what the menu shows, and they stay
	// fresh for the menu's max age.
	d, err := e.MenuData("demo", "accounts")
	if err != nil || len(d.Records) != 1 || d.Records[0]["username"] != "fresh" {
		t.Fatalf("menu after refresh: %+v %v", d, err)
	}
	if state, err = e.MenuRefresh("demo", "accounts"); err != nil || state.RunID != "" || state.Error != "" {
		t.Fatalf("fresh records were refreshed again: %+v %v", state, err)
	}
}

func TestMenuManifestValidation(t *testing.T) {
	cases := []struct {
		name  string
		menus string
		ok    bool
	}{
		{"valid", accountsMenu, true},
		{"bad id", `{ "id": "Bad Id", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}] } }`, false},
		{"empty title", `{ "id": "a", "title": "", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}] } }`, false},
		{"bad icon", `{ "id": "a", "title": "x", "icon": "fire", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}] } }`, false},
		{"bad view type", `{ "id": "a", "title": "x", "view": { "type": "chart", "store": "a", "columns": [{"key":"a","title":"A"}] } }`, false},
		{"no columns", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [] } }`, false},
		{"duplicate column key", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"},{"key":"a","title":"B"}] } }`, false},
		{"bad column kind", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A","kind":"chart"}] } }`, false},
		{"sort key not a column", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}], "sort": {"key":"b"} } }`, false},
		{"every column hidden", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A","hidden":true}] } }`, false},
		{"refresh of an undeclared action", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}], "refresh": {"action":"nope"} } }`, false},
		{"refresh of a declared action", `{ "id": "a", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}], "refresh": {"action":"go","max_age_seconds":60} } }`, true},
		{"two menus same id", accountsMenu + `, { "id": "accounts", "title": "y", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}] } }`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(strings.Replace(menuManifest, "%s", c.menus, 1)))
			if (err == nil) != c.ok {
				t.Fatalf("ok=%v err=%v", c.ok, err)
			}
		})
	}
	// More than the limit is refused.
	many := make([]string, maxMenus+1)
	one := `{ "id": "m%d", "title": "x", "view": { "type": "records", "store": "a", "columns": [{"key":"a","title":"A"}] } }`
	for i := range many {
		many[i] = strings.Replace(one, "%d", itoa(i), 1)
	}
	if _, err := ParseManifest([]byte(strings.Replace(menuManifest, "%s", strings.Join(many, ","), 1))); err == nil {
		t.Fatal("more menus than the limit was accepted")
	}
}

const typedMenu = `{ "id": "typed", "title": "类型", "view": { "type": "records", "store": "typed",
  "columns": [ { "key": "name", "title": "名称" },
               { "key": "ok", "title": "通过", "kind": "bool" },
               { "key": "site", "title": "网站", "kind": "url" },
               { "key": "when", "title": "时间", "kind": "datetime" } ] } }`

func readStore(t *testing.T, e *Engine) map[string]json.RawMessage {
	t.Helper()
	raw := map[string]json.RawMessage{}
	if err := readJSONFile(e.dir("store", "demo.json"), &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMenuRecordsCanBeWritten(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	linkedMenuApp(t, e, accountsMenu)
	// The store holds a second key as well; a write must leave it alone.
	seeded, _ := json.Marshal(map[string]json.RawMessage{
		"accounts": json.RawMessage(`[{"username":"a","password":"secret1","created":"2026-01-01T00:00:00Z","exit_ip":"1.1.1.1","run":"r1"}]`),
		"other":    json.RawMessage(`{"keep":true}`),
	})
	if err := writePrivate(e.dir("store", "demo.json"), seeded); err != nil {
		t.Fatal(err)
	}

	d, err := e.MenuData("demo", "accounts")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Indexes) != 1 || d.Indexes[0] != 0 || d.Revision == "" {
		t.Fatalf("indexes and revision: %+v %q", d.Indexes, d.Revision)
	}

	// Update: only the declared columns change; undeclared fields stay.
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "update", Index: 0, Revision: d.Revision,
		Values: map[string]any{"username": "a2", "password": "new-secret"}})
	if err != nil {
		t.Fatal(err)
	}
	stored := readStore(t, e)
	var records []map[string]any
	if err := json.Unmarshal(stored["accounts"], &records); err != nil {
		t.Fatal(err)
	}
	if records[0]["username"] != "a2" || records[0]["password"] != "new-secret" || records[0]["exit_ip"] != "1.1.1.1" || records[0]["run"] != "r1" {
		t.Fatalf("update changed the wrong fields: %+v", records[0])
	}
	if string(stored["other"]) != `{"keep":true}` {
		t.Fatalf("another store key changed: %s", stored["other"])
	}

	// An empty value clears a column.
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "update", Index: 0, Revision: d.Revision,
		Values: map[string]any{"password": ""}})
	if err != nil {
		t.Fatal(err)
	}
	records = nil
	if err := json.Unmarshal(readStore(t, e)["accounts"], &records); err != nil {
		t.Fatal(err)
	}
	if _, ok := records[0]["password"]; ok {
		t.Fatalf("an empty value did not clear the column: %+v", records[0])
	}

	// Insert appends; the newest record sorts first and keeps its store index.
	stale := d.Revision
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "insert", Revision: d.Revision,
		Values: map[string]any{"username": "c", "created": "2026-01-03T00:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 2 || d.Records[0]["username"] != "c" || d.Indexes[0] != 1 {
		t.Fatalf("insert: %+v %+v", d.Records, d.Indexes)
	}

	// A write made from an older read is refused.
	if _, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "delete", Index: 0, Revision: stale}); !errors.Is(err, ErrMenuStale) {
		t.Fatalf("a stale write was accepted: %v", err)
	}

	// Delete removes the whole stored object.
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "delete", Index: 1, Revision: d.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 1 || d.Records[0]["username"] != "a2" {
		t.Fatalf("delete: %+v", d.Records)
	}
	if _, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "delete", Index: 7, Revision: d.Revision}); err == nil {
		t.Fatal("deleting a missing record was accepted")
	}

	// Unknown columns, wrong kinds and unknown actions are refused.
	for name, values := range map[string]map[string]any{
		"unknown column": {"exit_ip": "2.2.2.2"},
		"bad datetime":   {"created": "yesterday"},
		"wrong type":     {"username": 42},
	} {
		if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "update", Index: 0, Revision: d.Revision, Values: values}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "rename", Index: 0, Revision: d.Revision}); err == nil {
		t.Fatal("an unknown action was accepted")
	}

	// A running app rewrites the whole store, so writes wait for it.
	e.mu.Lock()
	e.load()
	e.starting["demo"] = 1
	e.mu.Unlock()
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "insert", Revision: d.Revision, Values: map[string]any{"username": "d"}}); err == nil {
		t.Fatal("a write while the app runs was accepted")
	}
	e.mu.Lock()
	delete(e.starting, "demo")
	e.mu.Unlock()

	// A disabled app's menu cannot be written.
	if _, err := e.SetEnabled("demo", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{Action: "insert", Revision: d.Revision}); err == nil {
		t.Fatal("a disabled app's menu was written")
	}
}

func TestMenuRecordValuesAreValidated(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	linkedMenuApp(t, e, typedMenu)

	d, err := e.MenuData("demo", "typed")
	if err != nil {
		t.Fatal(err)
	}
	d, err = e.WriteMenuRecords("demo", "typed", MenuWrite{Action: "insert", Revision: d.Revision,
		Values: map[string]any{"name": "n1", "ok": true, "site": "https://example.com", "when": "2026-01-01T00:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 1 || d.Records[0]["ok"] != true || d.Records[0]["site"] != "https://example.com" {
		t.Fatalf("typed insert: %+v", d.Records)
	}

	for name, values := range map[string]map[string]any{
		"bool as text": {"ok": "yes"},
		"bad url":      {"site": "javascript:alert(1)"},
		"bad time":     {"when": "2026-01-01"},
		"too long":     {"name": strings.Repeat("x", maxMenuValueBytes+1)},
	} {
		if _, err := e.WriteMenuRecords("demo", "typed", MenuWrite{Action: "insert", Revision: d.Revision, Values: values}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}

	// The store keeps its 1 MB cap.
	big, _ := json.Marshal(map[string]json.RawMessage{
		"typed": json.RawMessage(`[]`),
		"blob":  json.RawMessage(`"` + strings.Repeat("x", 1<<20) + `"`),
	})
	if err := writePrivate(e.dir("store", "demo.json"), big); err != nil {
		t.Fatal(err)
	}
	d, err = e.MenuData("demo", "typed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.WriteMenuRecords("demo", "typed", MenuWrite{Action: "insert", Revision: d.Revision, Values: map[string]any{"name": "n"}}); err == nil || !strings.Contains(err.Error(), "1 MB") {
		t.Fatalf("a store over 1 MB was written: %v", err)
	}
}

func TestMenuColumnMetadataAndBatchDelete(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	src := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(src, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"name": "demo", "version": "1.0.0", "description": "menu metadata",
		"permissions": ["instances.read"],
		"contributes": {
			"actions": [{
				"id": "resume", "title": "Resume", "script": "src/main.ts",
				"inputs": [{"id": "usernames", "title": "Usernames", "type": "instances"}]
			}],
			"menus": [{
				"id": "accounts", "title": "Accounts",
				"view": {
					"type": "records", "store": "items",
					"creatable": false,
					"actions": [{
						"id": "import", "title": "Import", "action": "resume", "file_import": true
					}, {
						"id": "batch-resume", "title": "Resume Selected", "action": "resume",
						"scope": "batch", "icon": "play",
						"selection_input": "usernames", "selection_field": "name"
					}],
					"columns": [
						{"key": "name", "title": "Name", "copyable": true, "group": "Basic"},
						{"key": "secret", "title": "Secret", "secret": true, "hidden": true, "editable": true, "group": "Basic"},
						{"key": "status", "title": "Status", "readonly": true, "tone": "positive", "filterable": true, "filter_options": ["ok", "failed"]},
						{"key": "age", "title": "Age", "readonly": true}
					]
				}
			}]
		}
	}`
	if err := os.WriteFile(filepath.Join(src, "app.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "src", "main.ts"), []byte("export default async () => 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.InstallLink(src); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Grant("demo"); err != nil {
		t.Fatal(err)
	}

	d, err := e.MenuData("demo", "accounts")
	if err != nil {
		t.Fatal(err)
	}
	if d.View.Creatable == nil || *d.View.Creatable != false {
		t.Fatalf("expected creatable=false, got %v", d.View.Creatable)
	}
	if !d.View.Actions[0].FileImport {
		t.Fatalf("expected file_import=true on first action, got %+v", d.View.Actions[0])
	}
	if len(d.View.Columns[2].FilterOptions) != 2 {
		t.Fatalf("expected filter_options on status column, got %+v", d.View.Columns[2].FilterOptions)
	}
	for _, name := range []string{"u1", "u2", "u3"} {
		d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{
			Action: "insert", Revision: d.Revision, Values: map[string]any{"name": name, "secret": "pw-" + name},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action: "update", Index: 0, Revision: d.Revision, Values: map[string]any{"status": "tampered"},
	}); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("expected readonly error, got %v", err)
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action: "delete-many", Indexes: []int{0, 99}, Revision: d.Revision,
	}); err == nil {
		t.Fatal("expected out-of-range delete-many error")
	}
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action: "delete-many", Indexes: []int{0, 2, 0}, Revision: d.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 1 || d.Records[0]["name"] != "u2" {
		t.Fatalf("records after delete-many = %+v", d.Records)
	}

	// insert-many imports batch JSON records including readonly/numeric fields while ignoring unknown keys.
	d, err = e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action:   "insert-many",
		Revision: d.Revision,
		Items: []map[string]any{
			{"name": "imp1", "secret": "s1", "status": "ok", "extra_field": "ignored"},
			{"name": "imp2", "secret": "s2", "age": float64(7)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Records) != 3 || d.Records[1]["name"] != "imp1" || d.Records[1]["status"] != "ok" || d.Records[2]["name"] != "imp2" || d.Records[2]["age"] != float64(7) {
		t.Fatalf("records after insert-many = %+v", d.Records)
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action: "insert-many", Revision: d.Revision, Items: []map[string]any{{"unknown": "x"}},
	}); err == nil {
		t.Fatal("expected error for item without valid declared fields")
	}
	if _, err := e.WriteMenuRecords("demo", "accounts", MenuWrite{
		Action: "insert-many", Revision: d.Revision, Items: nil,
	}); err == nil {
		t.Fatal("expected error for empty items")
	}
}

func TestExamplesMCPTestManifestLoadsCleanly(t *testing.T) {
	m, err := LoadManifest(filepath.Join("..", "..", "examples", "apps", "mcp-test"))
	if err != nil {
		t.Fatalf("LoadManifest(examples/apps/mcp-test) failed: %v", err)
	}
	if m.Name != "mcp-test" {
		t.Fatalf("m.Name = %q, want mcp-test", m.Name)
	}
	if len(m.Contributes.Menus) != 1 {
		t.Fatalf("len(menus) = %d, want 1", len(m.Contributes.Menus))
	}
	view := m.Contributes.Menus[0].View
	if len(view.Actions) != 3 {
		t.Fatalf("len(actions) = %d, want 3", len(view.Actions))
	}
	if len(view.Columns) != 34 {
		t.Fatalf("len(columns) = %d, want 34", len(view.Columns))
	}
	if view.Creatable == nil || *view.Creatable {
		t.Fatalf("expected mcp-test creatable=false, got %v", view.Creatable)
	}
}
