package apps

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// Run states.
const (
	StateRunning     = "running"
	StateSucceeded   = "succeeded"
	StateFailed      = "failed"
	StateCanceled    = "canceled"
	StateInterrupted = "interrupted"
)

const (
	maxActiveRuns   = 4
	maxCallsPerRun  = 16
	keptRuns        = 200
	maxLogsInMemory = 1000
	maxLogBytes     = 64 << 20
	cancelGrace     = 5 * time.Second
)

// Instances is what apps need from the instance manager.
type Instances interface {
	List(ctx context.Context) ([]instances.Info, error)
	Resolve(selector string) (instances.Instance, error)
	Start(ctx context.Context, selector string, out, errOut io.Writer) error
	Stop(ctx context.Context, selector string, out, errOut io.Writer) error
	ConfigPath(inst instances.Instance) string
}

// AgentCaller runs one named workbench operation on an instance.
type AgentCaller func(ctx context.Context, configPath, operation string, input json.RawMessage) (json.RawMessage, error)

// Process is one runner.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Wait   func() error
	Kill   func()
}

// Launcher starts a runner.
type Launcher func() (*Process, error)

// Engine installs and runs apps for one Cage root.
type Engine struct {
	Root              string
	Instances         Instances
	Call              AgentCaller
	Launch            Launcher
	InstanceLifecycle func(ctx context.Context, action, instance string) error
	// HTTP serves http.fetch; nil uses a client that refuses private
	// addresses. AI serves ai.chat; nil uses a plain client.
	HTTP *http.Client
	AI   *http.Client
	// Catalog replaces the built-in offline catalog in tests.
	Catalog fs.FS
	// MCP opens an MCP session for apps with the mcp permission.
	MCP MCPConnector
	// UseHubApproval routes runtime permission prompts through Hub's file-backed
	// authz.Broker instead of the per-run Question box.
	UseHubApproval bool
	// HasDesktopShell reports whether the host Hub has a native desktop window binary.
	HasDesktopShell func() bool

	mu    sync.Mutex
	runs  map[string]*Run
	locks map[string]string
	// starting counts app starts that have reserved a run slot but have not
	// registered their Run yet. Installs and removals must not replace an app
	// while any of its code is still being compiled or prepared.
	starting map[string]int
	loaded   bool
	base     context.Context

	clientMu  sync.Mutex
	httpSafe  *http.Client
	aiDefault *http.Client

	// keyOnce loads the machine key that seals secrets.json and providers.json.
	keyOnce sync.Once
	key     []byte
	keyErr  error

	// refreshMu guards the per-menu refresh bookkeeping: the run that is
	// bringing a menu's records up to date, when its last refresh finished and
	// why the last one failed.
	refreshMu     sync.Mutex
	refreshing    map[string]string
	refreshedAt   map[string]time.Time
	refreshErrors map[string]string

	// done holds one channel per running run, closed when the run ends.
	// OnRunFinished is called with a copy of the finished run, outside the
	// lock; automation uses it instead of polling.
	done          map[string]chan struct{}
	OnRunFinished func(Run)

	// questions holds the question each running run is waiting on, if any.
	questions map[string]*pendingQuestion

	// viewMu guards single-instance UI view leases per app.
	viewMu          sync.Mutex
	viewLeases      map[string]*viewLease
	displacedLeases map[string]map[string]*ViewLeaseHolder
}

// New makes an engine. base ends every run when it is done.
func New(base context.Context, root string, inst Instances, call AgentCaller, launch Launcher) *Engine {
	return &Engine{Root: root, Instances: inst, Call: call, Launch: launch, base: base}
}

// ExecLauncher starts runners as `exe app-runner`, without a console window
// and with an environment that holds nothing of the Hub's.
func ExecLauncher(exe string) Launcher {
	return func() (*Process, error) {
		cmd := exec.Command(exe, RunnerCommand)
		env := []string{}
		for _, k := range []string{"SystemRoot", "SYSTEMROOT", "windir", "TEMP", "TMP", "HOME", "LANG"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
		cmd.Env = env
		host.HideCommandWindow(cmd)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("无法启动应用运行进程：%w", err)
		}
		return &Process{Stdin: stdin, Stdout: stdout, Wait: cmd.Wait, Kill: func() { _ = cmd.Process.Kill() }}, nil
	}
}

// InProcessLauncher runs runners as goroutines. Tests use it; it gives no
// isolation.
func InProcessLauncher() (*Process, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := RunRunner(inR, outW)
		outW.Close()
		done <- err
	}()
	var once sync.Once
	kill := func() { once.Do(func() { inR.CloseWithError(io.EOF); inW.Close(); outR.Close() }) }
	return &Process{Stdin: inW, Stdout: outR, Wait: func() error { return <-done }, Kill: kill}, nil
}

