package hubserver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v
}

func TestPlatformAPIRunsAnInstanceActionAsAnOperation(t *testing.T) {
	s, _ := testServer(t)
	created := do(s, "POST", "/api/instances", `{"action":"create","name":"demo","proxy":"Tokyo"}`, true)
	if created.Code != 200 {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	inst := decode[struct {
		ID string `json:"id"`
	}](t, created.Body.Bytes())
	action := do(s, "POST", "/api/v1/instances/"+inst.ID+"/actions/stop", "", true)
	if action.Code != 200 {
		t.Fatalf("action: %d %s", action.Code, action.Body.String())
	}
	accepted := decode[struct {
		OperationID string `json:"operation_id"`
		State       string `json:"state"`
	}](t, action.Body.Bytes())
	if accepted.OperationID == "" || accepted.State != "running" {
		t.Fatalf("accepted: %+v", accepted)
	}
	var op operationView
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		res := do(s, "GET", "/api/v1/operations/"+accepted.OperationID, "", true)
		if res.Code != 200 {
			t.Fatalf("operation: %d %s", res.Code, res.Body.String())
		}
		op = decode[operationView](t, res.Body.Bytes())
		if !op.Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if op.Running || op.State != operations.Succeeded || op.Kind != "stop" || op.InstanceID != inst.ID {
		t.Fatalf("operation did not finish: %+v", op)
	}
	list := do(s, "GET", "/api/v1/operations", "", true)
	got := decode[struct {
		Operations []operationView `json:"operations"`
	}](t, list.Body.Bytes())
	if len(got.Operations) != 1 || got.Operations[0].ID != accepted.OperationID {
		t.Errorf("list: %+v", got.Operations)
	}
	detail := do(s, "GET", "/api/v1/instances/"+inst.ID, "", true)
	if detail.Code != 200 {
		t.Fatalf("detail: %d %s", detail.Code, detail.Body.String())
	}
}

func TestPlatformAPIReportsARestartedOperationAsInterrupted(t *testing.T) {
	s, _ := testServer(t)
	store := operations.New(s.Root)
	id, _ := operations.NewID()
	if err := store.Create(operations.Operation{ID: id, Kind: "start", State: operations.Running, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// The first use of the runner performs recovery.
	res := do(s, "GET", "/api/v1/operations/"+id, "", true)
	if res.Code != 200 {
		t.Fatalf("operation: %d %s", res.Code, res.Body.String())
	}
	op := decode[operationView](t, res.Body.Bytes())
	if op.State != operations.Interrupted || op.Running {
		t.Errorf("recovery: %+v", op)
	}
}
