package apps

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// runCtx is what one run's calls are served with.
type runCtx struct {
	e          *Engine
	run        *Run
	m          Manifest
	dir        string
	settings   map[string]string
	secrets    map[string]string
	sem        chan struct{}
	mcp        mcpSession
	permMu     sync.Mutex
	askPermMu  sync.Mutex
	granted    map[string]bool
	grantedNet []string
}

func (rc *runCtx) redact(s string) string { return rc.e.redactRun(rc.run, s) }

func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 {
		return v, nil
	}
	d := json.NewDecoder(bytes.NewReader(params))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, fmt.Errorf("参数无效：%v", err)
	}
	return v, nil
}

func (rc *runCtx) hasGranted(p string) bool {
	rc.permMu.Lock()
	defer rc.permMu.Unlock()
	return rc.granted[p]
}

func (rc *runCtx) grantSessionPerm(p string) {
	rc.permMu.Lock()
	defer rc.permMu.Unlock()
	if rc.granted == nil {
		rc.granted = map[string]bool{}
	}
	rc.granted[p] = true
}

func (rc *runCtx) hasGrantedHost(host string) bool {
	rc.permMu.Lock()
	defer rc.permMu.Unlock()
	return hostAllowed(rc.grantedNet, host)
}

func (rc *runCtx) grantSessionHost(entry string) {
	rc.permMu.Lock()
	defer rc.permMu.Unlock()
	for _, existing := range rc.grantedNet {
		if existing == entry {
			return
		}
	}
	rc.grantedNet = append(rc.grantedNet, entry)
}

// matchingNetworkEntry finds the declared network rule matching host (preferring
// an exact match over a wildcard entry).
func matchingNetworkEntry(list []string, host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, h := range list {
		if h == host {
			return h
		}
	}
	for _, h := range list {
		if strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:]) {
			return h
		}
	}
	return ""
}

func callFinePermission(method, legacyPerm string) string {
	switch method {
	case "instances.list", "instances.select", "instances.get":
		return "instances.read"
	case "instances.start", "instances.stop", "instances.ensureRunning":
		return "instances.lifecycle"
	case "browser.tabs", "browser.snapshot", "browser.screenshot":
		return "browser.read"
	case "http.fetch":
		return "network.fetch"
	case "ai.chat", "ai.providers":
		return "ai.invoke"
	}
	if strings.HasPrefix(method, "browser.") {
		return "browser.control"
	}
	if fines := authz.LegacyAppPermissionToFine(legacyPerm); len(fines) > 0 {
		return fines[0]
	}
	return legacyPerm
}

