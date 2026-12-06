package operations

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func newOperation(t *testing.T, state State, at time.Time) Operation {
	t.Helper()
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	return Operation{ID: id, Kind: "start", State: state, CreatedAt: at}
}

func TestRecordsAreDurableAndNewestFirst(t *testing.T) {
	store := New(t.TempDir())
	old := newOperation(t, Succeeded, time.Now().Add(-time.Minute))
	newer := newOperation(t, Running, time.Now())
	for _, op := range []Operation{old, newer} {
		if err := store.Create(op); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.Get(newer.ID)
	if err != nil || got.ID != newer.ID || got.State != Running {
		t.Fatalf("get: %+v %v", got, err)
	}
	list, err := store.List()
	if err != nil || len(list) != 2 || list[0].ID != newer.ID {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := store.Get("0000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing record: %v", err)
	}
}

func TestUpdateAndInterruptUnfinished(t *testing.T) {
	store := New(t.TempDir())
	running := newOperation(t, Running, time.Now())
	if err := store.Create(running); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(running.ID, func(op *Operation) error {
		op.Message = "installing"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	n, err := store.InterruptUnfinished("hub restarted")
	if err != nil || n != 1 {
		t.Fatalf("interrupt: %d %v", n, err)
	}
	got, _ := store.Get(running.ID)
	if got.State != Interrupted || got.Error != "hub restarted" || got.FinishedAt == nil {
		t.Errorf("interrupted record: %+v", got)
	}
}

func TestPruneKeepsRunningAndTheNewestFinished(t *testing.T) {
	store := New(t.TempDir())
	now := time.Now()
	live := newOperation(t, Running, now.Add(-3*time.Hour))
	first := newOperation(t, Succeeded, now.Add(-2*time.Hour))
	second := newOperation(t, Succeeded, now.Add(-time.Hour))
	third := newOperation(t, Failed, now)
	for _, op := range []Operation{live, first, second, third} {
		if err := store.Create(op); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Prune(2); err != nil {
		t.Fatal(err)
	}
	list, _ := store.List()
	if len(list) != 3 {
		t.Fatalf("kept %d records: %+v", len(list), list)
	}
	for _, op := range list {
		if op.ID == first.ID {
			t.Error("the oldest finished record was not pruned")
		}
	}
}

// deadPID is a process that has already exited.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestNoSuchTest")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestRecorderWritesWhatTheHubLists(t *testing.T) {
	root := t.TempDir()
	id, finish, err := NewRecorder(root).Begin("start", "inst-1", "日本-01", OriginMCP)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := New(root).List()
	if len(list) != 1 || list[0].ID != id || !list[0].Running() {
		t.Fatalf("running record: %+v", list)
	}
	if list[0].Origin != OriginMCP || list[0].PID != os.Getpid() || list[0].Exe == "" || list[0].Version == "" {
		t.Errorf("provenance: %+v", list[0])
	}
	finish(nil, "started")
	got, err := New(root).Get(id)
	if err != nil || got.State != Succeeded || got.Output != "started" || got.FinishedAt == nil {
		t.Fatalf("finished record: %+v %v", got, err)
	}
}

func TestRecorderRecordsAFailure(t *testing.T) {
	root := t.TempDir()
	id, finish, err := NewRecorder(root).Begin("stop", "inst-1", "日本-01", OriginCLI)
	if err != nil {
		t.Fatal(err)
	}
	finish(errors.New("boom"), "output")
	got, _ := New(root).Get(id)
	if got.State != Failed || got.Error != "boom" || got.Phase != "failed" {
		t.Fatalf("failed record: %+v", got)
	}
}

func TestForeignRunningOnlyBlocksForALiveProcess(t *testing.T) {
	store := New(t.TempDir())
	live := newOperation(t, Running, time.Now())
	live.InstanceID, live.Origin, live.PID = "inst-1", OriginMCP, os.Getpid()
	gone := newOperation(t, Running, time.Now())
	gone.InstanceID, gone.Origin, gone.PID = "inst-1", OriginCLI, deadPID(t)
	own := newOperation(t, Running, time.Now())
	own.InstanceID, own.Origin, own.PID = "inst-1", OriginHub, os.Getpid()
	for _, op := range []Operation{live, gone, own} {
		if err := store.Create(op); err != nil {
			t.Fatal(err)
		}
	}
	op, blocked, err := store.ForeignRunning("inst-1", OriginHub)
	if err != nil || !blocked || op.ID != live.ID {
		t.Fatalf("live foreign job: %+v %v %v", op, blocked, err)
	}
	// From MCP's side the live Hub job is the foreign one; its own job is not.
	op, blocked, err = store.ForeignRunning("inst-1", OriginMCP)
	if err != nil || !blocked || op.ID != own.ID {
		t.Fatalf("live Hub job seen from MCP: %+v %v %v", op, blocked, err)
	}
	if _, blocked, _ := store.ForeignRunning("inst-2", OriginHub); blocked {
		t.Error("another instance must not block")
	}
	alone := New(t.TempDir())
	only := newOperation(t, Running, time.Now())
	only.InstanceID, only.Origin, only.PID = "inst-3", OriginMCP, os.Getpid()
	if err := alone.Create(only); err != nil {
		t.Fatal(err)
	}
	if _, blocked, _ := alone.ForeignRunning("inst-3", OriginMCP); blocked {
		t.Error("the origin's own job must not block it")
	}
}

func TestInterruptUnfinishedLeavesALiveForeignJobAlone(t *testing.T) {
	store := New(t.TempDir())
	live := newOperation(t, Running, time.Now())
	live.Origin, live.PID = OriginMCP, os.Getpid()
	gone := newOperation(t, Running, time.Now())
	gone.Origin, gone.PID = OriginCLI, deadPID(t)
	hubJob := newOperation(t, Running, time.Now())
	hubJob.Origin, hubJob.PID = OriginHub, os.Getpid()
	for _, op := range []Operation{live, gone, hubJob} {
		if err := store.Create(op); err != nil {
			t.Fatal(err)
		}
	}
	n, err := store.InterruptUnfinished("hub restarted")
	if err != nil || n != 2 {
		t.Fatalf("interrupted %d records: %v", n, err)
	}
	if got, _ := store.Get(live.ID); got.State != Running {
		t.Errorf("a live MCP job was interrupted: %+v", got)
	}
	if got, _ := store.Get(gone.ID); got.State != Interrupted {
		t.Errorf("a dead CLI job was kept: %+v", got)
	}
	if got, _ := store.Get(hubJob.ID); got.State != Interrupted {
		t.Errorf("the Hub's own job was kept: %+v", got)
	}
}
