package proxyhub

import (
	"context"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestCreateNodesCreatesEachSelectedNodeInOneTransaction(t *testing.T) {
	h := testHub(t)
	store := seed(t, h)
	ids := []string{store.Sources[0].Nodes[0].ID, store.Sources[0].Nodes[1].ID, store.Sources[0].Nodes[0].ID}
	created, failed, err := h.CreateNodes(context.Background(), ids, "")
	if err != nil {
		if strings.Contains(err.Error(), "代理核心缺失") {
			t.Skip("batch creation needs the bundled proxy core to start the new exits")
		}
		t.Fatal(err)
	}
	if len(created) != 2 || len(failed) != 0 {
		t.Fatalf("created=%+v failed=%+v", created, failed)
	}
	loaded, err := h.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Listeners) != 2 {
		t.Fatalf("listeners=%+v", loaded.Listeners)
	}
	if loaded.Listeners[0].Name == loaded.Listeners[1].Name || loaded.Listeners[0].Port == loaded.Listeners[1].Port {
		t.Fatalf("batch exits share a name or port: %+v", loaded.Listeners)
	}
}

func TestCreateNodesReportsOneBadNode(t *testing.T) {
	h := testHub(t)
	store := seed(t, h)
	created, failed, err := h.CreateNodes(context.Background(), []string{store.Sources[0].Nodes[0].ID, "missing"}, "batch")
	if err != nil {
		if strings.Contains(err.Error(), "代理核心缺失") {
			t.Skip("batch creation needs the bundled proxy core to start the new exits")
		}
		t.Fatal(err)
	}
	if len(created) != 1 || len(failed) != 1 || failed[0].NodeID != "missing" {
		t.Fatalf("created=%+v failed=%+v", created, failed)
	}
}

func TestCreateNodesSkipsNodeThatAlreadyHasAProxy(t *testing.T) {
	h := testHub(t)
	store := seed(t, h, proxy("a1b2c3d4", "existing", 18100))
	created, failed, err := h.CreateNodes(context.Background(), []string{store.Sources[0].Nodes[0].ID}, "")
	if err != nil {
		if strings.Contains(err.Error(), "代理核心缺失") {
			t.Skip("batch creation needs the bundled proxy core to start the new exits")
		}
		t.Fatal(err)
	}
	if len(created) != 0 || len(failed) != 1 || !strings.Contains(failed[0].Error, "已经有代理") {
		t.Fatalf("created=%+v failed=%+v", created, failed)
	}
}

func TestNodeClaimConflictRejectsAnotherProxyAndAllowsOwnRoute(t *testing.T) {
	h := testHub(t)
	store := seed(t, h, proxy("a1b2c3d4", "one", 18100))
	used := store.Sources[0].Nodes[0].ID
	free := store.Sources[0].Nodes[1].ID
	if err := nodeClaimConflict(store, managedproxy.Listener{Node: used}, ""); err == nil {
		t.Fatal("a node used as another proxy's final exit was accepted")
	}
	if err := nodeClaimConflict(store, managedproxy.Listener{Node: used}, "a1b2c3d4"); err != nil {
		t.Fatalf("an exit could not keep its own node: %v", err)
	}
	if err := nodeClaimConflict(store, managedproxy.Listener{Node: free}, ""); err != nil {
		t.Fatalf("an unused node was rejected: %v", err)
	}
}

func TestNodeClaimConflictAllowsSharedRelayAndPopulatesExitUsedBy(t *testing.T) {
	h := testHub(t)
	store := seed(t, h)
	relayID := store.Sources[0].Nodes[0].ID
	exit1ID := store.Sources[0].Nodes[1].ID
	exit2ID := store.Sources[1].Nodes[0].ID

	store.Listeners = []managedproxy.Listener{
		{
			ID:        "a1b2c3d4",
			Name:      "one",
			Node:      exit1ID,
			RouteHops: []managedproxy.RouteHop{{NodeID: relayID}, {NodeID: exit1ID}},
			Port:      18100,
		},
	}

	// Another proxy may reuse the same relay node or the same relay source group,
	// as long as its final exit node is distinct.
	candidateSameRelayNode := managedproxy.Listener{
		Node:      exit2ID,
		RouteHops: []managedproxy.RouteHop{{NodeID: relayID}, {NodeID: exit2ID}},
	}
	if err := nodeClaimConflict(store, candidateSameRelayNode, ""); err != nil {
		t.Fatalf("shared relay node was rejected: %v", err)
	}
	candidateSameRelaySource := managedproxy.Listener{
		Node: exit2ID,
		RouteHops: []managedproxy.RouteHop{
			{Relay: &managedproxy.RelayGroup{Strategy: "fallback", SourceID: store.Sources[0].ID}},
			{NodeID: exit2ID},
		},
	}
	if err := nodeClaimConflict(store, candidateSameRelaySource, ""); err != nil {
		t.Fatalf("shared relay source group was rejected: %v", err)
	}
	// A node used only as a relay by "one" can also serve as another proxy's final exit.
	if err := nodeClaimConflict(store, managedproxy.Listener{Node: relayID}, ""); err != nil {
		t.Fatalf("relay-only node could not become another proxy's final exit: %v", err)
	}
	// Reusing the same final exit node is still rejected.
	if err := nodeClaimConflict(store, managedproxy.Listener{Node: exit1ID}, ""); err == nil {
		t.Fatal("duplicate final exit node was accepted")
	}

	views := sourceViews(store)
	var relayView, exitView *NodeView
	for i := range views[0].Nodes {
		switch views[0].Nodes[i].ID {
		case relayID:
			relayView = &views[0].Nodes[i]
		case exit1ID:
			exitView = &views[0].Nodes[i]
		}
	}
	if relayView == nil || len(relayView.UsedBy) != 1 || relayView.UsedBy[0] != "one" || len(relayView.ExitUsedBy) != 0 {
		t.Fatalf("unexpected relay node view: %+v", relayView)
	}
	if exitView == nil || len(exitView.UsedBy) != 1 || len(exitView.ExitUsedBy) != 1 || exitView.ExitUsedBy[0] != "one" {
		t.Fatalf("unexpected exit node view: %+v", exitView)
	}
}

func TestDeleteManyRemovesUnusedAndKeepsInUse(t *testing.T) {
	h := testHub(t)
	store := seed(t, h, proxy("a1b2c3d4", "used", 18100), proxy("e5f6a7b8", "free", 18101))
	_ = store
	h.UsedBy = func(id string) ([]string, error) {
		if id == "a1b2c3d4" {
			return []string{"cage-01"}, nil
		}
		return nil, nil
	}
	deleted, failed, err := h.DeleteMany(context.Background(), []string{"a1b2c3d4", "e5f6a7b8"})
	if err != nil {
		if strings.Contains(err.Error(), "代理核心缺失") {
			t.Skip("batch deletion needs the bundled proxy core to reload the exits")
		}
		t.Fatal(err)
	}
	if len(deleted) != 1 || deleted[0].ID != "e5f6a7b8" || len(failed) != 1 {
		t.Fatalf("deleted=%+v failed=%+v", deleted, failed)
	}
}