func (rc *runCtx) authorizeFine(ctx context.Context, finePerm, legacyPerm, toolName, host, resource string) error {
	if resource == "" {
		resource = host
	}
	def := authz.Lookup(finePerm)
	audit := func(decision string) {
		_ = authz.AppendAudit(rc.e.Root, authz.AuditEntry{
			PrincipalType: "app",
			PrincipalID:   rc.m.Name,
			PrincipalName: rc.m.Title(),
			Permission:    finePerm,
			PermTitle:     def.Title,
			Tier:          def.Tier,
			Tool:          toolName,
			Resource:      resource,
			Decision:      decision,
		})
	}

	_, st, installed := rc.e.authzState(rc.m.Name)
	if !installed || st == nil {
		// Uninstalled dev runs (`cage app run`) pre-grant manifest permissions in rc.granted/rc.grantedNet.
		if host != "" {
			if rc.hasGrantedHost(host) {
				audit("policy_allow")
				return nil
			}
			return fmt.Errorf("未授予访问网站 %s 的权限", host)
		}
		if rc.hasGranted(finePerm) || (legacyPerm != "" && rc.hasGranted(legacyPerm)) {
			audit("policy_allow")
			return nil
		}
		return fmt.Errorf("未授予权限 %s", finePerm)
	}

	checkGranted := func(state *appState) (allowed bool, policy string) {
		if state != nil && state.Trust.IsTrusted(time.Now().UTC()) {
			return true, "trusted"
		}
		if host != "" {
			if rc.hasGrantedHost(host) {
				return true, "session"
			}
		} else if rc.hasGranted(finePerm) {
			return true, "session"
		}
		policies := effectiveAppPolicies(rc.m, state)
		pol := policies[finePerm]
		if pol == "" {
			pol = authz.PolicyAsk
		}
		if pol == authz.PolicyDeny {
			return false, authz.PolicyDeny
		}
		if pol == authz.PolicyAllow {
			if host == "" || (state != nil && hostAllowed(state.Network, host)) {
				return true, "policy_allow"
			}
		}
		return false, authz.PolicyAsk
	}

	if ok, dec := checkGranted(st); ok {
		audit(dec)
		return nil
	} else if dec == authz.PolicyDeny {
		audit("policy_deny")
		if host != "" {
			return fmt.Errorf("访问网站 %s 的权限已被拒绝", host)
		}
		return fmt.Errorf("权限 %s 已被拒绝", finePerm)
	}

	if rc.run.Trigger != nil {
		audit("policy_deny")
		if host != "" {
			return fmt.Errorf("未授予访问网站 %s 的权限，请在应用中心的“权限管理”中开启", host)
		}
		return fmt.Errorf("未授予权限 %s，请在应用中心的“权限管理”中开启", finePerm)
	}

	rc.askPermMu.Lock()
	defer rc.askPermMu.Unlock()

	_, stNow, _ := rc.e.authzState(rc.m.Name)
	if ok, dec := checkGranted(stNow); ok {
		audit(dec)
		return nil
	} else if dec == authz.PolicyDeny {
		audit("policy_deny")
		if host != "" {
			return fmt.Errorf("访问网站 %s 的权限已被拒绝", host)
		}
		return fmt.Errorf("权限 %s 已被拒绝", finePerm)
	}

	if rc.e.UseHubApproval {
		summary := fmt.Sprintf("应用“%s”正在请求 %s（%s · %s）", rc.m.Title(), toolName, def.Title, def.Tier)
		if host != "" {
			summary = fmt.Sprintf("应用“%s”正在请求访问网站 %s（%s · %s）", rc.m.Title(), host, def.Title, def.Tier)
		} else if resource != "" {
			summary = fmt.Sprintf("应用“%s”正在请求 %s（%s · %s · %s）", rc.m.Title(), toolName, def.Title, def.Tier, resource)
		}
		dec, err := authz.NewBroker(rc.e.Root).RequestApproval(ctx, authz.PendingRequest{
			PrincipalType: "app",
			PrincipalID:   rc.m.Name,
			PrincipalName: rc.m.Title(),
			Permission:    finePerm,
			PermTitle:     def.Title,
			Group:         def.Group,
			Tier:          def.Tier,
			Tool:          toolName,
			Resource:      resource,
			Summary:       summary,
		}, authz.DefaultApprovalTimeout)
		if err != nil {
			if errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "超时") {
				audit("timeout")
			} else {
				audit("deny")
			}
			if host != "" {
				return fmt.Errorf("未授予访问网站 %s 的权限：%v", host, err)
			}
			return fmt.Errorf("未授予权限 %s：%v", finePerm, err)
		}
		switch dec.Action {
		case authz.DecisionOnce:
			audit("once")
			return nil
		case authz.DecisionSession:
			if host != "" {
				rc.grantSessionHost(matchingNetworkEntry(rc.m.Network, host))
			} else {
				rc.grantSessionPerm(finePerm)
			}
			audit("session")
			return nil
		case authz.DecisionAlways:
			entry := ""
			if host != "" {
				entry = matchingNetworkEntry(rc.m.Network, host)
				rc.grantSessionHost(entry)
			} else {
				rc.grantSessionPerm(finePerm)
			}
			_ = rc.e.setAppOnePolicy(rc.m.Name, finePerm, authz.PolicyAllow, entry)
			audit("always")
			return nil
		case authz.DecisionTrust24h:
			_, _ = rc.e.SetAppTrust(rc.m.Name, authz.TrustConfig{Mode: authz.Trust24h})
			audit("trusted")
			return nil
		case authz.DecisionTrustAlways:
			_, _ = rc.e.SetAppTrust(rc.m.Name, authz.TrustConfig{Mode: authz.TrustAlways})
			audit("trusted")
			return nil
		case authz.DecisionDenyAlways:
			_ = rc.e.setAppOnePolicy(rc.m.Name, finePerm, authz.PolicyDeny, "")
			audit("deny_always")
			if host != "" {
				return fmt.Errorf("用户始终拒绝访问网站 %s", host)
			}
			return fmt.Errorf("用户始终拒绝权限 %s", finePerm)
		default:
			audit("deny")
			if host != "" {
				return fmt.Errorf("用户拒绝了访问网站 %s 的权限", host)
			}
			return fmt.Errorf("用户拒绝了权限 %s", finePerm)
		}
	}

	msg := fmt.Sprintf("应用“%s”正在请求权限 %s。是否允许？", rc.m.Title(), finePerm)
	if host != "" {
		msg = fmt.Sprintf("应用“%s”正在请求访问网站 %s。是否允许？", rc.m.Title(), host)
	}
	answer, err := rc.e.ask(ctx, rc.run, Question{
		ID:      newID(),
		Title:   "动态权限申请",
		Message: msg,
		Options: []QuestionOption{
			{Value: "allow_once", Label: "仅本次允许", Description: "仅在当前运行内生效，结束后自动收回"},
			{Value: "allow_always", Label: "始终允许", Description: "保存到权限管理，后续运行不再询问"},
			{Value: "deny", Label: "拒绝", Description: "拒绝本次权限请求"},
		},
		AskedAt: time.Now().UTC(),
	}, 2*time.Minute)
	if err != nil {
		audit("deny")
		if host != "" {
			return fmt.Errorf("未授予访问网站 %s 的权限：%v", host, err)
		}
		return fmt.Errorf("未授予权限 %s：%v", finePerm, err)
	}
	switch answer {
	case "allow_once":
		if host != "" {
			rc.grantSessionHost(matchingNetworkEntry(rc.m.Network, host))
		} else {
			rc.grantSessionPerm(finePerm)
		}
		audit("once")
		return nil
	case "allow_always":
		if host != "" {
			entry := matchingNetworkEntry(rc.m.Network, host)
			rc.grantSessionHost(entry)
			_ = rc.e.setAppOnePolicy(rc.m.Name, finePerm, authz.PolicyAllow, entry)
		} else {
			rc.grantSessionPerm(finePerm)
			_ = rc.e.setAppOnePolicy(rc.m.Name, finePerm, authz.PolicyAllow, "")
		}
		audit("always")
		return nil
	default:
		audit("deny")
		if host != "" {
			return fmt.Errorf("用户拒绝了访问网站 %s 的权限", host)
		}
		return fmt.Errorf("用户拒绝了权限 %s", finePerm)
	}
}

