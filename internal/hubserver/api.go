package hubserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
	"github.com/Lee-xeo/Claude-Cage/internal/uilocale"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

func (s *Server) routes(mux *http.ServeMux) {
	s.appRoutes(mux)
	mux.HandleFunc("GET /api/hub", s.hubStatus)
	mux.HandleFunc("GET /api/hub/summary", s.hubSummary)
	mux.HandleFunc("GET /api/logs", s.hubLogs)
	mux.HandleFunc("GET /api/doctor", s.hubDoctor)
	mux.HandleFunc("POST /api/hub/language", s.setLanguage)
	mux.HandleFunc("PUT /api/hub/settings", s.updateHubSettings)
	mux.HandleFunc("POST /api/hub/storage", s.updateStorageRoot)
	mux.HandleFunc("POST /api/hub/open-dir", s.openHubDir)
	mux.HandleFunc("POST /api/hub/account", s.createAccount)
	mux.HandleFunc("GET /api/base", s.baseStatus)
	mux.HandleFunc("POST /api/base", s.baseAction)
	mux.HandleFunc("GET /api/base/versions", s.baseVersionsStatus)
	mux.HandleFunc("GET /api/mcp", s.mcpStatus)
	mux.HandleFunc("POST /api/mcp", s.mcpAction)
	mux.HandleFunc("GET /api/mcp/clients", s.mcpClients)
	mux.HandleFunc("POST /api/mcp/clients", s.mcpClientAction)
	mux.HandleFunc("GET /api/authz/catalog", s.authzCatalog)
	mux.HandleFunc("GET /api/authz/pending", s.authzPending)
	mux.HandleFunc("POST /api/authz/decide", s.authzDecide)
	mux.HandleFunc("GET /api/authz/audit", s.authzAudit)
	mux.HandleFunc("GET /api/instances", s.instanceList)
	mux.HandleFunc("GET /api/instance-defaults", s.instanceCreateDefaults)
	mux.HandleFunc("POST /api/instances", s.instanceAction)
	mux.HandleFunc("POST /api/instances/import", s.instanceImport)
	mux.HandleFunc("GET /api/instances/{id}/export", s.instanceExport)
	mux.HandleFunc("GET /api/instances/{id}/preview", s.instancePreview)
	mux.HandleFunc("GET /api/instances/{id}/preview-credentials", s.instancePreviewCredentials)
	mux.HandleFunc("GET /api/instances/{id}/preview-vnc", s.instancePreviewVNC)
	mux.HandleFunc("GET /api/instances/{id}/network", s.instanceNetwork)
	mux.HandleFunc("POST /api/instances/{id}/network", s.instanceNetworkUpdate)
	mux.HandleFunc("POST /api/instances/{id}/network-check", s.instanceNetworkCheck)
	mux.HandleFunc("GET /api/instances/{id}/settings", s.instanceSettingsGet)
	mux.HandleFunc("PUT /api/instances/{id}/settings", s.instanceSettingsUpdate)
	mux.HandleFunc("POST /api/instances/{id}/settings/window", s.settingsWindowOpen)
	mux.HandleFunc("GET /api/instance-settings/lease", s.settingsLeaseGet)
	mux.HandleFunc("POST /api/instance-settings/lease", s.settingsLeaseUpdate)
	mux.HandleFunc("DELETE /api/instance-settings/lease", s.settingsLeaseUpdate)
	mux.HandleFunc("GET /api/instances/{id}/desktop", s.instanceDesktop)
	mux.HandleFunc("POST /api/instances/{id}/desktop/input", s.instanceDesktopInput)
	mux.HandleFunc("GET /api/instances/{id}/apps", s.instanceApps)
	mux.HandleFunc("POST /api/instances/{id}/apps/{plugin}/{app}/{action}", s.instanceAppAction)
	mux.HandleFunc("POST /api/instances/{id}/claude-desktop/{action}", s.instanceClaudeDesktopAction)
	mux.HandleFunc("GET /api/proxies", s.proxyStatus)
	mux.HandleFunc("GET /api/proxies/nodes", s.proxyNodes)
	mux.HandleFunc("GET /api/proxies/local-configs", s.proxyLocalConfigs)
	mux.HandleFunc("GET /api/proxies/connections", s.proxyConnections)
	mux.HandleFunc("GET /api/proxies/diagnostics", s.proxyDiagnostics)
	mux.HandleFunc("POST /api/proxies", s.proxyAction)
	mux.HandleFunc("GET /api/vault", s.vaultStatus)
	mux.HandleFunc("POST /api/vault", s.vaultAction)
	mux.HandleFunc("GET /api/mail", s.mailStatus)
	mux.HandleFunc("POST /api/mail", s.mailAction)
	mux.HandleFunc("POST /api/mail/oauth/config", s.mailOAuthConfig)
	mux.HandleFunc("POST /api/mail/oauth/open-console", s.mailOAuthConsole)
	mux.HandleFunc("POST /api/mail/oauth/start", s.mailOAuthStart)
	mux.HandleFunc("GET /api/mail/oauth/status", s.mailOAuthStatus)
	mux.HandleFunc("POST /api/mail/oauth/cancel", s.mailOAuthCancel)
	mux.HandleFunc("GET /api/mail/messages", s.mailMessages)
	mux.HandleFunc("GET /api/mail/messages/{id}", s.mailMessage)
	// Versioned platform API. The session and origin checks in Handler
	// apply to every /api/ route.
	mux.HandleFunc("GET /api/v1/host", s.apiV1Host)
	mux.HandleFunc("GET /api/v1/instances", s.apiV1Instances)
	mux.HandleFunc("GET /api/v1/instances/{id}", s.apiV1Instance)
	mux.HandleFunc("POST /api/v1/instances/{id}/actions/{action}", s.apiV1InstanceAction)
	mux.HandleFunc("GET /api/v1/operations", s.apiV1Operations)
	mux.HandleFunc("GET /api/v1/operations/{id}", s.apiV1Operation)
	mux.HandleFunc("POST /api/v1/operations/{id}/cancel", s.apiV1CancelOperation)
	mux.HandleFunc("GET /api/v1/templates", s.apiV1Templates)
	mux.HandleFunc("GET /api/v1/proxies", s.apiV1Proxies)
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
	registered, registeredErr := s.Instances.Registered()
	hasEnvironment := len(registered) > 0
	instancesError := ""
	if registeredErr != nil {
		instancesError = registeredErr.Error()
	}
	settings := s.loadHubSettings()
	maxMemory, maxCPUs := cage.ResourceLimits()
	minDisk, maxDisk := cage.DiskBounds(s.Root, 0, 0)
	defaultMemory, defaultCPUs, defaultDisk := s.resolvedResourceDefaults(settings)
	globalConfig := map[string]any{
		"root":               s.Root,
		"instances_root":     s.Instances.Root,
		"base_profile":       s.Instances.BaseProfile(),
		"proxy_profile":      s.Proxies.Profile(),
		"language":           pref.Language,
		"system_language":    system,
		"platform":           runtime.GOOS,
		"version":            version.Version,
		"default_memory_gib": defaultMemory,
		"default_cpus":       defaultCPUs,
		"default_disk_gib":   defaultDisk,
		"base_ready":         s.Instances.BaseReady(),
	}
	_, desktopShellAvailable := DesktopShellPath()
	jsonReply(w, map[string]any{
		"version": version.Version, "root": s.Root, "platform": runtime.GOOS,
		"desktop_shell": desktopShellAvailable,
		"language":      pref.Language, "active_language": pref.Active(system), "system_language": system,
		"account":    map[string]any{"exists": false, "disabled": true, "required": false},
		"base_ready": s.Instances.BaseReady(), "has_environment": hasEnvironment,
		"instances_error":    instancesError,
		"global_config":      globalConfig,
		"default_memory_gib": defaultMemory,
		"default_cpus":       defaultCPUs,
		"default_disk_gib":   defaultDisk,
		"settings": map[string]any{
			"theme":              settings.Theme,
			"default_memory_gib": settings.DefaultMemoryGiB,
			"default_cpus":       settings.DefaultCPUs,
			"default_disk_gib":   settings.DefaultDiskGiB,
			"mcp_port":           s.effectiveMCPPort(),
			"mcp_port_custom":    settings.MCPPort > 0,
			"mcp_auto_start":     settings.MCPAutoStart,
			"proxy_auto_start":   s.proxyAutoStartEnabled(),
		},
		"limits": map[string]any{
			"min_memory_gib": cage.MinMemoryGiB,
			"max_memory_gib": maxMemory,
			"max_cpus":       maxCPUs,
			"min_disk_gib":   minDisk,
			"max_disk_gib":   maxDisk,
		},
	})
}

