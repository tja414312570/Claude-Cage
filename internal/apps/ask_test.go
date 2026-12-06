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