func (rc *runCtx) needMethod(ctx context.Context, method, legacyPerm string) error {
	if !rc.m.Has(legacyPerm) {
		return fmt.Errorf("应用没有声明权限 %s", legacyPerm)
	}
	finePerm := callFinePermission(method, legacyPerm)
	return rc.authorizeFine(ctx, finePerm, legacyPerm, method, "", "")
}

func (rc *runCtx) ensureHost(ctx context.Context, host string) error {
	if !hostAllowed(rc.m.Network, host) {
		return fmt.Errorf("应用没有在 network 里声明主机 %s", host)
	}
	return rc.authorizeFine(ctx, "network.fetch", PermNetwork, "http.fetch", host, host)
}

// methodPermission is the permission each call needs; "" needs none.
var methodPermission = map[string]string{
	"instances.list": PermInstancesRead, "instances.select": PermInstancesRead, "instances.get": PermInstancesRead,
	"instances.start": PermInstancesManage, "instances.stop": PermInstancesManage, "instances.ensureRunning": PermInstancesManage,
	"http.fetch": PermNetwork, "ai.chat": PermAI, "ai.providers": PermAI,
	"settings.get": "", "store.get": "", "store.set": "", "store.delete": "", "artifact.save": "",
	// Asking the person who started the run needs no permission: it reaches
	// nobody but them, through the window they are already using.
	"ask":         "",
	"ask.dismiss": "",
}

func (rc *runCtx) dispatch(ctx context.Context, method string, params json.RawMessage) (any, error) {
	perm, known := methodPermission[method]
	if strings.HasPrefix(method, "browser.") {
		perm, known = PermBrowser, true
	}
	if method == "mcp.tools" || method == "mcp.call" {
		if !rc.m.Has(PermMCP) {
			return nil, fmt.Errorf("应用没有声明权限 %s", PermMCP)
		}
		return rc.callMCP(ctx, strings.TrimPrefix(method, "mcp."), params)
	}
	if !known {
		return nil, fmt.Errorf("没有接口 %s", method)
	}
	if perm != "" {
		if err := rc.needMethod(ctx, method, perm); err != nil {
			return nil, err
		}
	}
	switch {
	case strings.HasPrefix(method, "instances."):
		return rc.instances(ctx, strings.TrimPrefix(method, "instances."), params)
	case strings.HasPrefix(method, "browser."):
		return rc.browser(ctx, strings.TrimPrefix(method, "browser."), params)
	case method == "http.fetch":
		return rc.fetch(ctx, params)
	case method == "ai.chat":
		return rc.chat(ctx, params)
	case method == "ai.providers":
		return rc.e.Providers()
	case method == "settings.get":
		in, err := decode[struct {
			ID string `json:"id"`
		}](params)
		if err != nil {
			return nil, err
		}
		for _, s := range rc.m.Contributes.Settings {
			if s.ID == in.ID {
				if s.Type == "secret" {
					return nil, errors.New("密钥设置不会交给脚本；在 http.fetch 的请求头或请求内容里写 {{secret:" + s.ID + "}} 使用它")
				}
				return rc.settings[in.ID], nil
			}
		}
		return nil, fmt.Errorf("应用没有设置“%s”", in.ID)
	case strings.HasPrefix(method, "store."):
		return rc.store(strings.TrimPrefix(method, "store."), params)
	case method == "artifact.save":
		return rc.artifact(params)
	case method == "ask":
		return rc.ask(ctx, params)
	case method == "ask.dismiss":
		return map[string]any{"dismissed": rc.e.dismissQuestion(rc.run.ID)}, nil
	}
	return nil, fmt.Errorf("没有接口 %s", method)
}

// ---- asking the person ----

const (
	askDefaultTimeout = 10 * time.Minute
	askMaxTimeout     = 30 * time.Minute
)

type askInput struct {
	Title    string           `json:"title"`
	Message  string           `json:"message,omitempty"`
	Markdown string           `json:"markdown,omitempty"`
	Options  []QuestionOption `json:"options,omitempty"`
	Fields   []QuestionField  `json:"fields,omitempty"`
	Action   *QuestionAction  `json:"action,omitempty"`
	// Text allows an answer that is not one of the options.
	Text           bool `json:"text,omitempty"`
	TimeoutSeconds int  `json:"timeout_seconds,omitempty"`
}

