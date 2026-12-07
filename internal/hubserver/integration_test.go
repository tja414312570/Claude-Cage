package hubserver

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
)

func buildTestAppZip(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest, _ := json.Marshal(map[string]any{
		"name":        name,
		"displayName": "Integration App",
		"version":     version,
		"description": "Integration test app",
		"permissions": []string{"instances.read"},
		"contributes": map[string]any{
			"actions": []map[string]any{{
				"id":     "ping",
				"title":  "Ping",
				"script": "src/main.ts",
			}},
		},
	})
	files := map[string]string{
		"app.json":    string(manifest),
		"src/main.ts": `export default () => ({ ok: true });`,
	}
	for path, content := range files {
		w, err := zw.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func doBytes(s *Server, method, path string, body []byte, authed bool, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, origin+path, bytes.NewReader(body))
	if authed {
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: s.session})
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestIntegrationAuthAndWriteOperations(t *testing.T) {
	s, _ := testServer(t)

	// Protected write endpoints reject unauthenticated callers.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{"PUT", "/api/hub/settings", `{"theme":"dark"}`},
		{"POST", "/api/instances", `{"action":"create","name":"unauth","proxy":"Tokyo"}`},
		{"POST", "/api/mail/oauth/config", `{"action":"save","credentials":"{}"}`},
		{"POST", "/api/apps/upload", "not-a-zip"},
	} {
		w := do(s, tc.method, tc.path, tc.body, false)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth = %d, want 401", tc.method, tc.path, w.Code)
		}
	}

	// Hub settings update persists and reads back through GET /api/hub.
	if w := do(s, "PUT", "/api/hub/settings", `{"theme":"dark","default_cpus":4}`, true); w.Code != http.StatusOK {
		t.Fatalf("PUT /api/hub/settings: %d %s", w.Code, w.Body.String())
	}
	hubReply := do(s, "GET", "/api/hub", "", true)
	if hubReply.Code != http.StatusOK {
		t.Fatalf("GET /api/hub: %d %s", hubReply.Code, hubReply.Body.String())
	}
	var hubState struct {
		Settings struct {
			Theme       string `json:"theme"`
			DefaultCPUs int    `json:"default_cpus"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(hubReply.Body.Bytes(), &hubState); err != nil {
		t.Fatal(err)
	}
	if hubState.Settings.Theme != "dark" || hubState.Settings.DefaultCPUs != 4 {
		t.Fatalf("unexpected persisted hub settings: %+v", hubState.Settings)
	}

	// Create instance and update settings with optimistic revision check.
	createReply := do(s, "POST", "/api/instances", `{"action":"create","name":"it-vm","proxy":"Tokyo"}`, true)
	if createReply.Code != http.StatusOK {
		t.Fatalf("create instance: %d %s", createReply.Code, createReply.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(createReply.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("create payload = %s, err=%v", createReply.Body.String(), err)
	}
	settingsPath := "/api/instances/" + created.ID + "/settings"
	getSettings := do(s, "GET", settingsPath, "", true)
	if getSettings.Code != http.StatusOK {
		t.Fatalf("GET settings: %d %s", getSettings.Code, getSettings.Body.String())
	}
	var settingsView struct {
		Instance struct {
			SettingsRevision uint64 `json:"settings_revision"`
		} `json:"instance"`
	}
	if err := json.Unmarshal(getSettings.Body.Bytes(), &settingsView); err != nil {
		t.Fatalf("settings revision missing: %s", getSettings.Body.String())
	}
	patchBody, _ := json.Marshal(map[string]any{
		"revision": settingsView.Instance.SettingsRevision,
		"name":     "it-vm-renamed",
	})
	if w := do(s, "PUT", settingsPath, string(patchBody), true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"settings_revision":1`) {
		t.Fatalf("PUT settings: %d %s", w.Code, w.Body.String())
	}
	if check := do(s, "GET", settingsPath, "", true); check.Code != http.StatusOK || !strings.Contains(check.Body.String(), "it-vm-renamed") {
		t.Fatalf("GET settings after rename: %d %s", check.Code, check.Body.String())
	}
	if stale := do(s, "PUT", settingsPath, string(patchBody), true); stale.Code != http.StatusConflict {
		t.Fatalf("stale revision PUT = %d, want 409", stale.Code)
	}
}

