// Package apps runs Hub applications: scripts written in JavaScript or
// TypeScript that drive Cage through a fixed set of capabilities (instances,
// their browsers, HTTP and AI models). An app is a folder with app.json and
// its scripts. Each run is a separate runner process that only reaches Cage
// through calls the Hub checks against the app's granted permissions.
package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/authz"
)

// ManifestFile is the app's manifest in the app folder.
const ManifestFile = "app.json"

// Permissions an app may declare. Anything that reaches outside the run's own
// logs, artifacts and store needs one of them.
const (
	PermInstancesRead   = "instances.read"
	PermInstancesManage = "instances.manage"
	PermBrowser         = "browser.control"
	PermNetwork         = "network"
	PermAI              = "ai"
	PermUIWindow        = "ui.window"
	PermUITopmost       = "ui.topmost"
	PermInstanceInject  = "instance.inject"
	// PermMCP drives Cage through its MCP server, exactly as an external AI
	// tool would: every MCP tool, including sensitive and destructive ones.
	PermMCP = "mcp"
)

var knownPermissions = map[string]bool{
	PermInstancesRead: true, PermInstancesManage: true, PermBrowser: true, PermNetwork: true, PermAI: true,
	PermUIWindow: true, PermUITopmost: true, PermInstanceInject: true, PermMCP: true,
}

var (
	appName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	localID   = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,39}$`)
	version   = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	hostEntry = regexp.MustCompile(`^(\*\.)?([a-z0-9-]+\.)+[a-z]{2,}$`)
)

// Manifest is app.json.
type Manifest struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName,omitempty"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Author      string   `json:"author,omitempty"`
	Readme      string   `json:"readme,omitempty"`
	Icon        string   `json:"icon,omitempty"`
	WindowIcon  string   `json:"windowIcon,omitempty"`
	Permissions []string `json:"permissions"`
	// Network lists the hosts http.fetch may reach, such as api.example.com
	// or *.example.com. It needs the network permission.
	Network     []string   `json:"network,omitempty"`
	Entries     *Entries   `json:"entries,omitempty"`
	Contributes Contribute `json:"contributes"`
}

// Entries declares an app's explicit user-facing entry points, independent of
// runtime permissions, triggers, or instance contributions.
type Entries struct {
	Launch   *EntrySpec `json:"launch,omitempty"`
	Settings *EntrySpec `json:"settings,omitempty"`
}

// EntrySpec points to an action or an app-owned HTML page.
type EntrySpec struct {
	Action  string `json:"action,omitempty"`
	Page    string `json:"page,omitempty"`
	Title   string `json:"title,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Topmost bool   `json:"topmost,omitempty"`
}

// StatusBarItem registers an entry in the Hub bottom status bar.
type StatusBarItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Icon   string `json:"icon,omitempty"`
	Action string `json:"action,omitempty"`
	Page   string `json:"page,omitempty"`
}

// DeclaredSchedule declares a recurring background task shipped by an app.
type DeclaredSchedule struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Action       string `json:"action"`
	EveryMinutes int    `json:"every_minutes,omitempty"`
	At           string `json:"at,omitempty"`
}

// DeclaredEvent declares a Hub/instance event subscription shipped by an app.
type DeclaredEvent struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Event           string `json:"event"`
	Action          string `json:"action"`
	CooldownSeconds int    `json:"cooldown_seconds,omitempty"`
}

// TriggersSpec declares background schedules and event subscriptions.
type TriggersSpec struct {
	Schedules []DeclaredSchedule `json:"schedules,omitempty"`
	Events    []DeclaredEvent    `json:"events,omitempty"`
}

// InstanceContribute declares extensions injected by the Hub into scoped instances.
type InstanceContribute struct {
	DefaultScope string            `json:"defaultScope,omitempty"`
	MCPServers   []json.RawMessage `json:"mcpServers,omitempty"`
	Views        []json.RawMessage `json:"views,omitempty"`
	DesktopApps  []json.RawMessage `json:"desktopApps,omitempty"`
	URIHandlers  []json.RawMessage `json:"uriHandlers,omitempty"`
}

