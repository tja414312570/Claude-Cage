package apps

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestOrthogonalCapabilitiesManifestAndScope(t *testing.T) {
	// Background event app with ui.window permission, self-registered settings page,
	// status bar contribution, instance contribution, and triggers — but NO launch entry.
	manifest := `{
  "name": "bg-guard",
  "displayName": "验证守卫",
  "version": "1.0.0",
  "description": "监听实例事件并在需要时主动弹窗验证，无主动运行入口。",
  "permissions": ["ui.window", "instance.inject"],
  "readme": "README.md",
  "entries": {
    "settings": { "page": "ui/settings.html", "width": 500, "height": 420 }
  },
  "contributes": {
    "actions": [{ "id": "on-check", "title": "事件响应", "script": "src/main.ts" }],
    "statusBar": [{ "id": "guard", "title": "守卫", "page": "ui/settings.html" }],
    "triggers": {
      "events": [{ "id": "ev1", "title": "实例启动监听", "event": "instance.started", "action": "on-check" }]
    },
    "instance": {
      "defaultScope": "all",
      "mcpServers": [{ "name": "guard-mcp" }]
    }
  }
}`
	files := fstest.MapFS{
		"bg-guard/" + ManifestFile:  &fstest.MapFile{Data: []byte(manifest)},
		"bg-guard/README.md":         &fstest.MapFile{Data: []byte("# 验证守卫\n\n支持后台事件监听与**主动弹窗**。")},
		"bg-guard/src/main.ts":       &fstest.MapFile{Data: []byte(`export default async () => ({ ok: true });`)},
		"bg-guard/ui/settings.html":  &fstest.MapFile{Data: []byte(`<!doctype html><html><body><h1>Guard Settings</h1></body></html>`)},
	}
	e, _, _ := newTestEngine(t, files)
	v, err := e.InstallCatalog("bg-guard")
	if err != nil {
		t.Fatal(err)
	}
	if v.HasLaunch {
		t.Fatalf("expected HasLaunch=false when entries.launch is omitted, got %+v", v.Entries)
	}
	if !v.HasSettings || !v.HasTriggers || !v.HasInstance {
		t.Fatalf("expected HasSettings/HasTriggers/HasInstance true, got %+v", v)
	}
	if v.Scope.Mode != "all" {
		t.Fatalf("expected default instance scope all, got %+v", v.Scope)
	}
	if items, err := e.StatusBarItems(); err != nil || len(items) != 0 {
		t.Fatalf("status bar exposed ungranted app: %+v %v", items, err)
	}
	if _, err := e.Grant("bg-guard"); err != nil {
		t.Fatal(err)
	}
	items, err := e.StatusBarItems()
	if err != nil || len(items) != 1 || items[0].ID != "guard" {
		t.Fatalf("unexpected status bar items after grant: %+v %v", items, err)
	}
	scoped, err := e.SetScope("bg-guard", InstanceScope{Mode: "selected", Instances: []string{"inst-a", "inst-b"}})
	if err != nil || scoped.Scope.Mode != "selected" || len(scoped.Scope.Instances) != 2 {
		t.Fatalf("SetScope failed: %+v %v", scoped.Scope, err)
	}
	if _, err := e.PagePath("bg-guard", "../secret.txt"); err == nil {
		t.Fatal("PagePath accepted traversal path")
	}
	p, err := e.PagePath("bg-guard", "ui/settings.html")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(raw), "Guard Settings") {
		t.Fatalf("unexpected page content: %q %v", raw, err)
	}
	if v.InstalledAt == nil || v.UpdatedAt == nil {
		t.Fatalf("expected InstalledAt and UpdatedAt, got %+v", v)
	}
	if !strings.Contains(v.Readme, "# 验证守卫") {
		t.Fatalf("expected Readme content, got %q", v.Readme)
	}
	// Reinstall preserves original InstalledAt while advancing UpdatedAt.
	origInstalled := *v.InstalledAt
	time.Sleep(15 * time.Millisecond)
	v2, err := e.InstallCatalog("bg-guard")
	if err != nil {
		t.Fatal(err)
	}
	if v2.InstalledAt == nil || !v2.InstalledAt.Equal(origInstalled) {
		t.Fatalf("InstalledAt changed across update: before=%v after=%v", origInstalled, v2.InstalledAt)
	}
	if v2.UpdatedAt == nil || !v2.UpdatedAt.After(origInstalled) {
		t.Fatalf("UpdatedAt did not advance: before=%v after=%v", origInstalled, v2.UpdatedAt)
	}
}
