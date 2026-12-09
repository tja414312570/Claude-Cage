// Package authz defines Cage's unified fine-grained permission catalog,
// risk tiers, trust policies, file-backed runtime JIT approval broker, and
// persistent audit log shared across Hub apps and MCP clients.
package authz

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	TierL1 = "L1" // Low: read-only metadata and status
	TierL2 = "L2" // Medium: routine lifecycle, UI/browser automation, AI, app runs
	TierL3 = "L3" // High: sensitive data (mail body, vault secrets), guest exec, mutations
	TierL4 = "L4" // Critical: destructive deletes, app/plugin administration, unrestricted MCP
)

const (
	PolicyAllow = "allow"
	PolicyAsk   = "ask"
	PolicyDeny  = "deny"
)

const (
	TrustNone   = "none"
	Trust24h    = "24h"
	TrustAlways = "always"
)

// TrustConfig records whether a principal (app or MCP client) bypasses normal
// per-permission prompts temporarily (24h) or permanently until revoked.
type TrustConfig struct {
	Mode  string     `json:"mode,omitempty"`
	Until *time.Time `json:"until,omitempty"`
}

// IsTrusted reports whether t grants automatic approval at time now.
func (t TrustConfig) IsTrusted(now time.Time) bool {
	switch t.Mode {
	case TrustAlways:
		return true
	case Trust24h:
		return t.Until != nil && now.Before(*t.Until)
	default:
		return false
	}
}

// NormalizeTrust validates and resolves trust deadlines at time now.
func NormalizeTrust(t TrustConfig, now time.Time) (TrustConfig, error) {
	switch strings.TrimSpace(t.Mode) {
	case "", TrustNone:
		return TrustConfig{}, nil
	case TrustAlways:
		return TrustConfig{Mode: TrustAlways}, nil
	case Trust24h:
		until := now.UTC().Add(24 * time.Hour)
		if t.Until != nil && t.Until.After(now) {
			until = t.Until.UTC()
		}
		return TrustConfig{Mode: Trust24h, Until: &until}, nil
	default:
		return TrustConfig{}, fmt.Errorf("无效的信任模式 %q", t.Mode)
	}
}

// ValidPolicy reports whether policy is one of allow, ask, or deny.
func ValidPolicy(policy string) bool {
	return policy == PolicyAllow || policy == PolicyAsk || policy == PolicyDeny
}

