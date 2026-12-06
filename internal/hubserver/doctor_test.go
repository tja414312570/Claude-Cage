package hubserver

import (
	"encoding/json"
	"testing"
)

func TestHubDoctorReportsEveryCheck(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"doctor","proxy":"Tokyo"}`, true); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	w := do(s, "GET", "/api/doctor", "", true)
	if w.Code != 200 {
		t.Fatalf("doctor: %d %s", w.Code, w.Body.String())
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, check := range report.Checks {
		seen[check.ID] = check.State
		if check.State == "" {
			t.Errorf("check %s has no state", check.ID)
		}
	}
	for _, id := range []string{"version", "base", "proxy", "instances", "memory", "core", "operations", "mcp"} {
		if _, ok := seen[id]; !ok {
			t.Errorf("doctor did not report %q: %+v", id, seen)
		}
	}
	// A test Hub has no built base environment, so the report is not clean.
	if report.OK {
		t.Errorf("an unbuilt base must not report ok: %+v", report)
	}
	if w := do(s, "GET", "/api/doctor", "", false); w.Code != 401 {
		t.Errorf("doctor without a session: %d", w.Code)
	}
}
