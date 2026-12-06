package proxyhub

import (
	"context"
	"errors"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestExitCacheKeepsAMeasurementUntilTheExitChanges(t *testing.T) {
	h := testHub(t)
	seed(t, h, proxy("0000000a", "Tokyo", 18100))
	ctx := context.Background()

	exits, err := h.Exits(ctx)
	if err != nil || len(exits) != 1 || exits[0].State != "missing" {
		t.Fatalf("never measured: %+v %v", exits, err)
	}

	h.rememberExit("Tokyo", Verification{IP: "203.0.113.9", CountryCode: "JP"}, nil)
	exits, _ = h.Exits(ctx)
	if exits[0].State != "fresh" || exits[0].Verification == nil || exits[0].Verification.IP != "203.0.113.9" {
		t.Fatalf("measured: %+v", exits[0])
	}

	// A failed measurement says the exit must be measured again, and keeps
	// what was known before as the last thing that worked.
	h.rememberExit("Tokyo", Verification{}, errors.New("代理核心没有运行"))
	exits, _ = h.Exits(ctx)
	if exits[0].State != "failed" || exits[0].Verification == nil || exits[0].Verification.IP != "203.0.113.9" {
		t.Fatalf("failed: %+v", exits[0])
	}

	h.rememberExit("Tokyo", Verification{IP: "203.0.113.10"}, nil)
	exits, _ = h.Exits(ctx)
	if exits[0].State != "fresh" || exits[0].Verification.IP != "203.0.113.10" {
		t.Fatalf("measured again: %+v", exits[0])
	}
}

func TestExitCacheForgetsAMeasurementOfAnotherExit(t *testing.T) {
	h := testHub(t)
	s := seed(t, h, proxy("0000000a", "Tokyo", 18100))
	h.rememberExit("Tokyo", Verification{IP: "203.0.113.9"}, nil)

	// The same node configured differently is another exit, so what was
	// measured for the old one says nothing about it.
	changed := s
	changed.Sources = append([]managedproxy.Source(nil), s.Sources...)
	changed.Sources[0].Nodes = append([]managedproxy.Node(nil), s.Sources[0].Nodes...)
	changed.Sources[0].Nodes[0].Config = map[string]any{"type": "socks5", "server": "198.51.100.7", "port": 1080}
	if err := h.save(changed); err != nil {
		t.Fatal(err)
	}
	exits, err := h.Exits(context.Background())
	if err != nil || exits[0].State != "stale" || exits[0].Verification != nil {
		t.Fatalf("changed node: %+v %v", exits, err)
	}
}

func TestExitCacheDropsExitsThatAreGone(t *testing.T) {
	h := testHub(t)
	seed(t, h, proxy("0000000a", "Tokyo", 18100), proxy("0000000b", "Osaka", 18101))
	h.rememberExit("Tokyo", Verification{IP: "203.0.113.9"}, nil)
	h.rememberExit("Osaka", Verification{IP: "203.0.113.10"}, nil)
	if cache := h.readExitCache(); len(cache.Exits) != 2 {
		t.Fatalf("two exits: %+v", cache.Exits)
	}

	// Tokyo is gone from the store; measuring Osaka drops what Tokyo left.
	seed(t, h, proxy("0000000b", "Osaka", 18101))
	h.rememberExit("Osaka", Verification{IP: "203.0.113.10"}, nil)
	cache := h.readExitCache()
	if _, kept := cache.Exits["0000000a"]; kept || len(cache.Exits) != 1 {
		t.Fatalf("deleted exit kept: %+v", cache.Exits)
	}
}
