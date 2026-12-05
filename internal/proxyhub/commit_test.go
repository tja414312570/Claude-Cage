package proxyhub

import (
	"context"
	"errors"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestStoreIsSavedBeforeTheCoreChanges(t *testing.T) {
	h := testHub(t)
	s := seed(t, h)
	node := s.Sources[0].Nodes[0].ID
	reloads := 0
	previousReload := reloadCore
	reloadCore = func(context.Context, string, managedproxy.Store, managedproxy.Store) error {
		reloads++
		return nil
	}
	t.Cleanup(func() { reloadCore = previousReload })
	previousWrite := writeStore
	writeStore = func(managedproxy.Store, string) error { return errors.New("disk full") }
	t.Cleanup(func() { writeStore = previousWrite })

	if _, err := h.CreateRoute(context.Background(), "new exit", NodeHops(node)); err == nil {
		t.Fatal("created an exit whose configuration could not be saved")
	}
	if reloads != 0 {
		t.Errorf("the core changed %d times before the store was saved", reloads)
	}
}

func TestRefusedConfigurationLeavesTheSavedStoreUnchanged(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("aabb0001", "old", 18100))
	node := s.Sources[0].Nodes[0].ID
	calls := 0
	previousReload := reloadCore
	reloadCore = func(context.Context, string, managedproxy.Store, managedproxy.Store) error {
		calls++
		if calls == 1 {
			return errors.New("core refused")
		}
		return nil
	}
	t.Cleanup(func() { reloadCore = previousReload })

	if _, err := h.CreateRoute(context.Background(), "new exit", NodeHops(node)); err == nil {
		t.Fatal("created an exit the core refused")
	}
	loaded, err := h.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Listeners) != 1 || loaded.Listeners[0].Name != "old" {
		t.Errorf("a refused change remained saved: %+v", loaded.Listeners)
	}
}
