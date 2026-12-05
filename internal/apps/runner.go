package apps

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
)

//go:embed sdk.js
var sdkSource string

// RunnerCommand is the hidden cage subcommand that runs one app run.
const RunnerCommand = "app-runner"

// RunnerMain is the runner process: it reads the start message from standard
// input, runs the script and reports on standard output.
func RunnerMain() int {
	if err := RunRunner(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

var errCanceled = errors.New("运行已取消")

type runner struct {
	w       *wire
	vm      *goja.Runtime
	jobs    chan func()
	cancel  chan struct{}
	stop    sync.Once
	mu      sync.Mutex
	calls   map[int64]chan message
	nextID  atomic.Int64
	steps   atomic.Int64
	fatal   error
	fatalMu sync.Mutex
}

// RunRunner runs one script over the protocol in protocol.go.
func RunRunner(r io.Reader, w io.Writer) error {
	rt := &runner{w: newWire(r, w), jobs: make(chan func(), 256), cancel: make(chan struct{}), calls: map[int64]chan message{}}
	start, err := rt.w.read()
	if err != nil {
		return err
	}
	if start.T != "start" || start.App == nil {
		return errors.New("runner: expected a start message")
	}
	go rt.readLoop()
	result, runErr := rt.run(start)
	done := message{T: "done", Result: result}
	if runErr != nil {
		done.Result = nil
		done.Error, done.Stack = describe(runErr)
	}
	return rt.w.send(done)
}

func (rt *runner) canceled() {
	rt.stop.Do(func() { close(rt.cancel) })
}

// readLoop hands replies to their callers. A cancel message or the Hub going
// away ends the run.
func (rt *runner) readLoop() {
	for {
		m, err := rt.w.read()
		if err != nil {
			rt.canceled()
			return
		}
		switch m.T {
		case "reply":
			rt.mu.Lock()
			ch := rt.calls[m.ID]
			delete(rt.calls, m.ID)
			rt.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case "cancel":
			rt.canceled()
		}
	}
}

// rpc sends one call to the Hub and waits for its reply.
func (rt *runner) rpc(method string, params json.RawMessage) (json.RawMessage, error) {
	id := rt.nextID.Add(1)
	ch := make(chan message, 1)
	rt.mu.Lock()
	rt.calls[id] = ch
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		delete(rt.calls, id)
		rt.mu.Unlock()
	}()
	if err := rt.w.send(message{T: "call", ID: id, Method: method, Params: params}); err != nil {
		return nil, err
	}
	select {
	case m := <-ch:
		if m.Error != "" {
			return nil, errors.New(m.Error)
		}
		return m.Result, nil
	case <-rt.cancel:
		return nil, errCanceled
	}
}

// post schedules fn on the loop. It never blocks the caller for long: the
// loop drains jobs until the run ends.
func (rt *runner) post(fn func()) {
	select {
	case rt.jobs <- fn:
	case <-rt.cancel:
	}
}

func (rt *runner) settle(resolve func(any) error, v any) {
	if err := resolve(v); err != nil {
		rt.fatalMu.Lock()
		if rt.fatal == nil {
			rt.fatal = err
		}
		rt.fatalMu.Unlock()
	}
}

func (rt *runner) native() *goja.Object {
	vm := rt.vm
	o := vm.NewObject()
	_ = o.Set("call", func(method, params string) *goja.Promise {
		p, resolve, reject := vm.NewPromise()
		go func() {
			var res json.RawMessage
			var err error
			if len(method) > 200 {
				err = errors.New("接口名称过长")
			} else if len(params)+1024 > maxLine {
				err = errors.New("接口参数超过 16 MB")
			} else {
				res, err = rt.rpc(method, json.RawMessage(params))
			}
			rt.post(func() {
				if err != nil {
					rt.settle(reject, vm.NewGoError(err))
					return
				}
				rt.settle(resolve, string(res))
			})
		}()
		return p
	})
	_ = o.Set("sleep", func(ms float64) *goja.Promise {
		p, resolve, _ := vm.NewPromise()
		d := time.Duration(ms * float64(time.Millisecond))
		go func() {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
				rt.post(func() { rt.settle(resolve, goja.Undefined()) })
			case <-rt.cancel:
			}
		}()
		return p
	})
	// randomBytes is the operating system's secure random generator, for
	// passwords and tokens; Math.random is not suitable for them.
	_ = o.Set("randomBytes", func(n int) string {
		if n < 1 || n > 4096 {
			panic(vm.NewTypeError("randomBytes 需要 1 到 4096 字节"))
		}
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			panic(vm.NewGoError(err))
		}
		return hex.EncodeToString(b)
	})
	_ = o.Set("status", func(text string) {
		if len(text) > 2000 {
			text = text[:2000]
		}
		_ = rt.w.send(message{T: "status", Text: text})
	})
	_ = o.Set("log", func(level, text string) {
		if len(text) > 16<<10 {
			text = text[:16<<10] + "…"
		}
		_ = rt.w.send(message{T: "log", Level: level, Text: text})
	})
	_ = o.Set("step", func(state string, id int64, name, errText string) int64 {
		if state == "start" {
			id = rt.steps.Add(1)
		}
		if len(name) > 4<<10 {
			name = name[:4<<10] + "…"
		}
		if len(errText) > 16<<10 {
			errText = errText[:16<<10] + "…"
		}
		_ = rt.w.send(message{T: "step", Step: id, State: state, Text: name, Error: errText})
		return id
	})
	return o
}

