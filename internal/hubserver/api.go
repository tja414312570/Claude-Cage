package hubserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/uilocale"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/hub", s.hubStatus)
	mux.HandleFunc("POST /api/hub/language", s.setLanguage)
	mux.HandleFunc("POST /api/hub/account", s.createAccount)
	mux.HandleFunc("GET /api/instances", s.instanceList)
	mux.HandleFunc("POST /api/instances", s.instanceAction)
	mux.HandleFunc("GET /api/instances/{id}/preview", s.instancePreview)
	mux.HandleFunc("GET /api/proxies", s.proxyStatus)
	mux.HandleFunc("GET /api/proxies/nodes", s.proxyNodes)
	mux.HandleFunc("GET /api/proxies/local-configs", s.proxyLocalConfigs)
	mux.HandleFunc("GET /api/proxies/connections", s.proxyConnections)
	mux.HandleFunc("GET /api/proxies/diagnostics", s.proxyDiagnostics)
	mux.HandleFunc("POST /api/proxies", s.proxyAction)
	mux.HandleFunc("GET /api/vault", s.vaultStatus)
	mux.HandleFunc("POST /api/vault", s.vaultAction)
}

func (s *Server) context() context.Context {
	if s.lifetime != nil {
		return s.lifetime
	}
	return context.Background()
}

// ---- system ----

func (s *Server) hubStatus(w http.ResponseWriter, r *http.Request) {
	pref := uilocale.Load(s.Root)
	system := uilocale.Host()
	account := map[string]any{"exists": false}
	if exists, err := s.Instances.AccountExists(); err != nil {
		account["error"] = err.Error()
	} else if exists {
		_, name, _ := workbench.VaultAccount(s.Root)
		account = map[string]any{"exists": true, "username": name}
	}
	jsonReply(w, map[string]any{
		"version": version.Version, "root": s.Root, "platform": runtime.GOOS,
		"language": pref.Language, "active_language": pref.Active(system), "system_language": system,
		"account": account,
	})
}

