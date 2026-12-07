package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestVaultDiskEncryptionRoundTrip(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"enc","proxy":"Tokyo"}`, true); w.Code != 200 {
		t.Fatalf("create instance: %d %s", w.Code, w.Body.String())
	}
	state := vaultState(t, s)
	vaultID := state.Vaults[0].ID
	saveBody, _ := json.Marshal(map[string]any{
		"action": "save",
		"vault":  vaultID,
		"entry":  map[string]string{"origin": "https://secret.example", "username": "alice@example.test", "password": "disk-secret-password"},
	})
	if w := do(s, "POST", "/api/vault", string(saveBody), true); w.Code != 200 {
		t.Fatalf("save plaintext entry: %d %s", w.Code, w.Body.String())
	}
	vaultFile := filepath.Join(s.Root, "password-vault.json")
	if raw, err := os.ReadFile(vaultFile); err != nil || !strings.Contains(string(raw), "disk-secret-password") {
		t.Fatalf("expected plaintext before passphrase set: err=%v raw=%s", err, string(raw))
	}

	// Set passphrase -> encrypts password-vault.json on disk.
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","new_passphrase":"vault-pass-1"}`, true); w.Code != 200 {
		t.Fatalf("set-passphrase: %d %s", w.Code, w.Body.String())
	}
	rawEnc, err := os.ReadFile(vaultFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawEnc), "disk-secret-password") || strings.Contains(string(rawEnc), "alice@example.test") {
		t.Fatalf("encrypted vault leaked plaintext on disk: %s", string(rawEnc))
	}

	// Lock clears derived key in memory; unlock restores key and allows CRUD.
	if w := do(s, "POST", "/api/vault", `{"action":"lock"}`, true); w.Code != 200 {
		t.Fatalf("lock: %d %s", w.Code, w.Body.String())
	}
	if len(s.vaultKey) != 0 {
		t.Fatal("vaultKey must be cleared on lock")
	}
	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"vault-pass-1"}`, true); w.Code != 200 {
		t.Fatalf("unlock: %d %s", w.Code, w.Body.String())
	}
	unlocked := vaultState(t, s)
	if len(unlocked.Vaults[0].Entries) != 1 {
		t.Fatalf("entries after unlock = %+v", unlocked.Vaults[0].Entries)
	}
	entryID := unlocked.Vaults[0].Entries[0].ID
	revealBody, _ := json.Marshal(map[string]any{"action": "reveal", "vault": vaultID, "id": entryID})
	if w := do(s, "POST", "/api/vault", string(revealBody), true); w.Code != 200 || !strings.Contains(w.Body.String(), "disk-secret-password") {
		t.Fatalf("reveal while encrypted: %d %s", w.Code, w.Body.String())
	}

	// Save another entry while encrypted; verify still ciphertext on disk.
	save2Body, _ := json.Marshal(map[string]any{
		"action": "save",
		"vault":  vaultID,
		"entry":  map[string]string{"origin": "https://second.example", "username": "bob@example.test", "password": "second-disk-secret"},
	})
	if w := do(s, "POST", "/api/vault", string(save2Body), true); w.Code != 200 {
		t.Fatalf("save encrypted entry: %d %s", w.Code, w.Body.String())
	}
	if raw2, _ := os.ReadFile(vaultFile); strings.Contains(string(raw2), "second-disk-secret") {
		t.Fatalf("second entry leaked plaintext on disk: %s", string(raw2))
	}

	// Rotate passphrase -> re-encrypts with new key; unlock with new passphrase reads both entries.
	if w := do(s, "POST", "/api/vault", `{"action":"set-passphrase","passphrase":"vault-pass-1","new_passphrase":"vault-pass-2"}`, true); w.Code != 200 {
		t.Fatalf("rotate passphrase: %d %s", w.Code, w.Body.String())
	}
	do(s, "POST", "/api/vault", `{"action":"lock"}`, true)
	if w := do(s, "POST", "/api/vault", `{"action":"unlock","passphrase":"vault-pass-2"}`, true); w.Code != 200 {
		t.Fatalf("unlock rotated passphrase: %d %s", w.Code, w.Body.String())
	}
	afterRotate := vaultState(t, s)
	if len(afterRotate.Vaults[0].Entries) != 2 {
		t.Fatalf("entries after rotate = %+v", afterRotate.Vaults[0].Entries)
	}

	// Delete one entry while encrypted, then remove passphrase -> decrypts remaining back to plaintext.
	delBody, _ := json.Marshal(map[string]any{"action": "delete", "vault": vaultID, "id": entryID})
	if w := do(s, "POST", "/api/vault", string(delBody), true); w.Code != 200 {
		t.Fatalf("delete encrypted entry: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "POST", "/api/vault", `{"action":"remove-passphrase","passphrase":"vault-pass-2"}`, true); w.Code != 200 {
		t.Fatalf("remove-passphrase: %d %s", w.Code, w.Body.String())
	}
	rawPlain, err := os.ReadFile(vaultFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawPlain), "disk-secret-password") || !strings.Contains(string(rawPlain), "second-disk-secret") {
		t.Fatalf("plaintext after remove-passphrase unexpected: %s", string(rawPlain))
	}
	if _, err := os.Stat(s.vaultLockPath()); !os.IsNotExist(err) {
		t.Fatalf("vault-lock.json still exists: %v", err)
	}
}