func (rt *runner) run(start message) (json.RawMessage, error) {
	rt.vm = goja.New()
	vm := rt.vm
	vm.SetMaxCallStackSize(2000)
	vm.SetFieldNameMapper(goja.UncapFieldNameMapper())
	go func() {
		<-rt.cancel
		vm.Interrupt(errCanceled)
	}()
	inputs, _ := json.Marshal(start.Inputs)
	if start.Inputs == nil {
		inputs = []byte("{}")
	}
	info, _ := json.Marshal(start.App)
	sdkValue, err := vm.RunScript("cage-sdk.js", sdkSource)
	if err != nil {
		return nil, err
	}
	sdkFn, _ := goja.AssertFunction(sdkValue)
	sdk, err := sdkFn(goja.Undefined(), rt.native(), vm.ToValue(string(inputs)), vm.ToValue(string(info)))
	if err != nil {
		return nil, err
	}
	sdkObj := sdk.ToObject(vm)
	module := sdkObj.Get("module")
	require := func(name string) goja.Value {
		if name == SDKModule {
			return module
		}
		panic(vm.NewTypeError("没有模块“%s”", name))
	}
	filename := start.Filename
	if filename == "" {
		filename = "app.js"
	}
	prog, err := goja.Compile(filename, "(function(module, exports, require){"+start.Code+"\n})", false)
	if err != nil {
		return nil, err
	}
	wrapper, err := vm.RunProgram(prog)
	if err != nil {
		return nil, err
	}
	wrap, _ := goja.AssertFunction(wrapper)
	mod := vm.NewObject()
	exports := vm.NewObject()
	_ = mod.Set("exports", exports)
	if _, err = wrap(goja.Undefined(), mod, exports, vm.ToValue(require)); err != nil {
		return nil, err
	}
	exported := mod.Get("exports").ToObject(vm)
	entry := exported.Get("default")
	if entry == nil || goja.IsUndefined(entry) {
		entry = exported
	}
	fn, ok := goja.AssertFunction(entry)
	if !ok {
		if obj, isObj := entry.(*goja.Object); isObj {
			if run, has := goja.AssertFunction(obj.Get("run")); has {
				fn = func(this goja.Value, args ...goja.Value) (goja.Value, error) { return run(obj, args...) }
				ok = true
			}
		}
	}
	if !ok {
		return nil, errors.New("脚本需要 export default 一个函数，例如 export default app(async ({ cage }) => { … })")
	}
	v, err := fn(goja.Undefined(), sdkObj.Get("context"))
	if err != nil {
		return nil, err
	}
	if p, isPromise := v.Export().(*goja.Promise); isPromise {
		for p.State() == goja.PromiseStatePending {
			select {
			case job := <-rt.jobs:
				job()
				rt.fatalMu.Lock()
				fatal := rt.fatal
				rt.fatalMu.Unlock()
				if fatal != nil {
					return nil, fatal
				}
			case <-rt.cancel:
				return nil, errCanceled
			}
		}
		if p.State() == goja.PromiseStateRejected {
			return nil, &thrown{vm: vm, value: p.Result()}
		}
		v = p.Result()
	}
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	s, err := stringify(goja.Undefined(), v)
	if err != nil || goja.IsUndefined(s) {
		return nil, nil
	}
	out := s.String()
	if len(out) > 1<<20 {
		return nil, errors.New("返回值超过 1 MB；大的内容请用 cage.artifact 保存")
	}
	return json.RawMessage(out), nil
}

// thrown is a rejected promise's reason.
type thrown struct {
	vm    *goja.Runtime
	value goja.Value
}

func (t *thrown) Error() string {
	msg, _ := t.parts()
	return msg
}

func (t *thrown) parts() (string, string) {
	if obj, ok := t.value.(*goja.Object); ok {
		msg := obj.Get("message")
		stack := obj.Get("stack")
		m := ""
		if msg != nil && !goja.IsUndefined(msg) {
			m = msg.String()
		} else {
			m = obj.String()
		}
		s := ""
		if stack != nil && !goja.IsUndefined(stack) {
			s = stack.String()
		}
		return m, s
	}
	if t.value == nil {
		return "脚本失败", ""
	}
	return t.value.String(), ""
}

// describe turns a run error into a message and a stack.
func describe(err error) (string, string) {
	var th *thrown
	if errors.As(err, &th) {
		return th.parts()
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		msg := ex.Error()
		if v := ex.Value(); v != nil {
			if obj, ok := v.(*goja.Object); ok {
				if m := obj.Get("message"); m != nil && !goja.IsUndefined(m) {
					msg = m.String()
				}
			}
		}
		return msg, ex.String()
	}
	var in *goja.InterruptedError
	if errors.As(err, &in) {
		if e, ok := in.Value().(error); ok {
			return e.Error(), ""
		}
		return errCanceled.Error(), ""
	}
	msg := err.Error()
	if i := strings.Index(msg, " at "); i > 0 && strings.HasPrefix(msg, "SyntaxError") {
		return msg[:i], msg
	}
	return msg, ""
}
