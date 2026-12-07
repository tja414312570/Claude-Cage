package hubserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

func TestLifecycleCommandIdempotencySurvivesJobCompletion(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("test", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	url := "/api/v1/instances/" + inst.ID + "/actions/"
	submit := func(action string) (int, string) {
		w := do(s, "POST", url+action, "", true, "Idempotency-Key", "same-request")
		var reply struct {
			ID string `json:"operation_id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply.ID
	}
	code, first := submit("start")
	if code != 200 || first == "" {
		t.Fatalf("submit: %d %q", code, first)
	}
	if code, second := submit("start"); code != 200 || second != first {
		t.Fatalf("replay: %d %s, want %s", code, second, first)
	}
	if code, _ := submit("stop"); code != http.StatusConflict {
		t.Fatalf("changed request: %d", code)
	}
}

func TestBatchCreateResumesPersistedPlanWithoutAllocatingNewNames(t *testing.T) {
	s, _ := testServer(t)
	const body = `{"action":"batch-create","prefix":"qa","proxies":["0000000a"],"count":2}`
	submit := func(payload string) *httptest.ResponseRecorder {
		return do(s, "POST", "/api/instances", payload, true, "Idempotency-Key", "batch-request")
	}
	first := submit(body)
	if first.Code != http.StatusOK {
		t.Fatalf("create: %d %s", first.Code, first.Body.String())
	}
	files, err := filepath.Glob(filepath.Join(Dir(s.Root), "batch-requests", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one durable plan: %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var receipt batchCreateReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || !receipt.Complete || len(receipt.Created) != 2 {
		t.Fatalf("expected two created instances: %+v, %v", receipt, err)
	}
	// Simulate losing the batch completion write after the instance registry
	// committed both entries.
	receipt.Complete, receipt.Created, receipt.Failed = false, nil, nil
	data, _ = json.Marshal(receipt)
	if err := os.WriteFile(files[0], data, 0o600); err != nil {
		t.Fatal(err)
	}
	recovered := submit(body)
	if recovered.Code != http.StatusOK || recovered.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s, want %s", recovered.Code, recovered.Body.String(), first.Body.String())
	}
	registered, err := s.Instances.Registered()
	if err != nil || len(registered) != 2 || !reflect.DeepEqual([]string{registered[0].Name, registered[1].Name}, []string{"qa-01", "qa-02"}) {
		t.Fatalf("unexpected instance registry: %+v, %v", registered, err)
	}
	if mismatch := submit(`{"action":"batch-create","proxies":["0000000a"],"count":3}`); mismatch.Code != http.StatusConflict {
		t.Fatalf("changed request: %d %s", mismatch.Code, mismatch.Body.String())
	}
}

type queuedController struct {
	fakeController
	started chan string
	release chan struct{}
}

func (c *queuedController) Start(ctx context.Context, profile string, _, _ io.Writer) error {
	c.started <- profile
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestHostQueuesTenStartsAndCanCancelWithoutBooting(t *testing.T) {
	s, fake := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.lifetime = ctx
	controller := &queuedController{fakeController: fake, started: make(chan string, 10), release: make(chan struct{}, 10)}
	s.Instances.Controller = controller
	var submitted []string
	for _, name := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"} {
		inst, err := s.Instances.Create(name, "Tokyo")
		if err != nil {
			t.Fatal(err)
		}
		_, op, err := s.startInstanceAction(instanceRequest{Action: "start", Instance: inst.ID})
		if err != nil || op.State != operations.Queued {
			t.Fatalf("queue %s: %+v %v", name, op, err)
		}
		submitted = append(submitted, op.ID)
		if len(submitted) == 1 {
			select {
			case <-controller.started:
			case <-time.After(2 * time.Second):
				t.Fatal("first job did not start")
			}
		}
	}
	select {
	case profile := <-controller.started:
		t.Fatalf("queued job started while host slot was occupied: %s", profile)
	default:
	}
	if _, err := s.operations().cancel(submitted[9]); err != nil {
		t.Fatal(err)
	}
	for range 9 {
		controller.release <- struct{}{}
	}
	deadline := time.Now().Add(4 * time.Second)
	for !s.operations().idle() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !s.operations().idle() {
		t.Fatal("queue did not drain")
	}
	op, err := s.operations().get(submitted[9])
	if err != nil || op.State != operations.Cancelled || len(controller.started) != 8 {
		t.Fatalf("queued cancellation reached boot or disappeared: %+v %v", op, err)
	}
}

func TestInterruptedStopIsConfirmedWithoutReplayingCommand(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("previous", "Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	id, err := operations.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := operations.New(s.Root).Create(operations.Operation{ID: id, Kind: "stop", InstanceID: inst.ID,
		State: operations.Running, Origin: operations.OriginHub, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s.reconcileInterrupted(context.Background())
	op, err := s.operations().get(id)
	if err != nil || op.State != operations.Succeeded || op.Phase != "reconciled" || op.Observed != "stopped" {
		t.Fatalf("recovery did not inspect stopped state: %+v %v", op, err)
	}
}

func TestCreateAndSettingsValidateCompleteSpecificationBeforePublication(t *testing.T) {
	s, _ := testServer(t)
	created := do(s, "POST", "/api/instances", `{"action":"create","name":"complete","proxy":"Tokyo","features":{"preset":"browser"},"resources":{"memory_gib":1,"cpus":1}}`, true)
	if created.Code != 200 {
		t.Fatalf("configured create: %d %s", created.Code, created.Body.String())
	}
	inst, err := s.Instances.Resolve("complete")
	if err != nil {
		t.Fatal(err)
	}
	features, err := cage.LoadInstanceFeatures(s.Instances.ConfigPath(inst))
	if err != nil || features.Preset != "browser" {
		t.Fatalf("preset not present at publication: %+v %v", features, err)
	}
	path := "/api/instances/" + inst.ID + "/settings"
	invalid := do(s, "PUT", path, `{"name":"incorrect","resources":{"memory_gib":-1,"cpus":1}}`, true)
	if invalid.Code == 200 {
		t.Fatal("invalid settings saved")
	}
	if current, _ := s.Instances.Resolve(inst.ID); current.Name != inst.Name {
		t.Fatal("invalid save changed the name")
	}
	if w := do(s, "PUT", path, `{"name":"committed","revision":0}`, true); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "PUT", path, `{"name":"stale","revision":0}`, true); w.Code != 409 {
		t.Fatalf("stale save: %d %s", w.Code, w.Body.String())
	}
}