// Step is one cage.step of a run.
type Step struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Artifact is a file a run saved.
type Artifact struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

// LogEntry is one log line of a run.
type LogEntry struct {
	Seq   int       `json:"seq"`
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}

// Run is one execution of an action.
type Run struct {
	ID           string          `json:"id"`
	App          string          `json:"app"`
	AppTitle     string          `json:"app_title"`
	Version      string          `json:"version"`
	Action       string          `json:"action"`
	ActionTitle  string          `json:"action_title"`
	Inputs       map[string]any  `json:"inputs"`
	State        string          `json:"state"`
	Started      time.Time       `json:"started"`
	Ended        time.Time       `json:"ended,omitzero"`
	Error        string          `json:"error,omitempty"`
	Stack        string          `json:"stack,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	Steps        []Step          `json:"steps"`
	Artifacts    []Artifact      `json:"artifacts"`
	Logs         int             `json:"logs"`
	LogTruncated bool            `json:"logs_truncated,omitempty"`
	Instances    []string        `json:"instances"`
	// Status is what a running app says it is doing or waiting for
	// (cage.status); the app window shows it prominently.
	Status string `json:"status,omitempty"`
	// Trigger names the automation that started this run; a run the person
	// started has none.
	Trigger *TriggerRef `json:"trigger,omitempty"`
	// ClientMode and HostMode record whether the run was initiated from the
	// native desktop shell ("desktop") or a browser ("browser").
	ClientMode string `json:"client_mode,omitempty"`
	HostMode   string `json:"host_mode,omitempty"`
	// Question is what the run is asking the person right now, if it is
	// waiting for an answer.
	Question *Question `json:"question,omitempty"`
	// Paused is true while a running run has been temporarily paused by the user.
	Paused bool `json:"paused,omitempty"`

	cancel   context.CancelFunc
	pauseCh  chan struct{}
	logs     []LogEntry
	secrets  []string
	logFile  *os.File
	logBytes int64
}

// TriggerRef says which automation started a run.
type TriggerRef struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
}

// QuestionField describes one dynamic form input rendered in a question modal.
type QuestionField struct {
	Name        string           `json:"name"`
	Label       string           `json:"label"`
	Type        string           `json:"type"` // text | textarea | select | radio | checkbox | file
	Required    bool             `json:"required,omitempty"`
	Placeholder string           `json:"placeholder,omitempty"`
	Default     any              `json:"default,omitempty"`
	Options     []QuestionOption `json:"options,omitempty"`
}

// Question is what a running app asks the person who started it. The run
// waits until the question is answered, the run ends, or it times out.
type Question struct {
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Message  string           `json:"message,omitempty"`
	Markdown string           `json:"markdown,omitempty"`
	Options  []QuestionOption `json:"options,omitempty"`
	Fields   []QuestionField  `json:"fields,omitempty"`
	// Action optionally attaches a safe, allowlisted client UI navigation action
	// (e.g. opening an instance workbench in a new browser tab for human checks).
	Action *QuestionAction `json:"action,omitempty"`
	// Text allows an answer that is not one of the options.
	Text    bool      `json:"text,omitempty"`
	AskedAt time.Time `json:"asked_at"`
}

// QuestionAction describes an allowlisted Hub UI action triggered when the
// user clicks the confirmation button on a run question modal.
type QuestionAction struct {
	Kind        string `json:"kind"`
	InstanceID  string `json:"instance_id,omitempty"`
	BrowserView bool   `json:"browser_view,omitempty"`
	Path        string `json:"path,omitempty"`
	OpenLabel   string `json:"open_label,omitempty"`
	CancelLabel string `json:"cancel_label,omitempty"`
}

// QuestionOption is one answer a question offers.
type QuestionOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type pendingQuestion struct {
	question Question
	answer   chan string
	abort    chan struct{}
}

// accepts reports whether value is an answer this question allows.
func (q Question) accepts(value string) bool {
	if len(value) > 256<<10 {
		return false
	}
	if len(q.Fields) > 0 {
		var obj map[string]any
		if json.Unmarshal([]byte(value), &obj) == nil && obj != nil {
			opt, _ := obj["option"].(string)
			txt, _ := obj["text"].(string)
			if len(q.Options) > 0 && !q.Text && strings.TrimSpace(txt) == "" {
				matched := false
				for _, o := range q.Options {
					if o.Value == opt {
						matched = true
						break
					}
				}
				if !matched {
					return false
				}
			}
			return true
		}
	}
	if len(q.Options) == 0 {
		return q.Text && strings.TrimSpace(value) != ""
	}
	for _, o := range q.Options {
		if o.Value == value {
			return true
		}
	}
	return q.Text && strings.TrimSpace(value) != ""
}

// ask registers a run's question and waits for the answer.
func (e *Engine) ask(ctx context.Context, r *Run, q Question, timeout time.Duration) (string, error) {
	e.mu.Lock()
	if r.State != StateRunning {
		e.mu.Unlock()
		return "", errors.New("运行已经结束")
	}
	if e.questions == nil {
		e.questions = map[string]*pendingQuestion{}
	}
	if _, busy := e.questions[r.ID]; busy {
		e.mu.Unlock()
		return "", errors.New("已有一个问题在等待回答")
	}
	p := &pendingQuestion{question: q, answer: make(chan string, 1), abort: make(chan struct{})}
	e.questions[r.ID] = p
	r.Question = &q
	_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), r)
	e.mu.Unlock()
	defer e.clearQuestion(r.ID)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case v := <-p.answer:
		return v, nil
	case <-p.abort:
		return "", errors.New("运行已结束，问题没有回答")
	case <-ctx.Done():
		return "", errors.New("运行已结束，问题没有回答")
	case <-timer.C:
		return "", errors.New("等待回答超时")
	}
}

func (e *Engine) clearQuestion(runID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.questions, runID)
	if r, ok := e.runs[runID]; ok && r.Question != nil {
		r.Question = nil
		_ = writeJSONFile(e.dir("runs", runID, "run.json"), r)
	}
}

// dismissQuestion cancels a pending question on behalf of the running script
// (for example when browser-based verification completed in another tab).
func (e *Engine) dismissQuestion(runID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.questions[runID]
	if !ok {
		return false
	}
	delete(e.questions, runID)
	if r, ok := e.runs[runID]; ok && r.Question != nil {
		r.Question = nil
		_ = writeJSONFile(e.dir("runs", runID, "run.json"), r)
	}
	select {
	case p.answer <- "__dismissed__":
	default:
	}
	return true
}

// Answer answers the question a running run is waiting on.
func (e *Engine) Answer(runID, value string) error {
	e.mu.Lock()
	p, ok := e.questions[runID]
	e.mu.Unlock()
	if !ok {
		return errors.New("这个运行现在没有等待回答的问题")
	}
	if !p.question.accepts(value) {
		return errors.New("回答不是可选的值")
	}
	select {
	case p.answer <- value:
		return nil
	default:
		return errors.New("这个问题已经回答")
	}
}

// RunSummary is a run without its logs.
type RunSummary = Run

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// load reads recorded runs once. A run that was still running when the Hub
// stopped is marked interrupted. Callers hold e.mu.
func (e *Engine) load() {
	if e.loaded {
		return
	}
	e.loaded = true
	if e.runs == nil {
		e.runs = map[string]*Run{}
	}
	if e.locks == nil {
		e.locks = map[string]string{}
	}
	if e.starting == nil {
		e.starting = map[string]int{}
	}
	entries, _ := os.ReadDir(e.dir("runs"))
	for _, entry := range entries {
		var r Run
		if readJSONFile(e.dir("runs", entry.Name(), "run.json"), &r) != nil || r.ID != entry.Name() {
			continue
		}
		if r.State == StateRunning {
			r.State = StateInterrupted
			r.Error = "管理中心在运行结束前停止"
			if r.Ended.IsZero() {
				r.Ended = time.Now().UTC()
			}
			_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), &r)
		}
		rr := r
		e.runs[r.ID] = &rr
	}
	e.prune()
}

// prune keeps the newest keptRuns finished runs. Callers hold e.mu.
func (e *Engine) prune() {
	var done []*Run
	for _, r := range e.runs {
		if r.State != StateRunning {
			done = append(done, r)
		}
	}
	if len(done) <= keptRuns {
		return
	}
	sort.Slice(done, func(i, j int) bool { return done[i].Started.After(done[j].Started) })
	for _, r := range done[keptRuns:] {
		delete(e.runs, r.ID)
		_ = os.RemoveAll(e.dir("runs", r.ID))
	}
}

// Runs lists runs, newest first, optionally for one app.
func (e *Engine) Runs(app string) []Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	out := []Run{}
	for _, r := range e.runs {
		if app == "" || r.App == app {
			c := *r
			c.Result = nil
			c.Stack = ""
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	return out
}

// RunDetail is a run with its log lines after a sequence number.
type RunDetail struct {
	Run
	LogLines []LogEntry `json:"log_lines"`
}

// Get returns a run and its log lines with seq > after (at most 1000).
func (e *Engine) Get(id string, after int) (RunDetail, error) {
	e.mu.Lock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		e.mu.Unlock()
		return RunDetail{}, errors.New("没有这个运行记录")
	}
	d := RunDetail{Run: *r}
	d.Steps = append([]Step{}, r.Steps...)
	d.Artifacts = append([]Artifact{}, r.Artifacts...)
	var lines []LogEntry
	if r.logs != nil {
		for _, l := range r.logs {
			if l.Seq > after {
				lines = append(lines, l)
			}
		}
	}
	inMemoryThrough := len(r.logs)
	needsDisk := r.logs == nil || r.Logs > inMemoryThrough
	e.mu.Unlock()
	if needsDisk && len(lines) < 1000 {
		diskAfter := after
		if len(lines) > 0 {
			diskAfter = lines[len(lines)-1].Seq
		}
		lines = append(lines, readLogs(e.dir("runs", id, "log.jsonl"), diskAfter)...)
	}
	if len(lines) > 1000 {
		lines = lines[:1000]
	}
	if lines == nil {
		lines = []LogEntry{}
	}
	d.LogLines = lines
	return d, nil
}

func readLogs(path string, after int) []LogEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []LogEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var l LogEntry
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Seq > after {
			out = append(out, l)
		}
	}
	return out
}

// Cancel stops a running run.
func (e *Engine) Cancel(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		return errors.New("没有这个运行记录")
	}
	if r.State != StateRunning || r.cancel == nil {
		return errors.New("运行已经结束")
	}
	if r.pauseCh != nil {
		close(r.pauseCh)
		r.pauseCh = nil
	}
	r.Paused = false
	r.cancel()
	return nil
}

// Pause suspends further app calls on a running run until Resume or Cancel is called.
func (e *Engine) Pause(id string) error {
	e.mu.Lock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		e.mu.Unlock()
		return errors.New("没有这个运行记录")
	}
	if r.State != StateRunning {
		e.mu.Unlock()
		return errors.New("运行已经结束")
	}
	if r.Paused {
		e.mu.Unlock()
		return nil
	}
	r.Paused = true
	r.pauseCh = make(chan struct{})
	_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), r)
	e.mu.Unlock()
	e.log(r, "info", "运行已暂停")
	return nil
}

// Resume continues a paused run.
func (e *Engine) Resume(id string) error {
	e.mu.Lock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		e.mu.Unlock()
		return errors.New("没有这个运行记录")
	}
	if r.State != StateRunning {
		e.mu.Unlock()
		return errors.New("运行已经结束")
	}
	if !r.Paused {
		e.mu.Unlock()
		return nil
	}
	r.Paused = false
	if r.pauseCh != nil {
		close(r.pauseCh)
		r.pauseCh = nil
	}
	_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), r)
	e.mu.Unlock()
	e.log(r, "info", "运行已继续")
	return nil
}

func (e *Engine) waitIfPaused(ctx context.Context, r *Run) error {
	for {
		e.mu.Lock()
		ch := r.pauseCh
		paused := r.Paused && r.State == StateRunning && ch != nil
		e.mu.Unlock()
		if !paused {
			return ctx.Err()
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// DeleteRun removes a finished run record and its logs/artifacts from disk.
func (e *Engine) DeleteRun(id string) error {
	if id == "" || strings.ContainsAny(id, `/\`) {
		return errors.New("运行记录 ID 无效")
	}
	e.mu.Lock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		e.mu.Unlock()
		return errors.New("没有这个运行记录")
	}
	if r.State == StateRunning {
		e.mu.Unlock()
		return errors.New("运行尚未结束，无法删除")
	}
	delete(e.runs, id)
	e.mu.Unlock()
	return os.RemoveAll(e.dir("runs", id))
}

// ClearRuns removes all finished run records (optionally scoped to one app).
func (e *Engine) ClearRuns(app string) (int, error) {
	e.mu.Lock()
	e.load()
	var ids []string
	for id, r := range e.runs {
		if r.State == StateRunning {
			continue
		}
		if app == "" || r.App == app {
			ids = append(ids, id)
			delete(e.runs, id)
		}
	}
	e.mu.Unlock()
	for _, id := range ids {
		_ = os.RemoveAll(e.dir("runs", id))
	}
	return len(ids), nil
}

// ArtifactPath is the file of one artifact of a run.
func (e *Engine) ArtifactPath(id, name string) (string, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		return "", "", errors.New("没有这个运行记录")
	}
	for _, a := range r.Artifacts {
		if a.Name == name {
			return e.dir("runs", id, "artifacts", name), a.Mime, nil
		}
	}
	return "", "", errors.New("没有这个文件")
}

// reserveStart keeps the installed app stable until the run is registered.
// It also counts preparation work against the concurrency limit so a burst of
// invalid or slow-to-compile starts cannot consume unbounded temporary space.
func (e *Engine) reserveStart(name string) error {
	if !appName.MatchString(name) {
		return errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	active := 0
	for _, r := range e.runs {
		if r.State == StateRunning {
			active++
		}
	}
	for _, n := range e.starting {
		active += n
	}
	if active >= maxActiveRuns {
		return fmt.Errorf("同时最多运行 %d 个应用，请等其他运行结束", maxActiveRuns)
	}
	e.starting[name]++
	return nil
}

func (e *Engine) releaseStart(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.starting[name] <= 1 {
		delete(e.starting, name)
		return
	}
	e.starting[name]--
}

// appBusyLocked reports whether code from this app is installed, starting or
// running. Callers hold e.mu.
func (e *Engine) appBusyLocked(name string) bool {
	if e.starting[name] > 0 {
		return true
	}
	for _, r := range e.runs {
		if r.App == name && r.State == StateRunning {
			return true
		}
	}
	return false
}

func normalizeClientModes(given string, hasDesktop func() bool) (clientMode, hostMode string) {
	m := strings.ToLower(strings.TrimSpace(given))
	if m != "desktop" && m != "browser" {
		m = ""
	}
	desktopAvail := hasDesktop != nil && hasDesktop()
	if m == "" {
		if desktopAvail {
			clientMode = "desktop"
		} else {
			clientMode = "browser"
		}
	} else {
		clientMode = m
	}
	if clientMode == "desktop" && desktopAvail {
		hostMode = "desktop"
	} else {
		hostMode = "browser"
	}
	return clientMode, hostMode
}

// StartRun starts an installed, enabled and granted app's action.
func (e *Engine) StartRun(name, actionID string, inputs map[string]any) (Run, error) {
	return e.startRun(name, actionID, inputs, nil, "")
}

// StartRunWithMode starts an action with the caller's client mode ("desktop" or "browser").
func (e *Engine) StartRunWithMode(name, actionID string, inputs map[string]any, clientMode string) (Run, error) {
	return e.startRun(name, actionID, inputs, nil, clientMode)
}

// StartTriggeredRun starts an action on behalf of an automation trigger, so
// the run records what started it.
func (e *Engine) StartTriggeredRun(name, actionID string, inputs map[string]any, trigger TriggerRef) (Run, error) {
	return e.startRun(name, actionID, inputs, &trigger, "")
}

func (e *Engine) startRun(name, actionID string, inputs map[string]any, trigger *TriggerRef, clientMode string) (Run, error) {
	if err := e.reserveStart(name); err != nil {
		return Run{}, err
	}
	defer e.releaseStart(name)
	view, err := e.App(name)
	if err != nil {
		return Run{}, err
	}
	if view.Error != "" {
		return Run{}, errors.New(view.Error)
	}
	if !view.Granted {
		return Run{}, errors.New("请先确认应用的权限")
	}
	if !view.Enabled {
		return Run{}, errors.New("应用已停用")
	}
	dir := e.appDir(name)
	m, err := LoadManifest(dir)
	if err != nil {
		return Run{}, err
	}
	for _, s := range m.Contributes.Settings {
		if !s.Required {
			continue
		}
		for _, sv := range view.Settings {
			if sv.ID == s.ID && !sv.Set {
				return Run{}, fmt.Errorf("请先在应用设置里填写“%s”", s.Title)
			}
		}
	}
	return e.start(m, dir, actionID, inputs, trigger, clientMode, view.GrantedPermissions, view.GrantedNetwork)
}

// RunFolder runs an action straight from a folder, for `cage app run`
// during development. The caller has shown the permissions to the user.
func (e *Engine) RunFolder(dir, actionID string, inputs map[string]any) (Run, error) {
	m, err := LoadManifest(dir)
	if err != nil {
		return Run{}, err
	}
	if err := e.reserveStart(m.Name); err != nil {
		return Run{}, err
	}
	defer e.releaseStart(m.Name)
	return e.start(m, dir, actionID, inputs, nil, "", m.Permissions, m.Network)
}

func (e *Engine) start(m Manifest, dir, actionID string, given map[string]any, trigger *TriggerRef, rawClientMode string, grantedPerms, grantedNet []string) (Run, error) {
	action, err := m.Action(actionID)
	if err != nil {
		return Run{}, err
	}
	inputs, err := action.ResolveInputs(given)
	if err != nil {
		return Run{}, err
	}
	// A secret input reaches the runner, but the run record keeps no copy of
	// it: nothing written to disk holds a password or a key the person typed.
	recorded := map[string]any{}
	for id, v := range inputs {
		recorded[id] = v
	}
	for _, in := range action.Inputs {
		if in.Secret {
			delete(recorded, in.ID)
		}
	}
	code, err := Compile(dir, action.Script)
	if err != nil {
		return Run{}, err
	}
	settings, secrets, err := e.settingsFor(m)
	if err != nil {
		return Run{}, err
	}
	providerKeys := e.providerKeys()
	e.mu.Lock()
	e.load()
	active := 0
	for _, r := range e.runs {
		if r.State == StateRunning {
			active++
		}
	}
	if active >= maxActiveRuns {
		e.mu.Unlock()
		return Run{}, fmt.Errorf("同时最多运行 %d 个应用，请等其他运行结束", maxActiveRuns)
	}
	base := e.base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, time.Duration(action.Timeout())*time.Second)
	clientMode, hostMode := normalizeClientModes(rawClientMode, e.HasDesktopShell)
	r := &Run{
		ID: newID(), App: m.Name, AppTitle: m.Title(), Version: m.Version, Action: action.ID, ActionTitle: action.Title,
		Inputs: recorded, State: StateRunning, Started: time.Now().UTC(), Steps: []Step{}, Artifacts: []Artifact{},
		Instances: []string{}, cancel: cancel, logs: []LogEntry{}, Trigger: trigger,
		ClientMode: clientMode, HostMode: hostMode,
	}
	for _, in := range action.Inputs {
		if v, ok := inputs[in.ID].(string); ok && in.Secret {
			addSecret(r, v)
		}
	}
	for _, v := range secrets {
		addSecret(r, v)
	}
	for _, v := range providerKeys {
		addSecret(r, v)
	}
	if err := os.MkdirAll(e.dir("runs", r.ID, "artifacts"), 0o700); err != nil {
		e.mu.Unlock()
		cancel()
		return Run{}, err
	}
	logFile, err := os.OpenFile(e.dir("runs", r.ID, "log.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = os.RemoveAll(e.dir("runs", r.ID))
		e.mu.Unlock()
		cancel()
		return Run{}, fmt.Errorf("无法创建运行日志：%w", err)
	}
	r.logFile = logFile
	if err := writeJSONFile(e.dir("runs", r.ID, "run.json"), r); err != nil {
		_ = logFile.Close()
		_ = os.RemoveAll(e.dir("runs", r.ID))
		e.mu.Unlock()
		cancel()
		return Run{}, fmt.Errorf("无法保存运行记录：%w", err)
	}
	e.runs[r.ID] = r
	if e.done == nil {
		e.done = map[string]chan struct{}{}
	}
	e.done[r.ID] = make(chan struct{})
	snapshot := *r
	e.mu.Unlock()

	proc, err := e.Launch()
	if err != nil {
		e.finish(r, nil, err.Error(), "", StateFailed)
		cancel()
		return snapshot, nil
	}
	grantedSet := make(map[string]bool, len(grantedPerms))
	for _, p := range grantedPerms {
		grantedSet[p] = true
	}
	rc := &runCtx{
		e: e, run: r, m: m, dir: dir, settings: settings, secrets: secrets,
		sem:        make(chan struct{}, maxCallsPerRun),
		granted:    grantedSet,
		grantedNet: append([]string{}, grantedNet...),
	}
	go e.drive(ctx, cancel, rc, proc, message{
		T: "start", Code: code, Filename: action.Script, Inputs: inputs,
		App: &runApp{
			Name: m.Name, Title: m.Title(), Version: m.Version, Action: action.ID, RunID: r.ID,
			ClientMode: clientMode, HostMode: hostMode,
		},
	})
	return snapshot, nil
}

// drive talks to one runner until it reports done, goes away, or the run is
// canceled or times out.
func (e *Engine) drive(ctx context.Context, cancel context.CancelFunc, rc *runCtx, proc *Process, start message) {
	defer cancel()
	defer rc.closeMCP()
	w := newWire(proc.Stdout, proc.Stdin)
	if err := w.send(start); err != nil {
		proc.Kill()
		_ = proc.Wait()
		e.finish(rc.run, nil, "无法启动应用运行进程："+err.Error(), "", StateFailed)
		return
	}
	done := make(chan message, 1)
	callCtx, stopCalls := context.WithCancel(ctx)
	defer stopCalls()
	go func() {
		var calls sync.WaitGroup
		finish := func(m message) {
			_ = proc.Stdin.Close()
			stopCalls()
			calls.Wait()
			done <- m
		}
		for {
			m, err := w.read()
			if err != nil {
				finish(message{T: "gone", Error: err.Error()})
				return
			}
			switch m.T {
			case "call":
				calls.Add(1)
				rc.sem <- struct{}{}
				go func(m message) {
					defer calls.Done()
					defer func() { <-rc.sem }()
					if err := e.waitIfPaused(callCtx, rc.run); err != nil {
						return
					}
					result, err := rc.dispatch(callCtx, m.Method, m.Params)
					if err != nil && callCtx.Err() != nil {
						return
					}
					if err := e.waitIfPaused(callCtx, rc.run); err != nil {
						return
					}
					reply := message{T: "reply", ID: m.ID}
					if err != nil {
						reply.Error = limitText(rc.redact(err.Error()), 16<<10)
					} else {
						data, mErr := json.Marshal(result)
						if mErr != nil {
							reply.Error = "结果无法编码"
						} else if len(data)+1024 > maxLine {
							reply.Error = "接口结果超过 16 MB；大文件请用 cage.artifact 保存"
						} else {
							reply.Result = data
						}
					}
					if callCtx.Err() == nil {
						_ = w.send(reply)
					}
				}(m)
			case "log":
				e.log(rc.run, m.Level, m.Text)
			case "status":
				e.mu.Lock()
				rc.run.Status = limitText(e.redactRun(rc.run, m.Text), 500)
				e.mu.Unlock()
			case "step":
				e.step(rc.run, m)
			case "done":
				finish(m)
				return
			default:
				finish(message{T: "gone", Error: "无法识别的运行进程消息"})
				return
			}
		}
	}()
	var final message
	select {
	case final = <-done:
	case <-ctx.Done():
		_ = w.send(message{T: "cancel"})
		select {
		case final = <-done:
		case <-time.After(cancelGrace):
		}
		state, text := StateCanceled, "运行已取消"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			state, text = StateFailed, "运行超时"
		}
		proc.Kill()
		_ = proc.Wait()
		e.finish(rc.run, nil, text, final.Stack, state)
		return
	}
	proc.Stdin.Close()
	waitDone := make(chan struct{})
	go func() { _ = proc.Wait(); close(waitDone) }()
	select {
	case <-waitDone:
	case <-time.After(cancelGrace):
		proc.Kill()
	}
	if final.T != "done" {
		text := "应用运行进程意外退出"
		if final.Error != "" {
			text = "应用运行进程通信失败：" + final.Error
		}
		e.finish(rc.run, nil, text, "", StateFailed)
		return
	}
	if final.Error != "" {
		e.finish(rc.run, nil, final.Error, final.Stack, StateFailed)
		return
	}
	e.finish(rc.run, final.Result, "", "", StateSucceeded)
}

func (e *Engine) redactRun(r *Run, s string) string {
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "******")
	}
	return s
}

func limitText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "…"
}

func addSecret(r *Run, secret string) {
	if len(secret) < 4 {
		return
	}
	for _, have := range r.secrets {
		if have == secret {
			return
		}
	}
	r.secrets = append(r.secrets, secret)
}

// rememberSecretLocked starts redacting a newly saved key from existing run
// output as well. A run may observe an AI service that is configured while it
// is still executing.
func (e *Engine) rememberSecretLocked(secret string) {
	if len(secret) < 4 {
		return
	}
	for _, r := range e.runs {
		if r.State == StateRunning {
			addSecret(r, secret)
		}
	}
}

func (e *Engine) log(r *Run, level, text string) {
	switch level {
	case "info", "warn", "error":
	default:
		level = "info"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.LogTruncated {
		return
	}
	text = limitText(text, 16<<10)
	entry := LogEntry{Seq: r.Logs + 1, Time: time.Now().UTC(), Level: level, Text: e.redactRun(r, text)}
	line, _ := json.Marshal(entry)
	if r.logFile != nil && r.logBytes+int64(len(line)+1) > maxLogBytes {
		r.LogTruncated = true
		return
	}
	r.Logs = entry.Seq
	if len(r.logs) < maxLogsInMemory {
		r.logs = append(r.logs, entry)
	}
	if r.logFile != nil {
		_, _ = r.logFile.Write(append(line, '\n'))
		r.logBytes += int64(len(line) + 1)
	}
}

func (e *Engine) step(r *Run, m message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now().UTC()
	switch m.State {
	case "start":
		if len(r.Steps) >= 2000 {
			return
		}
		name := limitText(e.redactRun(r, m.Text), 4<<10)
		if len([]rune(name)) > 200 {
			name = string([]rune(name)[:200])
		}
		r.Steps = append(r.Steps, Step{ID: m.Step, Name: name, State: StateRunning, Started: now})
	case "ok", "error":
		for i := range r.Steps {
			if r.Steps[i].ID == m.Step {
				r.Steps[i].State = map[string]string{"ok": StateSucceeded, "error": StateFailed}[m.State]
				r.Steps[i].Error = limitText(e.redactRun(r, m.Error), 16<<10)
				r.Steps[i].Ended = now
			}
		}
	}
	_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), r)
}

func (e *Engine) finish(r *Run, result json.RawMessage, errText, stack, state string) {
	e.mu.Lock()
	ended := r.State == StateRunning
	if ended {
		r.State = state
		r.Ended = time.Now().UTC()
		r.Status = ""
		r.Error = limitText(e.redactRun(r, errText), 16<<10)
		r.Stack = limitText(e.redactRun(r, stack), 64<<10)
		if result != nil {
			r.Result = json.RawMessage(e.redactRun(r, string(result)))
		}
		for i := range r.Steps {
			if r.Steps[i].State == StateRunning {
				r.Steps[i].State = StateFailed
				r.Steps[i].Ended = r.Ended
			}
		}
		for inst, owner := range e.locks {
			if owner == r.ID {
				delete(e.locks, inst)
			}
		}
		// A question nobody will answer any more must not keep a call waiting.
		if p, waiting := e.questions[r.ID]; waiting {
			delete(e.questions, r.ID)
			close(p.abort)
		}
		r.Question = nil
		if r.logFile != nil {
			_ = r.logFile.Close()
			r.logFile = nil
		}
		_ = writeJSONFile(e.dir("runs", r.ID, "run.json"), r)
		r.logs = nil
		r.secrets = nil
		r.cancel = nil
		if r.pauseCh != nil {
			close(r.pauseCh)
			r.pauseCh = nil
		}
		r.Paused = false
		e.prune()
	}
	done := e.done[r.ID]
	delete(e.done, r.ID)
	snapshot := *r
	hook := e.OnRunFinished
	e.mu.Unlock()
	// Waiters and automation are told after the lock is gone, so a hook may
	// start another run.
	if done != nil {
		close(done)
	}
	if ended && hook != nil {
		hook(snapshot)
	}
}

// Done returns a channel that is closed when the run ends. A run that has
// already ended gives a closed channel; an id that is not a run is an error.
func (e *Engine) Done(id string) (<-chan struct{}, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	if ch, ok := e.done[id]; ok {
		return ch, nil
	}
	if r, ok := e.runs[id]; ok && r.State != StateRunning {
		closed := make(chan struct{})
		close(closed)
		return closed, nil
	}
	return nil, fmt.Errorf("没有运行“%s”", id)
}

// Wait blocks until a run ends and returns it. `cage app run` uses it.
func (e *Engine) Wait(ctx context.Context, id string, onLog func(LogEntry)) (Run, error) {
	after := 0
	for {
		d, err := e.Get(id, after)
		if err != nil {
			return Run{}, err
		}
		for _, l := range d.LogLines {
			if onLog != nil {
				onLog(l)
			}
			after = l.Seq
		}
		if d.State != StateRunning && len(d.LogLines) == 0 {
			return d.Run, nil
		}
		select {
		case <-ctx.Done():
			_ = e.Cancel(id)
			return d.Run, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// lockInstance gives this run control of an instance's browser. Another run
// holding it is an error rather than a wait, so two runs cannot deadlock.
func (e *Engine) lockInstance(r *Run, inst instances.Instance) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if owner, held := e.locks[inst.ID]; held && owner != r.ID {
		other := e.runs[owner]
		title := owner
		if other != nil {
			title = other.AppTitle
		}
		return fmt.Errorf("实例“%s”正被应用“%s”的另一个运行控制", inst.Name, title)
	}
	if e.locks[inst.ID] != r.ID {
		e.locks[inst.ID] = r.ID
		r.Instances = append(r.Instances, inst.Name)
	}
	return nil
}

// Busy reports which run controls each instance, for the instance list.
func (e *Engine) Busy() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]string{}
	for inst, id := range e.locks {
		if r := e.runs[id]; r != nil {
			out[inst] = r.AppTitle
		}
	}
	return out
}

// artifactFile is where a run's artifact goes.
func (e *Engine) artifactFile(r *Run, name string) string {
	return filepath.Join(e.dir("runs", r.ID, "artifacts"), name)
}
