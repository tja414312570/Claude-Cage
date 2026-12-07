package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const permManifest = `{
  "name": "demo", "version": "1.0.0", "description": "perm test",
  "permissions": ["instances.read", "network"],
  "network": ["api.example.com"],
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts", "timeout_seconds": 30 }]
  }
}`

func TestSetPermissionsAndDynamicPermissionPrompt(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const list = await cage.instances.list();
  return { count: list.length };
});`
	e, _, _ := newTestEngine(t, appFiles(permManifest, script))
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetPermissions("demo", []string{"ai"}, nil); err == nil {
		t.Fatal("undeclared permission was accepted")
	}
	if _, err := e.SetPermissions("demo", []string{"network"}, []string{"evil.example.com"}); err == nil {
		t.Fatal("undeclared network host was accepted")
	}

	// Grant no permissions initially: app is reviewed & enabled, ready for dynamic prompts.
	v, err := e.SetPermissions("demo", []string{}, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Granted || !v.Enabled || len(v.GrantedPermissions) != 0 || len(v.GrantedNetwork) != 0 {
		t.Fatalf("unexpected view after empty SetPermissions: %+v", v)
	}

	// Triggered (non-interactive) runs must fail without blocking on a question.
	rTrig, err := e.StartTriggeredRun("demo", "go", nil, TriggerRef{Type: "schedule", ID: "s1", Name: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	doneTrig, err := e.Wait(ctx, rTrig.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doneTrig.State != StateFailed || !strings.Contains(doneTrig.Error, "未授予权限 instances.read") {
		t.Fatalf("expected non-interactive denial, got %s %q", doneTrig.State, doneTrig.Error)
	}

	// Interactive run with allow_once: succeeds without persisting permission.
	rOnce, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	q := waitForQuestion(t, e, rOnce.ID)
	if q.Title != "动态权限申请" || !strings.Contains(q.Message, "instances.read") {
		t.Fatalf("unexpected question: %+v", q)
	}
	if err := e.Answer(rOnce.ID, "allow_once"); err != nil {
		t.Fatal(err)
	}
	doneOnce, err := e.Wait(ctx, rOnce.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doneOnce.State != StateSucceeded {
		t.Fatalf("allow_once run failed: %s %s", doneOnce.State, doneOnce.Error)
	}
	v, err = e.App("demo")
	if err != nil || len(v.GrantedPermissions) != 0 {
		t.Fatalf("allow_once leaked into persistent grants: %+v %v", v, err)
	}

	// Interactive run with allow_always: succeeds and persists permission.
	rAlways, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitForQuestion(t, e, rAlways.ID)
	if err := e.Answer(rAlways.ID, "allow_always"); err != nil {
		t.Fatal(err)
	}
	doneAlways, err := e.Wait(ctx, rAlways.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doneAlways.State != StateSucceeded {
		t.Fatalf("allow_always run failed: %s %s", doneAlways.State, doneAlways.Error)
	}
	v, err = e.App("demo")
	if err != nil || len(v.GrantedPermissions) != 1 || v.GrantedPermissions[0] != "instances.read" {
		t.Fatalf("allow_always did not persist instances.read: %+v %v", v, err)
	}

	// Subsequent run needs no prompt.
	rSecond, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	doneSecond, err := e.Wait(ctx, rSecond.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doneSecond.State != StateSucceeded {
		t.Fatalf("second run failed: %s %s", doneSecond.State, doneSecond.Error)
	}

	// Deleting individual & clearing runs.
	if err := e.DeleteRun(rTrig.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Get(rTrig.ID, 0); err == nil {
		t.Fatal("deleted run still readable")
	}
	removed, err := e.ClearRuns("demo")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 3 {
		t.Fatalf("expected 3 remaining demo runs cleared, got %d", removed)
	}
	if runs := e.Runs("demo"); len(runs) != 0 {
		t.Fatalf("expected 0 runs after clear, got %d", len(runs))
	}
}

func TestTestProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-ok-123" {
			http.Error(w, `{"error":{"message":"invalid key sk-bad"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"test-m","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	e, _, _ := newTestEngine(t, appFiles(permManifest, `export default async () => 1;`))
	e.AI = srv.Client()

	if _, err := e.SaveProvider(Provider{
		ID: "custom-ok", Name: "Custom OK", BaseURL: srv.URL, Model: "test-m", APIKey: "sk-ok-123",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := e.TestProvider(context.Background(), "custom-ok")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Message != "连接正常" {
		t.Fatalf("expected OK test result, got %+v", res)
	}

	if _, err := e.SaveProvider(Provider{
		ID: "custom-bad", Name: "Custom Bad", BaseURL: srv.URL, Model: "test-m", APIKey: "sk-bad",
	}); err != nil {
		t.Fatal(err)
	}
	resBad, err := e.TestProvider(context.Background(), "custom-bad")
	if err != nil {
		t.Fatal(err)
	}
	if resBad.OK || strings.Contains(resBad.Message, "sk-bad") || !strings.Contains(resBad.Message, "HTTP 401") {
		t.Fatalf("unexpected failed test result: %+v", resBad)
	}
}

func TestDenyDynamicPermissionPrompt(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  await cage.instances.list();
  return "ok";
});`
	e, _, _ := newTestEngine(t, appFiles(permManifest, script))
	if _, err := e.InstallCatalog("demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetPermissions("demo", []string{}, []string{}); err != nil {
		t.Fatal(err)
	}
	r, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitForQuestion(t, e, r.ID)
	if err := e.Answer(r.ID, "deny"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateFailed || !strings.Contains(done.Error, "拒绝") {
		t.Fatalf("expected denial error, got %s %q", done.State, done.Error)
	}
	var dummy any
	_ = json.Unmarshal([]byte("null"), &dummy)
}
