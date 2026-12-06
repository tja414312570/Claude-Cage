package automation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type fakeRunner struct {
	mu       sync.Mutex
	runs     map[string]apps.RunDetail
	done     map[string]chan struct{}
	starts   []apps.TriggerRef
	ids      []string
	startErr error
	seq      int
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{runs: map[string]apps.RunDetail{}, done: map[string]chan struct{}{}}
}

func (f *fakeRunner) StartTriggeredRun(name, action string, inputs map[string]any, trigger apps.TriggerRef) (apps.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return apps.Run{}, f.startErr
	}
	f.seq++
	id := fmt.Sprintf("run-%d", f.seq)
	f.starts = append(f.starts, trigger)
	f.ids = append(f.ids, id)
	run := apps.Run{ID: id, App: name, Action: action, State: apps.StateRunning}
	f.runs[id] = apps.RunDetail{Run: run}
	f.done[id] = make(chan struct{})
	return run, nil
}

func (f *fakeRunner) Done(id string) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.done[id]
	if !ok {
		return nil, errors.New("no such run")
	}
	return ch, nil
}

func (f *fakeRunner) Get(id string, after int) (apps.RunDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.runs[id]
	if !ok {
		return apps.RunDetail{}, errors.New("no such run")
	}
	return d, nil
}

func (f *fakeRunner) end(id, state, errText string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.runs[id]
	d.State, d.Error = state, errText
	f.runs[id] = d
	if ch, ok := f.done[id]; ok {
		close(ch)
		delete(f.done, id)
	}
}

func (f *fakeRunner) started() []apps.TriggerRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]apps.TriggerRef(nil), f.starts...)
}

func (f *fakeRunner) runIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ids...)
}

// endAll ends every run that is still open.
func (f *fakeRunner) endAll(state, errText string) {
	for _, id := range f.runIDs() {
		f.mu.Lock()
		_, open := f.done[id]
		f.mu.Unlock()
		if open {
			f.end(id, state, errText)
		}
	}
}

type fakeInstances struct{ inst instances.Instance }

func (f fakeInstances) Resolve(string) (instances.Instance, error) { return f.inst, nil }

// waitIdle waits until no automation is running.
func waitIdle(t *testing.T, s *Scheduler) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		busy := len(s.running) > 0
		s.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("an automation is still running")
}

func TestNextTimeComputesIntervalAndDaily(t *testing.T) {
	from := time.Date(2026, 12, 6, 10, 30, 0, 0, time.Local) // a Sunday
	next, err := NextTime(Trigger{Type: "interval", Minutes: 15}, from)
	if err != nil || !next.Equal(from.Add(15*time.Minute)) {
		t.Fatalf("interval next = %v %v", next, err)
	}
	// The same day when the time is still ahead.
	next, err = NextTime(Trigger{Type: "daily", At: "11:00"}, from)
	if err != nil || !next.Equal(time.Date(2026, 12, 6, 11, 0, 0, 0, time.Local)) {
		t.Fatalf("daily next = %v %v", next, err)
	}
	// Tomorrow when it already passed.
	next, err = NextTime(Trigger{Type: "daily", At: "09:00"}, from)
	if err != nil || !next.Equal(time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local)) {
		t.Fatalf("next day = %v %v", next, err)
	}
	// Weekdays only: Sunday is skipped for Monday.
	next, err = NextTime(Trigger{Type: "daily", At: "09:00", Weekdays: []int{1}}, from)
	if err != nil || next.Weekday() != time.Monday {
		t.Fatalf("weekday next = %v %v", next, err)
	}
	for _, bad := range []Trigger{{Type: "interval"}, {Type: "daily", At: "25:00"}, {Type: "weekly"}} {
		if _, err = NextTime(bad, from); err == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
}

