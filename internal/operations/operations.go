// Package operations keeps the lifecycle jobs of the platform: one durable
// record per start, stop, restart, clone or delete. A record is written
// before the job runs and updated as it finishes, so a Hub restart can tell
// the user what was interrupted instead of losing the job with the process.
package operations

import (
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

// Operation is one platform job.
type Operation struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	InstanceID      string     `json:"instance_id,omitempty"`
	InstanceName    string     `json:"instance_name,omitempty"`
	State           State      `json:"state"`
	Phase           string     `json:"phase,omitempty"`
	Message         string     `json:"message,omitempty"`
	Error           string     `json:"error,omitempty"`
	Output          string     `json:"output,omitempty"`
	CancelRequested bool       `json:"cancel_requested,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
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
// process. They cannot be resumed: the child command died with it.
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