// Contribute is what the app adds to the Hub and scoped instances.
type Contribute struct {
	Actions   []Action            `json:"actions,omitempty"`
	Settings  []Setting           `json:"settings,omitempty"`
	Menus     []Menu              `json:"menus,omitempty"`
	StatusBar []StatusBarItem     `json:"statusBar,omitempty"`
	Triggers  *TriggersSpec       `json:"triggers,omitempty"`
	Instance  *InstanceContribute `json:"instance,omitempty"`
}

// Action is one runnable entry point.
type Action struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Script      string  `json:"script"`
	Inputs      []Input `json:"inputs,omitempty"`
	// TimeoutSeconds ends the run; default 30 minutes, at most 24 hours.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// Window opens the action in its own small window: the run form and
	// the live run, independent of the main global management window.
	Window *WindowSpec `json:"window,omitempty"`
}

// WindowSpec is the size of an action's own window, in logical pixels.
type WindowSpec struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	// Topmost keeps the window above other windows.
	Topmost bool `json:"topmost,omitempty"`
}

// Input is one field of the form the Hub shows before a run.
type Input struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Choices     []string `json:"choices,omitempty"`
	// Secret keeps the value out of the run record and out of the logs: the
	// runner still receives it, but nothing written to disk keeps it.
	Secret bool `json:"secret,omitempty"`
}

// Setting is a value the user fills in once per app, such as an API token.
// A secret setting is never shown again and never handed to the script: the
// Hub substitutes it into request headers (see http.fetch).
type Setting struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
}

const (
	defaultTimeout = 30 * 60
	maxTimeout     = 24 * 60 * 60
)

// Timeout is the action's run limit in seconds.
func (a Action) Timeout() int {
	if a.TimeoutSeconds <= 0 {
		return defaultTimeout
	}
	return a.TimeoutSeconds
}

// Title is the name shown for the app.
func (m Manifest) Title() string {
	if m.DisplayName != "" {
		return m.DisplayName
	}
	return m.Name
}

// Action finds an action by id; an empty id means the only action.
func (m Manifest) Action(id string) (Action, error) {
	if id == "" && len(m.Contributes.Actions) == 1 {
		return m.Contributes.Actions[0], nil
	}
	for _, a := range m.Contributes.Actions {
		if a.ID == id {
			return a, nil
		}
	}
	return Action{}, fmt.Errorf("应用没有操作“%s”", id)
}

// Has reports whether the app declares permission p (supporting both legacy
// app permission names and their fine-grained authz equivalents).
func (m Manifest) Has(p string) bool {
	for _, have := range m.Permissions {
		if have == p {
			return true
		}
		if have == "network.fetch" && p == PermNetwork {
			return true
		}
		if have == "ai.invoke" && p == PermAI {
			return true
		}
		if (have == "instances.lifecycle" || have == "instances.write") && p == PermInstancesManage {
			return true
		}
		if have == "browser.read" && p == PermBrowser {
			return true
		}
		if have == "desktop.control" && (p == PermUIWindow || p == PermUITopmost) {
			return true
		}
		if have == "guest.inject" && p == PermInstanceInject {
			return true
		}
	}
	return false
}

// ParseManifest reads and checks app.json. Unknown fields are refused so a
// typo does not silently drop a permission or a limit.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("app.json 格式无效：%v", err)
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return m, errors.New("app.json 只能包含一个 JSON 对象")
	}
	return m, m.validate()
}

// LoadManifest reads dir/app.json.
func LoadManifest(dir string) (Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return Manifest{}, fmt.Errorf("找不到 app.json：%v", err)
	}
	if len(data) > 256<<10 {
		return Manifest{}, errors.New("app.json 超过 256 KB")
	}
	return ParseManifest(data)
}