func TestScheduleRetriesAFailedRunAndThenStops(t *testing.T) {
	runner := newFakeRunner()
	s := New(runner, fakeInstances{}, t.TempDir())
	if _, err := s.SaveSchedule(Schedule{
		Name: "检测", Enabled: true, App: "demo", Action: "check",
		Trigger: Trigger{Type: "interval", Minutes: 60},
		Retry:   Retry{MaxAttempts: 3, BackoffSeconds: 0},
	}); err != nil {
		t.Fatal(err)
	}
	schedules, _ := s.List()
	id := schedules[0].ID
	// Its moment has come.
	s.mu.Lock()
	s.schedules[0].NextAt = time.Now().Add(-time.Second)
	s.mu.Unlock()

	for attempt := 1; attempt <= 3; attempt++ {
		s.fireDue()
		starts := runner.started()
		if len(starts) != attempt || starts[attempt-1].Attempt != attempt {
			t.Fatalf("attempt %d: starts = %+v", attempt, starts)
		}
		runner.end(runner.runIDs()[attempt-1], apps.StateFailed, "boom")
		waitIdle(t, s)
	}
	// The third failure is the last: nothing is due any more.
	s.fireDue()
	waitIdle(t, s)
	if len(runner.started()) != 3 {
		t.Fatalf("a fourth attempt ran: %+v", runner.started())
	}
	schedules, _ = s.List()
	if schedules[0].LastState != apps.StateFailed || schedules[0].LastError != "boom" || schedules[0].LastAttempt != 3 {
		t.Fatalf("schedule after the last failure: %+v", schedules[0])
	}
	// A success clears the attempt counter.
	s.retryAt = map[string]time.Time{}
	s.start(KindSchedule, id, 1)
	runner.end(runner.runIDs()[3], apps.StateSucceeded, "")
	waitIdle(t, s)
	schedules, _ = s.List()
	if schedules[0].LastState != apps.StateSucceeded || schedules[0].LastAttempt != 0 {
		t.Fatalf("schedule after success: %+v", schedules[0])
	}
}

func TestBusyStartDoesNotSpendAnAttempt(t *testing.T) {
	runner := newFakeRunner()
	runner.startErr = errors.New("同时最多运行 4 个应用，请等其他运行结束")
	s := New(runner, fakeInstances{}, t.TempDir())
	if _, err := s.SaveSchedule(Schedule{
		Name: "检测", Enabled: true, App: "demo", Action: "check",
		Trigger: Trigger{Type: "interval", Minutes: 60},
		Retry:   Retry{MaxAttempts: 1, BackoffSeconds: 0},
	}); err != nil {
		t.Fatal(err)
	}
	schedules, _ := s.List()
	s.start(KindSchedule, schedules[0].ID, 1)
	waitIdle(t, s)
	schedules, _ = s.List()
	if schedules[0].LastAttempt != 1 {
		t.Fatalf("a busy start spent an attempt: %+v", schedules[0])
	}
	if at, ok := s.retryAt[KindSchedule+":"+schedules[0].ID]; !ok || time.Until(at) > 40*time.Second {
		t.Fatalf("a busy start was not requeued: %v %v", at, ok)
	}
	// With no retry budget left it is still requeued, because being busy is
	// not a failure of the action.
	runner.startErr = nil
	s.mu.Lock()
	s.retryAt[KindSchedule+":"+schedules[0].ID] = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.fireDue()
	if len(runner.started()) != 1 {
		t.Fatalf("the requeued run did not start: %+v", runner.started())
	}
	runner.endAll(apps.StateSucceeded, "")
	waitIdle(t, s)
}

