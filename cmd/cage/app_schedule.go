package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/automation"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

const appScheduleHelp = `cage app schedule COMMAND   Automations of the running Hub: an app action on a timer.
  cage app schedule list [--json]        Schedules and event subscriptions
  cage app schedule add NAME --app APP --action ID (--every MINUTES | --daily HH:MM [--weekdays 1,2])
                                         Add a schedule; --retries N and --backoff SECONDS
                                         say how a failed run is tried again
  cage app schedule rm ID                Remove a schedule
  cage app schedule run-now ID           Start it now, whatever its timer says
  cage app schedule enable ID | disable ID
  The Hub must be running: it owns the timers.
`

// runAppSchedule talks to the running Hub, which is where automations live.
func runAppSchedule(ctx context.Context, root string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, appScheduleHelp)
		return 0
	}
	hub, err := hubserver.OpenHub(ctx, root)
	if err != nil {
		return fail(err)
	}
	usage := func(text string) int {
		fmt.Fprintln(stderr, "Usage: cage app schedule "+text)
		return 2
	}
	switch args[0] {
	case "list":
		asJSON := len(args) == 2 && args[1] == "--json"
		if len(args) > 2 || len(args) == 2 && !asJSON {
			return usage("list [--json]")
		}
		var reply struct {
			Schedules     []automation.Schedule     `json:"schedules"`
			Subscriptions []automation.Subscription `json:"subscriptions"`
		}
		if err = hub.Do(ctx, "GET", "/api/automation", nil, &reply); err != nil {
			return fail(err)
		}
		if asJSON {
			return encodeJSON(stdout, reply)
		}
		for _, item := range reply.Schedules {
			state := "停用"
			if item.Enabled {
				state = "启用"
			}
			when := fmt.Sprintf("每 %d 分钟", item.Trigger.Minutes)
			if item.Trigger.Type == "daily" {
				when = "每天 " + item.Trigger.At
			}
			fmt.Fprintf(stdout, "%-28s %-8s %s · %s %s · 上次 %s\n", item.ID, state, item.Name, item.App, item.Action, when)
		}
		for _, item := range reply.Subscriptions {
			state := "停用"
			if item.Enabled {
				state = "启用"
			}
			fmt.Fprintf(stdout, "%-28s %-8s %s · %s %s · 事件 %s\n", item.ID, state, item.Name, item.App, item.Action, item.Event)
		}
		return 0
	case "add":
		in := automation.Schedule{Enabled: true}
		var every, daily, weekdays string
		for i := 1; i < len(args); i++ {
			value := ""
			if i+1 < len(args) {
				value = args[i+1]
			}
			switch args[i] {
			case "--app", "--action", "--every", "--daily", "--weekdays", "--retries", "--backoff":
				if i+1 >= len(args) {
					return usage("add NAME --app APP --action ID (--every MINUTES | --daily HH:MM)")
				}
				i++
			default:
				if in.Name == "" {
					in.Name = args[i]
					continue
				}
				return usage("add NAME --app APP --action ID (--every MINUTES | --daily HH:MM)")
			}
			switch args[i-1] {
			case "--app":
				in.App = value
			case "--action":
				in.Action = value
			case "--every":
				every = value
			case "--daily":
				daily = value
			case "--weekdays":
				weekdays = value
			case "--retries":
				if in.Retry.MaxAttempts, err = strconv.Atoi(value); err != nil {
					return fail(err)
				}
			case "--backoff":
				if in.Retry.BackoffSeconds, err = strconv.Atoi(value); err != nil {
					return fail(err)
				}
			}
		}
		switch {
		case every != "" && daily != "":
			return usage("add NAME --app APP --action ID (--every MINUTES | --daily HH:MM)")
		case every != "":
			if in.Trigger.Minutes, err = strconv.Atoi(every); err != nil {
				return fail(err)
			}
			in.Trigger.Type = "interval"
		case daily != "":
			in.Trigger.Type, in.Trigger.At = "daily", daily
			for _, day := range strings.Split(weekdays, ",") {
				if day = strings.TrimSpace(day); day != "" {
					n, convErr := strconv.Atoi(day)
					if convErr != nil {
						return fail(convErr)
					}
					in.Trigger.Weekdays = append(in.Trigger.Weekdays, n)
				}
			}
		default:
			return usage("add NAME --app APP --action ID (--every MINUTES | --daily HH:MM)")
		}
		var saved automation.Schedule
		if err = hub.Do(ctx, "POST", "/api/automation", map[string]any{
			"action": "save", "kind": automation.KindSchedule, "schedule": in,
		}, &saved); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "已添加定时任务 %s（%s）。\n", saved.ID, saved.Name)
		return 0
	case "rm", "run-now", "enable", "disable":
		if len(args) != 2 {
			return usage(args[0] + " ID")
		}
		body := map[string]any{"action": args[0], "kind": automation.KindSchedule, "id": args[1]}
		if args[0] == "enable" || args[0] == "disable" {
			body["action"] = args[0]
		}
		if err = hub.Do(ctx, "POST", "/api/automation", body, nil); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "已执行：%s %s\n", args[0], args[1])
		return 0
	}
	fmt.Fprint(stderr, appScheduleHelp)
	return 2
}

func encodeJSON(out io.Writer, value any) int {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fail(err)
	}
	fmt.Fprintln(out, string(data))
	return 0
}