func (m Manifest) validate() error {
	switch {
	case !appName.MatchString(m.Name):
		return errors.New("name 只能用小写字母、数字和连字符，最多 40 个字符")
	case windowsDeviceName(m.Name):
		return errors.New("name 不能使用 Windows 保留名称")
	case len([]rune(m.DisplayName)) > 80:
		return errors.New("displayName 最多 80 个字符")
	case !version.MatchString(m.Version):
		return errors.New("version 要写成 1.2.3 的形式")
	case strings.TrimSpace(m.Description) == "" || len([]rune(m.Description)) > 500:
		return errors.New("description 不能为空，最多 500 个字符")
	case len([]rune(m.Author)) > 80:
		return errors.New("author 最多 80 个字符")
	case m.Readme != "":
		if err := validateReadmePath(m.Readme); err != nil {
			return err
		}
	case m.Permissions == nil:
		return errors.New("permissions 必须写明，没有就写空列表")
	}
	if m.Permissions == nil {
		return errors.New("permissions 必须写明，没有就写空列表")
	}
	if m.Icon != "" {
		if err := validateIconPath(m.Icon); err != nil {
			return fmt.Errorf("icon：%w", err)
		}
	}
	if m.WindowIcon != "" {
		if err := validateIconPath(m.WindowIcon); err != nil {
			return fmt.Errorf("windowIcon：%w", err)
		}
	}
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		if !knownPermissions[p] && !authz.KnownPermission(p) {
			return fmt.Errorf("未知权限“%s”", p)
		}
		if seen[p] {
			return fmt.Errorf("权限“%s”重复", p)
		}
		seen[p] = true
	}
	if len(m.Network) > 0 && !m.Has(PermNetwork) {
		return errors.New("声明 network 主机需要 network 权限")
	}
	if len(m.Network) > 50 {
		return errors.New("network 最多 50 个主机")
	}
	hosts := map[string]bool{}
	for _, h := range m.Network {
		if !hostEntry.MatchString(h) {
			return fmt.Errorf("network 主机“%s”无效，应写成 api.example.com 或 *.example.com", h)
		}
		if hosts[h] {
			return fmt.Errorf("network 主机“%s”重复", h)
		}
		hosts[h] = true
	}
	hasPageEntry := m.Entries != nil && ((m.Entries.Launch != nil && m.Entries.Launch.Page != "") || (m.Entries.Settings != nil && m.Entries.Settings.Page != ""))
	if len(m.Contributes.Actions) == 0 && m.Contributes.Instance == nil && !hasPageEntry || len(m.Contributes.Actions) > 20 {
		return errors.New("contributes.actions 需要 1 到 20 个操作")
	}
	ids := map[string]bool{}
	for _, a := range m.Contributes.Actions {
		if err := a.validate(); err != nil {
			return fmt.Errorf("操作“%s”：%w", a.ID, err)
		}
		if ids[a.ID] {
			return fmt.Errorf("操作“%s”重复", a.ID)
		}
		ids[a.ID] = true
	}
	if m.Entries != nil {
		if m.Entries.Launch != nil {
			if err := m.Entries.Launch.validate(ids); err != nil {
				return fmt.Errorf("entries.launch：%w", err)
			}
		}
		if m.Entries.Settings != nil {
			if err := m.Entries.Settings.validate(ids); err != nil {
				return fmt.Errorf("entries.settings：%w", err)
			}
		}
	}
	if err := validateStatusBar(m.Contributes.StatusBar, ids); err != nil {
		return err
	}
	if err := validateTriggers(m.Contributes.Triggers, ids); err != nil {
		return err
	}
	if inst := m.Contributes.Instance; inst != nil {
		switch inst.DefaultScope {
		case "", "all", "none":
		default:
			return errors.New("contributes.instance.defaultScope 只能是 all 或 none")
		}
	}
	if err := m.Contributes.validateMenus(); err != nil {
		return err
	}
	if len(m.Contributes.Settings) > 20 {
		return errors.New("contributes.settings 最多 20 项")
	}
	ids = map[string]bool{}
	for _, s := range m.Contributes.Settings {
		switch {
		case !localID.MatchString(s.ID):
			return fmt.Errorf("设置“%s”的 id 无效", s.ID)
		case ids[s.ID]:
			return fmt.Errorf("设置“%s”重复", s.ID)
		case strings.TrimSpace(s.Title) == "" || len([]rune(s.Title)) > 80:
			return fmt.Errorf("设置“%s”需要 title，最多 80 个字符", s.ID)
		case len([]rune(s.Description)) > 500:
			return fmt.Errorf("设置“%s”的 description 最多 500 个字符", s.ID)
		case s.Type != "string" && s.Type != "secret":
			return fmt.Errorf("设置“%s”的 type 只能是 string 或 secret", s.ID)
		}
		ids[s.ID] = true
	}
	return nil
}