func TestSubscriptionHonoursCooldownAndMatch(t *testing.T) {
	runner := newFakeRunner()
	inst := instances.Instance{ID: "ab12cd", Name: "日本-01", Group: "日本", Tags: []string{"prod"}}
	s := New(runner, fakeInstances{inst: inst}, t.TempDir())
	save := func(name string, match Match, cooldown int) string {
		t.Helper()
		sub, err := s.SaveSubscription(Subscription{
			Name: name, Enabled: true, Event: EventInstanceStarted, Match: match,
			App: "demo", Action: "check", CooldownSeconds: cooldown,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sub.ID
	}
	save("同组", Match{Group: "日本"}, 60)
	save("别的组", Match{Group: "美国"}, 0)
	save("带标签", Match{Tag: "prod"}, 0)

	s.handleEvent(Event{Kind: EventInstanceStarted, Instance: "ab12cd"})
	if got := len(runner.started()); got != 2 {
		t.Fatalf("started %d subscriptions, want 2 (group and tag)", got)
	}
	runner.endAll(apps.StateSucceeded, "")
	waitIdle(t, s)
	// A second event inside the cooldown starts only the one without one.
	s.handleEvent(Event{Kind: EventInstanceStarted, Instance: "ab12cd"})
	starts := runner.started()
	if len(starts) != 3 {
		t.Fatalf("second event started %d runs: %+v", len(starts), starts)
	}
	runner.endAll(apps.StateSucceeded, "")
	waitIdle(t, s)
	// Another event kind starts nothing.
	s.handleEvent(Event{Kind: EventInstanceStopped, Instance: "ab12cd"})
	waitIdle(t, s)
	if len(runner.started()) != 3 {
		t.Fatalf("an unrelated event started a run: %+v", runner.started())
	}
}

func TestRestartDoesNotReplayMissedMoments(t *testing.T) {
	root := t.TempDir()
	runner := newFakeRunner()
	first := New(runner, fakeInstances{}, root)
	saved, err := first.SaveSchedule(Schedule{
		Name: "检测", Enabled: true, App: "demo", Action: "check",
		Trigger: Trigger{Type: "interval", Minutes: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The moment passed while the Hub was not running.
	first.mu.Lock()
	first.schedules[0].NextAt = time.Now().Add(-time.Hour)
	first.schedules[0].LastState = apps.StateRunning
	first.mu.Unlock()
	first.persist()

	second := New(newFakeRunner(), fakeInstances{}, root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go second.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		second.mu.Lock()
		loaded := len(second.schedules) == 1
		second.mu.Unlock()
		if loaded {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	second.mu.Lock()
	item := second.schedules[0]
	second.mu.Unlock()
	if item.ID != saved.ID {
		t.Fatalf("the schedule was not loaded: %+v", item)
	}
	if !item.NextAt.After(time.Now()) {
		t.Fatalf("a missed moment was kept: %v", item.NextAt)
	}
	if item.LastState != apps.StateInterrupted {
		t.Fatalf("an unfinished run was not marked: %+v", item)
	}
	time.Sleep(150 * time.Millisecond)
	if len(second.runner.(*fakeRunner).started()) != 0 {
		t.Fatal("a missed moment was replayed")
	}
}

func TestChecksRefuseBadAutomations(t *testing.T) {
	s := New(newFakeRunner(), fakeInstances{}, t.TempDir())
	for name, schedule := range map[string]Schedule{
		"no name":     {App: "a", Action: "b", Trigger: Trigger{Type: "interval", Minutes: 1}},
		"no app":      {Name: "n", Trigger: Trigger{Type: "interval", Minutes: 1}},
		"bad trigger": {Name: "n", App: "a", Action: "b", Trigger: Trigger{Type: "cron"}},
		"bad minutes": {Name: "n", App: "a", Action: "b", Trigger: Trigger{Type: "interval", Minutes: 0}},
		"bad retry":   {Name: "n", App: "a", Action: "b", Trigger: Trigger{Type: "interval", Minutes: 1}, Retry: Retry{MaxAttempts: 99}},
	} {
		if _, err := s.SaveSchedule(schedule); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	for name, sub := range map[string]Subscription{
		"no event":  {Name: "n", App: "a", Action: "b"},
		"bad event": {Name: "n", App: "a", Action: "b", Event: "instance.exploded"},
	} {
		if _, err := s.SaveSubscription(sub); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if err := s.Delete(KindSchedule, "nope"); err == nil {
		t.Fatal("deleting an unknown automation was accepted")
	}
	if err := s.RunNow(KindSchedule, "nope"); err == nil {
		t.Fatal("running an unknown automation was accepted")
	}
}
