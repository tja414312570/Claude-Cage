package authz

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

const (
	maxAuditBytes = 2 << 20
	maxAuditKeep  = 5000
)

// AuditEntry is one authorization/decision record persisted to hub/authz-audit.jsonl.
type AuditEntry struct {
	Time          time.Time `json:"time"`
	PrincipalType string    `json:"principal_type"`
	PrincipalID   string    `json:"principal_id"`
	PrincipalName string    `json:"principal_name"`
	Permission    string    `json:"permission"`
	PermTitle     string    `json:"perm_title,omitempty"`
	Tier          string    `json:"tier"`
	Tool          string    `json:"tool,omitempty"`
	Resource      string    `json:"resource,omitempty"`
	Decision      string    `json:"decision"` // trusted, policy_allow, once, session, always, deny, deny_always, policy_deny, timeout
}

// AuditFilter narrows audit queries returned to the Hub UI.
type AuditFilter struct {
	PrincipalType string
	PrincipalID   string
	Tier          string
	Decision      string
	Limit         int
}

func auditPath(root string) string {
	return filepath.Join(root, "hub", "authz-audit.jsonl")
}

// AppendAudit records one authorization event safely across processes and compacts
// the JSONL file once it exceeds maxAuditBytes.
func AppendAudit(root string, entry AuditEntry) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	path := auditPath(root)
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	if entry.Time.IsZero() {
		entry.Time = time.Now().UTC()
	}
	def := Lookup(entry.Permission)
	if entry.PermTitle == "" {
		entry.PermTitle = def.Title
	}
	if entry.Tier == "" {
		entry.Tier = def.Tier
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	unlock, err := filelock.Acquire(ctx, path+".lock", 3*time.Second, "权限审计日志正被写入")
	if err != nil {
		return err
	}
	defer unlock()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_ = host.ProtectFile(path)
	_, writeErr := f.Write(append(line, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}

	if info, err := os.Stat(path); err == nil && info.Size() > maxAuditBytes {
		_ = compactAuditLocked(path)
	}
	return nil
}

func compactAuditLocked(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) <= maxAuditKeep {
		return nil
	}
	kept := strings.Join(lines[len(lines)-maxAuditKeep:], "\n") + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(path), ".audit-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = host.ProtectFile(tmp.Name()); err == nil {
		_, err = tmp.WriteString(kept)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// QueryAudit reads matching audit records from newest to oldest.
func QueryAudit(root string, filter AuditFilter) ([]AuditEntry, error) {
	if strings.TrimSpace(root) == "" {
		return []AuditEntry{}, nil
	}
	path := auditPath(root)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []AuditEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	all := make([]AuditEntry, 0, 128)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var item AuditEntry
		if json.Unmarshal([]byte(raw), &item) != nil {
			continue
		}
		if filter.PrincipalType != "" && item.PrincipalType != filter.PrincipalType {
			continue
		}
		if filter.PrincipalID != "" && item.PrincipalID != filter.PrincipalID {
			continue
		}
		if filter.Tier != "" && item.Tier != filter.Tier {
			continue
		}
		if filter.Decision != "" && item.Decision != filter.Decision {
			continue
		}
		all = append(all, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	out := make([]AuditEntry, 0, min(limit, len(all)))
	for i := len(all) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, all[i])
	}
	return out, nil
}