// createAccount registers the Cage account every instance shares, once, and
// gives it to the instances that have none.
func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username        string `json:"username"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirm_password"`
		Remember        bool   `json:"remember"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	if exists, err := s.Instances.AccountExists(); err != nil || exists {
		http.Error(w, "已经有 Cage 账户，所有实例共用它", http.StatusConflict)
		return
	}
	if in.Password != in.ConfirmPassword {
		http.Error(w, "两次密码不一致", http.StatusBadRequest)
		return
	}
	recovery, err := workbench.CreateAccount(s.Root, in.Username, in.Password, in.Remember)
	if recovery == "" {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply := map[string]any{"recovery_key": recovery, "username": strings.TrimSpace(in.Username)}
	if err != nil {
		reply["warning"] = err.Error()
	}
	if n, shareErr := s.Instances.ShareAccount(); shareErr != nil {
		reply["warning"] = shareErr.Error()
	} else {
		reply["shared"] = n
	}
	jsonReply(w, reply)
}

func (s *Server) setLanguage(w http.ResponseWriter, r *http.Request) {
	var pref uilocale.Preference
	if !readJSON(w, r, &pref, 1024) {
		return
	}
	if !uilocale.Valid(pref.Language) {
		http.Error(w, "请选择支持的界面语言。", http.StatusBadRequest)
		return
	}
	data, _ := json.Marshal(pref)
	if err := managedproxy.Write(filepath.Join(s.Root, uilocale.PreferenceFile), data); err != nil {
		http.Error(w, "无法保存界面语言，请重试。", http.StatusInternalServerError)
		return
	}
	s.hubStatus(w, r)
}

// ---- instances ----

// An instance operation that failed stays visible this long, so a window
// that was not polling at that moment still tells the user.
const failureKeep = 2 * time.Minute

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
func (o *instanceOperations) begin(id, kind string) (func(error), bool) {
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
		op.Running, op.finished = false, time.Now()
		if err != nil && !errors.Is(err, context.Canceled) {
			op.Error = err.Error()
		}
	}, true
}

func (o *instanceOperations) snapshot(now time.Time) map[string]instanceOp {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[string]instanceOp{}
	for id, op := range o.ops {
		if !op.Running && (op.Error == "" || now.Sub(op.finished) >= failureKeep) {
			delete(o.ops, id)
			continue
		}
		out[id] = *op
	}
	return out
}

type instanceView struct {
	instances.Info
	Operation *instanceOp `json:"operation,omitempty"`
	// NeedsSetup: the instance has no Cage account yet. Its workbench
	// creates one and installs the environment; until then it cannot be
	// started from here.
	NeedsSetup bool `json:"needs_setup,omitempty"`
}

func (s *Server) instanceList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Instances.List(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	ops := s.ops.snapshot(time.Now())
	views := make([]instanceView, len(list))
	for i, info := range list {
		views[i] = instanceView{Info: info}
		if _, _, err := workbench.VaultAccount(info.Profile); errors.Is(err, workbench.ErrNoVaultAccount) {
			views[i].NeedsSetup = true
		}
		if op, ok := ops[info.ID]; ok {
			views[i].Operation = &op
		}
	}
	jsonReply(w, map[string]any{"instances": views})
}

type instanceRequest struct {
	Action      string `json:"action"`
	Instance    string `json:"instance,omitempty"`
	Name        string `json:"name,omitempty"`
	Proxy       string `json:"proxy,omitempty"`
	ConfirmName string `json:"confirm_name,omitempty"`
}

func (s *Server) instanceAction(w http.ResponseWriter, r *http.Request) {
	var in instanceRequest
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	m := s.Instances
	switch in.Action {
	case "create":
		inst, err := m.Create(in.Name, in.Proxy)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "rename":
		inst, err := m.Rename(in.Instance, in.Name)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "set-proxy":
		inst, err := m.SetProxy(r.Context(), in.Instance, in.Proxy)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "open":
		// Synchronous: the page opens the address it gets back.
		inst, err := m.Resolve(in.Instance)
		if err != nil {
			requestError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		address, err := s.Exec.WorkbenchURL(ctx, m.Profile(inst))
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]string{"url": address})
		return
	case "start", "stop", "restart", "clone", "delete":
	default:
		requestError(w, errors.New("不支持的实例操作"))
		return
	}
	inst, err := m.Resolve(in.Instance)
	if err != nil {
		requestError(w, err)
		return
	}
	if in.Action == "delete" && in.ConfirmName != inst.Name {
		requestError(w, errors.New("请输入实例的准确名称以确认删除"))
		return
	}
	if in.Action == "clone" && strings.TrimSpace(in.Proxy) == "" {
		requestError(w, errors.New("请为副本选择一个代理"))
		return
	}
	finish, ok := s.ops.begin(inst.ID, in.Action)
	if !ok {
		http.Error(w, "这个实例上的另一个操作仍在进行", http.StatusConflict)
		return
	}
	ctx := s.context()
	go func() {
		out := &instances.Tail{Max: 1500}
		var runErr error
		switch in.Action {
		case "start":
			runErr = m.Start(ctx, inst.ID, out, out)
		case "stop":
			runErr = m.Stop(ctx, inst.ID, out, out)
		case "restart":
			if runErr = m.Stop(ctx, inst.ID, out, out); runErr == nil {
				runErr = m.Start(ctx, inst.ID, out, out)
			}
		case "clone":
			_, runErr = m.Clone(ctx, inst.ID, in.Name, in.Proxy)
		case "delete":
			runErr = m.Delete(ctx, inst.ID)
		}
		finish(withOutput(runErr, out.String()))
	}()
	jsonReply(w, map[string]any{"ok": true, "instance": inst.ID, "action": in.Action})
}

// withOutput joins an error with the end of the command output that says why.
func withOutput(err error, output string) error {
	if err == nil {
		return nil
	}
	output = strings.TrimSpace(output)
	if output == "" || strings.Contains(err.Error(), output) {
		return err
	}
	return fmt.Errorf("%w：%s", err, output)
}

// previewCache keeps the last picture of each instance briefly, so several
// windows do not each ask the instance's browser.
var previewCache = struct {
	sync.Mutex
	at   map[string]time.Time
	data map[string][]byte
	mime map[string]string
}{at: map[string]time.Time{}, data: map[string][]byte{}, mime: map[string]string{}}

// instancePreview is a picture of a running instance's browser.
func (s *Server) instancePreview(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	previewCache.Lock()
	if time.Since(previewCache.at[inst.ID]) < 5*time.Second {
		data, mime := previewCache.data[inst.ID], previewCache.mime[inst.ID]
		previewCache.Unlock()
		w.Header().Set("Content-Type", mime)
		_, _ = w.Write(data)
		return
	}
	previewCache.Unlock()
	state, err := s.Instances.Controller.State(r.Context(), s.Instances.Profile(inst))
	if err != nil || !state.Service || !state.VM {
		http.Error(w, "实例没有运行", http.StatusConflict)
		return
	}
	take := s.Preview
	if take == nil {
		take = browserPicture
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	data, mime, err := take(ctx, s.Instances.ConfigPath(inst))
	if err != nil {
		http.Error(w, "暂时无法取得预览："+err.Error(), http.StatusBadGateway)
		return
	}
	previewCache.Lock()
	previewCache.at[inst.ID], previewCache.data[inst.ID], previewCache.mime[inst.ID] = time.Now(), data, mime
	previewCache.Unlock()
	w.Header().Set("Content-Type", mime)
	_, _ = w.Write(data)
}

// browserPicture asks the instance's own controller for a screenshot of its
// browser, through the same agent interface as `cage agent call`.
func browserPicture(ctx context.Context, configPath string) ([]byte, string, error) {
	reply, err := workbench.AgentCallTarget(ctx, configPath, workbench.AgentTarget{Scope: "local"}, "browser.automate", json.RawMessage(`{"op":"screenshot"}`))
	if err != nil {
		return nil, "", err
	}
	var shot struct {
		Mime string `json:"mime"`
		Data string `json:"data"`
	}
	if json.Unmarshal(reply, &shot) != nil || shot.Data == "" || !strings.HasPrefix(shot.Mime, "image/") {
		return nil, "", errors.New("浏览器没有返回画面")
	}
	data, err := base64.StdEncoding.DecodeString(shot.Data)
	return data, shot.Mime, err
}

// ---- proxies ----

func (s *Server) proxyStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Proxies.Status(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, st)
}

func (s *Server) proxyNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.Proxies.Nodes()
	if err != nil {
		requestError(w, err)
		return
	}
	if nodes == nil {
		nodes = []proxyhub.NodeView{}
	}
	jsonReply(w, map[string]any{"nodes": nodes})
}

func (s *Server) proxyLocalConfigs(w http.ResponseWriter, r *http.Request) {
	configs, err := s.Proxies.LocalConfigs()
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"configs": configs})
}

func (s *Server) proxyConnections(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	c, err := s.Proxies.Connections(ctx, r.URL.Query().Get("proxy"))
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, c)
}

func (s *Server) proxyDiagnostics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	d, err := s.Proxies.Diagnostics(ctx)
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, d)
}

type proxyRequest struct {
	Action      string `json:"action"`
	Proxy       string `json:"proxy,omitempty"`
	Name        string `json:"name,omitempty"`
	Node        string `json:"node,omitempty"`
	ConfirmName string `json:"confirm_name,omitempty"`
	Source      string `json:"source,omitempty"`
	URL         string `json:"url,omitempty"`
	Content     string `json:"content,omitempty"`
	Interval    int    `json:"interval_hours,omitempty"`
	// NodeIDs is a chain of fixed nodes, entry to exit; Hops is a chain
	// that may contain automatic relay groups.
	NodeIDs []string                `json:"node_ids,omitempty"`
	Hops    []managedproxy.RouteHop `json:"hops,omitempty"`
	// Via names the proxy a subscription downloads through.
	Via    string            `json:"via,omitempty"`
	Policy exitpolicy.Policy `json:"policy"`
	// Server and ServerPort edit a node of a local source.
	Server     string `json:"server,omitempty"`
	ServerPort int    `json:"server_port,omitempty"`
	// ID is a configuration found on this computer.
	ID string `json:"id,omitempty"`
}

// route is the chain a request gives: hops, a list of nodes, or one node.
func (in proxyRequest) route() []managedproxy.RouteHop {
	switch {
	case len(in.Hops) > 0:
		return in.Hops
	case len(in.NodeIDs) > 0:
		return proxyhub.NodeHops(in.NodeIDs...)
	case in.Node != "":
		return proxyhub.NodeHops(in.Node)
	}
	return nil
}

func (s *Server) proxyAction(w http.ResponseWriter, r *http.Request) {
	var in proxyRequest
	if !readJSON(w, r, &in, int64(managedproxy.MaxImport)+64<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	h := s.Proxies
	var reply any
	var err error
	switch in.Action {
	case "create":
		reply, err = h.CreateRoute(ctx, in.Name, in.route())
	case "set-node", "set-route":
		reply, err = h.SetRoute(ctx, in.Proxy, in.route())
	case "exit-policy":
		reply, err = h.SetExitPolicy(in.Proxy, in.Policy)
	case "verify":
		reply, err = h.VerifyExit(ctx, in.Proxy)
	case "delay-proxy":
		var ms int
		if ms, err = h.DelayProxy(ctx, in.Proxy); err == nil {
			reply = map[string]int{"delay": ms}
		}
	case "source-edit":
		reply, err = h.EditSource(in.Source, in.Name, in.URL, in.Interval)
	case "node-edit":
		reply, err = h.EditNode(ctx, in.Source, in.Node, in.Server, in.ServerPort)
	case "import-local":
		reply, err = h.ImportLocal(ctx, in.ID)
	case "rename":
		reply, err = h.Rename(in.Proxy, in.Name)
	case "delete":
		var l managedproxy.Listener
		if l, err = h.Find(in.Proxy); err == nil {
			if in.ConfirmName != l.Name {
				err = errors.New("请输入代理的准确名称以确认删除")
			} else {
				err = h.Delete(ctx, l.ID)
			}
		}
	case "delay":
		var ms int
		if ms, err = h.Delay(ctx, in.Node); err == nil {
			reply = map[string]int{"delay": ms}
		}
	case "start":
		err = h.Start(ctx)
	case "stop":
		err = h.Stop()
	case "restart":
		err = h.Restart(ctx)
	case "source-add":
		reply, err = h.AddSource(ctx, proxyhub.SourceInput{Name: in.Name, URL: in.URL, Content: []byte(in.Content), Interval: in.Interval, Via: in.Via})
	case "source-refresh":
		reply, err = h.RefreshSource(ctx, in.Source, []byte(in.Content), in.Via)
	case "source-remove":
		err = h.RemoveSource(in.Source)
	default:
		err = errors.New("不支持的代理操作")
	}
	if err != nil {
		requestError(w, err)
		return
	}
	if reply == nil {
		reply = map[string]bool{"ok": true}
	}
	jsonReply(w, reply)
}