func validateReadmePath(p string) error {
	if err := checkRelative(p); err != nil {
		return fmt.Errorf("readme %w", err)
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return nil
	default:
		return errors.New("readme 必须是 .md 或 .markdown 文件")
	}
}

func validateHTMLPage(p string) error {
	if err := checkRelative(p); err != nil {
		return fmt.Errorf("page %w", err)
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".htm":
		return nil
	default:
		return errors.New("page 必须是 .html 或 .htm 文件")
	}
}

func (e EntrySpec) validate(actions map[string]bool) error {
	if (e.Action == "" && e.Page == "") || (e.Action != "" && e.Page != "") {
		return errors.New("需要指定 action 或 page 中的一项")
	}
	if e.Action != "" && !actions[e.Action] {
		return fmt.Errorf("action“%s”不是应用的操作", e.Action)
	}
	if e.Page != "" {
		if err := validateHTMLPage(e.Page); err != nil {
			return err
		}
	}
	if len([]rune(e.Title)) > 80 {
		return errors.New("title 最多 80 个字符")
	}
	if e.Width != 0 && (e.Width < 320 || e.Width > 1600) || e.Height != 0 && (e.Height < 240 || e.Height > 1200) {
		return errors.New("窗口尺寸需在 320..1600 x 240..1200 之间")
	}
	return nil
}

func validateStatusBar(items []StatusBarItem, actions map[string]bool) error {
	if len(items) > 5 {
		return errors.New("contributes.statusBar 最多 5 项")
	}
	seen := map[string]bool{}
	for _, item := range items {
		switch {
		case !localID.MatchString(item.ID) || seen[item.ID]:
			return fmt.Errorf("statusBar“%s”的 id 无效或重复", item.ID)
		case strings.TrimSpace(item.Title) == "" || len([]rune(item.Title)) > 40:
			return fmt.Errorf("statusBar“%s”需要 title，最多 40 个字符", item.ID)
		case item.Action == "" && item.Page == "":
			return fmt.Errorf("statusBar“%s”需要 action 或 page", item.ID)
		case item.Action != "" && !actions[item.Action]:
			return fmt.Errorf("statusBar“%s”的 action“%s”不是应用的操作", item.ID, item.Action)
		}
		if item.Page != "" {
			if err := validateHTMLPage(item.Page); err != nil {
				return fmt.Errorf("statusBar“%s”：%w", item.ID, err)
			}
		}
		seen[item.ID] = true
	}
	return nil
}

func validateTriggers(t *TriggersSpec, actions map[string]bool) error {
	if t == nil {
		return nil
	}
	if len(t.Schedules) > 20 || len(t.Events) > 20 {
		return errors.New("contributes.triggers 最多 20 项")
	}
	seen := map[string]bool{}
	for _, s := range t.Schedules {
		switch {
		case !localID.MatchString(s.ID) || seen[s.ID]:
			return fmt.Errorf("定时任务“%s”的 id 无效或重复", s.ID)
		case strings.TrimSpace(s.Title) == "" || len([]rune(s.Title)) > 80:
			return fmt.Errorf("定时任务“%s”需要 title", s.ID)
		case !actions[s.Action]:
			return fmt.Errorf("定时任务“%s”的 action“%s”不是应用的操作", s.ID, s.Action)
		case s.EveryMinutes <= 0 && strings.TrimSpace(s.At) == "":
			return fmt.Errorf("定时任务“%s”需要 every_minutes 或 at", s.ID)
		}
		seen[s.ID] = true
	}
	seenEv := map[string]bool{}
	for _, ev := range t.Events {
		switch {
		case !localID.MatchString(ev.ID) || seenEv[ev.ID]:
			return fmt.Errorf("事件触发“%s”的 id 无效或重复", ev.ID)
		case strings.TrimSpace(ev.Title) == "" || len([]rune(ev.Title)) > 80:
			return fmt.Errorf("事件触发“%s”需要 title", ev.ID)
		case strings.TrimSpace(ev.Event) == "":
			return fmt.Errorf("事件触发“%s”需要 event", ev.ID)
		case !actions[ev.Action]:
			return fmt.Errorf("事件触发“%s”的 action“%s”不是应用的操作", ev.ID, ev.Action)
		}
		seenEv[ev.ID] = true
	}
	return nil
}

