package apps

import (
	"context"
	"testing"
	"testing/fstest"
	"time"
)

// A run an automation starts records its trigger, and whoever watches it is
// told when it ends without polling.
func TestTriggeredRunRecordsItsTriggerAndReportsItsEnd(t *testing.T) {
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), `export default async () => 1;`))
	installAndGrant(t, e)
	finished := make(chan Run, 4)
	e.OnRunFinished = func(r Run) { finished <- r }

	run, err := e.StartTriggeredRun("demo", "go", nil, TriggerRef{Type: "schedule", ID: "s1", Name: "检测", Attempt: 2})
	if err != nil {
		t.Fatal(err)
	}
	if run.Trigger == nil || run.Trigger.ID != "s1" || run.Trigger.Attempt != 2 {
		t.Fatalf("trigger = %+v", run.Trigger)
	}
	done, err := e.Done(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the run never ended")
	}
	select {
	case ended := <-finished:
		if ended.ID != run.ID || ended.State != StateSucceeded || ended.Trigger == nil {
			t.Fatalf("finished run = %+v", ended)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("OnRunFinished was not called")
	}
	// A run that already ended still gives a closed channel.
	again, err := e.Done(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-again:
	default:
		t.Fatal("an ended run's channel is open")
	}
	if _, err = e.Done("no-such-run"); err == nil {
		t.Fatal("an unknown run gave a channel")
	}

	// A run the person starts has no trigger, and it is reported too.
	manual, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	if manual.Trigger != nil {
		t.Fatalf("a manual run has a trigger: %+v", manual.Trigger)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = e.Wait(ctx, manual.ID, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case ended := <-finished:
		if ended.ID != manual.ID || ended.Trigger != nil {
			t.Fatalf("manual run = %+v", ended)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a manual run was not reported")
	}
}

// The store keeps a run's trigger so a restart still shows what started it.
func TestTriggeredRunKeepsItsTriggerOnDisk(t *testing.T) {
	e, _, _ := newTestEngine(t, fstest.MapFS{})
	if err := writeJSONFile(e.dir("runs", "r1", "run.json"), Run{
		ID: "r1", App: "demo", Action: "go", State: StateSucceeded,
		Trigger: &TriggerRef{Type: "subscription", ID: "sub1", Name: "启动后"},
	}); err != nil {
		t.Fatal(err)
	}
	d, err := e.Get("r1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Trigger == nil || d.Trigger.ID != "sub1" {
		t.Fatalf("trigger after reload = %+v", d.Trigger)
	}
}
