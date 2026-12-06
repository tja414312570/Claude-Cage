package hubserver

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// extensionView is one extension the Hub knows about: a Hub app, or a plugin
// that runs inside one instance. The two kinds are listed together so a person
// sees everything that extends Cage in one place; installing and configuring
// them still happens where each kind lives.
type extensionView struct {
	// Kind is "app" or "plugin".
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Title is what the person sees.
	Title   string `json:"title"`
	Version string `json:"version,omitempty"`
	Enabled bool   `json:"enabled"`
	// Scope is "hub" for an app, or "instance:<id>" for a plugin.
	Scope string `json:"scope"`
	// Owner is what the person calls the place it lives in: the Hub, or the
	// instance's name.
	Owner string `json:"owner,omitempty"`
	// Source says where it came from, when that is known.
	Source string `json:"source,omitempty"`
	// SecretsSet counts the settings that hold a secret.
	SecretsSet int `json:"secrets_set"`
	// NeedsSettings is true while a required setting has no value.
	NeedsSettings bool     `json:"needs_settings"`
	Permissions   []string `json:"permissions,omitempty"`
	// Problem says why this entry could not be read.
	Problem string `json:"problem,omitempty"`
}

// appExtensions lists the Hub's own apps.
func (s *Server) appExtensions() ([]extensionView, error) {
	if s.Apps == nil {
		return nil, nil
	}
	list, err := s.Apps.List()
	if err != nil {
		return nil, err
	}
	out := make([]extensionView, 0, len(list))
	for _, app := range list {
		view := extensionView{
			Kind: "app", ID: app.Name, Title: app.Title, Version: app.Version,
			Enabled: app.Enabled, Scope: "hub", Owner: "Hub", Source: app.Source, Permissions: app.Permissions,
		}
		if app.Linked != "" {
			view.Source = app.Linked
		}
		for _, setting := range app.Settings {
			if setting.Type == "secret" && setting.Set {
				view.SecretsSet++
			}
			if setting.Required && !setting.Set {
				view.NeedsSettings = true
			}
		}
		if app.Error != "" {
			view.Problem = app.Error
		}
		out = append(out, view)
	}
	return out, nil
}

// pluginExtensions lists the plugins of every instance, asking each instance's
// own controller. An instance that cannot be reached is not an extension, so
// it is only counted: unreadable says how many instances were skipped.
func (s *Server) pluginExtensions(ctx context.Context) ([]extensionView, int, error) {
	if s.Instances == nil {
		return nil, 0, nil
	}
	list, err := s.Instances.Registered()
	if err != nil {
		return nil, 0, err
	}
	var mu sync.Mutex
	out := []extensionView{}
	unreadable := 0
	var wg sync.WaitGroup
	for _, inst := range list {
		wg.Add(1)
		go func(inst instances.Instance) {
			defer wg.Done()
			views, problem := s.instancePlugins(ctx, inst, "instance:"+inst.ID, inst.Name)
			mu.Lock()
			defer mu.Unlock()
			if problem != "" {
				unreadable++
				return
			}
			out = append(out, views...)
		}(inst)
	}
	wg.Wait()
	// Instances answer in whatever order they finish, so sort for a list
	// that does not reshuffle on every read.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Owner != out[j].Owner {
			return out[i].Owner < out[j].Owner
		}
		return out[i].ID < out[j].ID
	})
	return out, unreadable, nil
}

func (s *Server) instancePlugins(ctx context.Context, inst instances.Instance, scope, owner string) ([]extensionView, string) {
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		return nil, err.Error()
	}
	raw, _, err := controller.do(ctx, http.MethodGet, "/api/host-tools", nil)
	if err != nil {
		return nil, err.Error()
	}
	var tools struct {
		Plugins []struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
			Version     string `json:"version"`
			Enabled     bool   `json:"enabled"`
			Permissions []string `json:"permissions"`
		} `json:"plugins"`
	}
	if json.Unmarshal(raw, &tools) != nil {
		return nil, "主机工具返回了无效数据"
	}
	out := make([]extensionView, 0, len(tools.Plugins))
	for _, plugin := range tools.Plugins {
		title := plugin.DisplayName
		if title == "" {
			title = plugin.Name
		}
		out = append(out, extensionView{
			Kind: "plugin", ID: plugin.Name, Title: title, Version: plugin.Version,
			Enabled: plugin.Enabled, Scope: scope, Owner: owner, Permissions: plugin.Permissions,
		})
	}
	return out, ""
}

// appExtensionList returns every app and plugin as one list. Instances whose
// plugins could not be read are counted in unreadable instead of taking a
// place in the list.
func (s *Server) appExtensionList(w http.ResponseWriter, r *http.Request) {
	apps, err := s.appExtensions()
	if err != nil {
		requestError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	plugins, unreadable, err := s.pluginExtensions(ctx)
	if err != nil {
		requestError(w, err)
		return
	}
	extensions := append(append([]extensionView{}, apps...), plugins...)
	jsonReply(w, map[string]any{"extensions": extensions, "unreadable": unreadable})
}
