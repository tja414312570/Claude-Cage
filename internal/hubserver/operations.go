package hubserver

// Durable instance operations: the Hub owns the process that runs them, so
// the record is written before it starts and updated when it ends. A record
// left running by a previous Hub process is marked interrupted on the next
// start; it is never silently retried.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

// A failed operation stays on the instance row for this long, so a window
// that was not polling at that moment still tells the user.
const failureKeep = 2 * time.Minute

var errOperationRunning = errors.New("这个实例上的另一个操作仍在进行")
var errRequestConflict = errors.New("这个请求编号已用于另一项操作")

type commandReceipt struct {
	id, fingerprint, source string
}

// instanceOp is the compact operation shown on an instance row.
type instanceOp struct {
	ID       string           `json:"id,omitempty"`
	Kind     string           `json:"kind"`
	Running  bool             `json:"running"`
	Message  string           `json:"message,omitempty"`
	Error    string           `json:"error,omitempty"`
	State    operations.State `json:"state"`
	Observed string           `json:"observed_state,omitempty"`
	Phase    string           `json:"phase,omitempty"`
	Ended    *time.Time       `json:"-"`
}

type operationRunner struct {
	root      string
	store     *operations.Store
	startLane chan struct{}

	mu       sync.Mutex
	active   map[string]context.CancelFunc
	instance map[string]string // instance id -> the operation running on it
	// onFinish is told when an operation ends, outside the lock: automation
	// reacts to it.
	onFinish func(kind, instanceID string, failed bool)
}

func newOperationRunner(root string) *operationRunner {
	return &operationRunner{root: root, store: operations.New(root), startLane: make(chan struct{}, 1),
		active: map[string]context.CancelFunc{}, instance: map[string]string{}}
}

func needsStartLane(kind string) bool {
	switch kind {
	case "start", "restart", "clone", "reinitialize":
		return true
	}
	return false
}

func (r *operationRunner) enter(ctx context.Context, id, kind string) (func(), error) {
	if !needsStartLane(kind) {
		return func() {}, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r.startLane <- struct{}{}:
	}
	release := func() { <-r.startLane }
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	_, err := r.store.Update(id, func(op *operations.Operation) error {
		now := time.Now().UTC()
		op.State, op.Phase, op.Message, op.StartedAt = operations.Running, "running", operationMessage(kind), &now
		return nil
	})
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (r *operationRunner) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.active) == 0
}

// operations initialises the durable store once, including recovery of jobs
// a previous Hub process left running.
func (s *Server) operations() *operationRunner {
	s.opsOnce.Do(func() {
		s.ops = newOperationRunner(s.Root)
		n, err := s.ops.store.InterruptUnfinished("Cage 管理中心已重启，操作被中断；请核对实例状态")
		if err != nil {
			diagnostics.Log("warn", "hub", "读取未完成操作："+err.Error())
		} else if n > 0 {
			diagnostics.Log("warn", "hub", fmt.Sprintf("有 %d 个操作因管理中心重启被中断", n))
		}
	})
	return s.ops
}

func operationMessage(kind string) string { return operations.KindMessage(kind) }

func (r *operationRunner) replay(request commandReceipt) (*instanceOp, error) {
	if request.id == "" {
		return nil, nil
	}
	records, err := r.store.List()
	if err != nil {
		return nil, err
	}
	for _, previous := range records {
		if previous.RequestID != request.id {
			continue
		}
		if previous.RequestFingerprint != request.fingerprint {
			return nil, errRequestConflict
		}
		view := instanceOpFrom(previous)
		return &view, nil
	}
	return nil, nil
}

