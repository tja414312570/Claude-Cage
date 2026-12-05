package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func TestHubVaultIsPlaintextAndNeedsNoAccount(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"vault","proxy":"Tokyo"}`, true); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	status := do(s, "GET", "/api/vault", "", true)
	if status.Code != 200 {
		t.Fatalf("vault status: %d %s", status.Code, status.Body.String())
	}
	var view struct {
		Plaintext bool `json:"plaintext"`
		Vaults    []struct {
			ID string `json:"id"`
		} `json:"vaults"`
	}
	if json.Unmarshal(status.Body.Bytes(), &view) != nil || !view.Plaintext || len(view.Vaults) == 0 {
		t.Fatalf("vault view: %s", status.Body.String())
	}
	body := `{"action":"save","vault":"` + view.Vaults[0].ID + `","entry":{"origin":"https://mail.example/login","username":"alice","password":"plain-secret"}}`
	if w := do(s, "POST", "/api/vault", body, true); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	raw, err := os.ReadFile(filepath.Join(s.Root, "password-vault.json"))
	if err != nil || !strings.Contains(string(raw), "plain-secret") || strings.Contains(string(raw), `"nonce"`) {
		t.Fatalf("vault file is not plaintext data: %s %v", raw, err)
	}
	status = do(s, "GET", "/api/vault", "", true)
	if strings.Contains(status.Body.String(), "plain-secret") {
		t.Fatal("vault listing leaked the password")
	}
	var entryID string
	if json.Unmarshal(status.Body.Bytes(), &view) != nil {
		t.Fatal("invalid vault status")
	}
	var entries struct {
		Vaults []struct {
			Entries []struct {
				ID string `json:"id"`
			} `json:"entries"`
		} `json:"vaults"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &entries); err != nil || len(entries.Vaults) == 0 || len(entries.Vaults[0].Entries) != 1 {
		t.Fatalf("saved entry missing: %s %v", status.Body.String(), err)
	}
	entryID = entries.Vaults[0].Entries[0].ID
	reveal := `{"action":"reveal","vault":"` + view.Vaults[0].ID + `","id":"` + entryID + `"}`
	if w := do(s, "POST", "/api/vault", reveal, true); w.Code != 200 || !strings.Contains(w.Body.String(), "plain-secret") {
		t.Fatalf("reveal: %d %s", w.Code, w.Body.String())
	}
}

func TestHubVaultDoesNotOverwriteLegacyEncryption(t *testing.T) {
	s, _ := testServer(t)
	path := filepath.Join(s.Root, "password-vault.json")
	legacy := []byte(`{"version":1,"nonce":"AAAAAAAAAAAAAAAA","data":"AAAA"}`)
	if err := host.CreatePrivateFile(path, legacy); err != nil {
		t.Fatal(err)
	}
	status := do(s, "GET", "/api/vault", "", true)
	if status.Code != 200 || !strings.Contains(status.Body.String(), "加密格式") {
		t.Fatalf("legacy vault was not reported: %d %s", status.Code, status.Body.String())
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(legacy) {
		t.Fatal("legacy vault was modified")
	}
}