func TestIntegrationMailOAuthLifecycleAndSealing(t *testing.T) {
	s, _ := testServer(t)
	s.OpenBrowser = func(string) error { return nil }

	creds := `{"installed":{"client_id":"integration-cid.apps.googleusercontent.com","client_secret":"integration-csecret"}}`
	cfgBody, _ := json.Marshal(map[string]any{"action": "save", "credentials": creds})
	if w := do(s, "POST", "/api/mail/oauth/config", string(cfgBody), true); w.Code != http.StatusOK {
		t.Fatalf("save oauth config: %d %s", w.Code, w.Body.String())
	}
	statusReply := do(s, "GET", "/api/mail", "", true)
	if statusReply.Code != http.StatusOK || !strings.Contains(statusReply.Body.String(), `"configured":true`) {
		t.Fatalf("GET /api/mail = %d %s", statusReply.Code, statusReply.Body.String())
	}
	rawOAuth, err := os.ReadFile(s.mailService().OAuthPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawOAuth), "integration-csecret") || strings.Contains(string(rawOAuth), "integration-cid") {
		t.Fatalf("google-oauth.json stored plaintext secrets: %s", string(rawOAuth))
	}

	startReply := do(s, "POST", "/api/mail/oauth/start", `{}`, true)
	if startReply.Code != http.StatusOK {
		t.Fatalf("oauth start: %d %s", startReply.Code, startReply.Body.String())
	}
	var flow struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(startReply.Body.Bytes(), &flow); err != nil || flow.ID == "" {
		t.Fatalf("oauth start body = %s", startReply.Body.String())
	}
	pollReply := do(s, "GET", "/api/mail/oauth/status?flow="+flow.ID, "", true)
	if pollReply.Code != http.StatusOK || !strings.Contains(pollReply.Body.String(), `"status":"pending"`) {
		t.Fatalf("oauth status = %d %s", pollReply.Code, pollReply.Body.String())
	}
	cancelBody, _ := json.Marshal(map[string]string{"flow": flow.ID})
	if w := do(s, "POST", "/api/mail/oauth/cancel", string(cancelBody), true); w.Code != http.StatusOK {
		t.Fatalf("oauth cancel = %d %s", w.Code, w.Body.String())
	}
	afterCancel := do(s, "GET", "/api/mail/oauth/status?flow="+flow.ID, "", true)
	if afterCancel.Code != http.StatusNotFound {
		t.Fatalf("oauth status after cancel = %d, want 404", afterCancel.Code)
	}
}

func TestIntegrationAppZipUploadGrantEnableExportReupload(t *testing.T) {
	s1, _ := testServer(t)
	s2, _ := testServer(t)
	for _, srv := range []*Server{s1, s2} {
		srv.Apps = apps.New(context.Background(), srv.Root, srv.Instances, func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		}, apps.InProcessLauncher)
	}

	pkg := buildTestAppZip(t, "it-app", "1.2.3")
	up := doBytes(s1, "POST", "/api/apps/upload", pkg, true, "Content-Type", "application/zip")
	if up.Code != http.StatusOK || !strings.Contains(up.Body.String(), `"granted":false`) {
		t.Fatalf("upload zip = %d %s", up.Code, up.Body.String())
	}
	if grant := do(s1, "POST", "/api/apps", `{"action":"grant","name":"it-app"}`, true); grant.Code != http.StatusOK || !strings.Contains(grant.Body.String(), `"granted":true`) {
		t.Fatalf("grant app = %d %s", grant.Code, grant.Body.String())
	}
	if disable := do(s1, "POST", "/api/apps", `{"action":"disable","name":"it-app"}`, true); disable.Code != http.StatusOK || !strings.Contains(disable.Body.String(), `"enabled":false`) {
		t.Fatalf("disable app = %d %s", disable.Code, disable.Body.String())
	}
	if enable := do(s1, "POST", "/api/apps", `{"action":"enable","name":"it-app"}`, true); enable.Code != http.StatusOK || !strings.Contains(enable.Body.String(), `"enabled":true`) {
		t.Fatalf("enable app = %d %s", enable.Code, enable.Body.String())
	}

	exp := do(s1, "GET", "/api/apps/export/it-app", "", true)
	if exp.Code != http.StatusOK || exp.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("export zip = %d ct=%q body=%s", exp.Code, exp.Header().Get("Content-Type"), exp.Body.String())
	}
	reup := doBytes(s2, "POST", "/api/apps/upload", exp.Body.Bytes(), true, "Content-Type", "application/zip")
	if reup.Code != http.StatusOK || !strings.Contains(reup.Body.String(), `"name":"it-app"`) {
		t.Fatalf("re-upload exported zip = %d %s", reup.Code, reup.Body.String())
	}
	list := do(s2, "GET", "/api/apps", "", true)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"it-app"`) {
		t.Fatalf("GET /api/apps on second server = %d %s", list.Code, list.Body.String())
	}
}
