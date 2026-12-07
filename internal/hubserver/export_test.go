package hubserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestInstanceExportImportRoundTripKeepsDiskAndReplacesHostBinding(t *testing.T) {
	s, _ := testServer(t)
	if err := os.MkdirAll(s.Instances.BaseProfile(), 0o700); err != nil {
		t.Fatal(err)
	}
	baseGuest, err := guestprofile.Create(s.Instances.BaseProfile(), guestprofile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.Instances.Create("cage-01", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	profile := s.Instances.Profile(inst)
	if inherited, err := guestprofile.Load(profile); err != nil || inherited == nil || inherited.Hostname != baseGuest.Hostname {
		t.Fatalf("test requires an inherited guest record: %+v, %v", inherited, err)
	}
	sourceGuest := *baseGuest
	sourceGuest.Hostname = "import-source"
	if err := guestprofile.Replace(profile, &sourceGuest); err != nil {
		t.Fatal(err)
	}
	vmName := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	home := filepath.Join(profile, "state", "lima", vmName)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "lima.yaml"), []byte("vmType: qemu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "disk"), []byte("disk-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(profile, "plugins", "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "plugins", "demo", "plugin.json"), []byte(`{"name":"demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "state", ".agent-vm-version-"+vmName), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := cage.Load(s.Instances.ConfigPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	config.Timezone = "Asia/Tokyo"
	config.BrowserLanguage = "zh-CN"
	data, _ := json.MarshalIndent(config, "", "  ")
	if err := managedproxy.Write(s.Instances.ConfigPath(inst), append(data, '\n')); err != nil {
		t.Fatal(err)
	}

	exportRequest := httptest.NewRequest(http.MethodGet, origin+"/api/instances/"+inst.ID+"/export", nil)
	exportRequest.AddCookie(&http.Cookie{Name: cookieName, Value: s.session})
	exported := httptest.NewRecorder()
	s.Handler().ServeHTTP(exported, exportRequest)
	if exported.Code != 200 {
		t.Fatalf("export: %d %s", exported.Code, exported.Body.String())
	}

	s.Instances.Reidentifier = func(_ context.Context, selector string) error {
		return nil
	}
	importRequest := httptest.NewRequest(http.MethodPost, origin+"/api/instances/import?name=cage-02&proxy=0000000a", bytes.NewReader(exported.Body.Bytes()))
	importRequest.Header.Set("Origin", origin)
	importRequest.AddCookie(&http.Cookie{Name: cookieName, Value: s.session})
	imported := httptest.NewRecorder()
	s.Handler().ServeHTTP(imported, importRequest)
	if imported.Code != 200 {
		t.Fatalf("import: %d %s", imported.Code, imported.Body.String())
	}
	var reply struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(imported.Body.Bytes(), &reply) != nil || reply.ID == "" {
		t.Fatalf("import reply: %s", imported.Body.String())
	}
	got, err := s.Instances.Resolve("cage-02")
	if err != nil {
		t.Fatal(err)
	}
	gotProfile := s.Instances.Profile(got)
	if importedGuest, err := guestprofile.Load(gotProfile); err != nil || importedGuest == nil || importedGuest.Hostname != sourceGuest.Hostname {
		t.Fatalf("import did not retain the guest record: %+v, %v", importedGuest, err)
	}
	gotVM := cage.InstanceName(gotProfile, cage.EnvironmentDir(gotProfile))
	disk, err := os.ReadFile(filepath.Join(gotProfile, "state", "lima", gotVM, "disk"))
	if err != nil || string(disk) != "disk-content" {
		t.Fatalf("imported disk = %q, %v", disk, err)
	}
	if _, err := os.Stat(filepath.Join(gotProfile, "state", ".agent-vm-version-"+gotVM)); err != nil {
		t.Fatalf("marker was not renamed: %v", err)
	}
	importedConfig, err := cage.Load(s.Instances.ConfigPath(got))
	if err != nil {
		t.Fatal(err)
	}
	if importedConfig.Timezone != "Asia/Tokyo" || importedConfig.BrowserLanguage != "zh-CN" {
		t.Fatalf("sandbox config was not imported: %+v", importedConfig)
	}
	if !strings.Contains(importedConfig.ProxyURL, ":18100") {
		t.Fatalf("import did not keep a destination proxy binding: %q", importedConfig.ProxyURL)
	}
}