func sanitizeQuestionAction(in *QuestionAction) (*QuestionAction, error) {
	if in == nil {
		return nil, nil
	}
	clean := &QuestionAction{
		Kind:        strings.TrimSpace(in.Kind),
		InstanceID:  strings.TrimSpace(in.InstanceID),
		BrowserView: in.BrowserView,
		Path:        strings.TrimSpace(in.Path),
		OpenLabel:   strings.TrimSpace(in.OpenLabel),
		CancelLabel: strings.TrimSpace(in.CancelLabel),
	}
	if len([]rune(clean.OpenLabel)) > 40 || len([]rune(clean.CancelLabel)) > 40 {
		return nil, errors.New("操作按钮文案最多 40 个字符")
	}
	switch clean.Kind {
	case "open_instance_workbench":
		if clean.InstanceID == "" || len(clean.InstanceID) > 120 {
			return nil, errors.New("open_instance_workbench 需要有效的 instance_id")
		}
		clean.Path = ""
	case "open_hub_route":
		p := clean.Path
		validPrefix := strings.HasPrefix(p, "/#") || strings.HasPrefix(p, "/api/apps/pages/")
		if !validPrefix || len(p) > 512 || strings.HasPrefix(p, "//") || strings.Contains(p, "..") || strings.ContainsRune(p, '\\') {
			return nil, errors.New("open_hub_route 只允许同源路径")
		}
		for _, ch := range p {
			if ch < 0x20 || ch == 0x7f {
				return nil, errors.New("open_hub_route 路径包含非法控制字符")
			}
		}
		clean.InstanceID = ""
	default:
		return nil, errors.New("不支持的提问跳转动作类型")
	}
	return clean, nil
}

// ask puts a question to the person who started the run and waits for the
// answer. The run ends, or the wait times out, when nobody answers.
func (rc *runCtx) ask(ctx context.Context, params json.RawMessage) (any, error) {
	in, err := decode[askInput](params)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Title) == "" || len([]rune(in.Title)) > 80 {
		return nil, errors.New("问题的 title 不能为空，最多 80 个字符")
	}
	if len([]rune(in.Message)) > 500 {
		return nil, errors.New("问题的 message 最多 500 个字符")
	}
	if len([]rune(in.Markdown)) > 4000 {
		return nil, errors.New("问题的 markdown 最多 4000 个字符")
	}
	if len(in.Fields) > 20 {
		return nil, errors.New("问题表单最多 20 个字段")
	}
	seenFields := map[string]bool{}
	for i := range in.Fields {
		f := &in.Fields[i]
		f.Name = strings.TrimSpace(f.Name)
		f.Label = strings.TrimSpace(f.Label)
		f.Type = strings.TrimSpace(f.Type)
		if f.Name == "" || len(f.Name) > 80 || seenFields[f.Name] {
			return nil, errors.New("表单字段 name 不能为空、重复或超过 80 字符")
		}
		seenFields[f.Name] = true
		if f.Label == "" || len([]rune(f.Label)) > 120 {
			return nil, errors.New("表单字段 label 不能为空或超过 120 字符")
		}
		f.Placeholder = strings.TrimSpace(f.Placeholder)
		if len([]rune(f.Placeholder)) > 200 {
			return nil, errors.New("表单字段 placeholder 最多 200 个字符")
		}
		switch f.Type {
		case "text", "textarea", "checkbox", "file":
		case "select", "radio":
			if len(f.Options) == 0 || len(f.Options) > 50 {
				return nil, errors.New("select/radio 字段必须提供 1 到 50 个选项")
			}
			seenOpts := map[string]bool{}
			for j := range f.Options {
				f.Options[j].Value = strings.TrimSpace(f.Options[j].Value)
				f.Options[j].Label = strings.TrimSpace(f.Options[j].Label)
				if f.Options[j].Value == "" || len(f.Options[j].Value) > 120 || seenOpts[f.Options[j].Value] {
					return nil, errors.New("表单字段选项 value 不能为空、重复或超过 120 字符")
				}
				if f.Options[j].Label == "" || len([]rune(f.Options[j].Label)) > 160 {
					return nil, errors.New("表单字段选项 label 不能为空或超过 160 字符")
				}
				seenOpts[f.Options[j].Value] = true
			}
		default:
			return nil, errors.New("不支持的表单字段类型")
		}
	}
	action, err := sanitizeQuestionAction(in.Action)
	if err != nil {
		return nil, err
	}
	if action != nil && len(in.Options) == 0 {
		openLabel := action.OpenLabel
		if openLabel == "" {
			openLabel = "在新标签页打开"
		}
		cancelLabel := action.CancelLabel
		if cancelLabel == "" {
			cancelLabel = "取消"
		}
		in.Options = []QuestionOption{
			{Value: "opened", Label: openLabel},
			{Value: "canceled", Label: cancelLabel},
		}
	}
	if len(in.Options) > 200 {
		return nil, errors.New("问题最多 200 个选项")
	}
	if len(in.Options) == 0 && !in.Text && len(in.Fields) == 0 {
		return nil, errors.New("问题需要选项、表单字段，或允许填写文字")
	}
	seen := map[string]bool{}
	for _, o := range in.Options {
		switch {
		case strings.TrimSpace(o.Value) == "" || len(o.Value) > 200:
			return nil, errors.New("问题的选项需要 value，最多 200 个字符")
		case strings.TrimSpace(o.Label) == "" || len([]rune(o.Label)) > 120:
			return nil, errors.New("问题的选项需要 label，最多 120 个字符")
		case len([]rune(o.Description)) > 300:
			return nil, errors.New("问题的选项 description 最多 300 个字符")
		case seen[o.Value]:
			return nil, errors.New("问题的选项有重复的 value")
		}
		seen[o.Value] = true
	}
	timeout := askDefaultTimeout
	if in.TimeoutSeconds > 0 {
		timeout = min(time.Duration(in.TimeoutSeconds)*time.Second, askMaxTimeout)
	}
	answer, err := rc.e.ask(ctx, rc.run, Question{
		ID: newID(), Title: in.Title, Message: in.Message, Markdown: in.Markdown, Options: in.Options, Fields: in.Fields, Action: action, Text: in.Text, AskedAt: time.Now().UTC(),
	}, timeout)
	if err != nil {
		return nil, err
	}
	return answer, nil
}