// createAccount is retained only as a clear compatibility response. Local
// Cage no longer creates or uses an application account.
func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "Cage 本机版不使用账户或密码", http.StatusGone)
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

type instanceView struct {
	instances.Info
	Operation            *instanceOp `json:"operation,omitempty"`
	NetworkGateMode      string      `json:"network_gate_mode,omitempty"`
	NetworkClosedSummary string      `json:"network_closed_summary,omitempty"`
	instanceUsage
}

func (s *Server) instanceList(w http.ResponseWriter, r *http.Request) {
	views, err := s.instanceViews(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	views = filterInstanceViews(views, instances.FilterFromQuery(r.URL.Query()))
	jsonReply(w, map[string]any{"instances": views})
}

func filterInstanceViews(views []instanceView, f instances.Filter) []instanceView {
	if f.Empty() {
		return views
	}
	out := make([]instanceView, 0, len(views))
	for _, view := range views {
		busy := view.Operation != nil && view.Operation.Running
		if f.Matches(view.Info, busy) {
			out = append(out, view)
		}
	}
	return out
}

// instanceViews is the inventory both the Hub page and the versioned API
// serve: the instance, its state, its proxy and its latest operation.
func (s *Server) instanceViews(ctx context.Context) ([]instanceView, error) {
	if s.lifetime == nil {
		return s.collectInstanceViews(ctx)
	}
	return s.inventory.read(ctx, s.collectInstanceViews)
}

func (s *Server) collectInstanceViews(ctx context.Context) ([]instanceView, error) {
	list, err := s.Instances.List(ctx)
	if err != nil {
		return nil, err
	}
	var exitsByKey map[string]*proxyhub.Verification
	if s.Proxies != nil {
		if exits, exErr := s.Proxies.Exits(ctx); exErr == nil && len(exits) > 0 {
			exitsByKey = make(map[string]*proxyhub.Verification, len(exits)*2)
			for _, ex := range exits {
				if ex.Verification == nil {
					continue
				}
				if id := strings.TrimSpace(ex.ID); id != "" {
					exitsByKey[id] = ex.Verification
				}
				if name := strings.TrimSpace(ex.Name); name != "" {
					if _, exists := exitsByKey[name]; !exists {
						exitsByKey[name] = ex.Verification
					}
				}
			}
		}
	}
	ops := s.operations().latestByInstance(time.Now())
	views := make([]instanceView, len(list))
	for i, info := range list {
		if exitsByKey != nil {
			v := exitsByKey[strings.TrimSpace(info.Proxy)]
			if v == nil {
				v = exitsByKey[strings.TrimSpace(info.ProxyName)]
			}
			if v != nil {
				info.ExitIP = strings.TrimSpace(v.IP)
				info.ExitCountry = strings.ToUpper(strings.TrimSpace(v.CountryCode))
				info.ExitCountryName = strings.TrimSpace(v.Country)
			}
		}
		views[i] = instanceView{Info: info}
		views[i].instanceUsage = s.usageFor(info)
		if op, ok := ops[info.ID]; ok {
			views[i].Operation = &op
			if info.State.VM && info.State.Service && !op.Running {
				views[i].Readiness = op.Observed
			}
		}
	}
	s.populateInstanceNetworkGates(ctx, views)
	return views, nil
}

func (s *Server) populateInstanceNetworkGates(ctx context.Context, views []instanceView) {
	if s.Instances == nil || len(views) == 0 {
		return
	}
	var runningIdx []int
	for i, view := range views {
		if view.State.VM && view.State.Service {
			runningIdx = append(runningIdx, i)
		}
	}
	if len(runningIdx) == 0 {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for _, idx := range runningIdx {
		profile := s.Instances.Profile(views[idx].Instance)
		if strings.TrimSpace(profile) == "" {
			continue
		}
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			mode, summary := readInstanceGateView(probeCtx, p)
			views[i].NetworkGateMode = mode
			views[i].NetworkClosedSummary = summary
		}(idx, profile)
	}
	wg.Wait()
}

func readInstanceGateView(ctx context.Context, profile string) (mode, closedSummary string) {
	controller, err := openDirectController(ctx, profile)
	if err != nil {
		return "", ""
	}
	raw, _, err := controller.do(ctx, http.MethodGet, "/api/status", nil)
	if err != nil {
		return "", ""
	}
	return parseInstanceGateView(raw, time.Now())
}

func parseInstanceGateView(raw []byte, now time.Time) (mode, closedSummary string) {
	var status struct {
		NetworkPaused bool   `json:"network_paused"`
		NetworkError  string `json:"network_error"`
		Safety        *struct {
			Error string `json:"error"`
			Gate  *struct {
				Mode   string `json:"mode"`
				Until  string `json:"until"`
				Reason string `json:"reason"`
			} `json:"gate"`
		} `json:"safety"`
		NetworkInterruption *struct {
			Summary string `json:"summary"`
		} `json:"network_interruption"`
	}
	if json.Unmarshal(raw, &status) != nil || status.Safety == nil || status.Safety.Gate == nil {
		return "", ""
	}
	gate := status.Safety.Gate
	until, err := time.Parse(time.RFC3339Nano, gate.Until)
	switch {
	case gate.Mode == cage.GateOpen && err == nil && until.After(now):
		return "open", ""
	case gate.Mode == cage.GateChecking && err == nil && until.After(now):
		return "checking", ""
	case gate.Mode == cage.GateClosed || (err == nil && !until.After(now)):
		summary := ""
		if status.NetworkInterruption != nil {
			summary = strings.TrimSpace(status.NetworkInterruption.Summary)
		}
		if summary == "" {
			summary = summarizeGateClosure(gate.Reason, status.Safety.Error, status.NetworkError, status.NetworkPaused)
		}
		return "closed", summary
	default:
		return "", ""
	}
}

func summarizeGateClosure(reason, safetyErr, netErr string, paused bool) string {
	if paused {
		return "外网已手动暂停"
	}
	combined := strings.TrimSpace(netErr + "\n" + safetyErr + "\n" + reason)
	switch {
	case combined == "":
		return "联网与隔离检查未通过，外网保持关闭"
	case strings.Contains(combined, "出口不符合") || strings.Contains(combined, "出口规则") || strings.Contains(combined, "出口地区") || strings.Contains(combined, "静态 IP") || strings.Contains(combined, "中国大陆") || strings.Contains(combined, "已保存规则"):
		return "当前出口 IP 或地区不符合已保存规则"
	case strings.Contains(combined, "授权已到期") || strings.Contains(combined, "未能续期"):
		return "联网安全许可已到期，正在等待重检"
	case strings.Contains(combined, "配置与运行环境不一致") || strings.Contains(combined, "运行配置已变化"):
		return "代理或网络配置已变更，需重新应用"
	case strings.Contains(combined, "时区") || strings.Contains(combined, "语言") || strings.Contains(combined, "浏览器配置检查未通过"):
		return "环境时区或语言校验未通过"
	case strings.Contains(combined, "宿主出口采样失败") || strings.Contains(combined, "代理") || strings.Contains(combined, "TLS") || strings.Contains(combined, "503") || strings.Contains(combined, "连接在返回完整结果前中断") || strings.Contains(combined, "DNS") || strings.Contains(combined, "SOCKS5") || strings.Contains(combined, "节点") || strings.Contains(combined, "出口 IP"):
		return "当前代理节点无响应或连接中断"
	default:
		return "联网与隔离检查未通过，外网保持关闭"
	}
}

type instanceRequest struct {
	instances.SettingsSpec
	RequestID   string   `json:"request_id,omitempty"`
	Source      string   `json:"source,omitempty"`
	Action      string   `json:"action"`
	Instance    string   `json:"instance,omitempty"`
	Name        string   `json:"name,omitempty"`
	Proxy       string   `json:"proxy,omitempty"`
	Proxies     []string `json:"proxies,omitempty"`
	Instances   []string `json:"instances,omitempty"`
	Count       int      `json:"count,omitempty"`
	Prefix      string   `json:"prefix,omitempty"`
	Base        string   `json:"base,omitempty"`
	BrowserView bool     `json:"browser_view,omitempty"`
	ClientMode  string   `json:"client_mode,omitempty"`
	// Group and Tags label instances; an empty Group or Tags list clears them.
	Group string   `json:"group,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

func (s *Server) instanceAction(w http.ResponseWriter, r *http.Request) {
	var in instanceRequest
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		in.RequestID = key
	}
	m := s.Instances
	switch in.Action {
	case "create":
		s.baseVersionMu.Lock()
		defer s.baseVersionMu.Unlock()
		dir := ""
		if strings.TrimSpace(in.Base) != "" {
			var baseErr error
			dir, baseErr = s.baseRevisionDir(in.Base)
			if baseErr != nil {
				requestError(w, baseErr)
				return
			}
		}
		inst, err := m.CreateConfiguredRequest(in.Name, in.Proxy, dir, in.RequestID, in.SettingsSpec)
		if errors.Is(err, instances.ErrSettingsChanged) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			requestError(w, err)
			return
		}
		if strings.TrimSpace(in.Group) != "" {
			if updated, gErr := m.SetGroup(inst.ID, in.Group); gErr == nil {
				inst = updated
			}
		}
		if len(in.Tags) > 0 {
			if updated, tErr := m.SetTags(inst.ID, in.Tags); tErr == nil {
				inst = updated
			}
		}
		jsonReply(w, inst)
		return
	case "batch-create":
		s.baseVersionMu.Lock()
		defer s.baseVersionMu.Unlock()
		created, failed, err := s.batchCreateInstances(in)
		if errors.Is(err, errRequestConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"created": created, "failed": failed})
		return
	case "batch-start", "batch-stop", "batch-restart":
		operations, failed, err := s.batchInstanceOperations(in)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"operations": operations, "failed": failed})
		return
	case "batch-set-proxy":
		updated, failed, err := s.batchSetProxy(r.Context(), in)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"updated": updated, "failed": failed})
		return
	case "batch-set-tags", "batch-set-group":
		updated, failed, err := s.batchSetLabels(in)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"updated": updated, "failed": failed})
		return
	case "set-tags":
		inst, err := m.SetTags(in.Instance, in.Tags)
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, inst)
		return
	case "set-group":
		inst, err := m.SetGroup(in.Instance, in.Group)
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
		// The native window starts its own one-time entry and shows the
		// startup progress itself. A browser address remains the fallback
		// for platforms with no Cage window.
		inst, err := m.Resolve(in.Instance)
		if err != nil {
			requestError(w, err)
			return
		}
		if !strings.EqualFold(strings.TrimSpace(in.ClientMode), "browser") {
			if shell, ok := DesktopShellPath(); ok {
				if err := launchDesktopShell(s.Root, m.Profile(inst), inst.Name, in.BrowserView); err != nil {
					requestError(w, err)
					return
				}
				jsonReply(w, map[string]any{"desktop": true, "shell": shell})
				return
			} else if configured := strings.TrimSpace(os.Getenv(DesktopShellEnv)); configured != "" {
				requestError(w, fmt.Errorf("找不到 Cage 本机窗口：%s", configured))
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		address, err := s.Exec.WorkbenchURL(ctx, m.Profile(inst))
		if err != nil {
			requestError(w, err)
			return
		}
		if in.BrowserView {
			entry, err := url.Parse(address)
			if err != nil {
				requestError(w, err)
				return
			}
			query := entry.Query()
			query.Set("view", "browser")
			entry.RawQuery = query.Encode()
			address = entry.String()
		}
		jsonReply(w, map[string]string{"url": address})
		return
	case "start", "stop", "restart", "clone", "delete", "reinitialize":
	default:
		requestError(w, errors.New("不支持的实例操作"))
		return
	}
	inst, op, err := s.startInstanceAction(in)
	if err != nil {
		if errors.Is(err, errOperationRunning) || errors.Is(err, errRequestConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "instance": inst.ID, "action": in.Action, "operation_id": op.ID})
}

// startInstanceAction validates and records a long instance action, then
// runs it without holding the HTTP request. Both the legacy Hub route and
// the versioned platform API use it.
func (s *Server) startInstanceAction(in instanceRequest) (instances.Instance, *instanceOp, error) {
	m := s.Instances
	if len(in.RequestID) > 128 {
		return instances.Instance{}, nil, errors.New("操作请求编号过长")
	}
	request := commandReceipt{id: in.RequestID, source: in.Source}
	switch request.source {
	case "cli", "mcp", "app":
	default:
		request.source = "hub"
	}
	if request.id != "" {
		raw, _ := json.Marshal([]string{in.Action, in.Instance, in.Name, in.Proxy})
		request.fingerprint = fmt.Sprintf("%x", sha256.Sum256(raw))
		if previous, err := s.operations().replay(request); previous != nil || err != nil {
			return instances.Instance{ID: in.Instance}, previous, err
		}
	}
	inst, err := m.Resolve(in.Instance)
	if err != nil {
		return inst, nil, err
	}
	if in.Action == "clone" && strings.TrimSpace(in.Proxy) == "" {
		return inst, nil, errors.New("请为副本选择一个代理")
	}
	op, ctx, finish, err := s.operations().begin(s.context(), inst, in.Action, request)
	if err != nil {
		return inst, nil, err
	}
	if finish == nil {
		return inst, op, nil
	}
	go func() {
		release, err := s.operations().enter(ctx, op.ID, in.Action)
		if err != nil {
			finish(err, "")
			return
		}
		defer release()
		out := &instances.Tail{Max: 1500}
		go s.operations().watch(ctx, op.ID, out.String)
		var runErr error
		var result instances.Instance
		switch in.Action {
		case "start":
			runErr = m.Start(ctx, inst.ID, out, out)
		case "stop":
			runErr = m.Stop(ctx, inst.ID, out, out)
		case "restart":
			runErr = m.Restart(ctx, inst.ID, out, out)
		case "clone":
			result, runErr = m.Clone(ctx, inst.ID, in.Name, in.Proxy)
		case "delete":
			runErr = m.Delete(ctx, inst.ID)
		case "reinitialize":
			result, runErr = m.Reinitialize(ctx, inst.ID, out, out)
		}
		if runErr != nil && ctx.Err() != nil {
			runErr = errors.Join(runErr, ctx.Err())
		}
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		s.operations().updateResult(op.ID, s.observedInstance(probe, inst.ID), result.ID)
		cancel()
		finish(withOutput(runErr, out.String()), out.String())
	}()
	return inst, op, nil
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

const (
	previewFreshFor     = 2 * time.Second
	previewCaptureLimit = 15 * time.Second
)

// previewCache keeps the last picture of each instance. Older pictures are
// still returned immediately while one background capture refreshes them, so
// a slow or temporarily unavailable controller never turns an existing
// thumbnail into an empty image.
var previewCache = struct {
	sync.Mutex
	at      map[string]time.Time
	data    map[string][]byte
	mime    map[string]string
	loading map[string]chan struct{}
}{
	at:      map[string]time.Time{},
	data:    map[string][]byte{},
	mime:    map[string]string{},
	loading: map[string]chan struct{}{},
}

// instancePreview is a picture of a running instance's browser.
func (s *Server) instancePreview(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	state, err := s.Instances.Controller.State(r.Context(), s.Instances.Profile(inst))
	if err != nil || !state.Service || !state.VM {
		dropPreview(inst.ID)
		http.Error(w, "实例没有运行", http.StatusConflict)
		return
	}

	data, mime, at, cached := readPreview(inst.ID)
	if cached && time.Since(at) < previewFreshFor {
		writePreview(w, data, mime, at, false)
		return
	}
	if cached {
		if done, owner := beginPreview(inst.ID); owner {
			go s.refreshPreview(inst, done)
		}
		// Stale-while-revalidate: the browser keeps the last good frame while
		// the snapshot runs off the request path.
		writePreview(w, data, mime, at, true)
		return
	}

	done, owner := beginPreview(inst.ID)
	if !owner {
		select {
		case <-done:
		case <-r.Context().Done():
			http.Error(w, "预览请求已取消", http.StatusRequestTimeout)
			return
		}
		data, mime, at, cached = readPreview(inst.ID)
		if !cached {
			http.Error(w, "暂时无法取得预览", http.StatusBadGateway)
			return
		}
		writePreview(w, data, mime, at, false)
		return
	}
	data, mime, err = s.capturePreview(r.Context(), inst)
	finishPreview(inst.ID, done, data, mime)
	if err != nil {
		http.Error(w, "暂时无法取得预览："+err.Error(), http.StatusBadGateway)
		return
	}
	writePreview(w, data, mime, time.Now(), false)
}

func (s *Server) refreshPreview(inst instances.Instance, done chan struct{}) {
	ctx, cancel := context.WithTimeout(s.context(), previewCaptureLimit)
	defer cancel()
	data, mime, err := s.capturePreview(ctx, inst)
	if err != nil {
		finishPreview(inst.ID, done, nil, "")
		return
	}
	finishPreview(inst.ID, done, data, mime)
}

func (s *Server) capturePreview(ctx context.Context, inst instances.Instance) ([]byte, string, error) {
	take := s.Preview
	if take == nil {
		take = browserPicture
	}
	ctx, cancel := context.WithTimeout(ctx, previewCaptureLimit)
	defer cancel()
	return take(ctx, s.Instances.ConfigPath(inst))
}

func readPreview(id string) (data []byte, mime string, at time.Time, ok bool) {
	previewCache.Lock()
	defer previewCache.Unlock()
	data, ok = previewCache.data[id]
	return append([]byte(nil), data...), previewCache.mime[id], previewCache.at[id], ok
}

func beginPreview(id string) (done chan struct{}, owner bool) {
	previewCache.Lock()
	defer previewCache.Unlock()
	if previewCache.loading[id] != nil {
		return previewCache.loading[id], false
	}
	done = make(chan struct{})
	previewCache.loading[id] = done
	return done, true
}

func finishPreview(id string, done chan struct{}, data []byte, mime string) {
	previewCache.Lock()
	defer previewCache.Unlock()
	if previewCache.loading[id] != done {
		return
	}
	if len(data) > 0 && mime != "" {
		previewCache.at[id] = time.Now()
		previewCache.data[id] = append(previewCache.data[id][:0], data...)
		previewCache.mime[id] = mime
	}
	delete(previewCache.loading, id)
	close(done)
}

func dropPreview(id string) {
	previewCache.Lock()
	defer previewCache.Unlock()
	if done := previewCache.loading[id]; done != nil {
		close(done)
	}
	delete(previewCache.at, id)
	delete(previewCache.data, id)
	delete(previewCache.mime, id)
	delete(previewCache.loading, id)
}

func writePreview(w http.ResponseWriter, data []byte, mime string, at time.Time, stale bool) {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cage-Preview-Age", fmt.Sprintf("%.1f", time.Since(at).Seconds()))
	if stale {
		w.Header().Set("X-Cage-Preview-Stale", "1")
	}
	_, _ = w.Write(data)
}

// browserPicture asks the instance's own controller for a screenshot of its
// browser, through the same agent interface as `cage agent call`.
func browserPicture(ctx context.Context, configPath string) ([]byte, string, error) {
	reply, err := workbench.AgentCallTarget(ctx, configPath, workbench.AgentTarget{Scope: "local"}, "browser.automate", json.RawMessage(`{"op":"screenshot"}`))
	if err == nil {
		if data, mime, shotErr := decodeBrowserPicture(reply); shotErr == nil {
			return data, mime, nil
		} else {
			err = shotErr
		}
	}
	// A controller left running by an older build refuses the current CLI's
	// version handshake even though its own authenticated browser API still
	// works. Ask that exact instance controller directly before giving up.
	data, mime, directErr := directBrowserPicture(ctx, filepath.Dir(configPath))
	if directErr == nil {
		return data, mime, nil
	}
	return nil, "", fmt.Errorf("%v（实例控制器预览：%v）", err, directErr)
}

func decodeBrowserPicture(reply []byte) ([]byte, string, error) {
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

type instanceControl struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// directBrowserPicture uses the running controller's own launch/session pair.
// It deliberately does not use AgentCallTarget, whose build handshake would
// reject a controller that was started before the current CLI was installed.
func directBrowserPicture(ctx context.Context, profile string) ([]byte, string, error) {
	c, err := openDirectController(ctx, profile)
	if err != nil {
		return nil, "", err
	}
	shot, _, err := c.do(ctx, http.MethodPost, "/api/browser/automate", map[string]string{"op": "screenshot"})
	if err != nil {
		return nil, "", err
	}
	return decodeBrowserPicture(shot)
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
	Action   string `json:"action"`
	Proxy    string `json:"proxy,omitempty"`
	Name     string `json:"name,omitempty"`
	Node     string `json:"node,omitempty"`
	Source   string `json:"source,omitempty"`
	URL      string `json:"url,omitempty"`
	Content  string `json:"content,omitempty"`
	Interval int    `json:"interval_hours,omitempty"`
	// NodeIDs is a chain of fixed nodes, entry to exit; Hops is a chain
	// that may contain automatic relay groups.
	NodeIDs []string                `json:"node_ids,omitempty"`
	Hops    []managedproxy.RouteHop `json:"hops,omitempty"`
	// Nodes selects nodes for batch-create.
	Nodes []string `json:"nodes,omitempty"`
	// Proxies selects exits for batch-delete.
	Proxies []string `json:"proxies,omitempty"`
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
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	h := s.Proxies
	var reply any
	var err error
	switch in.Action {
	case "create":
		reply, err = h.CreateRoute(ctx, in.Name, in.route())
	case "batch-create":
		reply, err = func() (any, error) {
			created, failed, batchErr := h.CreateNodes(ctx, in.Nodes, in.Name)
			if batchErr != nil {
				return nil, batchErr
			}
			return map[string]any{"created": created, "failed": failed}, nil
		}()
	case "batch-delete":
		reply, err = func() (any, error) {
			deleted, failed, batchErr := h.DeleteMany(ctx, in.Proxies)
			if batchErr != nil {
				return nil, batchErr
			}
			return map[string]any{"deleted": deleted, "failed": failed}, nil
		}()
	case "set-node", "set-route":
		reply, err = h.SetRoute(ctx, in.Proxy, in.route())
	case "exit-policy":
		reply, err = h.SetExitPolicy(in.Proxy, in.Policy)
	case "verify":
		reply, err = h.VerifyExit(ctx, in.Proxy)
	case "ensure-exit":
		reply, err = h.EnsureExit(ctx, in.Proxy)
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
			err = h.Delete(ctx, l.ID)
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
