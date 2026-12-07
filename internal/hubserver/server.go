package hubserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/apps"
	"github.com/Lee-xeo/Claude-Cage/internal/automation"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver/mail"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

const (
	controlFile = "hub-control.json"
	lockName    = "hub-control.lock"
	portFile    = "hub-port.json"
	cookieName  = "cage_hub_session"
	// Preferred ports, below the instance workbenches (17777 and up), so the
	// page keeps one origin and with it its cookie.
	firstPort = 17760
	portCount = 16
)

// Record is how a local program reaches the running service. It is private
// to the user: its token opens a session.
type Record struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// Dir is where the service keeps its files: proxy management's profile.
func Dir(root string) string { return filepath.Join(root, "hub") }

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func equalSecret(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Server is the global management service.
type Server struct {
	Root      string
	Instances *instances.Manager
	Proxies   *proxyhub.Hub
	// Exec drives instances: their workbench entries and previews.
	Exec instances.ExecController
	// Preview takes a picture of a running instance's browser; nil uses the
	// instance's own controller.
	Preview func(ctx context.Context, configPath string) ([]byte, string, error)
	// OpenBrowser opens an external authorization page. Tests can replace it.
	OpenBrowser func(address string) error
	// OpenDir opens a local directory in the host file manager. Tests can replace it.
	OpenDir func(dir string) error
	// MCP service hooks keep HTTP transport tests independent from child
	// processes. Production leaves them nil and uses mcpservice.
	MCPExe     string
	MCPStart   func(context.Context, string, int) (mcpservice.Record, error)
	MCPStop    func(context.Context, string) (bool, error)
	MCPCurrent func(context.Context, string) (mcpservice.Record, bool)
	// Web is the built interface.
	Web fs.FS
	// Apps runs Hub applications; nil turns the apps API off.
	Apps *apps.Engine
	// NoSession lets every local browser in without an entry address, for
	// testing (CAGE_HUB_NO_SESSION=1). Host and Origin checks still apply,
	// so other websites cannot drive it.
	NoSession bool
	origin    string
	token     string
	session   string

	ticketMu sync.Mutex
	tickets  map[string]time.Time

	ops      *operationRunner
	opsOnce  sync.Once
	auto     *automation.Scheduler
	autoOnce sync.Once
	base     baseBuild
	// baseVersionMu serializes template snapshots and removals.
	baseVersionMu sync.Mutex
	lifetime      context.Context
	stopHub       context.CancelFunc

	usageMu    sync.Mutex
	usage      map[usageKey]usageEntry
	inventory  inventorySnapshot
	proxyStats proxySampleCache

	hubSettingsMu sync.Mutex
	mailSvcMu     sync.Mutex
	mailSvc       *mail.Service

	desktopMu    sync.Mutex
	desktopLocks map[string]*sync.Mutex

	settingsMu    sync.Mutex
	settingsLease *settingsLeaseRecord

	vaultMu            sync.Mutex
	vaultUnlockedUntil time.Time
	vaultKey           []byte
}

// ticketLife is how long an entry address works. It is spent on first use,
// and it is long enough to pass the address on by hand.
const ticketLife = 10 * time.Minute

func (s *Server) issueTicket() string {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	now := time.Now()
	if s.tickets == nil {
		s.tickets = map[string]time.Time{}
	}
	for t, expires := range s.tickets {
		if now.After(expires) {
			delete(s.tickets, t)
		}
	}
	t := randomToken()
	s.tickets[t] = now.Add(ticketLife)
	return t
}

// redeem spends a ticket, valid or not, and records why one was refused.
func (s *Server) redeem(t string) bool {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	expires, ok := s.tickets[t]
	delete(s.tickets, t)
	switch {
	case !ok:
		diagnostics.Log("warn", "hub", "入口凭证无效：不存在或已经用过")
	case !time.Now().Before(expires):
		diagnostics.Log("warn", "hub", "入口凭证无效：已过期 "+time.Since(expires).Round(time.Second).String())
	default:
		return true
	}
	return false
}

// setSession gives the browser the session cookie.
func (s *Server) setSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
}

func jsonReply(w http.ResponseWriter, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "响应编码失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(append(data, '\n'))
}

func requestError(w http.ResponseWriter, err error) {
	diagnostics.Log("warn", "hub", err.Error())
	http.Error(w, err.Error(), http.StatusBadRequest)
}

