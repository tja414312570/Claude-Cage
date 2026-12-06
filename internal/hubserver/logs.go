package hubserver

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// logLevels orders the severities a reader can filter by.
var logLevels = map[string]int{"debug": 0, "info": 1, "warn": 2, "error": 3}

// hubLogs returns the newest diagnostic records of the Hub itself. The
// records are redacted before they are written, so they are safe to show.
func (s *Server) hubLogs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 1000)
		}
	}
	minimum := 0
	if level := strings.TrimSpace(r.URL.Query().Get("level")); level != "" {
		rank, ok := logLevels[level]
		if !ok {
			http.Error(w, "日志级别无效", http.StatusBadRequest)
			return
		}
		minimum = rank
	}
	store := diagnostics.New(Dir(s.Root))
	events, err := store.Recent(limit, time.Time{})
	if err != nil {
		requestError(w, err)
		return
	}
	kept := make([]diagnostics.Event, 0, len(events))
	for _, event := range events {
		if rank, ok := logLevels[event.Level]; ok && rank >= minimum {
			kept = append(kept, event)
		}
	}
	info, infoErr := store.Info()
	reply := map[string]any{"events": kept}
	if infoErr == nil {
		reply["retention_days"] = info.RetentionDays
		reply["bytes"] = info.Bytes
		reply["files"] = info.Files
	}
	jsonReply(w, reply)
}
