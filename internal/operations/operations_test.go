package operations

import (
	"errors"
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
