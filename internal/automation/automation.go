// Package automation runs an app's action on a schedule or when something
// happens, so work that used to need a person can repeat itself. Everything is
// kept in <root>/automation as two private JSON files; a Hub that restarts
// resumes its schedules and never replays a moment it missed.
package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// The events an automation can react to. They are all things the Hub already
// observes when an operation or an app run ends, so nothing is polled.
const (
	EventInstanceStarted         = "instance.started"
	EventInstanceStopped         = "instance.stopped"
	EventInstanceOperationFailed = "instance.operation_failed"
	EventAppRunSucceeded         = "app.run_succeeded"
	EventAppRunFailed            = "app.run_failed"
)

// Events lists every event an automation may subscribe to.
var Events = []string{
	EventInstanceStarted, EventInstanceStopped, EventInstanceOperationFailed,
	EventAppRunSucceeded, EventAppRunFailed,
}

const (
	KindSchedule     = "schedule"
	KindSubscription = "subscription"

	schedulesFile = "schedules.json"
	subsFile      = "subscriptions.json"
	maxItems      = 100
	maxNameRunes  = 60
	maxAttempts   = 10
)

// Trigger says when a schedule fires.
type Trigger struct {
	// Type is "interval" or "daily".
	Type string `json:"type"`
	// Minutes is the interval, 1 to 10080 (a week).
	Minutes int `json:"minutes,omitempty"`
	// At is the daily time as "HH:MM" in this computer's time zone.
	At string `json:"at,omitempty"`
	// Weekdays limits a daily trigger to 0 (Sunday) to 6 (Saturday); empty
	// means every day.
	Weekdays []int `json:"weekdays,omitempty"`
}

// Retry says how often a failed attempt is tried again.
type Retry struct {
	MaxAttempts    int `json:"max_attempts"`
	BackoffSeconds int `json:"backoff_seconds"`
}

// Schedule runs one action again and again.
type Schedule struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Enabled bool           `json:"enabled"`
	App     string         `json:"app"`
	Action  string         `json:"action"`
	Inputs  map[string]any `json:"inputs,omitempty"`
	Trigger Trigger        `json:"trigger"`
	Retry   Retry          `json:"retry"`

	NextAt      time.Time `json:"next_at,omitzero"`
	LastRunID   string    `json:"last_run_id,omitempty"`
	LastState   string    `json:"last_state,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	LastAttempt int       `json:"last_attempt,omitempty"`
	Created     time.Time `json:"created,omitzero"`
	Updated     time.Time `json:"updated,omitzero"`
}

// Match narrows an event to the instances it is about. An empty field matches
// everything.
type Match struct {
	Group    string `json:"group,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// Subscription runs one action when an event happens.
