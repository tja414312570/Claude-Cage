package hubserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// NewApps makes the app engine of a Hub: runners are `exe app-runner`
// processes and browser calls go to each instance's workbench.
func NewApps(ctx context.Context, root, exe string, m *instances.Manager) *apps.Engine {
	if exe == "" {
		exe, _ = os.Executable()
	}
	e := apps.New(ctx, root, m, AgentCall, apps.ExecLauncher(exe))
	e.UseHubApproval = true
	e.HasDesktopShell = func() bool {
		_, ok := DesktopShellPath()
		return ok
	}
	e.MCP = apps.StdioMCP(exe, root)
	e.InstanceLifecycle = func(ctx context.Context, action, instance string) error {
		_, err := ExecuteCommand(ctx, root, exe, Command{Action: action, Instance: instance, Source: "app"})
		return err
	}
	return e
}

// HubClient talks to the running global management of a root with its own
// session, as its window does. It never starts the service.
type HubClient struct {
	client *http.Client
	origin string
}

// OpenHub opens a session with the running global management of root.
func OpenHub(ctx context.Context, root string) (*HubClient, error) {
	if !Running(root) {
		return nil, errors.New("管理中心没有运行：请先运行 cage hub")
	}
	r, err := readRecord(root)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	c := &HubClient{client: &http.Client{Jar: jar, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       2 * time.Minute}, origin: fmt.Sprintf("http://localhost:%d", r.Port)}
	var launch struct {
		URL string `json:"url"`
	}
	if err := c.Do(ctx, http.MethodPost, "/api/launch", map[string]string{"token": r.Token}, &launch); err != nil {
		return nil, err
	}
	u, err := url.Parse(launch.URL)
	if err != nil || u.Scheme+"://"+u.Host != c.origin || u.User != nil || u.Query().Get("t") == "" {
		return nil, errors.New("管理中心没有返回入口")
	}
	if err := c.Do(ctx, http.MethodPost, "/api/session", map[string]string{"token": u.Query().Get("t")}, nil); err != nil {
		return nil, err
	}
	return c, nil
}

// Do sends one API request; body nil is a GET. Non-2xx replies are errors
// carrying the service's message.
func (c *HubClient) Do(ctx context.Context, method, path string, body, reply any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Origin", c.origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("管理中心没有响应：%w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("%s", strings.TrimSpace(string(data)))
	}
	if reply != nil {
		return json.Unmarshal(data, reply)
	}
	return nil
}

// AgentCall runs a named workbench operation on an instance. A controller
// started by another Cage build refuses the version handshake before any
// request is sent; browser operations then go to that controller's own
// authenticated browser API, as the Hub's previews do.
func AgentCall(ctx context.Context, configPath, operation string, input json.RawMessage) (json.RawMessage, error) {
	reply, err := workbench.AgentCallTarget(ctx, configPath, workbench.AgentTarget{Scope: "local"}, operation, input)
	var agentErr *workbench.AgentError
	if err == nil || !errors.As(err, &agentErr) || agentErr.Code != "controller_mismatch" || !strings.HasPrefix(operation, "browser.") {
		return reply, err
	}
	c, directErr := openDirectController(ctx, filepath.Dir(configPath))
	if directErr != nil {
		return nil, fmt.Errorf("%v（实例控制器：%v）", err, directErr)
	}
	c.client.Timeout = 2 * time.Minute
	method, path := http.MethodPost, "/api/browser/"+strings.TrimPrefix(operation, "browser.")
	var body any = input
	if operation == "browser.tabs" {
		method, body = http.MethodGet, nil
	}
	data, _, err := c.do(ctx, method, path, body)
	if err != nil && len(data) > 0 {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(data)))
	}
	return data, err
}