// ReferencedPages lists every static HTML entry page declared in the manifest.
func (m Manifest) ReferencedPages() []string {
	var pages []string
	if m.Entries != nil {
		if m.Entries.Launch != nil && m.Entries.Launch.Page != "" {
			pages = append(pages, m.Entries.Launch.Page)
		}
		if m.Entries.Settings != nil && m.Entries.Settings.Page != "" {
			pages = append(pages, m.Entries.Settings.Page)
		}
	}
	for _, item := range m.Contributes.StatusBar {
		if item.Page != "" {
			pages = append(pages, item.Page)
		}
	}
	return pages
}

func (a Action) validate() error {
	if a.Window != nil && (a.Window.Width < 320 || a.Window.Width > 1600 || a.Window.Height < 240 || a.Window.Height > 1200) {
		return errors.New("window 的宽需在 320 到 1600 之间，高需在 240 到 1200 之间")
	}
	switch {
	case !localID.MatchString(a.ID):
		return errors.New("id 无效")
	case strings.TrimSpace(a.Title) == "" || len([]rune(a.Title)) > 80:
		return errors.New("需要 title，最多 80 个字符")
	case len([]rune(a.Description)) > 500:
		return errors.New("description 最多 500 个字符")
	case a.TimeoutSeconds < 0 || a.TimeoutSeconds > maxTimeout:
		return fmt.Errorf("timeout_seconds 需在 1 到 %d 之间", maxTimeout)
	}
	if err := checkRelative(a.Script); err != nil {
		return fmt.Errorf("script %w", err)
	}
	switch path.Ext(a.Script) {
	case ".js", ".mjs", ".ts", ".mts":
	default:
		return errors.New("script 必须是 .js、.mjs、.ts 或 .mts 文件")
	}
	if len(a.Inputs) > 30 {
		return errors.New("inputs 最多 30 项")
	}
	return validateInputs(a.Inputs)
}

// validateInputs checks the fields of a form the Hub shows before a run.
func validateInputs(inputs []Input) error {
	ids := map[string]bool{}
	for _, in := range inputs {
		if !localID.MatchString(in.ID) || ids[in.ID] {
			return fmt.Errorf("输入“%s”的 id 无效或重复", in.ID)
		}
		ids[in.ID] = true
		if strings.TrimSpace(in.Title) == "" || len([]rune(in.Title)) > 80 {
			return fmt.Errorf("输入“%s”需要 title，最多 80 个字符", in.ID)
		}
		if len([]rune(in.Description)) > 500 {
			return fmt.Errorf("输入“%s”的 description 最多 500 个字符", in.ID)
		}
		switch in.Type {
		case "string", "text", "number", "integer", "boolean", "instances":
		case "choice":
			if len(in.Choices) == 0 || len(in.Choices) > 50 {
				return fmt.Errorf("输入“%s”需要 1 到 50 个 choices", in.ID)
			}
		default:
			return fmt.Errorf("输入“%s”的 type 无效", in.ID)
		}
		if in.Secret && in.Type != "string" {
			return fmt.Errorf("输入“%s”的 secret 只能用于 string 类型", in.ID)
		}
		if in.Minimum != nil && in.Maximum != nil && *in.Minimum > *in.Maximum {
			return fmt.Errorf("输入“%s”的 minimum 不能大于 maximum", in.ID)
		}
		choices := map[string]bool{}
		for _, choice := range in.Choices {
			if choices[choice] {
				return fmt.Errorf("输入“%s”的 choices 有重复值", in.ID)
			}
			choices[choice] = true
		}
		if in.Default != nil {
			if _, err := in.coerce(in.Default); err != nil {
				return fmt.Errorf("输入“%s”的 default：%w", in.ID, err)
			}
		}
	}
	return nil
}

