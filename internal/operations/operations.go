// Package operations keeps the lifecycle jobs of the platform: one durable
// record per start, stop, restart, clone or delete. A record is written
// before the job runs and updated as it finishes, so a Hub restart can tell
// the user what was interrupted instead of losing the job with the process.
package operations

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// State is the lifecycle of one operation.
type State string

const (
	Queued      State = "queued"
	Running     State = "running"
	Succeeded   State = "succeeded"
	Failed      State = "failed"
	Cancelled   State = "cancelled"
	Interrupted State = "interrupted"
)

// Keep is how many finished operations a root retains.
const Keep = 100

const maxRecord = 1 << 20

// Origins name the process that started a job. The Hub is the only one that
// keeps a job in memory and can cancel it; the others only leave a record.
const (
	OriginHub = "hub"
	OriginMCP = "mcp"
	OriginCLI = "cli"
)

// Operation is one platform job.
type Operation struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	InstanceID   string `json:"instance_id,omitempty"`
	InstanceName string `json:"instance_name,omitempty"`
	State        State  `json:"state"`
	Phase        string `json:"phase,omitempty"`
	Message      string `json:"message,omitempty"`
	Error        string `json:"error,omitempty"`
	Output       string `json:"output,omitempty"`
	RequestID    string `json:"request_id,omitempty"`
	// RequestFingerprint is persisted to detect use of a request ID with
	// different arguments. It contains no command arguments or credentials.
	RequestFingerprint string     `json:"request_fingerprint,omitempty"`
	Target             string     `json:"target_state,omitempty"`
	Observed           string     `json:"observed_state,omitempty"`
	ResultInstance     string     `json:"result_instance,omitempty"`
	RequestedBy        string     `json:"requested_by,omitempty"`
	CancelRequested    bool       `json:"cancel_requested,omitempty"`
	Origin             string     `json:"origin,omitempty"`
	PID                int        `json:"pid,omitempty"`
	Exe                string     `json:"exe,omitempty"`
	Version            string     `json:"version,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
}

// KindMessage is the progress text of a job kind.
func KindMessage(kind string) string {
	switch kind {
	case "start":
		return "正在启动实例…"
	case "stop":
		return "正在停止实例…"
	case "restart":
		return "正在重启实例…"
	case "clone":
		return "正在复制实例…"
	case "delete":
		return "正在删除实例…"
	case "reinitialize":
		return "正在重新初始化实例…"
	}
	return "正在处理…"
}

// Tail bounds what is saved as a job's output.
func Tail(s string) string {
	const max = 64 << 10
	if len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}

// Provenance fills in who runs a job: the origin, this process and the
// executable it runs, so a record says which build started it.
func (o *Operation) Provenance(origin string) {
	o.Origin = origin
	o.PID = os.Getpid()
	if exe, err := os.Executable(); err == nil {
		o.Exe = exe
	}
	o.Version = version.Version
}

// Running reports whether the job is queued or executing.
func (o Operation) Running() bool { return o.State == Queued || o.State == Running }

// Dir is the folder of operation records under a platform root.
func Dir(root string) string { return filepath.Join(root, "operations") }

// Store owns the records of one root.
type Store struct {
	dir string
	mu  sync.Mutex
}

func New(root string) *Store { return &Store{dir: Dir(root)} }

// Recorder writes the same durable records as the Hub from a process that is
// not the Hub, so an MCP or command-line job shows up in the Hub's operations
// page and a Hub restart can tell it was interrupted.
type Recorder struct{ store *Store }

func NewRecorder(root string) *Recorder { return &Recorder{store: New(root)} }

// Begin records a running job and returns its id and the function that ends
// it. A record that cannot be written is not fatal: the job still runs, it
// just stays invisible to the Hub.
func (r *Recorder) Begin(kind, instanceID, instanceName, origin string) (string, func(error, string), error) {
	id, err := NewID()
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	op := Operation{
		ID: id, Kind: kind, InstanceID: instanceID, InstanceName: instanceName,
		State: Running, Phase: "running", Message: KindMessage(kind),
		CreatedAt: now, StartedAt: &now,
	}
	op.Provenance(origin)
	if err := r.store.Create(op); err != nil {
		return "", nil, err
	}
	finish := func(runErr error, output string) {
		_, _ = r.store.Update(id, func(saved *Operation) error {
			ended := time.Now().UTC()
			saved.FinishedAt = &ended
			saved.Output = Tail(output)
			switch {
			case runErr == nil:
				saved.State, saved.Phase, saved.Message, saved.Error = Succeeded, "done", "完成", ""
			case errors.Is(runErr, context.Canceled):
				saved.State, saved.Phase, saved.Message = Cancelled, "cancelled", "已取消"
				saved.Error = "操作已取消；请核对实例状态"
			default:
				saved.State, saved.Phase, saved.Message, saved.Error = Failed, "failed", "失败", runErr.Error()
			}
			return nil
		})
		_ = r.store.Prune(Keep)
	}
	return id, finish, nil
}

// ForeignRunning reports a job of another live process on the instance, so
// the Hub can refuse to start a second one. A record of a process that is
// gone is stale and never blocks.
func (s *Store) ForeignRunning(instanceID, origin string) (Operation, bool, error) {
	if instanceID == "" {
		return Operation{}, false, nil
	}
	list, err := s.List()
	if err != nil {
		return Operation{}, false, err
	}
	for _, op := range list {
		if !op.Running() || op.InstanceID != instanceID || op.Origin == origin {
			continue
		}
		if op.PID > 0 && processAlive(op.PID) {
			return op, true, nil
		}
	}
	return Operation{}, false, nil
}

// NewID makes an operation id.
func NewID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func validID(id string) bool {
	if len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// Create writes a new record. The caller must not reuse an id.
func (s *Store) Create(op Operation) error {
	if !validID(op.ID) {
		return errors.New("操作编号无效")
	}
	if op.CreatedAt.IsZero() {
		op.CreatedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.path(op.ID)
	if _, err := os.Lstat(path); err == nil {
		return errors.New("操作编号已存在")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.writeLocked(op)
}

// Update changes one record and returns the saved value.
func (s *Store) Update(id string, fn func(*Operation) error) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.readLocked(id)
	if err != nil {
		return Operation{}, err
	}
	if err := fn(&op); err != nil {
		return Operation{}, err
	}
	if err := s.writeLocked(op); err != nil {
		return Operation{}, err
	}
	return op, nil
}

// Get reads one record.
func (s *Store) Get(id string) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked(id)
}

// List returns every record, newest first.
func (s *Store) List() ([]Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Operation{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Operation, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		op, err := s.readLocked(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// InterruptUnfinished marks jobs left queued or running by a previous Hub
// process. They cannot be resumed: the child command died with it. A job of
// another process that is still alive is left alone: it is not this Hub's to
// interrupt, and its own process will finish it.
func (s *Store) InterruptUnfinished(reason string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	changed := 0
	now := time.Now().UTC()
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		op, err := s.readLocked(id)
		if err != nil {
			return changed, err
		}
		if !op.Running() {
			continue
		}
		if op.Origin != "" && op.Origin != OriginHub && op.PID > 0 && processAlive(op.PID) {
			continue
		}
		op.State = Interrupted
		op.Phase = string(Interrupted)
		op.Message = "操作被中断"
		op.Error = reason
		op.FinishedAt = &now
		if err := s.writeLocked(op); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// Prune keeps the newest finished records and never removes a running one.
func (s *Store) Prune(keep int) error {
	if keep <= 0 {
		keep = Keep
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type record struct {
		id   string
		name string
		at   time.Time
		live bool
	}
	var records []record
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		op, err := s.readLocked(id)
		if err != nil {
			return err
		}
		records = append(records, record{id: id, name: entry.Name(), at: op.CreatedAt, live: op.Running()})
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].at.After(records[j].at) })
	finished := 0
	for _, r := range records {
		if r.live {
			continue
		}
		finished++
		if finished <= keep {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, r.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

func (s *Store) readLocked(id string) (Operation, error) {
	var op Operation
	if !validID(id) {
		return op, errors.New("操作编号无效")
	}
	f, err := os.Open(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return op, ErrNotFound
	}
	if err != nil {
		return op, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return op, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxRecord {
		return op, fmt.Errorf("操作记录 %s 无效", id)
	}
	if err := json.NewDecoder(f).Decode(&op); err != nil {
		return op, fmt.Errorf("操作记录 %s 已损坏：%w", id, err)
	}
	if op.ID != id || !validID(op.ID) {
		return op, fmt.Errorf("操作记录 %s 编号不一致", id)
	}
	return op, nil
}

func (s *Store) writeLocked(op Operation) error {
	data, err := json.MarshalIndent(op, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxRecord {
		return errors.New("操作记录超过 1 MiB")
	}
	if err := host.EnsurePrivateDir(s.dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".operation-*")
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
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path(op.ID))
}

// ErrNotFound is returned for an unknown operation id.
var ErrNotFound = errors.New("没有这个操作")
