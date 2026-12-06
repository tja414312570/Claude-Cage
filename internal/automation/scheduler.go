package automation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// Runner starts app actions and reports when they end.
type Runner interface {
	StartTriggeredRun(name, action string, inputs map[string]any, trigger apps.TriggerRef) (apps.Run, error)
	Done(id string) (<-chan struct{}, error)
	Get(id string, after int) (apps.RunDetail, error)
}

// Instances resolves an instance id for event matching.
type Instances interface {
	Resolve(selector string) (instances.Instance, error)
}

// Scheduler fires the schedules and subscriptions of one root. It never
// catches up on a moment that passed while the Hub was not running.
type Scheduler struct {
	runner Runner
	insts  Instances
	store  *Store

	mu        sync.Mutex
	schedules []Schedule
	subs      []Subscription
	running   map[string]bool
	retryAt   map[string]time.Time
	events    chan Event
	wake      chan struct{}
	started   bool
	ctx       context.Context
}

// New makes a scheduler for root.
func New(runner Runner, insts Instances, root string) *Scheduler {
	return &Scheduler{
		runner: runner, insts: insts, store: NewStore(root),
		running: map[string]bool{}, retryAt: map[string]time.Time{},
		events: make(chan Event, 64), wake: make(chan struct{}, 1),
		ctx: context.Background(),
	}
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func (s *Scheduler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Fire tells the scheduler that something happened. It never blocks: a full
// queue drops the event and says so in the diagnostics log.
func (s *Scheduler) Fire(event Event) {
	if event.Kind == "" {
		return
	}
	select {
	case s.events <- event:
		s.signal()
	default:
		diagnostics.Log("warn", "automation", "事件队列已满，已丢弃："+event.Kind)
	}
}

// Run loads what is stored and keeps firing until ctx ends.
func (s *Scheduler) Run(ctx context.Context) error {
	schedules, subs, err := s.store.Load()
	if err != nil {
		return err
	}
	now := time.Now()
	s.mu.Lock()
	s.started = true
	s.ctx = ctx
	for i := range schedules {
		// A run that was still going when the Hub stopped is over; its moment
		// is not replayed.
		if schedules[i].LastState == apps.StateRunning {
			schedules[i].LastState = apps.StateInterrupted
			schedules[i].LastError = "管理中心重启，这次运行被中断"
		}
		if next, nextErr := NextTime(schedules[i].Trigger, now); nextErr == nil {
			schedules[i].NextAt = next
		} else {
			schedules[i].Enabled = false
			schedules[i].LastError = nextErr.Error()
		}
	}
	for i := range subs {
		if subs[i].LastState == apps.StateRunning {
			subs[i].LastState = apps.StateInterrupted
			subs[i].LastError = "管理中心重启，这次运行被中断"
		}
	}
	s.schedules, s.subs = schedules, subs
	s.mu.Unlock()
	s.persist()

	for {
		timer := time.NewTimer(s.untilNext())
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-s.wake:
			timer.Stop()
		case <-timer.C:
		case event := <-s.events:
			timer.Stop()
			s.handleEvent(event)
		}
		s.fireDue()
	}
}

// untilNext is how long until the next schedule or retry is due.
func (s *Scheduler) untilNext() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	wait := time.Hour
	for _, item := range s.schedules {
		if !item.Enabled || item.NextAt.IsZero() || s.running[KindSchedule+":"+item.ID] {
			continue
		}
		if d := item.NextAt.Sub(now); d < wait {
			wait = d
		}
	}
	for key, at := range s.retryAt {
		if s.running[key] {
			continue
		}
		if d := at.Sub(now); d < wait {
			wait = d
		}
	}
	if wait < 0 {
		return 0
	}
	return wait
}

