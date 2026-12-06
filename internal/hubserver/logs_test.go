package hubserver

import (
	"encoding/json"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

func TestHubLogsReturnsRecentRecordsAndFiltersByLevel(t *testing.T) {
	s, _ := testServer(t)
	store := diagnostics.New(Dir(s.Root))
	for _, record := range []struct{ level, message string }{
		{"info", "service started"},
		{"warn", "slow answer"},
		{"error", "core failed"},
	} {
		if err := store.Record(record.level, "hub", record.message); err != nil {
			t.Fatal(err)
		}
	}
	w := do(s, "GET", "/api/logs", "", true)
	if w.Code != 200 {
		t.Fatalf("logs: %d %s", w.Code, w.Body.String())
	}
	var all struct {
		Events        []diagnostics.Event `json:"events"`
		RetentionDays int                 `json:"retention_days"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Events) != 3 || all.RetentionDays == 0 {
		t.Fatalf("all events: %+v", all)
	}
	if all.Events[0].Message != "service started" || all.Events[2].Message != "core failed" {
		t.Errorf("order: %+v", all.Events)
	}

	w = do(s, "GET", "/api/logs?level=warn", "", true)
	var warned struct {
		Events []diagnostics.Event `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &warned); err != nil {
		t.Fatal(err)
	}
	if len(warned.Events) != 2 || warned.Events[0].Level != "warn" {
		t.Fatalf("warn and above: %+v", warned.Events)
	}

	w = do(s, "GET", "/api/logs?level=error", "", true)
	var errorsOnly struct {
		Events []diagnostics.Event `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &errorsOnly); err != nil {
		t.Fatal(err)
	}
	if len(errorsOnly.Events) != 1 || errorsOnly.Events[0].Message != "core failed" {
		t.Fatalf("errors only: %+v", errorsOnly.Events)
	}

	if w := do(s, "GET", "/api/logs?level=nope", "", true); w.Code != 400 {
		t.Errorf("an unknown level must be refused: %d", w.Code)
	}
	if w := do(s, "GET", "/api/logs", "", false); w.Code != 401 {
		t.Errorf("logs without a session: %d", w.Code)
	}
}
