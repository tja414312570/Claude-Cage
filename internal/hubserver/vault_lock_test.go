package hubserver

import (
	"encoding/json"
	"strings"
	"testing"
)

type vaultStatusView struct {
	Unlocked      bool `json:"unlocked"`
	HasPassphrase bool `json:"has_passphrase"`
	UnlockMinutes int  `json:"unlock_minutes"`
	Vaults        []struct {
		ID      string `json:"id"`
		Entries []struct {
			ID string `json:"id"`
		} `json:"entries"`
	} `json:"vaults"`
}

func vaultState(t *testing.T, s *Server) vaultStatusView {
	t.Helper()
	w := do(s, "GET", "/api/vault", "", true)
	if w.Code != 200 {
		t.Fatalf("vault status: %d %s", w.Code, w.Body.String())
	}
	var view vaultStatusView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestVaultPassphraseLocksTheHubSide(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"vault","proxy":"Tokyo"}`, true); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	open := vaultState(t, s)
	if !open.Unlocked || open.HasPassphrase || open.UnlockMinutes == 0 {
		t.Fatalf("an unset passphrase leaves the vault open: %+v", open)
	}
	vaultID := open.Vaults[0].ID
	save := `{"action":"save","vault":"` + vaultID + `","entry":{"origin":"https://mail.example/login","username":"alice","password":"plain-secret"}}`
	if w := do(s, "POST", "/api/vault", save, true); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}

	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","new_passphrase":"123"}`, true); w.Code != 403 {
		t.Fatalf("a short passphrase must be refused: %d", w.Code)
	}
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","new_passphrase":"open-sesame"}`, true); w.Code != 200 {
		t.Fatalf("set passphrase: %d %s", w.Code, w.Body.String())
	}
	if state := vaultState(t, s); !state.HasPassphrase || !state.Unlocked {
		t.Fatalf("setting a passphrase keeps the vault open once: %+v", state)
	}

	if w := do(s, "POST", "/api/vault", `{"action":"lock"}`, true); w.Code != 200 {
		t.Fatalf("lock: %d %s", w.Code, w.Body.String())
	}
	locked := vaultState(t, s)
	if locked.Unlocked || len(locked.Vaults[0].Entries) != 0 {
		t.Fatalf("a locked vault shows nothing: %+v", locked)
	}
	for _, body := range []string{save, `{"action":"reveal","vault":"` + vaultID + `","id":"x"}`, `{"action":"delete","vault":"` + vaultID + `","id":"x"}`} {
		w := do(s, "POST", "/api/vault", body, true)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "锁定") {
			t.Fatalf("a locked vault must refuse %s: %d %s", body, w.Code, w.Body.String())
		}
	}

	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"wrong"}`, true); w.Code != 403 {
		t.Fatalf("a wrong passphrase must be refused: %d", w.Code)
	}
	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"open-sesame"}`, true); w.Code != 200 {
		t.Fatalf("unlock: %d %s", w.Code, w.Body.String())
	}
	if state := vaultState(t, s); !state.Unlocked || len(state.Vaults[0].Entries) != 1 {
		t.Fatalf("unlocked vault: %+v", state)
	}

	if w := do(s, "POST", "/api/vault", `{"action":"remove-passphrase","passphrase":"wrong"}`, true); w.Code != 403 {
		t.Fatalf("removing with a wrong passphrase must be refused: %d", w.Code)
	}
	if w := do(s, "POST", "/api/vault", `{"action":"remove-passphrase","passphrase":"open-sesame"}`, true); w.Code != 200 {
		t.Fatalf("remove passphrase: %d %s", w.Code, w.Body.String())
	}
	if state := vaultState(t, s); state.HasPassphrase || !state.Unlocked {
		t.Fatalf("removed passphrase: %+v", state)
	}
}

func TestVaultPassphraseChangeNeedsTheCurrentOne(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","new_passphrase":"first-pass"}`, true); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","passphrase":"nope","new_passphrase":"second-pass"}`, true); w.Code != 403 {
		t.Fatalf("changing without the current passphrase must be refused: %d", w.Code)
	}
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","passphrase":"first-pass","new_passphrase":"second-pass"}`, true); w.Code != 200 {
		t.Fatalf("change: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"first-pass"}`, true); w.Code != 403 {
		t.Fatalf("the old passphrase must not work: %d", w.Code)
	}
	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"second-pass"}`, true); w.Code != 200 {
		t.Fatalf("the new passphrase must work: %d %s", w.Code, w.Body.String())
	}
}