// ---- instances ----

// InstanceView is an instance as scripts see it.
type InstanceView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Proxy     string `json:"proxy,omitempty"`
	ProxyName string `json:"proxy_name,omitempty"`
	State     string `json:"state"`
	Running   bool   `json:"running"`
}

func instanceView(info instances.Info) InstanceView {
	v := InstanceView{ID: info.ID, Name: info.Name, Proxy: info.Proxy, ProxyName: info.ProxyName}
	switch {
	case info.StateError != "":
		v.State = "unknown"
	case info.State.Service && info.State.VM:
		v.State, v.Running = "running", true
	case info.State.Running():
		v.State = "starting"
	default:
		v.State = "stopped"
	}
	return v
}

type instanceFilter struct {
	State string `json:"state,omitempty"`
	Proxy string `json:"proxy,omitempty"`
	Name  string `json:"name,omitempty"`
}

func (f instanceFilter) match(v InstanceView) bool {
	if f.State != "" && f.State != "any" && v.State != f.State {
		return false
	}
	if f.Proxy != "" && f.Proxy != v.Proxy && !strings.EqualFold(f.Proxy, v.ProxyName) {
		return false
	}
	if f.Name != "" && !strings.Contains(strings.ToLower(v.Name), strings.ToLower(f.Name)) {
		return false
	}
	return true
}

func (rc *runCtx) list(ctx context.Context) ([]InstanceView, error) {
	infos, err := rc.e.Instances.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]InstanceView, 0, len(infos))
	for _, info := range infos {
		out = append(out, instanceView(info))
	}
	return out, nil
}

func (rc *runCtx) find(ctx context.Context, selector string) (InstanceView, instances.Instance, error) {
	if strings.TrimSpace(selector) == "" {
		return InstanceView{}, instances.Instance{}, errors.New("需要指定实例")
	}
	inst, err := rc.e.Instances.Resolve(selector)
	if err != nil {
		return InstanceView{}, instances.Instance{}, err
	}
	all, err := rc.list(ctx)
	if err != nil {
		return InstanceView{}, inst, err
	}
	for _, v := range all {
		if v.ID == inst.ID {
			return v, inst, nil
		}
	}
	return InstanceView{ID: inst.ID, Name: inst.Name, State: "unknown"}, inst, nil
}

func (rc *runCtx) instances(ctx context.Context, op string, params json.RawMessage) (any, error) {
	switch op {
	case "list":
		f, err := decode[instanceFilter](params)
		if err != nil {
			return nil, err
		}
		all, err := rc.list(ctx)
		if err != nil {
			return nil, err
		}
		out := []InstanceView{}
		for _, v := range all {
			if f.match(v) {
				out = append(out, v)
			}
		}
		return out, nil
	case "select":
		in, err := decode[struct {
			Selector json.RawMessage `json:"selector"`
			instanceFilter
		}](params)
		if err != nil {
			return nil, err
		}
		all, err := rc.list(ctx)
		if err != nil {
			return nil, err
		}
		var word string
		var names []string
		if json.Unmarshal(in.Selector, &word) != nil {
			if json.Unmarshal(in.Selector, &names) != nil {
				return nil, errors.New(`selector 需要 "running"、"all" 或实例列表`)
			}
		}
		out := []InstanceView{}
		switch {
		case names != nil:
			seen := map[string]bool{}
			for _, n := range names {
				inst, err := rc.e.Instances.Resolve(n)
				if err != nil {
					return nil, fmt.Errorf("%s：%w", n, err)
				}
				for _, v := range all {
					if v.ID == inst.ID && !seen[v.ID] && in.instanceFilter.match(v) {
						seen[v.ID] = true
						out = append(out, v)
					}
				}
			}
		case word == "running" || word == "" || word == "all":
			f := in.instanceFilter
			if word != "all" && f.State == "" {
				f.State = "running"
			}
			for _, v := range all {
				if f.match(v) {
					out = append(out, v)
				}
			}
		default:
			return nil, errors.New(`selector 需要 "running"、"all" 或实例列表`)
		}
		return out, nil
	case "get", "start", "stop", "ensureRunning":
		in, err := decode[struct {
			Instance       string `json:"instance"`
			TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
		}](params)
		if err != nil {
			return nil, err
		}
		v, inst, err := rc.find(ctx, in.Instance)
		if err != nil {
			return nil, err
		}
		if op == "get" || op == "ensureRunning" && v.Running {
			return v, nil
		}
		var out bytes.Buffer
		run := rc.e.Instances.Start
		if op == "stop" {
			run = rc.e.Instances.Stop
		}
		callCtx := ctx
		if in.TimeoutSeconds > 0 {
			var cancel context.CancelFunc
			callCtx, cancel = context.WithTimeout(ctx, time.Duration(in.TimeoutSeconds)*time.Second)
			defer cancel()
		}
		verb := "启动"
		if op == "stop" {
			verb = "停止"
		}
		rc.e.log(rc.run, "info", fmt.Sprintf("%s实例“%s”…", verb, inst.Name))
		var runErr error
		if rc.e.InstanceLifecycle != nil {
			action := "start"
			if op == "stop" {
				action = "stop"
			}
			runErr = rc.e.InstanceLifecycle(callCtx, action, inst.ID)
		} else {
			runErr = run(callCtx, inst.ID, &limited{w: &out, n: 64 << 10}, &limited{w: &out, n: 64 << 10})
		}
		if runErr != nil {
			return nil, fmt.Errorf("%v %s", runErr, tail(out.String(), 600))
		}
		v, _, err = rc.find(ctx, inst.ID)
		return v, err
	}
	return nil, fmt.Errorf("没有接口 instances.%s", op)
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// ---- browser ----

type browserInput struct {
	Instance  string   `json:"instance"`
	Tab       string   `json:"tab,omitempty"`
	URL       string   `json:"url,omitempty"`
	Incognito bool     `json:"incognito,omitempty"`
	X         *float64 `json:"x,omitempty"`
	Y         *float64 `json:"y,omitempty"`
	Text      string   `json:"text,omitempty"`
	Index     *int     `json:"index,omitempty"`
	Exact     bool     `json:"exact,omitempty"`
	Double    bool     `json:"double,omitempty"`
	Key       string   `json:"key,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
	DeltaY    float64  `json:"delta_y,omitempty"`
	Timeout   float64  `json:"timeout,omitempty"`
	Interval  float64  `json:"interval,omitempty"`
}

type snapshot struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Text     string `json:"text"`
	Elements []struct {
		Index int     `json:"index"`
		Tag   string  `json:"tag"`
		Type  string  `json:"type"`
		Label string  `json:"label"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
		Href  string  `json:"href,omitempty"`
	} `json:"elements"`
}