// GroupDef describes one logical domain of permissions shown in the UI.
type GroupDef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// PermDef describes one fine-grained permission and its risk classification.
type PermDef struct {
	ID          string `json:"id"`
	Group       string `json:"group"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Tier        string `json:"tier"`
}

// PresetDef defines a reusable policy template in the permission editor.
type PresetDef struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Policies map[string]string `json:"policies"`
}

// CatalogData is the full permission schema served to the Hub UI.
type CatalogData struct {
	Groups      []GroupDef  `json:"groups"`
	Permissions []PermDef   `json:"permissions"`
	Presets     []PresetDef `json:"presets"`
}

var groups = []GroupDef{
	{ID: "instances", Title: "实例"},
	{ID: "browser_desktop", Title: "浏览器与桌面"},
	{ID: "guest", Title: "虚拟机内部"},
	{ID: "proxy_network", Title: "代理与网络"},
	{ID: "mail", Title: "邮箱"},
	{ID: "vault", Title: "密码保险箱"},
	{ID: "apps_automation", Title: "应用与自动化"},
	{ID: "ai", Title: "AI 能力"},
}

var permissions = []PermDef{
	// 实例
	{ID: "instances.read", Group: "instances", Title: "查看实例", Description: "列出实例、代理绑定与运行状态", Tier: TierL1},
	{ID: "instances.lifecycle", Group: "instances", Title: "启停实例", Description: "启动、停止、重启与打开实例工作台", Tier: TierL2},
	{ID: "instances.write", Group: "instances", Title: "修改实例配置", Description: "新建、克隆、重命名、分组标签与切换代理", Tier: TierL3},
	{ID: "instances.delete", Group: "instances", Title: "删除实例", Description: "删除、批量删除或重建重置实例磁盘", Tier: TierL4},

	// 浏览器与桌面
	{ID: "browser.read", Group: "browser_desktop", Title: "读取浏览器画面", Description: "查看标签页列表、网页 DOM 快照与截图", Tier: TierL1},
	{ID: "browser.control", Group: "browser_desktop", Title: "控制浏览器操作", Description: "在页面内点击、输入文本、按键、滚动与导航", Tier: TierL2},
	{ID: "desktop.view", Group: "browser_desktop", Title: "查看桌面画面", Description: "读取桌面窗口列表与远程桌面截图", Tier: TierL1},
	{ID: "desktop.control", Group: "browser_desktop", Title: "控制桌面与窗口", Description: "发送桌面键鼠输入、调整窗口排列与置顶弹窗", Tier: TierL2},

	// 虚拟机内部
	{ID: "guest.exec", Group: "guest", Title: "虚拟机内执行命令", Description: "在实例虚拟机操作系统中运行命令或内部调用", Tier: TierL3},
	{ID: "guest.terminal", Group: "guest", Title: "交互式终端会话", Description: "创建、读写与关闭实例内的 Shell 终端", Tier: TierL3},
	{ID: "guest.inject", Group: "guest", Title: "注入实例扩展", Description: "将扩展程序或脚本挂载并注入目标实例", Tier: TierL3},

	// 代理与网络
	{ID: "proxy.read", Group: "proxy_network", Title: "查看代理与出口", Description: "查看代理状态、节点列表与出口探测结果", Tier: TierL1},
	{ID: "proxy.write", Group: "proxy_network", Title: "修改代理与节点", Description: "新增或修改代理路由、订阅源与核心启停", Tier: TierL3},
	{ID: "proxy.delete", Group: "proxy_network", Title: "删除代理", Description: "删除代理、批量删代理或移除订阅配置", Tier: TierL4},
	{ID: "network.fetch", Group: "proxy_network", Title: "发起网络请求", Description: "通过 HTTP 访问 manifest 声明的域名白名单", Tier: TierL2},

	// 邮箱
	{ID: "mail.meta", Group: "mail", Title: "检索邮箱摘要", Description: "列出已接入 Gmail 并搜索邮件主题发件人", Tier: TierL1},
	{ID: "mail.read", Group: "mail", Title: "读取邮件正文", Description: "读取邮件完整正文、验证码与附件信息", Tier: TierL3},

	// 密码保险箱
	{ID: "vault.meta", Group: "vault", Title: "查看保险箱目录", Description: "列出保存的账号条目名称（不包含明文密码）", Tier: TierL1},
	{ID: "vault.read", Group: "vault", Title: "读取敏感凭据", Description: "读取保险箱密码或在浏览器内自动填充凭据", Tier: TierL3},
	{ID: "vault.write", Group: "vault", Title: "修改保险箱与账号", Description: "新增、修改或删除密码保险箱与系统凭据", Tier: TierL3},

	// 应用与自动化
	{ID: "apps.read", Group: "apps_automation", Title: "查看应用与菜单", Description: "列出已安装应用、运行记录、菜单数据与 AI 服务", Tier: TierL1},
	{ID: "apps.run", Group: "apps_automation", Title: "运行应用与写菜单", Description: "启动应用动作并插入、修改或删除菜单数据", Tier: TierL2},
	{ID: "automation.manage", Group: "apps_automation", Title: "管理自动化规则", Description: "创建、启用、立即触发或删除定时与事件订阅", Tier: TierL3},
	{ID: "apps.admin", Group: "apps_automation", Title: "应用与系统管理", Description: "安装、卸载、修改其他应用授权及全局高危操作", Tier: TierL4},

	// AI 能力
	{ID: "ai.invoke", Group: "ai", Title: "调用 AI 模型", Description: "向已配置的 AI 服务发送推理或诊断请求", Tier: TierL2},
}

var permIndex = func() map[string]PermDef {
	m := make(map[string]PermDef, len(permissions))
	for _, p := range permissions {
		m[p.ID] = p
	}
	return m
}()

var toolPermissions = map[string]string{
	// 实例
	"instance_list":          "instances.read",
	"instance_window_state":  "instances.read",
	"account_status":         "instances.read",
	"desktop_instance_list":  "instances.read",
	"claude_desktop_status":  "instances.read",
	"mobile_list":            "instances.read",
	"claude_accounts_list":   "instances.read",
	"client_context":         "instances.read",
	"client_hosts":           "instances.read",
	"instance_start":         "instances.lifecycle",
	"instance_stop":          "instances.lifecycle",
	"instance_restart":       "instances.lifecycle",
	"instance_batch_start":   "instances.lifecycle",
	"instance_batch_stop":    "instances.lifecycle",
	"instance_batch_restart": "instances.lifecycle",
	"instance_open":          "instances.lifecycle",
	"instance_create":        "instances.write",
	"instance_batch_create":  "instances.write",
	"instance_set_proxy":     "instances.write",
	"instance_batch_set_proxy": "instances.write",
	"instance_set_tags":      "instances.write",
	"instance_set_group":     "instances.write",
	"instance_rename":        "instances.write",
	"instance_clone":         "instances.write",
	"desktop_instance_create": "instances.write",
	"account_action":         "instances.write",
	"instance_delete":        "instances.delete",
	"instance_batch_delete":  "instances.delete",
	"instance_reinitialize":  "instances.delete",
	"desktop_instance_delete": "instances.delete",
	"mobile_remove":          "instances.delete",
	"host_memory":            "instances.read",

	// 浏览器与桌面
	"browser_tabs":       "browser.read",
	"browser_snapshot":   "browser.read",
	"browser_screenshot": "browser.read",
	"browser_navigate":   "browser.control",
	"browser_open":       "browser.control",
	"browser_activate":   "browser.control",
	"browser_close":      "browser.control",
	"browser_back":       "browser.control",
	"browser_forward":    "browser.control",
	"browser_reload":     "browser.control",
	"browser_click":      "browser.control",
	"browser_type":       "browser.control",
	"browser_key":        "browser.control",
	"browser_scroll":     "browser.control",
	"client_action":      "browser.control",
	"desktop_screenshot": "desktop.view",
	"desktop_input":      "desktop.control",
	"instance_focus":     "desktop.control",
	"instance_topmost":   "desktop.control",
	"instance_arrange":   "desktop.control",
	"instance_close_window": "desktop.control",
	"hub_window_raise":   "desktop.control",
	"desktop_instance_open": "desktop.control",
	"desktop_instance_stop": "desktop.control",
	"desktop_instance_resize": "desktop.control",
	"claude_desktop_action": "desktop.control",
	"claude_desktop_resize": "desktop.control",
	"app_resize":         "desktop.control",

	// 虚拟机内部
	"guest_exec":      "guest.exec",
	"cage_operations": "guest.exec",
	"cage_call":       "guest.exec",
	"native_submit":   "guest.exec",
	"terminal_create": "guest.terminal",
	"terminal_write":  "guest.terminal",
	"terminal_read":   "guest.terminal",
	"terminal_close":  "guest.terminal",

	// 代理与网络
	"proxy_status":        "proxy.read",
	"proxy_nodes":         "proxy.read",
	"proxy_exits":         "proxy.read",
	"proxy_delay":         "proxy.read",
	"proxy_connections":   "proxy.read",
	"proxy_diagnostics":   "proxy.read",
	"proxy_local_configs": "proxy.read",
	"proxy_create":        "proxy.write",
	"proxy_batch_create":  "proxy.write",
	"proxy_set_route":     "proxy.write",
	"proxy_set_node":      "proxy.write",
	"proxy_rename":        "proxy.write",
	"proxy_exit_policy":   "proxy.write",
	"proxy_verify":        "proxy.write",
	"proxy_source_add":    "proxy.write",
	"proxy_source_refresh": "proxy.write",
	"proxy_source_edit":   "proxy.write",
	"proxy_node_edit":     "proxy.write",
	"proxy_import_local":  "proxy.write",
	"proxy_core":          "proxy.write",
	"proxy_delete":        "proxy.delete",
	"proxy_batch_delete":  "proxy.delete",
	"proxy_source_remove": "proxy.delete",

	// 邮箱
	"mail_accounts": "mail.meta",
	"mail_search":   "mail.meta",
	"mail_read":     "mail.read",

	// 密码保险箱
	"vault_list":             "vault.meta",
	"vault_browser":          "vault.read",
	"vault_change":           "vault.write",
	"account_create":         "vault.write",
	"account_unlock":         "vault.write",
	"claude_accounts_change": "vault.write",

	// 应用与自动化
	"hub_app_list":                     "apps.read",
	"hub_extension_list":               "apps.read",
	"hub_automation_list":              "apps.read",
	"app_list":                         "apps.read",
	"hub_app_run_status":               "apps.read",
	"hub_app_runs":                     "apps.read",
	"hub_app_menus":                    "apps.read",
	"hub_app_menu_data":                "apps.read",
	"hub_ai_providers":                 "apps.read",
	"hub_app_run":                      "apps.run",
	"hub_app_cancel":                   "apps.run",
	"hub_app_menu_insert":              "apps.run",
	"hub_app_menu_update":              "apps.run",
	"hub_app_menu_delete":              "apps.run",
	"app_open_window":                  "desktop.control",
	"app_install":                      "apps.admin",
	"app_grant":                        "apps.admin",
	"app_enable":                       "apps.admin",
	"app_remove":                       "apps.admin",
	"hub_automation_save_schedule":     "automation.manage",
	"hub_automation_save_subscription": "automation.manage",
	"hub_automation_delete":            "automation.manage",
	"hub_automation_enable":            "automation.manage",
	"hub_automation_run_now":           "automation.manage",
	"hub_app_install":                  "apps.admin",
	"hub_app_link":                     "apps.admin",
	"hub_app_grant":                    "apps.admin",
	"hub_app_enable":                   "apps.admin",
	"hub_app_remove":                   "apps.admin",
	"mobile_pair":                      "apps.admin",
	"cage_request":                     "apps.admin",
}

// KnownPermission reports whether id is a declared fine-grained permission.
func KnownPermission(id string) bool {
	_, ok := permIndex[id]
	return ok
}

// Lookup returns metadata for id; unknown IDs synthesize a L4 admin fallback.
func Lookup(id string) PermDef {
	if def, ok := permIndex[id]; ok {
		return def
	}
	return PermDef{
		ID:          id,
		Group:       "apps_automation",
		Title:       id,
		Description: "未归类能力",
		Tier:        TierL4,
	}
}

// ToolPermission resolves an MCP tool name to its required fine-grained permission.
func ToolPermission(toolName string) string {
	if p, ok := toolPermissions[toolName]; ok {
		return p
	}
	return "apps.admin"
}

// LegacyMCPScopePermissions maps legacy MCP scope names onto fine-grained permissions.
var LegacyMCPScopePermissions = map[string][]string{
	"read": {"instances.read", "proxy.read"},
	"operate": {
		"instances.lifecycle", "instances.write",
	},
	"desktop": {
		"browser.read", "browser.control", "desktop.view", "desktop.control",
	},
	"guest": {"guest.exec", "guest.terminal"},
	"mail":  {"mail.meta", "mail.read"},
	"vault": {"vault.meta", "vault.read", "vault.write"},
}

// LegacyAppPermissionToFine maps legacy app.json permission names to fine-grained permission IDs.
func LegacyAppPermissionToFine(appPerm string) []string {
	switch appPerm {
	case "instances.read":
		return []string{"instances.read"}
	case "instances.manage":
		return []string{"instances.lifecycle", "instances.write"}
	case "browser.control":
		return []string{"browser.read", "browser.control"}
	case "network":
		return []string{"network.fetch"}
	case "ai":
		return []string{"ai.invoke"}
	case "ui.window", "ui.topmost":
		return []string{"desktop.control"}
	case "instance.inject":
		return []string{"guest.inject"}
	case "mcp":
		return []string{
			"instances.read", "instances.lifecycle", "instances.write", "instances.delete",
			"browser.read", "browser.control", "desktop.view", "desktop.control",
			"guest.exec", "guest.terminal",
			"proxy.read", "proxy.write", "proxy.delete",
			"mail.meta", "mail.read",
			"vault.meta", "vault.read", "vault.write",
			"apps.read", "apps.run", "automation.manage", "apps.admin",
		}
	default:
		if KnownPermission(appPerm) {
			return []string{appPerm}
		}
		return nil
	}
}

// ExpandLegacyMCPScopes expands legacy scopes into a complete permission map.
// Legacy clients only authorized scopes explicitly listed; unlisted tools are denied.
func ExpandLegacyMCPScopes(scopes []string) map[string]string {
	out := make(map[string]string, len(permissions))
	admin := slices.Contains(scopes, "admin")
	for _, p := range permissions {
		if admin {
			out[p.ID] = PolicyAllow
		} else {
			out[p.ID] = PolicyDeny
		}
	}
	if admin {
		return out
	}
	for _, scope := range scopes {
		for _, perm := range LegacyMCPScopePermissions[scope] {
			out[perm] = PolicyAllow
		}
	}
	return out
}

// ValidatePolicies checks that a permission map only contains known IDs and allow/ask/deny values.
func ValidatePolicies(policies map[string]string) error {
	for perm, policy := range policies {
		if !KnownPermission(perm) {
			return fmt.Errorf("未知权限项 %q", perm)
		}
		if !ValidPolicy(policy) {
			return fmt.Errorf("权限 %q 的策略 %q 无效", perm, policy)
		}
	}
	return nil
}

// ValidatePolicyMapWithExtraAllowed validates policies where keys can be either known
// fine-grained permissions or explicit extra IDs (for legacy app.json permission keys).
func ValidatePolicyMap(policies map[string]string, allowedKeys []string) error {
	allowed := make(map[string]bool, len(allowedKeys))
	for _, k := range allowedKeys {
		allowed[k] = true
	}
	for perm, policy := range policies {
		if len(allowed) > 0 && !allowed[perm] {
			return fmt.Errorf("包含未声明的权限 %q", perm)
		}
		if len(allowed) == 0 && !KnownPermission(perm) {
			return fmt.Errorf("未知权限项 %q", perm)
		}
		if !ValidPolicy(policy) {
			return fmt.Errorf("权限 %q 的策略 %q 无效", perm, policy)
		}
	}
	return nil
}

// DefaultMCPPolicies builds a balanced starting policy map for newly issued MCP clients:
// L1 read permissions allowed, L2/L3/L4 set to ask unless specified.
func DefaultMCPPolicies() map[string]string {
	out := make(map[string]string, len(permissions))
	for _, p := range permissions {
		if p.Tier == TierL1 {
			out[p.ID] = PolicyAllow
		} else {
			out[p.ID] = PolicyAsk
		}
	}
	return out
}

// Catalog returns the full grouped permissions schema and recommended presets.
func Catalog() CatalogData {
	readonly := make(map[string]string, len(permissions))
	browserAuto := make(map[string]string, len(permissions))
	operator := make(map[string]string, len(permissions))
	askAll := make(map[string]string, len(permissions))

	for _, p := range permissions {
		askAll[p.ID] = PolicyAsk
		if p.Tier == TierL1 {
			readonly[p.ID] = PolicyAllow
		} else {
			readonly[p.ID] = PolicyDeny
		}
		switch p.Tier {
		case TierL1, TierL2:
			operator[p.ID] = PolicyAllow
		default:
			operator[p.ID] = PolicyAsk
		}
		switch {
		case p.Tier == TierL1:
			browserAuto[p.ID] = PolicyAllow
		case p.ID == "instances.lifecycle" || p.ID == "browser.control" || p.ID == "desktop.control" || p.ID == "apps.run" || p.ID == "ai.invoke" || p.ID == "network.fetch":
			browserAuto[p.ID] = PolicyAllow
		case p.Tier == TierL4:
			browserAuto[p.ID] = PolicyDeny
		default:
			browserAuto[p.ID] = PolicyAsk
		}
	}

	gCopy := make([]GroupDef, len(groups))
	copy(gCopy, groups)
	pCopy := make([]PermDef, len(permissions))
	copy(pCopy, permissions)

	return CatalogData{
		Groups:      gCopy,
		Permissions: pCopy,
		Presets: []PresetDef{
			{ID: "readonly", Title: "只读观察", Policies: readonly},
			{ID: "browser_auto", Title: "浏览器自动化", Policies: browserAuto},
			{ID: "operator", Title: "常规操作员", Policies: operator},
			{ID: "ask_all", Title: "全部按需询问", Policies: askAll},
		},
	}
}

// Action constants for runtime approval decisions.
const (
	DecisionOnce        = "once"
	DecisionSession     = "session"
	DecisionAlways      = "always"
	DecisionDeny        = "deny"
	DecisionDenyAlways  = "deny_always"
	DecisionTrust24h    = "trust_24h"
	DecisionTrustAlways = "trust_always"
)

// ValidDecision reports whether action is accepted from the Hub approval modal.
func ValidDecision(action string) bool {
	switch action {
	case DecisionOnce, DecisionSession, DecisionAlways, DecisionDeny, DecisionDenyAlways, DecisionTrust24h, DecisionTrustAlways:
		return true
	default:
		return false
	}
}

// ValidateAuditFilter validates filter options.
func ErrInvalidDecision(action string) error {
	if ValidDecision(action) {
		return nil
	}
	return errors.New("审批动作无效")
}
