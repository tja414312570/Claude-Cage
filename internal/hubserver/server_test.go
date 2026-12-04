package hubserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type fakeController struct{ running map[string]bool }

func (f fakeController) State(_ context.Context, profile string) (instances.State, error) {
	return instances.State{Service: f.running[profile], VM: f.running[profile]}, nil
}
func (fakeController) Start(context.Context, string, io.Writer, io.Writer) error { return nil }
func (fakeController) Stop(context.Context, string, io.Writer, io.Writer) error  { return nil }
func (fakeController) Open(context.Context, string, io.Writer, io.Writer) error  { return nil }

const origin = "http://localhost:17760"

// testServer has one proxy, "Tokyo", saved without a core.
func testServer(t *testing.T) (*Server, fakeController) {
	t.Helper()
	root, err := os.MkdirTemp("", "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	m, hub := Managers(root, filepath.Join(root, "no-such-cage"))
	controller := fakeController{running: map[string]bool{}}
	m.Controller = controller
	m.CheckPaths = func(string) error { return nil }
	s := managedproxy.NewHubStore()
	if err := s.Import("lib", "", []byte("proxies:\n- {name: tokyo, type: socks5, server: 192.0.2.1, port: 1080}\n"), "", 0, ""); err != nil {
		t.Fatal(err)
	}
	s.Listeners = []managedproxy.Listener{{ID: "0000000a", Name: "Tokyo", Node: s.Sources[0].Nodes[0].ID, Port: 18100, Password: strings.Repeat("ab", 24)}}
	if err := os.MkdirAll(managedproxy.Dir(hub.Profile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(hub.Profile()); err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{"hub.html": {Data: []byte("<html>hub</html>")}, "assets/app.js": {Data: []byte("1")}}
	return &Server{Root: root, Instances: m, Proxies: hub, Web: web, origin: origin, token: strings.Repeat("t", 64), session: strings.Repeat("s", 64)}, controller
}

func do(s *Server, method, path, body string, cookie bool, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if method != "GET" {
		r.Header.Set("Origin", origin)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	if cookie {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: strings.Repeat("s", 64)})
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestAccessChecks(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "GET", "/api/instances", "", false); w.Code != 401 {
		t.Errorf("no session: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "http://rebind.example:17760/api/instances", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: strings.Repeat("s", 64)})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("foreign host: %d", w.Code)
	}
	for _, o := range []string{"https://attacker.example", "http://localhost:17761", ""} {
		if w := do(s, "POST", "/api/proxies", `{"action":"stop"}`, true, "Origin", o); w.Code != 403 {
			t.Errorf("origin %q: %d", o, w.Code)
		}
	}
	if w := do(s, "GET", "/api/instances", "", true); w.Code != 200 {
		t.Errorf("with session: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "GET", "/", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "hub") || w.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("page: %d %q", w.Code, w.Body.String())
	}
}

func TestNoSessionModeKeepsHostAndOriginChecks(t *testing.T) {
	s, _ := testServer(t)
	s.NoSession = true
	if w := do(s, "GET", "/api/instances", "", false); w.Code != 200 {
		t.Errorf("no session in test mode: %d", w.Code)
	}
	if w := do(s, "POST", "/api/proxies", `{"action":"stop"}`, false, "Origin", "https://attacker.example"); w.Code != 403 {
		t.Errorf("foreign origin in test mode: %d", w.Code)
	}
}

func TestLaunchTicketOpensOneSession(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/launch", `{"token":"wrong"}`, false); w.Code != 401 {
		t.Errorf("wrong token: %d", w.Code)
	}
	w := do(s, "POST", "/api/launch", `{"token":"`+strings.Repeat("t", 64)+`"}`, false)
	var launch struct{ URL string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &launch) != nil || !strings.HasPrefix(launch.URL, origin+"/?t=") {
		t.Fatalf("launch: %d %s", w.Code, w.Body.String())
	}
	ticket := strings.TrimPrefix(launch.URL, origin+"/?t=")
	// A link preview fetches the address; that must not spend the ticket.
	if w := do(s, "GET", "/?t="+ticket, "", false); w.Code != 200 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("fetching the entry address: %d %+v", w.Code, w.Result().Cookies())
	}
	w = do(s, "POST", "/api/session", `{"token":"`+ticket+`"}`, false)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || cookies[0].Value != strings.Repeat("s", 64) || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("session: %d %+v", w.Code, cookies)
	}
	if w := do(s, "POST", "/api/session", `{"token":"`+ticket+`"}`, false); w.Code != 401 {
		t.Errorf("a ticket worked twice: %d", w.Code)
	}
	if w := do(s, "POST", "/api/session", `{"token":"`+ticket+`"}`, true); w.Code != 200 {
		t.Errorf("a spent ticket in a browser with a session: %d", w.Code)
	}
}

func TestInstanceCreateNeedsAProxyAndShowsIt(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"work"}`, true); w.Code != 400 {
		t.Errorf("created without a proxy: %d", w.Code)
	}
	if w := do(s, "POST", "/api/instances", `{"action":"create","name":"work","proxy":"Tokyo"}`, true); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	w := do(s, "GET", "/api/instances", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"proxy_name":"Tokyo"`) || !strings.Contains(w.Body.String(), `"proxy_port":18100`) {
		t.Errorf("list: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), strings.Repeat("ab", 24)) {
		t.Error("the list leaks the proxy password")
	}
}

func TestInstanceDeleteNeedsTheExactName(t *testing.T) {
	s, _ := testServer(t)
	do(s, "POST", "/api/instances", `{"action":"create","name":"work","proxy":"Tokyo"}`, true)
	if w := do(s, "POST", "/api/instances", `{"action":"delete","instance":"work","confirm_name":"Work"}`, true); w.Code != 400 {
		t.Errorf("wrong confirmation: %d", w.Code)
	}
	if w := do(s, "POST", "/api/instances", `{"action":"clone","instance":"work","name":"copy"}`, true); w.Code != 400 {
		t.Errorf("a clone without a proxy: %d", w.Code)
	}
	if w := do(s, "POST", "/api/instances", `{"action":"explode","instance":"work"}`, true); w.Code != 400 {
		t.Errorf("unknown action: %d", w.Code)
	}
}

func TestProxyInUseCannotBeDeleted(t *testing.T) {
	s, _ := testServer(t)
	do(s, "POST", "/api/instances", `{"action":"create","name":"work","proxy":"Tokyo"}`, true)
	w := do(s, "POST", "/api/proxies", `{"action":"delete","proxy":"Tokyo","confirm_name":"Tokyo"}`, true)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "work") {
		t.Errorf("deleted a proxy in use: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "POST", "/api/proxies", `{"action":"delete","proxy":"Tokyo","confirm_name":"tokyo"}`, true); w.Code != 400 {
		t.Errorf("wrong confirmation: %d", w.Code)
	}
	st := do(s, "GET", "/api/proxies", "", true)
	if !strings.Contains(st.Body.String(), `"used_by":["work"]`) || strings.Contains(st.Body.String(), strings.Repeat("ab", 24)) {
		t.Errorf("status: %s", st.Body.String())
	}
	if nodes := do(s, "GET", "/api/proxies/nodes", "", true); nodes.Code != 200 || !strings.Contains(nodes.Body.String(), `"used_by":["Tokyo"]`) {
		t.Errorf("nodes: %s", nodes.Body.String())
	}
}

func TestPreviewOnlyOfARunningInstance(t *testing.T) {
	s, controller := testServer(t)
	do(s, "POST", "/api/instances", `{"action":"create","name":"work","proxy":"Tokyo"}`, true)
	inst, _ := s.Instances.Resolve("work")
	var asked []string
	s.Preview = func(_ context.Context, config string) ([]byte, string, error) {
		asked = append(asked, config)
		return []byte{0xff, 0xd8, 9}, "image/jpeg", nil
	}
	if w := do(s, "GET", "/api/instances/"+inst.ID+"/preview", "", true); w.Code != 409 {
		t.Errorf("preview of a stopped instance: %d", w.Code)
	}
	controller.running[s.Instances.Profile(inst)] = true
	w := do(s, "GET", "/api/instances/"+inst.ID+"/preview", "", true)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.Len() != 3 {
		t.Errorf("preview: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if len(asked) != 1 || asked[0] != s.Instances.ConfigPath(inst) {
		t.Errorf("asked %v", asked)
	}
	// A second window within seconds reuses the picture.
	do(s, "GET", "/api/instances/"+inst.ID+"/preview", "", true)
	if len(asked) != 1 {
		t.Errorf("the browser was asked %d times", len(asked))
	}
	if w := do(s, "GET", "/api/instances/work/preview", "", true); w.Code != 404 {
		t.Errorf("a preview by name: %d", w.Code)
	}
}

func TestLanguageIsSaved(t *testing.T) {
	s, _ := testServer(t)
	if w := do(s, "POST", "/api/hub/language", `{"language":"xx"}`, true); w.Code != 400 {
		t.Errorf("unknown language: %d", w.Code)
	}
	w := do(s, "POST", "/api/hub/language", `{"language":"fr"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"active_language":"fr"`) {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "GET", "/api/hub", "", true); !strings.Contains(w.Body.String(), `"language":"fr"`) {
		t.Errorf("not kept: %s", w.Body.String())
	}
}

func TestProxyActionsRejectBadInput(t *testing.T) {
	s, _ := testServer(t)
	for body, want := range map[string]int{
		`{"action":"explode"}`:                       400,
		`{"action":"create","name":"x","node":"no"}`: 400,
		`{"action":"source-add","name":"x"}`:         400,
		`{"action":"source-remove","source":"zz"}`:   400,
		`not json`: 400,
		`{"action":"rename","proxy":"Tokyo","name":""}`: 400,
	} {
		if w := do(s, "POST", "/api/proxies", body, true); w.Code != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := do(s, "POST", "/api/proxies", `{"action":"rename","proxy":"Tokyo","name":"Tokyo 2"}`, true); w.Code != 200 {
		t.Errorf("rename: %d %s", w.Code, w.Body.String())
	}
}

func TestHubRegistersTheSharedAccountOnce(t *testing.T) {
	s, _ := testServer(t)
	do(s, "POST", "/api/instances", `{"action":"create","name":"before","proxy":"Tokyo"}`, true)
	if w := do(s, "GET", "/api/hub", "", true); !strings.Contains(w.Body.String(), `"account":{"exists":false}`) {
		t.Fatalf("hub before registration: %s", w.Body.String())
	}
	if w := do(s, "POST", "/api/hub/account", `{"username":"me","password":"long-password-1","confirm_password":"other-password"}`, true); w.Code != 400 {
		t.Errorf("mismatched confirmation: %d", w.Code)
	}
	w := do(s, "POST", "/api/hub/account", `{"username":"me","password":"long-password-1","confirm_password":"long-password-1"}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"recovery_key":"`) || !strings.Contains(w.Body.String(), `"shared":1`) {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	if w := do(s, "GET", "/api/hub", "", true); !strings.Contains(w.Body.String(), `"exists":true,"username":"me"`) {
		t.Errorf("hub after registration: %s", w.Body.String())
	}
	if w := do(s, "POST", "/api/hub/account", `{"username":"x","password":"long-password-2","confirm_password":"long-password-2"}`, true); w.Code != 409 {
		t.Errorf("registered twice: %d", w.Code)
	}
	// The instance made before, and one made after, open with the password.
	do(s, "POST", "/api/instances", `{"action":"create","name":"after","proxy":"Tokyo"}`, true)
	all, _ := s.Instances.Registered()
	for _, inst := range all {
		key, err := workbench.OpenVaultKey(s.Instances.Profile(inst), "long-password-1")
		if err != nil {
			t.Errorf("%s: %v", inst.Name, err)
		}
		clear(key)
	}
	if list := do(s, "GET", "/api/instances", "", true).Body.String(); strings.Contains(list, `"needs_setup":true`) {
		t.Errorf("an instance still needs its own setup: %s", list)
	}
}