func (rc *runCtx) agent(ctx context.Context, inst instances.Instance, op string, body any) (json.RawMessage, error) {
	var raw json.RawMessage
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		raw = data
	}
	return rc.e.Call(ctx, rc.e.Instances.ConfigPath(inst), op, raw)
}

func (rc *runCtx) snapshot(ctx context.Context, inst instances.Instance, tab string) (snapshot, error) {
	var s snapshot
	data, err := rc.agent(ctx, inst, "browser.automate", map[string]any{"id": tab, "op": "snapshot"})
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(data, &s)
	return s, err
}

func (rc *runCtx) browser(ctx context.Context, op string, params json.RawMessage) (any, error) {
	in, err := decode[browserInput](params)
	if err != nil {
		return nil, err
	}
	v, inst, err := rc.find(ctx, in.Instance)
	if err != nil {
		return nil, err
	}
	if !v.Running {
		return nil, fmt.Errorf("实例“%s”没有运行；可先调用 cage.instances.ensureRunning", inst.Name)
	}
	if err := rc.e.lockInstance(rc.run, inst); err != nil {
		return nil, err
	}
	raw := func(data json.RawMessage, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return json.RawMessage(data), nil
	}
	switch op {
	case "tabs":
		return raw(rc.agent(ctx, inst, "browser.tabs", nil))
	case "open":
		body := map[string]any{"incognito": in.Incognito}
		if in.URL != "" {
			body["url"] = in.URL
		}
		return raw(rc.agent(ctx, inst, "browser.new", body))
	case "navigate":
		if strings.TrimSpace(in.URL) == "" {
			return nil, errors.New("需要 url")
		}
		return raw(rc.agent(ctx, inst, "browser.navigate", map[string]any{"id": in.Tab, "url": in.URL}))
	case "activate", "close", "reload", "back", "forward":
		return raw(rc.agent(ctx, inst, "browser."+op, map[string]any{"id": in.Tab}))
	case "snapshot":
		return rc.snapshot(ctx, inst, in.Tab)
	case "screenshot":
		return raw(rc.agent(ctx, inst, "browser.automate", map[string]any{"id": in.Tab, "op": "screenshot"}))
	case "type":
		return raw(rc.agent(ctx, inst, "browser.automate", map[string]any{"id": in.Tab, "op": "type", "text": in.Text}))
	case "key":
		return raw(rc.agent(ctx, inst, "browser.automate", map[string]any{"id": in.Tab, "op": "key", "key": in.Key, "modifiers": in.Modifiers}))
	case "scroll":
		return raw(rc.agent(ctx, inst, "browser.automate", map[string]any{"id": in.Tab, "op": "scroll", "deltaY": in.DeltaY}))
	case "click":
		x, y, label := 0.0, 0.0, ""
		switch {
		case in.X != nil && in.Y != nil:
			x, y = *in.X, *in.Y
		case in.Text != "" || in.Index != nil:
			s, err := rc.snapshot(ctx, inst, in.Tab)
			if err != nil {
				return nil, err
			}
			found := false
			for pass := 0; pass < 2 && !found; pass++ {
				for _, el := range s.Elements {
					hit := in.Index != nil && el.Index == *in.Index ||
						in.Text != "" && (pass == 0 && strings.TrimSpace(el.Label) == in.Text ||
							pass == 1 && !in.Exact && strings.Contains(el.Label, in.Text))
					if hit {
						x, y, label, found = el.X, el.Y, el.Label, true
						break
					}
				}
			}
			if !found {
				if in.Index != nil {
					return nil, fmt.Errorf("页面上没有第 %d 个可点击元素", *in.Index)
				}
				return nil, fmt.Errorf("页面上找不到可点击的“%s”", in.Text)
			}
		default:
			return nil, errors.New("click 需要 {x, y}、{text} 或 {index}")
		}
		body := map[string]any{"id": in.Tab, "op": "click", "x": x, "y": y}
		if in.Double {
			body["clickCount"] = 2
		}
		if _, err := rc.agent(ctx, inst, "browser.automate", body); err != nil {
			return nil, err
		}
		return map[string]any{"x": x, "y": y, "label": label}, nil
	case "waitFor":
		if in.Text == "" && in.URL == "" {
			return nil, errors.New("waitFor 需要 text 或 url")
		}
		timeout := time.Duration(in.Timeout) * time.Millisecond
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		timeout = min(timeout, 5*time.Minute)
		interval := time.Duration(in.Interval) * time.Millisecond
		if interval < 200*time.Millisecond {
			interval = 700 * time.Millisecond
		}
		deadline := time.Now().Add(timeout)
		var last snapshot
		var lastErr error
		for {
			s, err := rc.snapshot(ctx, inst, in.Tab)
			if err == nil {
				last = s
				ok := (in.URL == "" || strings.Contains(s.URL, in.URL)) && (in.Text == "" || strings.Contains(s.Text, in.Text) || hasLabel(s, in.Text))
				if ok {
					return map[string]any{"url": s.URL, "title": s.Title}, nil
				}
			}
			lastErr = err
			if time.Now().After(deadline) {
				want := in.Text
				if want == "" {
					want = in.URL
				}
				if lastErr != nil {
					return nil, fmt.Errorf("等待“%s”超时：%v", want, lastErr)
				}
				return nil, fmt.Errorf("等待“%s”超时（%s）；当前页面：%s", want, timeout, last.URL)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(interval):
			}
		}
	}
	return nil, fmt.Errorf("没有接口 browser.%s", op)
}

