package cagemcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// fakeWindows adds window placement to the fake instance manager.
type fakeWindows struct {
	*fakeInstances
	arranged   []string
	hubRaised  int
}

func (f *fakeWindows) InstanceWindowState(sel string) (instances.WindowState, error) {
	return instances.WindowState{Open: true, PID: 42, Visible: true, Topmost: false, Centered: false,
		Bounds: &instances.Rect{X: 10, Y: 10, Width: 800, Height: 600}, WorkArea: &instances.Rect{Width: 2560, Height: 1400}}, nil
}

func (f *fakeWindows) ArrangeInstanceWindow(sel string, center, topmost bool) (instances.WindowState, error) {
	f.arranged = append(f.arranged, sel+" "+map[bool]string{true: "center", false: "keep"}[center]+" "+map[bool]string{true: "top", false: "normal"}[topmost])
	return instances.WindowState{Open: true, Visible: true, Topmost: topmost, Centered: center}, nil
}

func (f *fakeWindows) RaiseHubWindow() (instances.WindowState, error) {
	f.hubRaised++
	return instances.WindowState{Open: true, PID: 100, Visible: true, Topmost: false, Title: "Cage 管理中心"}, nil
}

func TestWindowToolsReadAndArrangeTheInstanceWindow(t *testing.T) {
	fake := &fakeWindows{fakeInstances: &fakeInstances{list: []instances.Instance{{ID: "ab12cd", Name: "work"}}}}
	var browserBodies []string
	server := &Server{Instances: fake, Call: func(_ context.Context, _ string, op string, input json.RawMessage) (json.RawMessage, error) {
		browserBodies = append(browserBodies, op+" "+string(input))
		return json.RawMessage(`{"ok":true}`), nil
	}}
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	r, err := run(t, s, "instance_window_state", map[string]any{"instance": "work"})
	if err != nil || r.IsError || !strings.Contains(firstText(t, r), `"centered": false`) {
		t.Fatalf("state %v %+v", err, r)
	}
	r, err = run(t, s, "instance_arrange", map[string]any{"instance": "work"})
	if err != nil || r.IsError || strings.Join(fake.arranged, ",") != "work center top" {
		t.Fatalf("arrange defaults %v %+v %v", err, r, fake.arranged)
	}
	if _, err = run(t, s, "instance_arrange", map[string]any{"instance": "work", "center": false, "topmost": false}); err != nil {
		t.Fatal(err)
	}
	if fake.arranged[1] != "work keep normal" {
		t.Fatalf("arrange %v", fake.arranged)
	}
	r, err = run(t, s, "hub_window_raise", map[string]any{})
	if err != nil || r.IsError || fake.hubRaised != 1 || !strings.Contains(firstText(t, r), `"topmost": false`) {
		t.Fatalf("hub_window_raise %v %+v raised=%d", err, r, fake.hubRaised)
	}
	// show asks the Cage window to switch to the tab; without it, only the
	// browser's own active tab changes.
	if _, err = run(t, s, "browser_activate", map[string]any{"instance": "work", "tab": "T1", "show": true}); err != nil {
		t.Fatal(err)
	}
	if _, err = run(t, s, "browser_activate", map[string]any{"instance": "work", "tab": "T2"}); err != nil {
		t.Fatal(err)
	}
	if len(browserBodies) != 2 || !strings.Contains(browserBodies[0], `"focus":true`) || strings.Contains(browserBodies[1], "focus") {
		t.Fatalf("browser calls %v", browserBodies)
	}
}

func TestWindowToolsNeedAWindowCapableManager(t *testing.T) {
	s, _, _ := connect(t, func(call) (json.RawMessage, error) { return nil, nil })
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "instance_window_state" || tool.Name == "instance_arrange" {
			t.Fatalf("%s listed for a manager without windows", tool.Name)
		}
	}
}