// readJSON decodes one JSON object of at most limit bytes.
func readJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "需要 JSON 请求", http.StatusUnsupportedMediaType)
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, "请求格式无效", http.StatusBadRequest)
		return false
	}
	if d.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "请求体只能包含一个 JSON 值", http.StatusBadRequest)
		return false
	}
	return true
}

// Handler serves the API and the interface. It checks the host, the session
// and, for every change, the origin.
func (s *Server) Handler() http.Handler {
	// A port can be reused by a different Hub. Keep a stable, non-secret
	// identity across restarts of this root so an open window can refuse it.
	instance := fmt.Sprintf("%x", sha256.Sum256([]byte("cage-hub\x00"+filepath.Clean(s.Root))))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { jsonReply(w, map[string]bool{"ready": true}) })
	mux.HandleFunc("POST /api/launch", s.launch)
	mux.HandleFunc("POST /api/session", s.openSession)
	mux.HandleFunc("POST /api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if !readJSON(w, r, &in, 1024) {
			return
		}
		if !equalSecret(in.Token, s.token) || s.stopHub == nil {
			http.Error(w, "管理中心关闭请求被拒绝", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = http.NewResponseController(w).Flush()
		s.stopHub()
	})
	s.routes(mux)
	if s.Web != nil {
		files := http.FileServer(http.FS(s.Web))
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				// The workbench's page is index.html; this one is hub.html.
				http.ServeFileFS(w, r, s.Web, "hub.html")
				return
			}
			files.ServeHTTP(w, r)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, _ := url.Parse(s.origin)
		if origin == nil || r.Host != origin.Host {
			http.Error(w, "Host refused", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data: blob:; font-src 'self'; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != s.origin {
			http.Error(w, "Origin refused", http.StatusForbidden)
			return
		}
		h.Set("X-Cage-Hub-ID", instance)
		if expected := r.Header.Get("X-Cage-Hub-ID"); expected != "" && expected != instance {
			http.Error(w, "管理中心地址已变化", http.StatusConflict)
			return
		}
		// Opening the Hub itself in any local browser establishes its session.
		// Entry tickets still remain one-use for launchers, while a direct
		// visit no longer depends on remembering a cookie from an earlier Hub
		// process. Host and Origin checks continue to block cross-site access.
		directPage := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(r.URL.Path == "/" || r.URL.Path == "/index.html") && r.URL.Query().Get("t") == ""
		if !s.NoSession && directPage {
			c, err := r.Cookie(cookieName)
			if err != nil || !equalSecret(c.Value, s.session) {
				s.setSession(w)
			}
		}
		if !s.NoSession && strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/launch" && r.URL.Path != "/api/session" && r.URL.Path != "/api/shutdown" {
			c, err := r.Cookie(cookieName)
			if err != nil || !equalSecret(c.Value, s.session) {
				h.Set("X-Cage-Recovery", "hub-session")
				http.Error(w, "请从 Cage 重新打开管理中心", http.StatusUnauthorized)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// launch gives a local program that knows the token an entry address.
func (s *Server) launch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in, 1024) {
		return
	}
	if !equalSecret(in.Token, s.token) {
		http.Error(w, "Launcher refused", http.StatusUnauthorized)
		return
	}
	// In the query, not after "#": some programs that open links drop the
	// fragment. The page's script spends it, so a link preview that only
	// fetches the address does not.
	jsonReply(w, map[string]string{"url": s.origin + "/?t=" + s.issueTicket()})
}

// openSession turns a ticket into the session cookie.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in, 1024) {
		return
	}
	if !s.redeem(in.Token) {
		// Opening a spent address again in a browser that already has a
		// session is fine; only a browser without one is turned away.
		if c, err := r.Cookie(cookieName); err == nil && equalSecret(c.Value, s.session) {
			jsonReply(w, map[string]bool{"ok": true})
			return
		}
		http.Error(w, "访问凭证无效，请从 Cage 重新打开管理中心。", http.StatusUnauthorized)
		return
	}
	diagnostics.Log("info", "hub", "入口凭证已兑换："+r.UserAgent())
	s.setSession(w)
	jsonReply(w, map[string]bool{"ok": true})
}