// fireDue starts every schedule and retry whose moment has come.
func (s *Scheduler) fireDue() {
	now := time.Now()
	type due struct {
		kind, id string
		attempt  int
	}
	var ready []due
	s.mu.Lock()
	for i := range s.schedules {
		item := &s.schedules[i]
		key := KindSchedule + ":" + item.ID
		if !item.Enabled || item.NextAt.IsZero() || item.NextAt.After(now) || s.running[key] {
			continue
		}
		// The next moment is set now, so a long run does not fire twice.
		if next, err := NextTime(item.Trigger, now); err == nil {
			item.NextAt = next
		} else {
			item.Enabled = false
			item.LastError = err.Error()
		}
		ready = append(ready, due{KindSchedule, item.ID, 1})
	}
	for key, at := range s.retryAt {
		if s.running[key] || at.After(now) {
			continue
		}
		delete(s.retryAt, key)
		kind, id, ok := strings.Cut(key, ":")
		if !ok {
			continue
		}
		ready = append(ready, due{kind, id, s.attemptOfLocked(kind, id) + 1})
	}
	s.mu.Unlock()
	for _, item := range ready {
		s.start(item.kind, item.id, item.attempt)
	}
	s.persist()
}

// attemptOfLocked reads the attempt counter of one automation. Callers hold
// s.mu.
func (s *Scheduler) attemptOfLocked(kind, id string) int {
	if kind == KindSchedule {
		for _, item := range s.schedules {
			if item.ID == id {
				return item.LastAttempt
			}
		}
		return 0
	}
	for _, item := range s.subs {
		if item.ID == id {
			return item.LastAttempt
		}
	}
	return 0
}

// handleEvent starts the subscriptions that want this event.
func (s *Scheduler) handleEvent(event Event) {
	now := time.Now()
	var ready []string
	s.mu.Lock()
	for i := range s.subs {
		item := &s.subs[i]
		key := KindSubscription + ":" + item.ID
		if !item.Enabled || item.Event != event.Kind || s.running[key] {
			continue
		}
		if !item.LastFired.IsZero() && now.Sub(item.LastFired) < time.Duration(item.CooldownSeconds)*time.Second {
			continue
		}
		if !s.matches(item.Match, event.Instance) {
			continue
		}
		item.LastFired = now
		ready = append(ready, item.ID)
	}
	s.mu.Unlock()
	for _, id := range ready {
		s.start(KindSubscription, id, 1)
	}
	s.persist()
}