func fileModTime(f *os.File) time.Time {
	st, err := f.Stat()
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// appRoutes serves Hub applications: the installed apps, the offline
// catalog, runs and AI providers. Everything goes through apps.Engine.
func (s *Server) appRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/apps", s.appList)
	mux.HandleFunc("POST /api/apps", s.appAction)
	mux.HandleFunc("POST /api/apps/upload", s.appUpload)
	mux.HandleFunc("GET /api/apps/export/{name}", s.appExport)
	mux.HandleFunc("GET /api/apps/revision/{name}", s.appRevision)
	mux.HandleFunc("POST /api/apps/run", s.appRun)
	mux.HandleFunc("GET /api/apps/runs", s.appRuns)
	mux.HandleFunc("POST /api/apps/runs/clear", s.appRunsClear)
	mux.HandleFunc("GET /api/apps/runs/{id}", s.appRunDetail)
	mux.HandleFunc("DELETE /api/apps/runs/{id}", s.appRunDelete)
	mux.HandleFunc("POST /api/apps/runs/{id}/pause", s.appRunPause)
	mux.HandleFunc("POST /api/apps/runs/{id}/resume", s.appRunResume)
	mux.HandleFunc("POST /api/apps/runs/{id}/cancel", s.appRunCancel)
	mux.HandleFunc("POST /api/apps/runs/{id}/answer", s.appRunAnswer)
	mux.HandleFunc("GET /api/apps/runs/{id}/artifacts/{name}", s.appArtifact)
	mux.HandleFunc("GET /api/apps/providers", s.appProviders)
	mux.HandleFunc("GET /api/apps/menus", s.appMenus)
	mux.HandleFunc("GET /api/apps/menus/{app}/{menu}", s.appMenuData)
	mux.HandleFunc("POST /api/apps/menus/{app}/{menu}", s.appMenuWrite)
	mux.HandleFunc("GET /api/apps/status-bar", s.appStatusBar)
	mux.HandleFunc("GET /api/apps/ui-state/{name}", s.appUIState)
	mux.HandleFunc("POST /api/apps/ui-state/{name}", s.appUIStateWrite)
	mux.HandleFunc("POST /api/apps/view-lease/{name}", s.appViewLease)
	mux.HandleFunc("GET /api/apps/icon/{name}", s.appIcon)
	mux.HandleFunc("GET /api/apps/pages/{name}/{page...}", s.appPage)
	mux.HandleFunc("GET /api/automation", s.appAutomationList)
	mux.HandleFunc("POST /api/automation", s.appAutomationAction)
	mux.HandleFunc("POST /api/apps/providers", s.appProviderAction)
	mux.HandleFunc("GET /api/extensions", s.appExtensionList)
}

func (s *Server) apps(w http.ResponseWriter) *apps.Engine {
	if s.Apps == nil {
		http.Error(w, "应用功能没有启用", http.StatusServiceUnavailable)
	}
	return s.Apps
}

func (s *Server) appList(w http.ResponseWriter, _ *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	installed, err := e.List()
	if err != nil {
		requestError(w, err)
		return
	}
	catalog, err := e.CatalogList()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"apps": installed, "catalog": catalog, "busy": e.Busy()})
}

type appRequest struct {
	Action      string              `json:"action"`
	Name        string              `json:"name"`
	Permissions []string            `json:"permissions,omitempty"`
	Policies    map[string]string   `json:"policies,omitempty"`
	Trust       *authz.TrustConfig  `json:"trust,omitempty"`
	Network     []string            `json:"network,omitempty"`
	Scope       *apps.InstanceScope `json:"scope,omitempty"`
	Settings    map[string]string   `json:"settings,omitempty"`
	Clear       []string            `json:"clear,omitempty"`
	// Path is the folder of a linked app.
	Path string `json:"path,omitempty"`
}

