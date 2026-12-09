package workbench

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserSessionStateValidationAndCapabilities(t *testing.T) {
	srv := &Server{ready: true}
	if _, err := srv.browserAction(context.Background(), "session-state", nil); err == nil {
		t.Fatal("expected nil input rejection")
	}
	if _, err := srv.browserAction(context.Background(), "session-state", &browserInput{Mode: "bogus"}); err == nil {
		t.Fatal("expected invalid mode rejection")
	}
	if _, err := srv.browserAction(context.Background(), "session-state", &browserInput{Mode: "export"}); err == nil {
		t.Fatal("expected empty domains rejection")
	}
	if _, err := srv.browserAction(context.Background(), "session-state", &browserInput{Mode: "import"}); err == nil {
		t.Fatal("expected missing state rejection")
	}

	var found bool
	for _, op := range AgentOperations() {
		if op.Name == "browser.session-state" {
			found = true
			if op.path != "/api/browser/session-state" || !op.Mutates {
				t.Fatalf("unexpected operation metadata: %+v", op)
			}
		}
	}
	if !found {
		t.Fatal("browser.session-state missing from AgentOperations()")
	}

	raw, err := json.Marshal(browserInput{
		Mode:         "import",
		TargetOrigin: "https://mail.proton.me",
		State:        json.RawMessage(`{"cookies":[]}`),
	})
	if err != nil || !strings.Contains(string(raw), `"targetOrigin":"https://mail.proton.me"`) {
		t.Fatalf("unexpected browserInput JSON encoding: %s err=%v", raw, err)
	}
}