type Subscription struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Enabled bool           `json:"enabled"`
	Event   string         `json:"event"`
	Match   Match          `json:"match,omitempty"`
	App     string         `json:"app"`
	Action  string         `json:"action"`
	Inputs  map[string]any `json:"inputs,omitempty"`
	// CooldownSeconds keeps one noisy event from starting run after run.
	CooldownSeconds int   `json:"cooldown_seconds,omitempty"`
	Retry           Retry `json:"retry"`

	LastFired   time.Time `json:"last_fired,omitzero"`
	LastRunID   string    `json:"last_run_id,omitempty"`
	LastState   string    `json:"last_state,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	LastAttempt int       `json:"last_attempt,omitempty"`
	Created     time.Time `json:"created,omitzero"`
	Updated     time.Time `json:"updated,omitzero"`
}

// Event is something that happened.
type Event struct {
	Kind string `json:"kind"`
	// Instance is the instance's id when the event is about one.
	Instance string `json:"instance,omitempty"`
}

type file[T any] struct {
	Version int `json:"version"`
	Items   []T `json:"items"`
}

// Store keeps the schedules and subscriptions of one root.
type Store struct{ dir string }

// NewStore keeps them under root/automation.
func NewStore(root string) *Store { return &Store{dir: filepath.Join(root, "automation")} }

func loadFile[T any](path string) ([]T, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f file[T]
	if err = json.Unmarshal(data, &f); err != nil || f.Version != 1 {
		return nil, fmt.Errorf("%s 损坏；现有文件未修改", filepath.Base(path))
	}
	return f.Items, nil
}

func saveFile[T any](path string, items []T) error {
	if items == nil {
		items = []T{}
	}
	data, err := json.MarshalIndent(file[T]{Version: 1, Items: items}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = host.EnsurePrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".automation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Load reads both files; a missing file is an empty list, a damaged one is an
// error so nothing is overwritten.
func (s *Store) Load() ([]Schedule, []Subscription, error) {
	schedules, err := loadFile[Schedule](filepath.Join(s.dir, schedulesFile))
	if err != nil {
		return nil, nil, err
	}
	subs, err := loadFile[Subscription](filepath.Join(s.dir, subsFile))
	if err != nil {
		return nil, nil, err
	}
	return schedules, subs, nil
}

// Save writes both files.
func (s *Store) Save(schedules []Schedule, subs []Subscription) error {
	if err := saveFile(filepath.Join(s.dir, schedulesFile), schedules); err != nil {
		return err
	}
	return saveFile(filepath.Join(s.dir, subsFile), subs)
}

func checkName(name string) error {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n == 0 || n > maxNameRunes || !utf8.ValidString(name) {
		return fmt.Errorf("名称需为 1 到 %d 个字符", maxNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("名称不能包含控制字符")
		}
	}
	return nil
}

func checkTarget(app, action string) error {
	if strings.TrimSpace(app) == "" || strings.TrimSpace(action) == "" {
		return errors.New("要填写应用和操作")
	}
	return nil
}

func checkRetry(r Retry) error {
	if r.MaxAttempts < 0 || r.MaxAttempts > maxAttempts {
		return fmt.Errorf("重试次数需在 0 到 %d 之间", maxAttempts)
	}
	if r.BackoffSeconds < 0 || r.BackoffSeconds > 3600 {
		return errors.New("重试间隔需在 0 到 3600 秒之间")
	}
	return nil
}

// Check validates one schedule and fills in what it can.
func (s *Schedule) Check() error {
	if err := checkName(s.Name); err != nil {
		return err
	}
	if err := checkTarget(s.App, s.Action); err != nil {
		return err
	}
	if err := checkRetry(s.Retry); err != nil {
		return err
	}
	switch s.Trigger.Type {
	case "interval":
		if s.Trigger.Minutes < 1 || s.Trigger.Minutes > 10080 {
			return errors.New("间隔需为 1 到 10080 分钟")
		}
	case "daily":
		if _, _, err := parseClock(s.Trigger.At); err != nil {
			return err
		}
		for _, day := range s.Trigger.Weekdays {
			if day < 0 || day > 6 {
				return errors.New("星期需为 0（周日）到 6（周六）")
			}
		}
	default:
		return errors.New("触发方式只能是 interval 或 daily")
	}
	return nil
}

// Check validates one subscription.
func (s *Subscription) Check() error {
	if err := checkName(s.Name); err != nil {
		return err
	}
	if err := checkTarget(s.App, s.Action); err != nil {
		return err
	}
	if err := checkRetry(s.Retry); err != nil {
		return err
	}
	known := false
	for _, event := range Events {
		if s.Event == event {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("事件只能是 %s", strings.Join(Events, "、"))
	}
	if s.CooldownSeconds < 0 || s.CooldownSeconds > 86400 {
		return errors.New("冷却时间需在 0 到 86400 秒之间")
	}
	return nil
}

// sameTrigger reports whether two triggers fire at the same moments.
func sameTrigger(a, b Trigger) bool {
	if a.Type != b.Type || a.Minutes != b.Minutes || a.At != b.At || len(a.Weekdays) != len(b.Weekdays) {
		return false
	}
	for i := range a.Weekdays {
		if a.Weekdays[i] != b.Weekdays[i] {
			return false
		}
	}
	return true
}

func parseClock(at string) (int, int, error) {
	var hour, minute int
	if _, err := fmt.Sscanf(strings.TrimSpace(at), "%d:%d", &hour, &minute); err != nil ||
		hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, errors.New("时间需写成 HH:MM，例如 09:30")
	}
	return hour, minute, nil
}

// NextTime is when a trigger fires after from.
func NextTime(t Trigger, from time.Time) (time.Time, error) {
	switch t.Type {
	case "interval":
		if t.Minutes < 1 {
			return time.Time{}, errors.New("间隔需为 1 分钟以上")
		}
		return from.Add(time.Duration(t.Minutes) * time.Minute), nil
	case "daily":
		hour, minute, err := parseClock(t.At)
		if err != nil {
			return time.Time{}, err
		}
		allowed := map[int]bool{}
		for _, day := range t.Weekdays {
			allowed[day] = true
		}
		candidate := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, from.Location())
		for i := 0; i < 8; i++ {
			if candidate.After(from) && (len(allowed) == 0 || allowed[int(candidate.Weekday())]) {
				return candidate, nil
			}
			candidate = candidate.AddDate(0, 0, 1)
		}
		return time.Time{}, errors.New("找不到下一个触发时间")
	}
	return time.Time{}, errors.New("触发方式只能是 interval 或 daily")
}
