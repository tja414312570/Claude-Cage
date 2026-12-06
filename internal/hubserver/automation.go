package hubserver

import (
	"errors"
	"net/http"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/automation"
)

var (
	errUnknownAutomationKind   = errors.New("kind 只能是 schedule 或 subscription")
	errUnknownAutomationAction = errors.New("未知操作")
)

// automation returns this root's scheduler, creating it and wiring the events
// it reacts to the first time it is needed.
func (s *Server) automation() *automation.Scheduler {
	s.autoOnce.Do(func() {
		s.auto = automation.New(s.Apps, s.Instances, s.Root)
		s.operations().onFinish = func(kind, instanceID string, failed bool) {
			switch {
			case failed:
				s.auto.Fire(automation.Event{Kind: automation.EventInstanceOperationFailed, Instance: instanceID})
			case kind == "start":
				s.auto.Fire(automation.Event{Kind: automation.EventInstanceStarted, Instance: instanceID})
			case kind == "stop":
				s.auto.Fire(automation.Event{Kind: automation.EventInstanceStopped, Instance: instanceID})
			}
		}
		if s.Apps != nil {
			// A run an automation started does not trigger another automation.
			s.Apps.OnRunFinished = func(r apps.Run) {
				if r.Trigger != nil {
					return
				}
				kind := automation.EventAppRunSucceeded
				if r.State != apps.StateSucceeded {
					kind = automation.EventAppRunFailed
				}
				s.auto.Fire(automation.Event{Kind: kind})
			}
		}
	})
	return s.auto
}

// appAutomationList returns every schedule and subscription.
func (s *Server) appAutomationList(w http.ResponseWriter, _ *http.Request) {
	if s.Apps == nil {
		http.Error(w, "应用功能没有启用", http.StatusServiceUnavailable)
		return
	}
	schedules, subs := s.automation().List()
	jsonReply(w, map[string]any{"schedules": schedules, "subscriptions": subs, "events": automation.Events})
}

// appAutomationAction creates, changes, removes, switches or runs one
// automation.
func (s *Server) appAutomationAction(w http.ResponseWriter, r *http.Request) {
	if s.Apps == nil {
		http.Error(w, "应用功能没有启用", http.StatusServiceUnavailable)
		return
	}
	var in struct {
		Action       string                  `json:"action"`
		Kind         string                  `json:"kind"`
		ID           string                  `json:"id,omitempty"`
		Enabled      bool                    `json:"enabled,omitempty"`
		Schedule     automation.Schedule     `json:"schedule,omitempty"`
		Subscription automation.Subscription `json:"subscription,omitempty"`
	}
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	auto := s.automation()
	var err error
	switch in.Action {
	case "save":
		switch in.Kind {
		case automation.KindSchedule:
			var saved automation.Schedule
			if saved, err = auto.SaveSchedule(in.Schedule); err == nil {
				jsonReply(w, saved)
				return
			}
		case automation.KindSubscription:
			var saved automation.Subscription
			if saved, err = auto.SaveSubscription(in.Subscription); err == nil {
				jsonReply(w, saved)
				return
			}
		default:
			err = errUnknownAutomationKind
		}
	case "delete":
		err = auto.Delete(in.Kind, in.ID)
	case "enable", "disable":
		err = auto.SetEnabled(in.Kind, in.ID, in.Action == "enable")
	case "run-now":
		err = auto.RunNow(in.Kind, in.ID)
	default:
		err = errUnknownAutomationAction
	}
	if err != nil {
		requestError(w, err)
		return
	}
	schedules, subs := auto.List()
	jsonReply(w, map[string]any{"schedules": schedules, "subscriptions": subs})
}
