package cagemcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/automation"
)

// The hub_automation_* tools drive the Hub's automation through its own API,
// so MCP sees the same schedules and subscriptions as the Hub window.

type hubAutomationKindInput struct {
	Kind string `json:"kind" jsonschema:"schedule or subscription"`
	ID   string `json:"id" jsonschema:"the automation's id from hub_automation_list"`
}

type hubAutomationEnableInput struct {
	Kind    string `json:"kind" jsonschema:"schedule or subscription"`
	ID      string `json:"id" jsonschema:"the automation's id from hub_automation_list"`
	Enabled bool   `json:"enabled"`
}

type hubAutomationScheduleInput struct {
	ID             string         `json:"id,omitempty" jsonschema:"leave empty to create a new schedule"`
	Name           string         `json:"name"`
	Enabled        bool           `json:"enabled"`
	App            string         `json:"app" jsonschema:"app name from hub_app_list"`
	Action         string         `json:"action" jsonschema:"action id of that app"`
	Inputs         map[string]any `json:"inputs,omitempty"`
	TriggerType    string         `json:"trigger_type" jsonschema:"interval or daily"`
	Minutes        int            `json:"minutes,omitempty" jsonschema:"interval: minutes between runs, 1 to 10080"`
	At             string         `json:"at,omitempty" jsonschema:"daily: local time as HH:MM"`
	Weekdays       []int          `json:"weekdays,omitempty" jsonschema:"daily: 0 (Sunday) to 6 (Saturday); empty means every day"`
	MaxAttempts    int            `json:"max_attempts,omitempty" jsonschema:"how often a failed run is tried again, 0 to 10"`
	BackoffSeconds int            `json:"backoff_seconds,omitempty" jsonschema:"seconds between attempts"`
}

type hubAutomationSubscriptionInput struct {
	ID              string         `json:"id,omitempty" jsonschema:"leave empty to create a new subscription"`
	Name            string         `json:"name"`
	Enabled         bool           `json:"enabled"`
	Event           string         `json:"event" jsonschema:"instance.started, instance.stopped, instance.operation_failed, app.run_succeeded or app.run_failed"`
	Group           string         `json:"group,omitempty" jsonschema:"only instances of this group"`
	Tag             string         `json:"tag,omitempty" jsonschema:"only instances with this tag"`
	Instance        string         `json:"instance,omitempty" jsonschema:"only this instance"`
	App             string         `json:"app" jsonschema:"app name from hub_app_list"`
	Action          string         `json:"action" jsonschema:"action id of that app"`
	Inputs          map[string]any `json:"inputs,omitempty"`
	CooldownSeconds int            `json:"cooldown_seconds,omitempty" jsonschema:"ignore the same event for this long after it fired"`
	MaxAttempts     int            `json:"max_attempts,omitempty" jsonschema:"how often a failed run is tried again, 0 to 10"`
	BackoffSeconds  int            `json:"backoff_seconds,omitempty" jsonschema:"seconds between attempts"`
}

func (s *Server) registerHubAutomationTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_list",
		Description: "List the Hub's automations: schedules that run an app action on a timer, and subscriptions that run one when an instance or an app run finishes. Also lists the events a subscription can use.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, "GET", "/api/automation", nil)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_save_schedule",
		Description: "Create or change a schedule. An interval fires every N minutes; a daily trigger fires at a local HH:MM, optionally only on the given weekdays. A failed run is tried again up to max_attempts times.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAutomationScheduleInput) (*mcp.CallToolResult, any, error) {
		schedule := automation.Schedule{
			ID: in.ID, Name: in.Name, Enabled: in.Enabled, App: in.App, Action: in.Action, Inputs: in.Inputs,
			Trigger: automation.Trigger{Type: in.TriggerType, Minutes: in.Minutes, At: in.At, Weekdays: in.Weekdays},
			Retry:   automation.Retry{MaxAttempts: in.MaxAttempts, BackoffSeconds: in.BackoffSeconds},
		}
		return s.hubJSON(ctx, "POST", "/api/automation", map[string]any{
			"action": "save", "kind": automation.KindSchedule, "schedule": schedule,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_save_subscription",
		Description: "Create or change a subscription: run an app action when an event happens, optionally only for instances of a group, with a tag, or one instance. cooldown_seconds keeps a noisy event from starting run after run.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAutomationSubscriptionInput) (*mcp.CallToolResult, any, error) {
		sub := automation.Subscription{
			ID: in.ID, Name: in.Name, Enabled: in.Enabled, Event: in.Event,
			Match: automation.Match{Group: in.Group, Tag: in.Tag, Instance: in.Instance},
			App:   in.App, Action: in.Action, Inputs: in.Inputs, CooldownSeconds: in.CooldownSeconds,
			Retry: automation.Retry{MaxAttempts: in.MaxAttempts, BackoffSeconds: in.BackoffSeconds},
		}
		return s.hubJSON(ctx, "POST", "/api/automation", map[string]any{
			"action": "save", "kind": automation.KindSubscription, "subscription": sub,
		})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_delete",
		Description: "Remove one schedule or subscription.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAutomationKindInput) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, "POST", "/api/automation", map[string]any{"action": "delete", "kind": in.Kind, "id": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_enable",
		Description: "Turn one schedule or subscription on or off.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAutomationEnableInput) (*mcp.CallToolResult, any, error) {
		action := "disable"
		if in.Enabled {
			action = "enable"
		}
		return s.hubJSON(ctx, "POST", "/api/automation", map[string]any{"action": action, "kind": in.Kind, "id": in.ID})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "hub_automation_run_now",
		Description: "Start one schedule or subscription right now, whatever its trigger says.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubAutomationKindInput) (*mcp.CallToolResult, any, error) {
		return s.hubJSON(ctx, "POST", "/api/automation", map[string]any{"action": "run-now", "kind": in.Kind, "id": in.ID})
	})
}