func (s *Server) appAction(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in appRequest
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	var v apps.AppView
	var err error
	switch in.Action {
	case "install":
		v, err = e.InstallCatalog(in.Name)
	case "link":
		// Development: run the app straight from a folder; edits take
		// effect on the next run without reinstalling or restarting Cage.
		v, err = e.InstallLink(in.Path)
	case "grant":
		v, err = e.Grant(in.Name)
	case "permissions":
		if in.Policies != nil || in.Trust != nil {
			v, err = e.SetPermissionsPolicy(in.Name, in.Policies, in.Network, in.Trust)
		} else {
			v, err = e.SetPermissions(in.Name, in.Permissions, in.Network)
		}
	case "trust":
		if in.Trust == nil {
			err = errors.New("缺少信任策略参数")
		} else {
			v, err = e.SetAppTrust(in.Name, *in.Trust)
		}
	case "scope":
		if in.Scope == nil {
			err = errors.New("缺少实例范围参数")
		} else {
			v, err = e.SetScope(in.Name, *in.Scope)
		}
	case "revoke":
		v, err = e.Revoke(in.Name)
	case "enable", "disable":
		v, err = e.SetEnabled(in.Name, in.Action == "enable")
	case "settings":
		v, err = e.SaveSettings(in.Name, in.Settings, in.Clear)
	case "remove":
		if err = e.Remove(in.Name); err == nil {
			jsonReply(w, map[string]bool{"removed": true})
			return
		}
	default:
		err = errors.New("未知操作")
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, v)
}

// appUpload installs a zip package sent as the raw request body.
func (s *Server) appUpload(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/zip" && ct != "application/x-zip-compressed" && ct != "application/octet-stream" {
		http.Error(w, "需要 zip 文件", http.StatusUnsupportedMediaType)
		return
	}
	v, err := e.InstallZip(http.MaxBytesReader(w, r.Body, 21<<20))
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, v)
}

func (s *Server) appExport(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var buf bytes.Buffer
	filename, err := e.ExportZip(r.PathValue("name"), &buf)
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) appRun(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in struct {
		Name       string         `json:"name"`
		Action     string         `json:"action"`
		Inputs     map[string]any `json:"inputs"`
		ClientMode string         `json:"client_mode,omitempty"`
	}
	if !readJSON(w, r, &in, 256<<10) {
		return
	}
	run, err := e.StartRunWithMode(in.Name, in.Action, in.Inputs, in.ClientMode)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, run)
}

// appRevision fingerprints an app's files, so its window can rerun it as
// soon as its code changes.
func (s *Server) appRevision(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	rev, err := e.Revision(r.PathValue("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonReply(w, map[string]any{"revision": rev, "linked": e.LinkedPath(r.PathValue("name"))})
}

func (s *Server) appRuns(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	jsonReply(w, map[string]any{"runs": e.Runs(r.URL.Query().Get("app"))})
}

func (s *Server) appRunDetail(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	d, err := e.Get(r.PathValue("id"), after)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	jsonReply(w, d)
}

func (s *Server) appRunPause(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	if err := e.Pause(r.PathValue("id")); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "paused": true})
}

func (s *Server) appRunResume(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	if err := e.Resume(r.PathValue("id")); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "paused": false})
}

func (s *Server) appRunCancel(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	if err := e.Cancel(r.PathValue("id")); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"canceled": true})
}

func (s *Server) appRunDelete(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	if err := e.DeleteRun(r.PathValue("id")); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"deleted": true})
}