func hasLabel(s snapshot, text string) bool {
	for _, el := range s.Elements {
		if strings.Contains(el.Label, text) {
			return true
		}
	}
	return false
}

// ---- http ----

type fetchInput struct {
	URL            string            `json:"url"`
	Method         string            `json:"method,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           *string           `json:"body,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
}

var secretRef = regexp.MustCompile(`\{\{secret:([a-zA-Z0-9_-]+)\}\}`)

// substituteSecrets replaces every {{secret:id}} in s with the stored secret,
// so a script can send a key it never sees. It reports the first setting that
// has no value.
func (rc *runCtx) substituteSecrets(s string) (string, string) {
	var missing string
	out := secretRef.ReplaceAllStringFunc(s, func(ref string) string {
		id := secretRef.FindStringSubmatch(ref)[1]
		value, ok := rc.secrets[id]
		if !ok || value == "" {
			if missing == "" {
				missing = id
			}
			return ""
		}
		return value
	})
	return out, missing
}

// hostAllowed matches a host against the manifest's network list.
func hostAllowed(list []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, h := range list {
		if h == host || strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:]) {
			return true
		}
	}
	return false
}

// publicOnly refuses connections to this computer, its networks and other
// non-public addresses, so an app cannot reach the Hub or local services.
func publicOnly(_ string, address string, _ syscall.RawConn) error {
	h, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(h)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return fmt.Errorf("不允许访问本机或内网地址 %s", h)
	}
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1]&0xc0 == 64 { // 100.64.0.0/10
		return fmt.Errorf("不允许访问内网地址 %s", h)
	}
	return nil
}

func (e *Engine) httpClient() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	e.clientMu.Lock()
	defer e.clientMu.Unlock()
	if e.httpSafe == nil {
		dialer := &net.Dialer{Timeout: 15 * time.Second, Control: publicOnly}
		e.httpSafe = &http.Client{Transport: &http.Transport{
			Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 15 * time.Second,
			MaxIdleConns: 20, MaxIdleConnsPerHost: 10, IdleConnTimeout: 60 * time.Second,
		}}
	}
	return e.httpSafe
}

