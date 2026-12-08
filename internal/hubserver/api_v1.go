package hubserver

// Versioned platform API. It is a thin adapter over the same Managers the
// Hub page uses; MCP and automation depend on this shape, not on the page's
// legacy routes.

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

type operationView struct {
	operations.Operation
	Running bool `json:"running"`
}

func viewOperation(op operations.Operation) operationView {
	return operationView{Operation: op, Running: op.Running()}
}

func (s *Server) apiV1Host(w http.ResponseWriter, r *http.Request) {
	instances, err := s.Instances.Registered()
	if err != nil {
		requestError(w, err)
		return
	}
	ops, _ := s.operations().list()
	running := 0
	for _, op := range ops {
		if op.Running() {
			running++
		}
	}
	jsonReply(w, map[string]any{
		"version": version.Version, "platform": runtime.GOOS, "root": s.Root,
		"instances":  len(instances),
		"account":    map[string]any{"exists": false, "disabled": true, "required": false},
		"base_ready": s.Instances.BaseReady(), "operations_running": running,
	})
}

func (s *Server) apiV1Instances(w http.ResponseWriter, r *http.Request) {
	views, err := s.instanceViews(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	views = filterInstanceViews(views, instances.FilterFromQuery(r.URL.Query()))
	jsonReply(w, map[string]any{"instances": views})
}

func (s *Server) apiV1Instance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	views, err := s.instanceViews(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	for _, view := range views {
		if view.ID == id {
			log, err := s.operations().list()
			if err != nil {
				requestError(w, err)
				return
			}
			history := []operationView{}
			for _, op := range log {
				if op.InstanceID == id {
					history = append(history, viewOperation(op))
				}
			}
			jsonReply(w, map[string]any{"instance": view, "operations": history})
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) apiV1InstanceAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "start", "stop", "restart", "clone", "delete", "reinitialize":
	default:
		http.Error(w, "不支持的操作；长生命周期操作有 start、stop、restart、clone、delete、reinitialize", http.StatusBadRequest)
		return
	}
	var in instanceRequest
	if r.ContentLength != 0 {
		if !readJSON(w, r, &in, 8<<10) {
			return
		}
	}
	in.Action, in.Instance = action, r.PathValue("id")
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		in.RequestID = key
	}
	inst, op, err := s.startInstanceAction(in)
	if err != nil {
		if errors.Is(err, errOperationRunning) || errors.Is(err, errRequestConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{
		"operation_id": op.ID, "instance": inst.ID, "action": action,
		"state": op.State, "operation_url": "/api/v1/operations/" + op.ID,
	})
}

func (s *Server) apiV1Operations(w http.ResponseWriter, r *http.Request) {
	list, err := s.operations().list()
	if err != nil {
		requestError(w, err)
		return
	}
	views := make([]operationView, len(list))
	for i, op := range list {
		views[i] = viewOperation(op)
	}
	jsonReply(w, map[string]any{"operations": views})
}

func (s *Server) apiV1Operation(w http.ResponseWriter, r *http.Request) {
	op, err := s.operations().get(r.PathValue("id"))
	if errors.Is(err, operations.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, viewOperation(op))
}

func (s *Server) apiV1CancelOperation(w http.ResponseWriter, r *http.Request) {
	op, err := s.operations().cancel(r.PathValue("id"))
	if errors.Is(err, operations.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		code := http.StatusConflict
		if strings.Contains(err.Error(), "损坏") {
			code = http.StatusInternalServerError
		}
		http.Error(w, err.Error(), code)
		return
	}
	jsonReply(w, viewOperation(op))
}

func (s *Server) apiV1Templates(w http.ResponseWriter, r *http.Request) {
	b := &s.base
	b.mu.Lock()
	phase, message, buildErr := b.phase, b.message, b.err
	running := b.running
	b.mu.Unlock()
	rec := s.loadBaseRecord()
	base := s.Instances.BaseProfile()
	versionText, _ := os.ReadFile(filepath.Join(base, "state", state.BaseVersion))
	reply := map[string]any{
		"id": "base", "system": "debian-13", "profile": base,
		"ready": s.Instances.BaseReady(), "building": running,
		"phase": phase, "message": message, "error": buildErr,
		"proxy": rec.Proxy, "options": rec.Options,
		"version": strings.TrimSpace(string(versionText)),
		"storage": s.Root,
	}
	if !rec.Built.IsZero() {
		reply["built_at"] = rec.Built
	}
	jsonReply(w, reply)
}

func (s *Server) apiV1Proxies(w http.ResponseWriter, r *http.Request) {
	st, err := s.Proxies.Status(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, st)
}
