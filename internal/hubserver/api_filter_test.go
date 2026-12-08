package hubserver

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

func TestInstanceEndpointsFilterAndEnrichExits(t *testing.T) {
	s, ctrl := testServer(t)

	// Seed an exit verification record matching the server's Tokyo listener ("0000000a").
	hubState, err := s.Proxies.Load()
	if err != nil {
		t.Fatal(err)
	}
	l := hubState.Listeners[0]
	l.Digest = hubState.NodeDigest(l)
	rev := managedproxy.BoundRevision(l)
	exitCache := map[string]any{
		"version": 1,
		"exits": map[string]any{
			l.ID: map[string]any{
				"revision":   rev,
				"checked_at": time.Now().UTC(),
				"verification": proxyhub.Verification{
					IP:          "198.51.100.42",
					Country:     "Japan",
					CountryCode: "JP",
					CheckedAt:   time.Now().UTC(),
				},
			},
		},
	}
	cacheBytes, _ := json.Marshal(exitCache)
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(s.Proxies.Profile()), "exit-cache.json"), cacheBytes); err != nil {
		t.Fatal(err)
	}

	r1 := do(s, "POST", "/api/instances", `{"action":"create","name":"jp-browser","proxy":"Tokyo","group":"轻量浏览器","tags":["prod","proton"]}`, true)
	if r1.Code != 200 {
		t.Fatalf("create 1: %d %s", r1.Code, r1.Body.String())
	}
	inst1 := decode[instances.Instance](t, r1.Body.Bytes())

	r2 := do(s, "POST", "/api/instances", `{"action":"create","name":"jp-android","proxy":"Tokyo","group":"安卓虚拟机","tags":["android"]}`, true)
	if r2.Code != 200 {
		t.Fatalf("create 2: %d %s", r2.Code, r2.Body.String())
	}
	inst2 := decode[instances.Instance](t, r2.Body.Bytes())

	r3 := do(s, "POST", "/api/instances", `{"action":"create","name":"ungrouped-node","proxy":"Tokyo"}`, true)
	if r3.Code != 200 {
		t.Fatalf("create 3: %d %s", r3.Code, r3.Body.String())
	}

	ctrl.running[s.Instances.Profile(inst1)] = true

	// /api/instances should enrich exit metadata and filter by group + country + state.
	res := do(s, "GET", "/api/instances?group=%E8%BD%BB%E9%87%8F%E6%B5%8F%E8%A7%88%E5%99%A8&country=jp&state=running", "", true)
	if res.Code != 200 {
		t.Fatalf("list filtered: %d %s", res.Code, res.Body.String())
	}
	got := decode[struct {
		Instances []instanceView `json:"instances"`
	}](t, res.Body.Bytes())
	if len(got.Instances) != 1 || got.Instances[0].ID != inst1.ID {
		t.Fatalf("filtered /api/instances = %+v, want only %s", got.Instances, inst1.ID)
	}
	if got.Instances[0].ExitIP != "198.51.100.42" || got.Instances[0].ExitCountry != "JP" || got.Instances[0].ExitCountryName != "Japan" {
		t.Fatalf("exit metadata not enriched: %+v", got.Instances[0].Info)
	}

	// /api/v1/instances with exclude_groups and tag filter.
	v1 := do(s, "GET", "/api/v1/instances?exclude_groups=%E8%BD%BB%E9%87%8F%E6%B5%8F%E8%A7%88%E5%99%A8,__ungrouped__&tag=android", "", true)
	if v1.Code != 200 {
		t.Fatalf("v1 filtered: %d %s", v1.Code, v1.Body.String())
	}
	gotV1 := decode[struct {
		Instances []instanceView `json:"instances"`
	}](t, v1.Body.Bytes())
	if len(gotV1.Instances) != 1 || gotV1.Instances[0].ID != inst2.ID {
		t.Fatalf("filtered /api/v1/instances = %+v, want only %s", gotV1.Instances, inst2.ID)
	}
}
