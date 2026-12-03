package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// An instance operation that failed stays visible this long, so a window
// that was not polling at that moment still tells the user.
const instanceFailureKeep = 2 * time.Minute

// instanceOp is what the workbench knows about an operation it started on an
// instance. Starting, copying and deleting take minutes, so the request
// returns at once and the page polls the list.
type instanceOp struct {
	Kind    string `json:"kind"`
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"`

	finished time.Time
}

type instanceOperations struct {
	mu  sync.Mutex
	ops map[string]*instanceOp
}

// begin records an operation on id, or reports false while another runs.
func (o *instanceOperations) begin(id, kind string) (finish func(error), ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ops == nil {
		o.ops = map[string]*instanceOp{}
	}
	if current := o.ops[id]; current != nil && current.Running {
		return nil, false
	}
	op := &instanceOp{Kind: kind, Running: true}
	o.ops[id] = op
	return func(err error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		op.Running = false
		op.finished = time.Now()
		if err != nil {
			op.Error = err.Error()
		}
	}, true
}

// snapshot copies the operations worth showing: those running, and failures
// not yet old. A success needs no message; the list itself changes.
func (o *instanceOperations) snapshot(now time.Time) map[string]instanceOp {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[string]instanceOp{}
	for id, op := range o.ops {
		switch {
		case op.Running:
		case op.Error != "" && now.Sub(op.finished) < instanceFailureKeep:
		default:
			delete(o.ops, id)
			continue
		}
		out[id] = *op
	}
	return out
}

func (o *instanceOperations) busy(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.ops[id]
	return op != nil && op.Running
}

type instanceView struct {
	instances.Info
	// Current is the instance this workbench belongs to.
	Current   bool        `json:"current"`
	Operation *instanceOp `json:"operation,omitempty"`
}

type instanceRequest struct {
	Action      string `json:"action"`
	Instance    string `json:"instance,omitempty"`
	Name        string `json:"name,omitempty"`
	ConfirmName string `json:"confirm_name,omitempty"`
}

// Tests replace these: the executable that would run `cage start` (the test
// binary itself must never be run that way), and the Lima path check, which
// a long temporary directory fails.
var (
	instanceExecutable string
	instanceCheckPaths func(profile string) error
)

// instanceManager is the manager of the list this workbench's profile
// belongs to. The default environment and every instance see the same list.
func (s *Server) instanceManager() (*instances.Manager, string, error) {
	root, err := instances.RootFor(s.profile)
	if err != nil {
		return nil, "", errors.New("无法确定实例所在的目录")
	}
	return &instances.Manager{
		Root: root,
		Controller: instances.ExecController{Exe: instanceExecutable, Probe: func(profile string) (instances.State, error) {
			state, err := ProfileState(profile)
			return instances.State{Service: state.Service, VM: state.VM}, err
		}},
		Cloner:     instances.ExecCloner(instanceExecutable),
		CheckPaths: instanceCheckPaths,
	}, root, nil
}

func (s *Server) instanceList(w http.ResponseWriter, r *http.Request) {
	if s.clientOnly {
		http.NotFound(w, r)
		return
	}
	m, root, err := s.instanceManager()
	if err != nil {
		requestError(w, err)
		return
	}
	list, err := m.List(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	current := instances.IDOf(root, s.profile)
	ops := s.instanceOps.snapshot(time.Now())
	views := make([]instanceView, len(list))
	for i, info := range list {
		views[i] = instanceView{Info: info, Current: info.ID == current}
		if op, ok := ops[info.ID]; ok {
			views[i].Operation = &op
		}
	}
	jsonReply(w, map[string]any{"instances": views, "current": current})
}

func (s *Server) instanceAction(w http.ResponseWriter, r *http.Request) {
	if s.clientOnly {
		http.NotFound(w, r)
		return
	}
	var input instanceRequest
	if !readJSON(w, r, &input, 4<<10) {
		return
	}
	m, root, err := s.instanceManager()
	if err != nil {
		requestError(w, err)
		return
	}
	switch input.Action {
	case "create":
		inst, err := m.Create(input.Name)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "rename":
		inst, err := m.Rename(input.Instance, input.Name)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "start", "stop", "restart", "open", "clone", "delete":
	default:
		requestError(w, errors.New("不支持的实例操作"))
		return
	}
	inst, err := m.Resolve(input.Instance)
	if err != nil {
		requestError(w, err)
		return
	}
	// This workbench is served by its own instance's service: stopping or
	// deleting that instance from here would cut the page off its server.
	if inst.ID == instances.IDOf(root, s.profile) {
		switch input.Action {
		case "stop", "restart", "delete":
			requestError(w, errors.New("这是当前正在使用的实例。请在它自己的环境设置中停止它，或在另一个实例的工作台里管理它。"))
			return
		case "start", "open":
			requestError(w, errors.New("当前实例已经在这个窗口中打开"))
			return
		}
	}
	if input.Action == "delete" && input.ConfirmName != inst.Name {
		requestError(w, errors.New("请输入实例的准确名称以确认删除"))
		return
	}
	finish, ok := s.instanceOps.begin(inst.ID, input.Action)
	if !ok {
		http.Error(w, "这个实例上的另一个操作仍在进行", http.StatusConflict)
		return
	}
	ctx := s.lifetimeContext()
	name := input.Name
	go func() {
		var out instances.Tail
		out.Max = 1500
		var runErr error
		switch input.Action {
		case "start":
			runErr = m.Start(ctx, inst.ID, &out, &out)
		case "stop":
			runErr = m.Stop(ctx, inst.ID, &out, &out)
		case "restart":
			if runErr = m.Stop(ctx, inst.ID, &out, &out); runErr == nil {
				runErr = m.Start(ctx, inst.ID, &out, &out)
			}
		case "open":
			runErr = m.Open(ctx, inst.ID, &out, &out)
		case "clone":
			_, runErr = m.Clone(ctx, inst.ID, name)
		case "delete":
			runErr = m.Delete(ctx, inst.ID)
		}
		finish(describeInstanceFailure(runErr, out.String()))
	}()
	jsonReply(w, map[string]any{"ok": true, "instance": inst.ID, "action": input.Action})
}

// describeInstanceFailure joins an error with the end of the command output
// that explains it. A cancelled context is not a failure to report.
func describeInstanceFailure(err error, output string) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}
	output = strings.TrimSpace(output)
	if output == "" || strings.Contains(err.Error(), output) {
		return err
	}
	return fmt.Errorf("%w：%s", err, output)
}