func (rc *runCtx) fetch(ctx context.Context, params json.RawMessage) (any, error) {
	in, err := decode[fetchInput](params)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, errors.New("url 需要是 http 或 https 地址")
	}
	if err := rc.ensureHost(ctx, u.Hostname()); err != nil {
		return nil, err
	}
	method := strings.ToUpper(in.Method)
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
	default:
		return nil, errors.New("method 无效")
	}
	var body io.Reader
	if in.Body != nil {
		if len(*in.Body) > 5<<20 {
			return nil, errors.New("请求内容超过 5 MB")
		}
		text, missing := rc.substituteSecrets(*in.Body)
		if missing != "" {
			return nil, fmt.Errorf("密钥设置“%s”没有填写", missing)
		}
		body = strings.NewReader(text)
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 5*time.Minute))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	for k, v := range in.Headers {
		if strings.EqualFold(k, "Host") || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return nil, fmt.Errorf("请求头 %s 无效", k)
		}
		text, missing := rc.substituteSecrets(v)
		if missing != "" {
			return nil, fmt.Errorf("密钥设置“%s”没有填写", missing)
		}
		req.Header.Set(k, text)
	}
	client := *rc.e.httpClient()
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		if r.URL.Scheme != "https" && r.URL.Scheme != "http" {
			return fmt.Errorf("重定向到了不支持的地址 %s", r.URL)
		}
		if err := rc.ensureHost(r.Context(), r.URL.Hostname()); err != nil {
			return fmt.Errorf("重定向：%w", err)
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20+1))
	if err != nil {
		return nil, err
	}
	truncated := len(data) > 5<<20
	if truncated {
		data = data[:5<<20]
	}
	headers := map[string]string{}
	for k, v := range resp.Header {
		headers[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	out := map[string]any{"status": resp.StatusCode, "ok": resp.StatusCode >= 200 && resp.StatusCode < 300, "headers": headers, "url": resp.Request.URL.String(), "truncated": truncated}
	if utf8.Valid(data) {
		out["text"] = string(data)
	} else {
		out["text"] = ""
		out["base64"] = base64.StdEncoding.EncodeToString(data)
	}
	return out, nil
}

// ---- store ----

func (rc *runCtx) store(op string, params json.RawMessage) (any, error) {
	in, err := decode[struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value,omitempty"`
	}](params)
	if err != nil {
		return nil, err
	}
	if in.Key == "" || len(in.Key) > 200 {
		return nil, errors.New("key 需要 1 到 200 个字符")
	}
	rc.e.mu.Lock()
	defer rc.e.mu.Unlock()
	path := rc.e.dir("store", rc.m.Name+".json")
	data := map[string]json.RawMessage{}
	if err := readJSONFile(path, &data); err != nil {
		return nil, err
	}
	switch op {
	case "get":
		if v, ok := data[in.Key]; ok {
			return v, nil
		}
		return nil, nil
	case "set":
		if len(in.Value) == 0 {
			in.Value = json.RawMessage("null")
		}
		data[in.Key] = in.Value
	case "delete":
		delete(data, in.Key)
	default:
		return nil, fmt.Errorf("没有接口 store.%s", op)
	}
	encoded, _ := json.Marshal(data)
	if len(encoded) > 8<<20 {
		return nil, errors.New("应用存储超过 8 MB")
	}
	return nil, writePrivate(path, encoded)
}

// ---- artifacts ----

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

func (rc *runCtx) artifact(params json.RawMessage) (any, error) {
	in, err := decode[struct {
		Name   string `json:"name"`
		Mime   string `json:"mime"`
		Base64 string `json:"base64,omitempty"`
		Text   string `json:"text,omitempty"`
	}](params)
	if err != nil {
		return nil, err
	}
	name := strings.Trim(unsafeName.ReplaceAllString(in.Name, "_"), "._")
	if name == "" || len(name) > 120 || windowsDeviceName(name) {
		return nil, errors.New("文件名无效")
	}
	var data []byte
	if in.Base64 != "" {
		if data, err = base64.StdEncoding.DecodeString(in.Base64); err != nil {
			return nil, errors.New("文件内容无效")
		}
	} else {
		data = []byte(rc.redact(in.Text))
	}
	if len(data) > 10<<20 {
		return nil, errors.New("单个文件超过 10 MB")
	}
	mime := in.Mime
	if mime == "" || len(mime) > 100 || strings.ContainsAny(mime, "\r\n") {
		mime = "application/octet-stream"
	}
	r := rc.run
	rc.e.mu.Lock()
	defer rc.e.mu.Unlock()
	var total int64
	for _, a := range r.Artifacts {
		total += a.Size
		if a.Name == name {
			return nil, fmt.Errorf("文件“%s”已经保存过", name)
		}
	}
	if len(r.Artifacts) >= 200 || total+int64(len(data)) > 200<<20 {
		return nil, errors.New("一次运行最多保存 200 个、共 200 MB 文件")
	}
	if err := os.WriteFile(rc.e.artifactFile(r, name), data, 0o600); err != nil {
		return nil, err
	}
	r.Artifacts = append(r.Artifacts, Artifact{Name: name, Mime: mime, Size: int64(len(data))})
	if err := writeJSONFile(rc.e.dir("runs", r.ID, "run.json"), r); err != nil {
		r.Artifacts = r.Artifacts[:len(r.Artifacts)-1]
		_ = os.Remove(rc.e.artifactFile(r, name))
		return nil, err
	}
	return map[string]any{"name": name, "size": len(data)}, nil
}

// settingsFor reads an app's plain settings and secrets.
func (e *Engine) settingsFor(m Manifest) (map[string]string, map[string]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.loadState()
	if err != nil {
		return nil, nil, err
	}
	secrets, err := e.loadSecrets()
	if err != nil {
		return nil, nil, err
	}
	declared := map[string]string{}
	for _, s := range m.Contributes.Settings {
		declared[s.ID] = s.Type
	}
	plain := map[string]string{}
	if st := s.Apps[m.Name]; st != nil {
		for k, v := range st.Settings {
			if declared[k] == "string" {
				plain[k] = v
			}
		}
	}
	sec := map[string]string{}
	for k, v := range secrets[m.Name] {
		if declared[k] == "secret" {
			sec[k] = v
		}
	}
	return plain, sec, nil
}
