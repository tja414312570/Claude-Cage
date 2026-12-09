package apps

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

const askManifest = `{
  "name": "demo", "version": "1.0.0", "description": "test app",
  "permissions": [],
  "contributes": {
    "actions": [{ "id": "go", "title": "Go", "script": "src/main.ts", "timeout_seconds": 60,
      "inputs": [{ "id": "email", "title": "邮箱", "type": "string", "required": true },
                 { "id": "password", "title": "密码", "type": "string", "secret": true }] }]
  }
}`

const askScript = `
import { app } from "cage:app";
export default app(async ({ inputs, cage }) => {
  const answer = await cage.ask({ title: "选择实例", message: "没有找到这个 IP 的代理", options: [
    { value: "aa11", label: "one" },
    { value: "bb22", label: "two" },
  ] });
  return { answer, length: inputs.password.length, password: inputs.password };
});`

func waitForQuestion(t *testing.T, e *Engine, id string) Question {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		d, err := e.Get(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if d.Question != nil {
			return *d.Question
		}
		if d.State != StateRunning {
			t.Fatalf("run ended before asking: %s %s", d.State, d.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the run never asked")
	return Question{}
}

func TestAskWaitsForTheAnswerAndKeepsSecretInputsOutOfTheRecord(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(askManifest, askScript))
	installAndGrant(t, e)
	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com", "password": "hunter2-secret"})
	if err != nil {
		t.Fatal(err)
	}
	q := waitForQuestion(t, e, r.ID)
	if q.Title != "选择实例" || len(q.Options) != 2 || q.Options[1].Label != "two" {
		t.Fatalf("question %+v", q)
	}
	if err := e.Answer(r.ID, "nowhere"); err == nil {
		t.Fatal("an answer that is not an option was accepted")
	}
	if err := e.Answer(r.ID, "bb22"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", done.State, done.Error, done.Stack)
	}
	var res struct {
		Answer   string `json:"answer"`
		Length   int    `json:"length"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal(done.Result, &res); err != nil {
		t.Fatal(err)
	}
	// The script saw the real value; what the run reports is redacted.
	if res.Answer != "bb22" || res.Length != len("hunter2-secret") || res.Password != "******" {
		t.Fatalf("result %s", done.Result)
	}
	if _, kept := done.Inputs["password"]; kept {
		t.Fatalf("the run record kept the secret input: %+v", done.Inputs)
	}
	record, err := os.ReadFile(e.dir("runs", r.ID, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(record), "hunter2-secret") {
		t.Fatalf("run.json holds the secret input: %s", record)
	}
	if d, _ := e.Get(r.ID, 0); d.Question != nil {
		t.Fatalf("the answered question is still shown: %+v", d.Question)
	}
}

func TestAskEndsWithTheRun(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(askManifest, askScript))
	installAndGrant(t, e)
	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	waitForQuestion(t, e, r.ID)
	if err := e.Cancel(r.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateCanceled || done.Question != nil {
		t.Fatalf("run %s question %+v", done.State, done.Question)
	}
	if err := e.Answer(r.ID, "aa11"); err == nil {
		t.Fatal("a finished run still takes an answer")
	}
}

func TestAskRefusesAQuestionWithoutOptionsOrText(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  try {
    await cage.ask({ title: "选择实例" });
    return "asked";
  } catch (e) {
    return e.message;
  }
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)
	r := runToEnd(t, e, map[string]any{"email": "a@example.com"})
	if r.State != StateSucceeded || !strings.Contains(string(r.Result), "选项") {
		t.Fatalf("run %s: %s", r.State, r.Result)
	}
}

func TestManifestRefusesASecretInputThatIsNotText(t *testing.T) {
	bad := strings.Replace(askManifest, `"type": "string", "secret": true`, `"type": "integer", "secret": true`, 1)
	e, _, _ := newTestEngine(t, appFiles(bad, askScript))
	if _, err := e.InstallCatalog("demo"); err == nil {
		t.Fatal("a secret number input was accepted")
	}
}

func TestAskQuestionActionDefaultsOptionsAndAcceptsValidKinds(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const first = await cage.ask({
    title: "需要人工操作",
    message: "请在新标签页打开实例窗口完成人机验证。",
    action: { kind: "open_instance_workbench", instance_id: "inst-123", browser_view: true }
  });
  const second = await cage.ask({
    title: "继续确认",
    action: { kind: "open_hub_route", path: "/#instance-settings/inst-123", open_label: "查看设置", cancel_label: "跳过" }
  });
  return { first, second };
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)
	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	q1 := waitForQuestion(t, e, r.ID)
	if q1.Action == nil || q1.Action.Kind != "open_instance_workbench" || q1.Action.InstanceID != "inst-123" || !q1.Action.BrowserView {
		t.Fatalf("unexpected q1 action: %+v", q1.Action)
	}
	if len(q1.Options) != 2 || q1.Options[0].Value != "opened" || q1.Options[1].Value != "canceled" {
		t.Fatalf("unexpected default action options: %+v", q1.Options)
	}
	if err := e.Answer(r.ID, "opened"); err != nil {
		t.Fatal(err)
	}
	// Wait until the run asks the second question (or completes first one).
	var q2 Question
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		d, err := e.Get(r.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if d.Question != nil && d.Question.Action != nil && d.Question.Action.Kind == "open_hub_route" {
			q2 = *d.Question
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if q2.Action == nil || q2.Action.Path != "/#instance-settings/inst-123" || len(q2.Options) != 2 || q2.Options[0].Label != "查看设置" || q2.Options[1].Label != "跳过" {
		t.Fatalf("unexpected q2: %+v", q2)
	}
	if err := e.Answer(r.ID, "canceled"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", done.State, done.Error, done.Stack)
	}
	var res struct {
		First  string `json:"first"`
		Second string `json:"second"`
	}
	if err := json.Unmarshal(done.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.First != "opened" || res.Second != "canceled" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestAskQuestionActionRejectsUnsafeTargets(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const cases = [
    { kind: "open_hub_route", path: "javascript:alert(1)" },
    { kind: "open_hub_route", path: "https://evil.example.com/" },
    { kind: "open_hub_route", path: "//evil.example.com/path" },
    { kind: "open_hub_route", path: "/#../escape" },
    { kind: "open_instance_workbench", instance_id: "" },
    { kind: "unknown_kind" }
  ];
  const errs = [];
  for (const action of cases) {
    try {
      await cage.ask({ title: "测试", action });
      errs.push("unexpected-ok");
    } catch (e) {
      errs.push(String(e.message || e));
    }
  }
  return errs;
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)
	r := runToEnd(t, e, map[string]any{"email": "a@example.com"})
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s", r.State, r.Error)
	}
	var errs []string
	if err := json.Unmarshal(r.Result, &errs); err != nil {
		t.Fatal(err)
	}
	if len(errs) != 6 {
		t.Fatalf("got %d errors: %+v", len(errs), errs)
	}
	for i, msg := range errs {
		if msg == "unexpected-ok" || msg == "" {
			t.Fatalf("case %d should have failed validation, got %q", i, msg)
		}
	}
}

func TestRunHostModePropagatesToAppInfo(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => ({
  client_mode: cage.app.client_mode,
  host_mode: cage.app.host_mode
}));`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	e.HasDesktopShell = func() bool { return true }
	installAndGrant(t, e)

	rBrowser, err := e.StartRunWithMode("demo", "go", map[string]any{"email": "a@example.com"}, "browser")
	if err != nil {
		t.Fatal(err)
	}
	if rBrowser.ClientMode != "browser" || rBrowser.HostMode != "browser" {
		t.Fatalf("browser run modes = (%q, %q)", rBrowser.ClientMode, rBrowser.HostMode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	doneBrowser, err := e.Wait(ctx, rBrowser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doneBrowser.Result), `"host_mode":"browser"`) {
		t.Fatalf("browser script appInfo = %s", doneBrowser.Result)
	}

	e.HasDesktopShell = func() bool { return false }
	rFallback, err := e.StartRunWithMode("demo", "go", map[string]any{"email": "a@example.com"}, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	if rFallback.ClientMode != "desktop" || rFallback.HostMode != "browser" {
		t.Fatalf("desktop fallback run modes = (%q, %q)", rFallback.ClientMode, rFallback.HostMode)
	}
}

func TestRunPauseAndResumeAndCancelWhilePaused(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage, log }) => {
  log.info("before-pause");
  await cage.sleep(80);
  await cage.store.set("resumed", true);
  log.info("after-pause");
  return "done";
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)

	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Pause(r.ID); err != nil {
		t.Fatal(err)
	}
	d, err := e.Get(r.ID, 0)
	if err != nil || !d.Paused {
		t.Fatalf("expected paused run, got err=%v paused=%v", err, d.Paused)
	}
	time.Sleep(220 * time.Millisecond)
	d, err = e.Get(r.ID, 0)
	if err != nil || d.State != StateRunning || !d.Paused {
		t.Fatalf("run should stay paused while suspended: err=%v state=%s paused=%v", err, d.State, d.Paused)
	}
	for _, entry := range d.LogLines {
		if entry.Text == "after-pause" {
			t.Fatalf("run progressed past sleep while paused: %+v", d.LogLines)
		}
	}
	if err := e.Resume(r.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded || done.Paused {
		t.Fatalf("expected succeeded and unpaused, got state=%s paused=%v err=%s", done.State, done.Paused, done.Error)
	}

	// Cancel while paused must exit cleanly without hanging.
	r2, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Pause(r2.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Cancel(r2.ID); err != nil {
		t.Fatal(err)
	}
	done2, err := e.Wait(ctx, r2.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done2.State != StateCanceled || done2.Paused {
		t.Fatalf("expected canceled while paused, got state=%s paused=%v", done2.State, done2.Paused)
	}
}

func TestDismissPendingQuestion(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const askPromise = cage.ask({
    title: "需要人工操作",
    action: { kind: "open_instance_workbench", instance_id: "i1", browser_view: true },
  });
  let res = null;
  for (let i = 0; i < 40; i++) {
    await cage.sleep(25);
    res = await cage.dismissAsk();
    if (res && res.dismissed) break;
  }
  const ans = await askPromise;
  return { res, ans };
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)
	e.HasDesktopShell = func() bool { return false }

	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded {
		t.Fatalf("expected succeeded, got %s (%s)", done.State, done.Error)
	}
	if done.Question != nil {
		t.Fatalf("expected pending question cleared, got %+v", done.Question)
	}
	if !strings.Contains(string(done.Result), `"dismissed":true`) || !strings.Contains(string(done.Result), `"ans":"__dismissed__"`) {
		t.Fatalf("unexpected result: %s", done.Result)
	}
}

func TestAskWithMarkdownAndDynamicFields(t *testing.T) {
	script := `
import { app } from "cage:app";
export default app(async ({ cage }) => {
  const answer = await cage.ask({
    title: "AI 需要确认表单",
    markdown: "## 检查结果\n- 发现验证框\n\n请填写以下信息",
    fields: [
      { name: "code", label: "验证码", type: "text", required: true },
      { name: "mode", label: "模式", type: "select", options: [{ value: "fast", label: "快速" }] },
      { name: "agree", label: "确认", type: "checkbox", default: false },
    ],
    options: [{ value: "submit", label: "提交" }],
    text: true,
  });
  return JSON.parse(answer);
});`
	e, _, _ := newTestEngine(t, appFiles(askManifest, script))
	installAndGrant(t, e)
	r, err := e.StartRun("demo", "go", map[string]any{"email": "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	q := waitForQuestion(t, e, r.ID)
	if !strings.Contains(q.Markdown, "## 检查结果") || len(q.Fields) != 3 || q.Fields[0].Name != "code" {
		t.Fatalf("unexpected question: %+v", q)
	}
	if err := e.Answer(r.ID, `{"option":"submit","fields":{"code":"123456","mode":"fast","agree":true},"text":"ok"}`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", done.State, done.Error, done.Stack)
	}
	if !strings.Contains(string(done.Result), `"code":"123456"`) || !strings.Contains(string(done.Result), `"option":"submit"`) {
		t.Fatalf("unexpected result: %s", done.Result)
	}
}
