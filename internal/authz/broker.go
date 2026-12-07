package authz

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// DefaultApprovalTimeout is how long a runtime JIT approval waits before auto-denying.
const DefaultApprovalTimeout = 2 * time.Minute

// PendingRequest describes one live permission approval request waiting for user action.
type PendingRequest struct {
	ID            string    `json:"id"`
	PrincipalType string    `json:"principal_type"` // "app" | "mcp"
	PrincipalID   string    `json:"principal_id"`
	PrincipalName string    `json:"principal_name"`
	Permission    string    `json:"permission"`
	PermTitle     string    `json:"perm_title,omitempty"`
	Group         string    `json:"group,omitempty"`
	Tier          string    `json:"tier"`
	Tool          string    `json:"tool,omitempty"`
	Resource      string    `json:"resource,omitempty"`
	Summary       string    `json:"summary"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// Decision is the user's response written by the Hub server for a waiting caller.
type Decision struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	DecidedAt time.Time `json:"decided_at"`
}

// Broker coordinates cross-process JIT permission prompts through private Hub files.
type Broker struct {
	Root string
}

// NewBroker returns a file-backed approval broker rooted at root.
func NewBroker(root string) *Broker {
	return &Broker{Root: root}
}

func (b *Broker) pendingDir() string  { return filepath.Join(b.Root, "hub", "authz", "pending") }
func (b *Broker) decisionDir() string { return filepath.Join(b.Root, "hub", "authz", "decisions") }

func newRequestID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405.000000000")))
}

func writeAtomicJSON(path string, v any) error {
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".authz-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func safeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isHexOrWord := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_'
		if !isHexOrWord {
			return false
		}
	}
	return true
}

// RequestApproval creates a pending request file and blocks until the user responds,
// the context cancels, or timeout elapses.
func (b *Broker) RequestApproval(ctx context.Context, req PendingRequest, timeout time.Duration) (Decision, error) {
	if strings.TrimSpace(b.Root) == "" {
		return Decision{}, errors.New("缺少权限审批根目录")
	}
	if timeout <= 0 {
		timeout = DefaultApprovalTimeout
	}
	now := time.Now().UTC()
	if req.ID == "" {
		req.ID = newRequestID()
	}
	def := Lookup(req.Permission)
	if req.PermTitle == "" {
		req.PermTitle = def.Title
	}
	if req.Group == "" {
		req.Group = def.Group
	}
	if req.Tier == "" {
		req.Tier = def.Tier
	}
	if req.CreatedAt.IsZero() {
		req.CreatedAt = now
	}
	req.ExpiresAt = now.Add(timeout)

	pendingPath := filepath.Join(b.pendingDir(), req.ID+".json")
	decisionPath := filepath.Join(b.decisionDir(), req.ID+".json")
	if err := writeAtomicJSON(pendingPath, req); err != nil {
		return Decision{}, err
	}
	defer func() {
		_ = os.Remove(pendingPath)
		_ = os.Remove(decisionPath)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	for {
		if data, err := os.ReadFile(decisionPath); err == nil {
			var dec Decision
			if json.Unmarshal(data, &dec) == nil && ValidDecision(dec.Action) {
				return dec, nil
			}
		}
		select {
		case <-ctx.Done():
			return Decision{}, ctx.Err()
		case <-timer.C:
			return Decision{}, errors.New("等待管理中心权限审批超时")
		case <-ticker.C:
		}
	}
}

// ListPending returns active non-expired approval requests ordered oldest-first,
// pruning expired request files along the way.
func (b *Broker) ListPending() ([]PendingRequest, error) {
	dir := b.pendingDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []PendingRequest{}, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]PendingRequest, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var req PendingRequest
		if json.Unmarshal(data, &req) != nil || req.ID == "" {
			continue
		}
		if !req.ExpiresAt.IsZero() && now.After(req.ExpiresAt) {
			_ = os.Remove(path)
			_ = os.Remove(filepath.Join(b.decisionDir(), req.ID+".json"))
			continue
		}
		out = append(out, req)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// SubmitDecision validates the pending request ID, writes the user's decision, and
// returns the resolved request metadata so the Hub can persist always/trust updates.
func (b *Broker) SubmitDecision(id, action string) (PendingRequest, error) {
	if !safeID(id) {
		return PendingRequest{}, errors.New("审批请求编号无效")
	}
	if !ValidDecision(action) {
		return PendingRequest{}, errors.New("审批动作无效")
	}
	pendingPath := filepath.Join(b.pendingDir(), id+".json")
	data, err := os.ReadFile(pendingPath)
	if errors.Is(err, os.ErrNotExist) {
		return PendingRequest{}, errors.New("该审批请求已失效或已处理")
	}
	if err != nil {
		return PendingRequest{}, err
	}
	var req PendingRequest
	if json.Unmarshal(data, &req) != nil || req.ID == "" {
		return PendingRequest{}, errors.New("审批请求内容无效")
	}
	if !req.ExpiresAt.IsZero() && time.Now().UTC().After(req.ExpiresAt) {
		_ = os.Remove(pendingPath)
		return PendingRequest{}, errors.New("该审批请求已超时")
	}
	dec := Decision{
		ID:        req.ID,
		Action:    action,
		DecidedAt: time.Now().UTC(),
	}
	if err := writeAtomicJSON(filepath.Join(b.decisionDir(), req.ID+".json"), dec); err != nil {
		return PendingRequest{}, err
	}
	_ = os.Remove(pendingPath)
	return req, nil
}