// begin records and starts one operation. It refuses a second job on the
// same instance, whether this Hub or another Cage process (MCP, the command
// line) started it; the per-instance file lock in instances also protects
// other Cage processes.
func (r *operationRunner) begin(parent context.Context, inst instances.Instance, kind string, requests ...commandReceipt) (*instanceOp, context.Context, func(error, string), error) {
	id, err := operations.NewID()
	if err != nil {
		return nil, nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var request commandReceipt
	if len(requests) != 0 {
		request = requests[0]
	}
	if view, err := r.replay(request); view != nil || err != nil {
		return view, nil, nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, nil, nil, err
	}
	if current := r.instance[inst.ID]; current != "" {
		if _, running := r.active[current]; running {
			return nil, nil, nil, errOperationRunning
		}
		delete(r.instance, inst.ID)
	}
	if foreign, live, err := r.store.ForeignRunning(inst.ID, operations.OriginHub); err == nil && live {
		_ = foreign
		return nil, nil, nil, errOperationRunning
	}
	now := time.Now().UTC()
	record := operations.Operation{
		ID: id, Kind: kind, InstanceID: inst.ID, InstanceName: inst.Name,
		State: operations.Running, Phase: "running", Message: operationMessage(kind),
		CreatedAt: now, StartedAt: &now,
		RequestID: request.id, RequestFingerprint: request.fingerprint, RequestedBy: request.source,
	}
	switch kind {
	case "start", "restart":
		record.Target = "ready"
	case "stop", "reinitialize":
		record.Target = "stopped"
	case "delete":
		record.Target = "absent"
	}
	if needsStartLane(kind) {
		record.State, record.Phase, record.Message, record.StartedAt = operations.Queued, "queued", "等待执行", nil
	}
	record.Provenance(operations.OriginHub)
	if err := r.store.Create(record); err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r.active[id], r.instance[inst.ID] = cancel, id
	view := instanceOpFrom(record)
	finish := func(runErr error, output string) {
		r.finish(id, runErr, output)
	}
	return &view, ctx, finish, nil
}

func (r *operationRunner) finish(id string, runErr error, output string) {
	r.mu.Lock()
	cancel := r.active[id]
	hook := r.onFinish
	if cancel != nil {
		cancel()
	}
	var finished operations.Operation
	_, err := r.store.Update(id, func(op *operations.Operation) error {
		now := time.Now().UTC()
		op.FinishedAt = &now
		op.Output = tailText(output)
		switch {
		case runErr == nil:
			op.State, op.Phase, op.Message, op.Error = operations.Succeeded, "done", "完成", ""
		case op.CancelRequested || errors.Is(runErr, context.Canceled):
			op.State, op.Phase, op.Message = operations.Cancelled, "cancelled", "已取消"
			op.Error = "操作已取消；请核对实例状态"
		default:
			op.State, op.Phase, op.Message, op.Error = operations.Failed, "failed", "失败", runErr.Error()
		}
		finished = *op
		return nil
	})
	delete(r.active, id)
	for instance, current := range r.instance {
		if current == id {
			delete(r.instance, instance)
		}
	}
	r.mu.Unlock()
	if err == nil {
		_ = r.store.Prune(operations.Keep)
		if hook != nil {
			hook(finished.Kind, finished.InstanceID, finished.State == operations.Failed)
		}
	}
}

func (r *operationRunner) updateResult(id, observed, result string) {
	_, _ = r.store.Update(id, func(op *operations.Operation) error {
		op.Observed, op.ResultInstance = observed, result
		return nil
	})
}

func (s *Server) observedInstance(ctx context.Context, id string) string {
	inst, err := s.Instances.Resolve(id)
	if errors.Is(err, instances.ErrNotFound) && len(id) == 6 {
		if _, statErr := os.Lstat(s.Instances.Profile(instances.Instance{ID: id})); errors.Is(statErr, os.ErrNotExist) {
			return "absent"
		}
	}
	if err != nil {
		return "unknown"
	}
	profile := s.Instances.Profile(inst)
	state, err := s.Instances.Controller.State(ctx, profile)
	if err != nil {
		return "unknown"
	}
	if !state.Running() {
		return "stopped"
	}
	if !state.VM {
		return "service"
	}
	if !state.Service {
		return "orphan_vm"
	}
	controller, err := openDirectController(ctx, profile)
	if err != nil {
		return "vm_running"
	}
	raw, _, err := controller.do(ctx, http.MethodGet, "/api/status", nil)
	var status struct {
		Ready       bool `json:"ready"`
		NeedsUpdate bool `json:"environment_update_required"`
	}
	if err != nil || json.Unmarshal(raw, &status) != nil {
		return "vm_running"
	}
	if status.NeedsUpdate {
		return "needs_update"
	}
	if status.Ready {
		return "ready"
	}
	return "browser_unready"
}

// Reconcile the last interrupted command of each instance after a restart.
// Restart, clone and reinitialize are never reported as completed merely
// because an old VM still runs: that would require a lifecycle generation.
func (s *Server) reconcileInterrupted(ctx context.Context) {
	r := s.operations()
	records, err := r.store.List()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, op := range records {
		if seen[op.InstanceID] || op.InstanceID == "" || ctx.Err() != nil {
			continue
		}
		seen[op.InstanceID] = true
		if op.State != operations.Interrupted || op.Observed != "" {
			continue
		}
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		actual := s.observedInstance(probe, op.InstanceID)
		cancel()
		_, _ = r.store.Update(op.ID, func(saved *operations.Operation) error {
			saved.Observed = actual
			if (saved.Kind == "start" && actual == "ready") ||
				(saved.Kind == "stop" && actual == "stopped") ||
				(saved.Kind == "delete" && actual == "absent") {
				saved.State, saved.Phase, saved.Message, saved.Error = operations.Succeeded, "reconciled", "已核对结果", ""
			}
			return nil
		})
	}
}

// touch saves the latest command output while the job runs.
func (r *operationRunner) touch(id, output string) {
	_, _ = r.store.Update(id, func(op *operations.Operation) error {
		if !op.Running() {
			return nil
		}
		op.Output = tailText(output)
		return nil
	})
}

// watch saves the tail of a running command every two seconds.
func (r *operationRunner) watch(ctx context.Context, id string, tail func() string) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.touch(id, tail())
		}
	}
}

