package hubserver

import (
	"context"
	"encoding/json"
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
