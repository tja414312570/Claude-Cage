package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"
)

type instanceAppView struct {
	Plugin        string `json:"plugin"`
	ID            string `json:"id"`
	Title         string `json:"title"`
	Installed     bool   `json:"installed"`
	Running       bool   `json:"running"`
	Failed        bool   `json:"failed"`
	FailureReason string `json:"failure_reason,omitempty"`
	Busy          bool   `json:"busy,omitempty"`
	Message       string `json:"message,omitempty"`
	Error         string `json:"error,omitempty"`
}

type instanceAppsView struct {
	Apps    []instanceAppView `json:"apps"`
	Claude  json.RawMessage   `json:"claude,omitempty"`
	Problem string            `json:"problem,omitempty"`
}

var appPathPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (s *Server) instanceApps(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		requestError(w, err)
		return
	}
	raw, _, err := controller.do(ctx, http.MethodGet, "/api/host-tools", nil)
	if err != nil {
		requestError(w, err)
		return
	}
	var tools struct {
		Plugins []struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
			Enabled     bool   `json:"enabled"`
			Contributes *struct {
				DesktopApps []struct {
					ID    string `json:"id"`
					Title string `json:"title"`
				} `json:"desktop_apps"`
			} `json:"contributes"`
		} `json:"plugins"`
	}
	view := instanceAppsView{Apps: []instanceAppView{}}
	if json.Unmarshal(raw, &tools) != nil {
		view.Problem = "主机工具返回了无效数据"
		jsonReply(w, view)
		return
	}
	for _, plugin := range tools.Plugins {
		if !plugin.Enabled || plugin.Contributes == nil {
			continue
		}
		for _, app := range plugin.Contributes.DesktopApps {
			title := app.Title
			if title == "" {
				title = app.ID
			}
			entry := instanceAppView{Plugin: plugin.Name, ID: app.ID, Title: title}
			if status, _, statusErr := controller.do(ctx, http.MethodGet, "/api/desktop-apps/"+plugin.Name+"/"+app.ID+"/status", nil); statusErr == nil {
				_ = json.Unmarshal(status, &entry)
				entry.Plugin, entry.ID, entry.Title = plugin.Name, app.ID, title
			}
			view.Apps = append(view.Apps, entry)
		}
	}
	if claude, _, claudeErr := controller.do(ctx, http.MethodGet, "/api/claude-desktop", nil); claudeErr == nil {
		view.Claude = json.RawMessage(claude)
	}
	jsonReply(w, view)
}

func (s *Server) instanceAppAction(w http.ResponseWriter, r *http.Request) {
	controller, ok := s.instanceController(w, r)
	if !ok {
		return
	}
	plugin, app, action := r.PathValue("plugin"), r.PathValue("app"), r.PathValue("action")
	if !appPathPart.MatchString(plugin) || !appPathPart.MatchString(app) {
		requestError(w, errors.New("应用标识无效"))
		return
	}
	switch action {
	case "start", "stop", "install", "update", "remove":
	default:
		requestError(w, errors.New("不支持的插件应用操作"))
		return
	}
	raw, _, err := controller.do(r.Context(), http.MethodPost, "/api/desktop-apps/"+plugin+"/"+app+"/"+action, map[string]any{})
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (s *Server) instanceClaudeDesktopAction(w http.ResponseWriter, r *http.Request) {
	controller, ok := s.instanceController(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	switch action {
	case "install", "update", "start", "stop":
	default:
		requestError(w, errors.New("不支持的 Claude Desktop 操作"))
		return
	}
	raw, _, err := controller.do(r.Context(), http.MethodPost, "/api/claude-desktop/"+action, map[string]any{})
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (s *Server) instanceController(w http.ResponseWriter, r *http.Request) (*directController, bool) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		requestError(w, err)
		return nil, false
	}
	return controller, true
}
