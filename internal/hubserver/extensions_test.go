package hubserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
)

func TestExtensionsListShowsInstalledApps(t *testing.T) {
	s, _ := testServer(t)
	s.Apps = apps.New(context.Background(), s.Root, s.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	}, apps.InProcessLauncher)
	if w := do(s, "GET", "/api/extensions", "", false); w.Code != 401 {
		t.Fatalf("extensions without a session: %d", w.Code)
	}
	if w := do(s, "POST", "/api/apps", `{"action":"install","name":"douyin-browse"}`, true); w.Code != 200 {
		t.Fatalf("install %d %s", w.Code, w.Body)
	}
	w := do(s, "GET", "/api/extensions", "", true)
	if w.Code != 200 {
		t.Fatalf("extensions %d %s", w.Code, w.Body)
	}
	var reply struct {
		Extensions []extensionView `json:"extensions"`
		Unreadable int             `json:"unreadable"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	// The test root has no instance, so nothing was skipped.
	if reply.Unreadable != 0 {
		t.Fatalf("unreadable %d", reply.Unreadable)
	}
	for _, extension := range reply.Extensions {
		if extension.Kind == "app" && extension.ID == "douyin-browse" {
			if extension.Scope != "hub" || extension.Owner != "Hub" {
				t.Fatalf("app scope %q owner %q", extension.Scope, extension.Owner)
			}
			return
		}
	}
	t.Fatalf("the installed app is missing: %s", w.Body)
}