func (r *operationRunner) cancel(id string) (operations.Operation, error) {
	r.mu.Lock()
	cancel := r.active[id]
	r.mu.Unlock()
	if cancel == nil {
		op, err := r.store.Get(id)
		if err != nil {
			return op, err
		}
		if op.Running() {
			return op, errors.New("操作已不在运行")
		}
		return op, errors.New("操作已经结束")
	}
	op, err := r.store.Update(id, func(op *operations.Operation) error {
		op.CancelRequested = true
		op.Message = "正在取消…"
		return nil
	})
	if err != nil {
		return op, err
	}
	cancel()
	return op, nil
}

func (r *operationRunner) get(id string) (operations.Operation, error) { return r.store.Get(id) }

func (r *operationRunner) list() ([]operations.Operation, error) { return r.store.List() }

// latestByInstance is the operation shown on each instance row.
func (r *operationRunner) latestByInstance(now time.Time) map[string]instanceOp {
	all, err := r.store.List()
	if err != nil {
		return map[string]instanceOp{}
	}
	out := map[string]instanceOp{}
	seen := map[string]bool{}
	for _, op := range all {
		if op.InstanceID == "" || seen[op.InstanceID] {
			continue
		}
		seen[op.InstanceID] = true
		if !op.Running() && op.Error != "" && op.FinishedAt != nil && now.Sub(*op.FinishedAt) >= failureKeep {
			continue
		}
		out[op.InstanceID] = instanceOpFrom(op)
	}
	return out
}

func instanceOpFrom(op operations.Operation) instanceOp {
	view := instanceOp{ID: op.ID, Kind: op.Kind, Running: op.Running(), Message: op.Message, Error: op.Error, State: op.State, Observed: op.Observed, Phase: op.Phase, Ended: op.FinishedAt}
	if op.State == operations.Cancelled && view.Error == "" {
		view.Error = "操作已取消"
	}
	return view
}

// tailText bounds what is shown and saved.
func tailText(s string) string {
	const max = 64 << 10
	if len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}
