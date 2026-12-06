package sealed

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealAndOpenRoundTrip(t *testing.T) {
	dir := t.TempDir()
	key, err := LocalKey(dir)
	if err != nil || len(key) != KeySize {
		t.Fatalf("key = %d bytes, err = %v", len(key), err)
	}
	// The key is created once and reused.
	again, err := LocalKey(dir)
	if err != nil || string(again) != string(key) {
		t.Fatalf("the key was not reused: %v", err)
	}

	path := filepath.Join(dir, "secrets.json")
	if found, err := Open(path, key, "domain", 1<<20, new(map[string]string)); found || err != nil {
		t.Fatalf("a missing file: found=%v err=%v", found, err)
	}
	want := map[string]string{"token": "s3cret-value"}
	if err = Seal(path, key, "domain", 1<<20, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret-value") {
		t.Fatalf("the sealed file holds the plaintext: %s", raw)
	}
	var got map[string]string
	found, err := Open(path, key, "domain", 1<<20, &got)
	if err != nil || !found || got["token"] != "s3cret-value" {
		t.Fatalf("open: found=%v err=%v got=%v", found, err, got)
	}
	// Another domain cannot read it.
	if _, err = Open(path, key, "other", 1<<20, &got); err == nil {
		t.Fatal("a file sealed for one domain opened under another")
	}
}

func TestOpenRefusesADamagedFileAndLeavesItAlone(t *testing.T) {
	dir := t.TempDir()
	key, err := LocalKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "secrets.json")
	if err = Seal(path, key, "domain", 1<<20, map[string]string{"token": "value"}); err != nil {
		t.Fatal(err)
	}
	damaged := []byte(`{"version":1,"nonce":"AAAA","data":"AAAA"}`)
	if err = os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if found, err := Open(path, key, "domain", 1<<20, &got); found || err == nil {
		t.Fatalf("a damaged file opened: found=%v err=%v", found, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(damaged) {
		t.Fatalf("the damaged file was changed: %s (%v)", raw, err)
	}
	// A file that is not sealed at all is reported as such, so the caller can
	// read it in its own format and seal it.
	if err = os.WriteFile(path, []byte(`{"token":"plain"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(path, key, "domain", 1<<20, &got); !errors.Is(err, ErrNotSealed) {
		t.Fatalf("a plaintext file: err = %v", err)
	}
}

func TestSealRefusesOversizedContent(t *testing.T) {
	dir := t.TempDir()
	key, err := LocalKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "secrets.json")
	big := map[string]string{"token": strings.Repeat("x", 4096)}
	if err = Seal(path, key, "domain", 1024, big); err == nil {
		t.Fatal("oversized content was sealed")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a refused seal left a file behind: %v", err)
	}
	// The envelope keeps its shape on disk.
	if err = Seal(path, key, "domain", 1<<20, big); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.Version != 1 || len(envelope.Data) == 0 {
		t.Fatalf("envelope = %s", raw)
	}
}