// matches reports whether an event about instance id is for this
// subscription. It reads the instance outside the scheduler lock.
func (s *Scheduler) matches(match Match, id string) bool {
	if match.Group == "" && match.Tag == "" && match.Instance == "" {
		return true
	}
	if id == "" {
		return false
	}
	if s.insts == nil {
		return match.Instance != "" && match.Instance == id
	}
	inst, err := s.insts.Resolve(id)
	if err != nil {
		return false
	}
	if match.Instance != "" && match.Instance != inst.ID && !strings.EqualFold(match.Instance, inst.Name) {
		return false
	}
	if match.Group != "" && !strings.EqualFold(match.Group, inst.Group) {
		return false
	}
	if match.Tag != "" {
		found := false
		for _, tag := range inst.Tags {
			if strings.EqualFold(tag, match.Tag) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// start begins one attempt and watches it to the end.
func (s *Scheduler) start(kind, id string, attempt int) {
	key := kind + ":" + id
	s.mu.Lock()
	if s.running[key] {
		s.mu.Unlock()
		return
	}
	var app, action, name string
	var inputs map[string]any
	var retry Retry
	if kind == KindSchedule {
		for i := range s.schedules {
			if s.schedules[i].ID == id {
				item := &s.schedules[i]
				app, action, name, inputs, retry = item.App, item.Action, item.Name, item.Inputs, item.Retry
				item.LastAttempt = attempt
			}
		}
	} else {
		for i := range s.subs {
			if s.subs[i].ID == id {
				item := &s.subs[i]
				app, action, name, inputs, retry = item.App, item.Action, item.Name, item.Inputs, item.Retry
				item.LastAttempt = attempt
			}
		}
	}
	if app == "" {
		s.mu.Unlock()
		return
	}
	s.running[key] = true
	s.mu.Unlock()

	run, err := s.runner.StartTriggeredRun(app, action, inputs, apps.TriggerRef{Type: kind, ID: id, Name: name, Attempt: attempt})
	if err != nil {
		s.mu.Lock()
		delete(s.running, key)
		busy := strings.Contains(err.Error(), "最多运行")
		s.recordLocked(kind, id, "", apps.StateFailed, err.Error())
		if busy {
			// The app platform is full; try again shortly without spending an
			// attempt.
			s.retryAt[key] = time.Now().Add(30 * time.Second)
		} else if attempt < retry.MaxAttempts {
			s.retryAt[key] = time.Now().Add(time.Duration(retry.BackoffSeconds*attempt) * time.Second)
		}
		s.mu.Unlock()
		s.persist()
		s.signal()
		return
	}
	s.mu.Lock()
	s.recordLocked(kind, id, run.ID, apps.StateRunning, "")
	s.mu.Unlock()
	s.persist()

	go s.watch(kind, id, key, run.ID, attempt, retry)
}

// watch waits for one run to end and records how it went.
func (s *Scheduler) watch(kind, id, key, runID string, attempt int, retry Retry) {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	done, err := s.runner.Done(runID)
	if err == nil {
		select {
		case <-done:
		case <-ctx.Done():
		case <-time.After(24 * time.Hour):
		}
	}
	state, errText := apps.StateFailed, "运行没有结束"
	if detail, getErr := s.runner.Get(runID, 0); getErr == nil {
		state, errText = detail.State, detail.Error
	}
	s.mu.Lock()
	delete(s.running, key)
	s.recordLocked(kind, id, runID, state, errText)
	switch {
	case state == apps.StateSucceeded || state == apps.StateCanceled:
		s.clearAttemptLocked(kind, id)
	case attempt < retry.MaxAttempts:
		s.retryAt[key] = time.Now().Add(time.Duration(retry.BackoffSeconds*attempt) * time.Second)
	}
	s.mu.Unlock()
	s.persist()
	s.signal()
}

func (s *Scheduler) recordLocked(kind, id, runID, state, errText string) {
	if kind == KindSchedule {
		for i := range s.schedules {
			if s.schedules[i].ID == id {
				s.schedules[i].LastRunID, s.schedules[i].LastState, s.schedules[i].LastError = runID, state, errText
				s.schedules[i].Updated = time.Now().UTC()
			}
		}
		return
	}
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs[i].LastRunID, s.subs[i].LastState, s.subs[i].LastError = runID, state, errText
			s.subs[i].Updated = time.Now().UTC()
		}
	}
}

func (s *Scheduler) clearAttemptLocked(kind, id string) {
	if kind == KindSchedule {
		for i := range s.schedules {
			if s.schedules[i].ID == id {
				s.schedules[i].LastAttempt = 0
			}
		}
		return
	}
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs[i].LastAttempt = 0
		}
	}
}

func (s *Scheduler) persist() {
	s.mu.Lock()
	schedules := append([]Schedule(nil), s.schedules...)
	subs := append([]Subscription(nil), s.subs...)
	s.mu.Unlock()
	if err := s.store.Save(schedules, subs); err != nil {
		diagnostics.Log("error", "automation", "保存自动化配置失败："+err.Error())
	}
}

// List returns a copy of everything stored.
func (s *Scheduler) List() ([]Schedule, []Subscription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Schedule(nil), s.schedules...), append([]Subscription(nil), s.subs...)
}

// SaveSchedule adds or changes one schedule.
func (s *Scheduler) SaveSchedule(in Schedule) (Schedule, error) {
	if err := in.Check(); err != nil {
		return Schedule{}, err
	}
	s.mu.Lock()
	if in.ID == "" {
		if len(s.schedules) >= maxItems {
			s.mu.Unlock()
			return Schedule{}, fmt.Errorf("最多 %d 个定时任务", maxItems)
		}
		in.ID, in.Created = newID(), time.Now().UTC()
		in.NextAt, _ = NextTime(in.Trigger, time.Now())
		in.LastAttempt = 0
		s.schedules = append(s.schedules, in)
	} else {
		found := false
		for i := range s.schedules {
			if s.schedules[i].ID == in.ID {
				kept := s.schedules[i]
				in.Created, in.LastRunID, in.LastState, in.LastError, in.LastAttempt = kept.Created, kept.LastRunID, kept.LastState, kept.LastError, kept.LastAttempt
				if !sameTrigger(in.Trigger, kept.Trigger) || !in.Enabled {
					in.NextAt, _ = NextTime(in.Trigger, time.Now())
				} else {
					in.NextAt = kept.NextAt
				}
				s.schedules[i] = in
				found = true
			}
		}
		if !found {
			s.mu.Unlock()
			return Schedule{}, errors.New("没有这个定时任务")
		}
	}
	in.Updated = time.Now().UTC()
	s.mu.Unlock()
	s.persist()
	s.signal()
	return in, nil
}

