package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// NewApps makes the app engine of a Hub: runners are `exe app-runner`
// processes and browser calls go to each instance's workbench.
func NewApps(ctx context.Context, root, exe string, m *instances.Manager) *apps.Engine {
	if exe == "" {
		exe, _ = os.Executable()
	}
	return apps.New(ctx, root, m, AgentCall, apps.ExecLauncher(exe))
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
	mux.HandleFunc("POST /api/apps/run", s.appRun)
	mux.HandleFunc("GET /api/apps/runs", s.appRuns)
	mux.HandleFunc("GET /api/apps/runs/{id}", s.appRunDetail)
	mux.HandleFunc("POST /api/apps/runs/{id}/cancel", s.appRunCancel)
	mux.HandleFunc("GET /api/apps/runs/{id}/artifacts/{name}", s.appArtifact)
	mux.HandleFunc("GET /api/apps/providers", s.appProviders)
	mux.HandleFunc("POST /api/apps/providers", s.appProviderAction)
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
	Action   string            `json:"action"`
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings,omitempty"`
	Clear    []string          `json:"clear,omitempty"`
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
	case "grant":
		v, err = e.Grant(in.Name)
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

func (s *Server) appRun(w http.ResponseWriter, r *http.Request) {
	e := s.apps(w)
	if e == nil {
		return
	}
	var in struct {
		Name   string         `json:"name"`
		Action string         `json:"action"`
		Inputs map[string]any `json:"inputs"`
	}
	if !readJSON(w, r, &in, 256<<10) {
		return
	}
	run, err := e.StartRun(in.Name, in.Action, in.Inputs)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, run)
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
	default:
		err = errors.New("未知操作")
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"providers": list})
}