// checkRelative accepts a clean relative path inside the app folder.
func validateIconPath(p string) error {
	if err := checkRelative(p); err != nil {
		return err
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".ico", ".svg", ".webp", ".jpg", ".jpeg":
		return nil
	default:
		return fmt.Errorf("“%s”必须是 png/ico/svg/webp/jpg 图片文件", p)
	}
}

func checkRelative(p string) error {
	platformPath := filepath.FromSlash(p)
	drivePath := len(p) >= 2 && p[1] == ':' &&
		(p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z')
	if p == "" || p == "." || strings.ContainsAny(p, "\\\x00<>:\"|?*") || path.IsAbs(p) ||
		filepath.IsAbs(platformPath) || filepath.VolumeName(platformPath) != "" || drivePath ||
		path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("“%s”必须是应用目录内的相对路径", p)
	}
	for _, segment := range strings.Split(p, "/") {
		if strings.HasSuffix(segment, " ") || strings.HasSuffix(segment, ".") || windowsDeviceName(segment) {
			return fmt.Errorf("“%s”包含 Windows 不允许的文件名", p)
		}
	}
	return nil
}

func windowsDeviceName(segment string) bool {
	base, _, _ := strings.Cut(segment, ".")
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.EqualFold(base[:3], "COM") || strings.EqualFold(base[:3], "LPT")) {
		return base[3] >= '1' && base[3] <= '9'
	}
	return false
}

// Inputs checks submitted values against the action's inputs and fills in
// defaults. Unknown keys are refused.
func (a Action) ResolveInputs(given map[string]any) (map[string]any, error) {
	out := map[string]any{}
	known := map[string]bool{}
	for _, in := range a.Inputs {
		known[in.ID] = true
		v, ok := given[in.ID]
		if !ok || v == nil || v == "" {
			if in.Default != nil {
				v = in.Default
			} else if in.Required {
				return nil, fmt.Errorf("请填写“%s”", in.Title)
			} else {
				continue
			}
		}
		c, err := in.coerce(v)
		if err != nil {
			return nil, fmt.Errorf("“%s”%w", in.Title, err)
		}
		out[in.ID] = c
	}
	for k := range given {
		if !known[k] {
			return nil, fmt.Errorf("未知输入“%s”", k)
		}
	}
	return out, nil
}

func (in Input) coerce(v any) (any, error) {
	switch in.Type {
	case "string", "text":
		s, ok := v.(string)
		if !ok || len(s) > 64<<10 {
			return nil, errors.New("需要不超过 64 KB 的文字")
		}
		return s, nil
	case "choice":
		s, _ := v.(string)
		for _, c := range in.Choices {
			if c == s {
				return s, nil
			}
		}
		return nil, errors.New("不是可选的值")
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("需要是或否")
		}
		return b, nil
	case "number", "integer":
		var f float64
		switch n := v.(type) {
		case float64:
			f = n
		case int:
			f = float64(n)
		case json.Number:
			var err error
			if f, err = n.Float64(); err != nil {
				return nil, errors.New("需要数字")
			}
		default:
			return nil, errors.New("需要数字")
		}
		if in.Type == "integer" && f != float64(int64(f)) {
			return nil, errors.New("需要整数")
		}
		if in.Minimum != nil && f < *in.Minimum || in.Maximum != nil && f > *in.Maximum {
			return nil, errors.New("超出允许的范围")
		}
		return f, nil
	case "instances":
		switch s := v.(type) {
		case string:
			if s == "running" || s == "all" {
				return s, nil
			}
		case []any:
			if len(s) > 500 {
				return nil, errors.New("最多选 500 个实例")
			}
			list := make([]string, 0, len(s))
			for _, item := range s {
				id, ok := item.(string)
				if !ok || id == "" || len(id) > 80 {
					return nil, errors.New("实例列表无效")
				}
				list = append(list, id)
			}
			return list, nil
		case []string:
			return s, nil
		}
		return nil, errors.New(`需要 "running"、"all" 或实例列表`)
	}
	return nil, errors.New("类型无效")
}