// SaveSubscription adds or changes one subscription.
func (s *Scheduler) SaveSubscription(in Subscription) (Subscription, error) {
	if err := in.Check(); err != nil {
		return Subscription{}, err
	}
	s.mu.Lock()
	if in.ID == "" {
		if len(s.subs) >= maxItems {
			s.mu.Unlock()
			return Subscription{}, fmt.Errorf("最多 %d 个事件订阅", maxItems)
		}
		in.ID, in.Created = newID(), time.Now().UTC()
		in.LastAttempt = 0
		s.subs = append(s.subs, in)
	} else {
		found := false
		for i := range s.subs {
			if s.subs[i].ID == in.ID {
				kept := s.subs[i]
				in.Created, in.LastFired, in.LastRunID, in.LastState, in.LastError, in.LastAttempt =
					kept.Created, kept.LastFired, kept.LastRunID, kept.LastState, kept.LastError, kept.LastAttempt
				s.subs[i] = in
				found = true
			}
		}
		if !found {
			s.mu.Unlock()
			return Subscription{}, errors.New("没有这个事件订阅")
		}
	}
	in.Updated = time.Now().UTC()
	s.mu.Unlock()
	s.persist()
	return in, nil
}

// Delete removes one schedule or subscription.
func (s *Scheduler) Delete(kind, id string) error {
	s.mu.Lock()
	removed := false
	if kind == KindSchedule {
		for i := range s.schedules {
			if s.schedules[i].ID == id {
				s.schedules = append(s.schedules[:i], s.schedules[i+1:]...)
				removed = true
				break
			}
		}
	} else {
		for i := range s.subs {
			if s.subs[i].ID == id {
				s.subs = append(s.subs[:i], s.subs[i+1:]...)
				removed = true
				break
			}
		}
	}
	delete(s.retryAt, kind+":"+id)
	s.mu.Unlock()
	if !removed {
		return errors.New("没有这个自动化")
	}
	s.persist()
	return nil
}

// SetEnabled turns one automation on or off.
func (s *Scheduler) SetEnabled(kind, id string, on bool) error {
	s.mu.Lock()
	found := false
	if kind == KindSchedule {
		for i := range s.schedules {
			if s.schedules[i].ID == id {
				s.schedules[i].Enabled = on
				if on {
					s.schedules[i].NextAt, _ = NextTime(s.schedules[i].Trigger, time.Now())
				}
				found = true
			}
		}
	} else {
		for i := range s.subs {
			if s.subs[i].ID == id {
				s.subs[i].Enabled = on
				found = true
			}
		}
	}
	if !on {
		delete(s.retryAt, kind+":"+id)
	}
	s.mu.Unlock()
	if !found {
		return errors.New("没有这个自动化")
	}
	s.persist()
	s.signal()
	return nil
}

// RunNow starts one automation immediately, whatever its trigger says.
func (s *Scheduler) RunNow(kind, id string) error {
	s.mu.Lock()
	found := false
	if kind == KindSchedule {
		for _, item := range s.schedules {
			if item.ID == id {
				found = true
			}
		}
	} else {
		for _, item := range s.subs {
			if item.ID == id {
				found = true
			}
		}
	}
	s.mu.Unlock()
	if !found {
		return errors.New("没有这个自动化")
	}
	go s.start(kind, id, 1)
	return nil
}