func listen(root string) (net.Listener, int, error) {
	for port := firstPort; port < firstPort+portCount; port++ {
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			return l, port, nil
		}
	}
	var saved struct {
		Port int `json:"port"`
	}
	if b, err := os.ReadFile(filepath.Join(Dir(root), portFile)); err == nil && json.Unmarshal(b, &saved) == nil && saved.Port >= 1024 {
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", saved.Port)); err == nil {
			return l, saved.Port, nil
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, 0, fmt.Errorf("无法在本机回环地址上监听管理中心端口：%w", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	data, _ := json.Marshal(map[string]int{"port": port})
	_ = managedproxy.Write(filepath.Join(Dir(root), portFile), data)
	return l, port, nil
}

// Serve runs the service of root in the foreground until it is stopped or
// signalled. Only one runs per root.
func Serve(root, exe string) error {
	dir := Dir(root)
	if err := host.EnsurePrivateDir(dir); err != nil {
		return err
	}
	store := diagnostics.New(dir)
	diagnostics.SetDefault(store)
	lock, err := workbench.LockFile(filepath.Join(dir, lockName))
	if err != nil {
		if errors.Is(err, workbench.ErrLocked) {
			return errors.New("管理中心已经在运行")
		}
		return err
	}
	defer lock.Close()
	_ = os.Remove(filepath.Join(dir, controlFile))
	listener, port, err := listen(root)
	if err != nil {
		return err
	}
	defer listener.Close()
	web, err := workbench.WebAssets()
	if err != nil {
		return err
	}
	m, hub := Managers(root, exe)
	defer hub.StopProbe()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := &Server{
		Root: root, Instances: m, Proxies: hub, Exec: instances.ExecController{Exe: exe},
		Web: web, origin: fmt.Sprintf("http://localhost:%d", port), token: randomToken(), session: randomToken(),
		lifetime: ctx, stopHub: stop, NoSession: os.Getenv("CAGE_HUB_NO_SESSION") == "1",
	}
	m.BaseSource = s.activeBasePath
	s.Apps = NewApps(ctx, root, exe, m)
	go s.automation().Run(ctx)
	s.ensureInitialBaseRevision()
	// Recover jobs a previous Hub process left running before serving.
	s.operations()
	go s.reconcileInterrupted(ctx)
	if s.NoSession {
		diagnostics.Log("warn", "hub", "测试模式：管理中心不检查会话，本机任何浏览器都能直接打开")
	}
	record, _ := json.Marshal(Record{Port: port, Token: s.token, PID: os.Getpid()})
	if err := managedproxy.Write(filepath.Join(dir, controlFile), record); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(dir, controlFile))
	diagnostics.Log("info", "hub", "service started")
	if s.proxyAutoStartEnabled() {
		go s.startProxyCore()
	}
	if s.loadHubSettings().MCPAutoStart {
		go s.startMCPService()
	}
	go s.refreshSubscriptions()
	// An environment made before global management is one instance too.
	if _, err := m.EnsureDefault(); err != nil {
		diagnostics.Log("warn", "hub", "无法登记默认环境："+err.Error())
	}
	// Existing empty profiles join the local plaintext vault. Profiles with
	// their own vault are left untouched so no saved login is hidden.
	if _, err := m.ShareVault(); err != nil {
		diagnostics.Log("warn", "hub", "无法把本机密码保险箱共享给实例："+err.Error())
	}
	// Instances without an environment of their own take the base's.
	if _, err := m.PointToBase(); err != nil {
		diagnostics.Log("warn", "hub", "无法让实例使用基础环境："+err.Error())
	}
	server := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !s.operations().idle() {
		select {
		case <-timer.C:
			return nil // The next Hub will reconcile records not settled in time.
		case <-tick.C:
		}
	}
	return nil
}

// refreshSubscriptions updates the subscriptions whose interval passed, while
// the service runs.
func (s *Server) refreshSubscriptions() {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-s.lifetime.Done():
			return
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(s.lifetime, 10*time.Minute)
		if n := s.Proxies.RefreshDue(ctx); n > 0 {
			diagnostics.Log("info", "hub", fmt.Sprintf("已自动更新 %d 个订阅", n))
		}
		cancel()
		timer.Reset(10 * time.Minute)
	}
}

// startProxyCore brings the shared core up with the service, so instances
// started later find their proxies. A failure is shown in proxy management.
func (s *Server) startProxyCore() {
	ctx, cancel := context.WithTimeout(s.lifetime, time.Minute)
	defer cancel()
	st, err := s.Proxies.Status(ctx)
	if err != nil || len(st.Proxies) == 0 || st.Running || !st.CoreAvailable {
		return
	}
	if err := s.Proxies.Start(ctx); err != nil {
		diagnostics.Log("error", "hub", "代理核心启动失败："+err.Error())
	}
}