func (s *Server) appRunsClear(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in struct {
		App string `json:"app,omitempty"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	removed, err := e.ClearRuns(in.App)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]int{"removed": removed})
}

// appRunAnswer answers the question a running app is waiting on.
func (s *Server) appRunAnswer(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		requestError(w, errors.New("回答无效"))
		return
	}
	if err := e.Answer(r.PathValue("id"), in.Value); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"answered": true})
}

func (s *Server) appArtifact(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	path, mime, err := e.ArtifactPath(r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "文件不存在", http.StatusNotFound)
		return
	}
	defer f.Close()
	// Only pictures and plain text are shown inline; anything else is a
	// download so a page an app saved cannot run in the Hub's origin.
	switch mime {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	case "text/plain", "application/json":
		mime += "; charset=utf-8"
	default:
		mime = "application/octet-stream"
		w.Header().Set("Content-Disposition", "attachment")
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	http.ServeContent(w, r, "", fileModTime(f), f)
}

func (s *Server) appProviders(w http.ResponseWriter, _ *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	list, err := e.Providers()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"providers": list})
}

func (s *Server) appMenus(w http.ResponseWriter, _ *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	list, err := e.Menus()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, list)
}
func (s *Server) appMenuData(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	d, err := e.MenuData(r.PathValue("app"), r.PathValue("menu"))
	if err != nil {
		requestError(w, err)
		return
	}
	// A menu may bring its own records up to date; the window keeps reading
	// while that run is going.
	if state, refreshErr := e.MenuRefresh(d.App, d.ID); refreshErr != nil {
		d.RefreshError = refreshErr.Error()
	} else {
		d.Refreshing, d.RefreshError = state.RunID, state.Error
	}
	jsonReply(w, d)
}

// appMenuWrite inserts, updates or deletes one record of a menu's store.
func (s *Server) appMenuWrite(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in apps.MenuWrite
	if !readJSON(w, r, &in, 8<<20) {
		return
	}
	d, err := e.WriteMenuRecords(r.PathValue("app"), r.PathValue("menu"), in)
	if err != nil {
		if errors.Is(err, apps.ErrMenuStale) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		requestError(w, err)
		return
	}
	jsonReply(w, d)
}
func (s *Server) appStatusBar(w http.ResponseWriter, _ *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	items, err := e.StatusBarItems()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"items": items})
}

func (s *Server) appUIState(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	raw, err := e.UIState(r.PathValue("name"))
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"state": raw})
}

func (s *Server) appUIStateWrite(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var raw json.RawMessage
	if !readJSON(w, r, &raw, 64<<10) {
		return
	}
	if err := e.SaveUIState(r.PathValue("name"), raw); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true})
}

func (s *Server) appViewLease(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in apps.ViewLeaseInput
	if !readJSON(w, r, &in, 8<<10) {
		return
	}
	st, err := e.ViewLeaseAction(r.PathValue("name"), in)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, st)
}

func (s *Server) appIcon(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	p, err := e.IconPath(r.PathValue("name"), r.URL.Query().Get("kind"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.Error(w, "图标不存在", http.StatusNotFound)
		return
	}
	defer f.Close()
	mime := "application/octet-stream"
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		mime = "image/png"
	case ".ico":
		mime = "image/x-icon"
	case ".svg":
		mime = "image/svg+xml"
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:")
	case ".webp":
		mime = "image/webp"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", fileModTime(f), f)
}

func (s *Server) appPage(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	p, err := e.PagePath(r.PathValue("name"), r.PathValue("page"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.Error(w, "文件不存在", http.StatusNotFound)
		return
	}
	defer f.Close()
	mime := "application/octet-stream"
	switch strings.ToLower(filepath.Ext(p)) {
	case ".html", ".htm":
		mime = "text/html; charset=utf-8"
	case ".js", ".mjs":
		mime = "application/javascript; charset=utf-8"
	case ".css":
		mime = "text/css; charset=utf-8"
	case ".json":
		mime = "application/json; charset=utf-8"
	case ".svg":
		mime = "image/svg+xml"
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".webp":
		mime = "image/webp"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")
	http.ServeContent(w, r, "", fileModTime(f), f)
}

func (s *Server) appProviderAction(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in struct {
		Action   string        `json:"action"`
		Provider apps.Provider `json:"provider"`
		ID       string        `json:"id,omitempty"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	var list []apps.ProviderView
	var err error
	switch in.Action {
	case "save":
		list, err = e.SaveProvider(in.Provider)
	case "remove":
		list, err = e.RemoveProvider(in.ID, false)
	case "clear-key":
		list, err = e.RemoveProvider(in.ID, true)
	case "test":
		res, err := e.TestProvider(r.Context(), in.ID)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, res)
		return
	default:
		err = errors.New("未知操作")
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"providers": list})
}
