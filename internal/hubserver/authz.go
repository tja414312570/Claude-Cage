package hubserver

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

func (s *Server) authzCatalog(w http.ResponseWriter, _ *http.Request) {
	jsonReply(w, authz.Catalog())
}

func (s *Server) authzPending(w http.ResponseWriter, _ *http.Request) {
	pending, err := authz.NewBroker(s.Root).ListPending()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"pending": pending})
}

func (s *Server) authzDecide(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.Header.Get("Referer"), "/api/apps/pages/") || r.Header.Get("X-Cage-Hub-Control") != "1" {
		http.Error(w, "第三方应用页面不能自行审批权限", http.StatusForbidden)
		return
	}
	var in struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if !readJSON(w, r, &in, 2048) {
		return
	}
	req, err := authz.NewBroker(s.Root).SubmitDecision(in.ID, in.Action)
	if err != nil {
		requestError(w, err)
		return
	}
	// Persist trust / permanent policy updates immediately so Hub UI queries reflect
	// the new state without waiting for the remote caller's next poll.
	s.applyPersistentDecision(r.Context(), req, in.Action)
	jsonReply(w, map[string]any{"ok": true, "request": req, "action": in.Action})
}

func (s *Server) applyPersistentDecision(ctx context.Context, req authz.PendingRequest, action string) {
	switch req.PrincipalType {
	case "mcp":
		switch action {
		case authz.DecisionAlways:
			_ = mcpservice.SetClientPermission(ctx, s.Root, req.PrincipalID, req.Permission, authz.PolicyAllow)
		case authz.DecisionDenyAlways:
			_ = mcpservice.SetClientPermission(ctx, s.Root, req.PrincipalID, req.Permission, authz.PolicyDeny)
		case authz.DecisionTrust24h:
			_ = mcpservice.SetClientTrust(ctx, s.Root, req.PrincipalID, authz.TrustConfig{Mode: authz.Trust24h})
		case authz.DecisionTrustAlways:
			_ = mcpservice.SetClientTrust(ctx, s.Root, req.PrincipalID, authz.TrustConfig{Mode: authz.TrustAlways})
		}
	case "app":
		if s.Apps == nil {
			return
		}
		switch action {
		case authz.DecisionTrust24h:
			_, _ = s.Apps.SetAppTrust(req.PrincipalID, authz.TrustConfig{Mode: authz.Trust24h})
		case authz.DecisionTrustAlways:
			_, _ = s.Apps.SetAppTrust(req.PrincipalID, authz.TrustConfig{Mode: authz.TrustAlways})
		}
	}
}

func (s *Server) authzAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	entries, err := authz.QueryAudit(s.Root, authz.AuditFilter{
		PrincipalType: q.Get("principal_type"),
		PrincipalID:   q.Get("principal_id"),
		Tier:          q.Get("tier"),
		Decision:      q.Get("decision"),
		Limit:         limit,
	})
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"entries": entries})
}
