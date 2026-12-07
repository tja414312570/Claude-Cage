package apps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// An app adds a menu to the Hub in its manifest (contributes.menus). The Hub
// lists the menus of enabled apps only, so enabling an app registers its menus
// and disabling or removing it unregisters them. A linked app (hot reload)
// changes its menus by editing app.json: the Hub rereads the manifests every
// few seconds. A menu opens a read-only view of data the app keeps in its own
// store; the app's code never runs inside the Hub window.

// MenuIcons are the icons a menu may ask for; the Hub draws them itself.
var MenuIcons = map[string]bool{"users": true, "key": true, "database": true, "table": true, "mail": true, "shield": true}

var (
	storeKeyName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,200}$`)
	fieldName    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,59}$`)
)

const (
	maxMenus         = 5
	maxMenuColumns   = 50
	maxMenuActions   = 5
	maxFilterOptions = 30
	maxRefreshAge    = 24 * 60 * 60
)

// Menu is one entry an app adds to the Hub's navigation.
type Menu struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Icon  string   `json:"icon,omitempty"`
	View  MenuView `json:"view"`
}

// MenuView says what the menu shows. Type "records" is a list of the objects
// stored under one store key, one card per object.
type MenuView struct {
	Type    string       `json:"type"`
	Store   string       `json:"store"`
	Columns []MenuColumn `json:"columns"`
	Sort    *MenuSort    `json:"sort,omitempty"`
	// Empty is the text shown when there are no records.
	Empty string `json:"empty,omitempty"`
	// Detail sends every stored field of a record, not only the declared
	// columns, so the Hub can list them all in a details dialog.
	Detail bool `json:"detail,omitempty"`
	// Refresh names an action the Hub runs to bring the records up to date.
	Refresh *MenuRefresh `json:"refresh,omitempty"`
	// Creatable controls whether the menu toolbar offers a manual "+ 添加" button.
	// When omitted (nil), the Hub treats the menu as creatable.
	Creatable *bool `json:"creatable,omitempty"`
	// Actions are buttons the toolbar shows next to 添加. Each runs one of
	// the app's own actions with the form it declares, so a menu can offer
	// more than editing records by hand.
	Actions []MenuAction `json:"actions,omitempty"`
}

// MenuAction is one toolbar or batch button: an action of the app, and the
// form the Hub shows before it starts.
type MenuAction struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Action         string  `json:"action"`
	Primary        bool    `json:"primary,omitempty"`
	Icon           string  `json:"icon,omitempty"`
	Scope          string  `json:"scope,omitempty"`
	FileImport     bool    `json:"file_import,omitempty"`
	SelectionInput string  `json:"selection_input,omitempty"`
	SelectionField string  `json:"selection_field,omitempty"`
	Inputs         []Input `json:"inputs,omitempty"`
}

// MenuRefresh is the action that brings a menu's records up to date. The Hub
// runs it while the menu is being read, so the person opening a menu sees
// fresh records without starting anything themselves.
type MenuRefresh struct {
	Action string `json:"action"`
	// MaxAgeSeconds is how long a finished refresh keeps the records fresh;
	// 0 refreshes on every read.
	MaxAgeSeconds int `json:"max_age_seconds,omitempty"`
}

// MenuColumn is one field of a record. Secret fields are hidden until the
// person asks to see them. Suffix is appended to the shown value (a user name
// plus "@proton.me" is the address). A hidden column is left out of the table
// but still describes its field for the details drawer.
type MenuColumn struct {
	Key        string `json:"key"`
	Title      string `json:"title"`
	Kind       string `json:"kind,omitempty"`
	Secret     bool   `json:"secret,omitempty"`
	Suffix     string `json:"suffix,omitempty"`
	Hidden     bool   `json:"hidden,omitempty"`
	ReadOnly   bool   `json:"readonly,omitempty"`
	Editable   bool   `json:"editable,omitempty"`
	Group      string `json:"group,omitempty"`
	Tone       string `json:"tone,omitempty"`
	Filterable    bool     `json:"filterable,omitempty"`
	FilterOptions []string `json:"filter_options,omitempty"`
	Copyable      bool     `json:"copyable,omitempty"`
}

// MenuSort orders the records by one field.
type MenuSort struct {
	Key   string `json:"key"`
	Order string `json:"order,omitempty"`
}

func (m Menu) validate() error {
	switch {
	case !localID.MatchString(m.ID):
		return errors.New("id 无效")
	case strings.TrimSpace(m.Title) == "" || len([]rune(m.Title)) > 40:
		return errors.New("需要 title，最多 40 个字符")
	case m.Icon != "" && !MenuIcons[m.Icon]:
		return fmt.Errorf("icon 只能是 %s", strings.Join(sortedKeys(MenuIcons), "、"))
	case m.View.Type != "records":
		return errors.New("view.type 目前只支持 records")
	case !storeKeyName.MatchString(m.View.Store):
		return errors.New("view.store 要写应用存储里的键名")
	case len(m.View.Columns) == 0 || len(m.View.Columns) > maxMenuColumns:
		return fmt.Errorf("view.columns 需要 1 到 %d 项", maxMenuColumns)
	case len([]rune(m.View.Empty)) > 200:
		return errors.New("view.empty 最多 200 个字符")
	}
	seen := map[string]bool{}
	shown := 0
	for _, c := range m.View.Columns {
		switch {
		case !fieldName.MatchString(c.Key):
			return fmt.Errorf("列“%s”的 key 无效", c.Key)
		case seen[c.Key]:
			return fmt.Errorf("列“%s”重复", c.Key)
		case strings.TrimSpace(c.Title) == "" || len([]rune(c.Title)) > 40:
			return fmt.Errorf("列“%s”需要 title，最多 40 个字符", c.Key)
		case c.Kind != "" && c.Kind != "text" && c.Kind != "datetime" && c.Kind != "bool" && c.Kind != "url":
			return fmt.Errorf("列“%s”的 kind 只能是 text、datetime、bool 或 url", c.Key)
		case len([]rune(c.Suffix)) > 40:
			return fmt.Errorf("列“%s”的 suffix 最多 40 个字符", c.Key)
		case len([]rune(c.Group)) > 40:
			return fmt.Errorf("列“%s”的 group 最多 40 个字符", c.Key)
		case c.Tone != "" && c.Tone != "positive" && c.Tone != "danger":
			return fmt.Errorf("列“%s”的 tone 只能是 positive 或 danger", c.Key)
		case len(c.FilterOptions) > maxFilterOptions:
			return fmt.Errorf("列“%s”的 filter_options 最多 %d 项", c.Key, maxFilterOptions)
		}
		for _, opt := range c.FilterOptions {
			if trimmed := strings.TrimSpace(opt); trimmed == "" || len([]rune(trimmed)) > 40 {
				return fmt.Errorf("列“%s”的 filter_options 每项需为 1 到 40 个字符", c.Key)
			}
		}
		seen[c.Key] = true
		if !c.Hidden {
			shown++
		}
	}
	if shown == 0 {
		return errors.New("view.columns 至少要有一列不是 hidden")
	}
	if s := m.View.Sort; s != nil {
		if !seen[s.Key] {
			return fmt.Errorf("sort.key“%s”不在 columns 里", s.Key)
		}
		if s.Order != "" && s.Order != "asc" && s.Order != "desc" {
			return errors.New("sort.order 只能是 asc 或 desc")
		}
	}
	if r := m.View.Refresh; r != nil {
		switch {
		case !localID.MatchString(r.Action):
			return errors.New("refresh.action 无效")
		case r.MaxAgeSeconds < 0 || r.MaxAgeSeconds > maxRefreshAge:
			return fmt.Errorf("refresh.max_age_seconds 需在 0 到 %d 之间", maxRefreshAge)
		}
	}
	return nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c Contribute) validateMenus() error {
	if len(c.Menus) > maxMenus {
		return fmt.Errorf("contributes.menus 最多 %d 项", maxMenus)
	}
	actions := map[string]bool{}
	declared := map[string]map[string]bool{}
	for _, a := range c.Actions {
		actions[a.ID] = true
		fields := map[string]bool{}
		for _, in := range a.Inputs {
			fields[in.ID] = true
		}
		declared[a.ID] = fields
	}
	ids := map[string]bool{}
	for _, m := range c.Menus {
		if err := m.validate(); err != nil {
			return fmt.Errorf("菜单“%s”：%w", m.ID, err)
		}
		if r := m.View.Refresh; r != nil && !actions[r.Action] {
			return fmt.Errorf("菜单“%s”：refresh.action“%s”不是应用的操作", m.ID, r.Action)
		}
		if len(m.View.Actions) > maxMenuActions {
			return fmt.Errorf("菜单“%s”：view.actions 最多 %d 项", m.ID, maxMenuActions)
		}
		cols := map[string]bool{}
		for _, col := range m.View.Columns {
			cols[col.Key] = true
		}
		toolbar := map[string]bool{}
		for _, a := range m.View.Actions {
			switch {
			case !localID.MatchString(a.ID) || toolbar[a.ID]:
				return fmt.Errorf("菜单“%s”：view.actions 的 id“%s”无效或重复", m.ID, a.ID)
			case strings.TrimSpace(a.Title) == "" || len([]rune(a.Title)) > 40:
				return fmt.Errorf("菜单“%s”：view.actions 的“%s”需要 title，最多 40 个字符", m.ID, a.ID)
			case !actions[a.Action]:
				return fmt.Errorf("菜单“%s”：view.actions 的 action“%s”不是应用的操作", m.ID, a.Action)
			case a.Icon != "" && a.Icon != "play" && a.Icon != "upload" && a.Icon != "refresh" && a.Icon != "sparkles" && a.Icon != "download":
				return fmt.Errorf("菜单“%s”：view.actions 的 icon“%s”无效", m.ID, a.Icon)
			case a.Scope != "" && a.Scope != "toolbar" && a.Scope != "batch":
				return fmt.Errorf("菜单“%s”：view.actions 的 scope“%s”无效", m.ID, a.Scope)
			case a.SelectionInput != "" && !declared[a.Action][a.SelectionInput]:
				return fmt.Errorf("菜单“%s”的动作“%s”：selection_input“%s”不是操作“%s”的输入", m.ID, a.ID, a.SelectionInput, a.Action)
			case a.SelectionField != "" && !cols[a.SelectionField]:
				return fmt.Errorf("菜单“%s”的动作“%s”：selection_field“%s”不在 columns 里", m.ID, a.ID, a.SelectionField)
			}
			toolbar[a.ID] = true
			if err := validateInputs(a.Inputs); err != nil {
				return fmt.Errorf("菜单“%s”的动作“%s”：%w", m.ID, a.ID, err)
			}
			// A toolbar form may ask for less than the action takes, never
			// for something the action would refuse.
			for _, in := range a.Inputs {
				if !declared[a.Action][in.ID] {
					return fmt.Errorf("菜单“%s”的动作“%s”：输入“%s”不是操作“%s”的输入", m.ID, a.ID, in.ID, a.Action)
				}
			}
		}
		if ids[m.ID] {
			return fmt.Errorf("菜单“%s”重复", m.ID)
		}
		ids[m.ID] = true
	}
	return nil
}

// withActionInputs gives a toolbar button the form of the action it runs
// when the menu declares none, so the Hub always knows what to ask for.
func withActionInputs(m Manifest, menu Menu) Menu {
	for i, a := range menu.View.Actions {
		if len(a.Inputs) > 0 {
			continue
		}
		if action, err := m.Action(a.Action); err == nil {
			menu.View.Actions[i].Inputs = action.Inputs
		}
	}
	return menu
}

// MenuEntry is a registered menu with the app it belongs to.
type MenuEntry struct {
	App      string `json:"app"`
	AppTitle string `json:"app_title"`
	Menu
}

// MenuList is every menu of the enabled apps. Revision changes whenever the
// set of menus or any menu's definition changes, so a window knows to redraw.
type MenuList struct {
	Menus    []MenuEntry `json:"menus"`
	Revision string      `json:"revision"`
}

// Menus lists the menus of enabled apps. An app whose manifest does not load
// contributes none.
func (e *Engine) Menus() (MenuList, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.menusLocked()
}

func (e *Engine) menusLocked() (MenuList, error) {
	st, err := e.loadState()
	if err != nil {
		return MenuList{}, err
	}
	out := MenuList{Menus: []MenuEntry{}}
	names := make([]string, 0, len(st.Apps))
	for name, app := range st.Apps {
		if app != nil && app.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if !appName.MatchString(name) {
			continue
		}
		m, err := LoadManifest(e.appDir(name))
		if err != nil || m.Name != name {
			continue
		}
		for _, menu := range m.Contributes.Menus {
			out.Menus = append(out.Menus, MenuEntry{App: name, AppTitle: m.Title(), Menu: withActionInputs(m, menu)})
		}
	}
	sort.SliceStable(out.Menus, func(i, j int) bool {
		return strings.ToLower(out.Menus[i].AppTitle) < strings.ToLower(out.Menus[j].AppTitle)
	})
	sum := sha256.New()
	enc, _ := json.Marshal(out.Menus)
	sum.Write(enc)
	out.Revision = hex.EncodeToString(sum.Sum(nil))[:16]
	return out, nil
}

// MenuData is what a menu shows: its definition and the stored records,
// reduced to the columns the menu declares.
type MenuData struct {
	MenuEntry
	Records []map[string]any `json:"records"`
	// Indexes are the positions of the records in the app's stored array, in
	// the same order as Records, so a record can be addressed for a change.
	Indexes []int `json:"indexes"`
	// Revision fingerprints the stored array; a write must repeat it so a
	// change made from an older read is refused.
	Revision string `json:"revision"`
	// Refreshing is the id of the run that is bringing these records up to
	// date, if one is running.
	Refreshing string `json:"refreshing,omitempty"`
	// RefreshError says why the records could not be refreshed.
	RefreshError string `json:"refresh_error,omitempty"`
}

// MenuRefreshState is what a menu's refresh action is doing.
type MenuRefreshState struct {
	// RunID is the refresh run that is running or was just started.
	RunID string `json:"run_id,omitempty"`
	// Error is why the last refresh failed, if it did.
	Error string `json:"error,omitempty"`
}

// revisionOf fingerprints one stored key's raw bytes.
func revisionOf(raw json.RawMessage) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// menuEntry finds one registered menu. Callers hold e.mu.
func menuEntry(list MenuList, app, id string) *MenuEntry {
	for i := range list.Menus {
		if list.Menus[i].App == app && list.Menus[i].ID == id {
			return &list.Menus[i]
		}
	}
	return nil
}

// MenuData reads the records of one menu. The app must be enabled.
func (e *Engine) MenuData(app, id string) (MenuData, error) {
	if !appName.MatchString(app) {
		return MenuData{}, errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	list, err := e.menusLocked()
	if err != nil {
		return MenuData{}, err
	}
	entry := menuEntry(list, app, id)
	if entry == nil {
		return MenuData{}, fmt.Errorf("没有菜单“%s/%s”（应用未启用或没有这个菜单）", app, id)
	}
	return e.menuDataLocked(*entry)
}

// menuDataLocked reads one menu's records from the app's store. Callers hold
// e.mu.
func (e *Engine) menuDataLocked(entry MenuEntry) (MenuData, error) {
	raw := map[string]json.RawMessage{}
	if err := readJSONFile(e.dir("store", entry.App+".json"), &raw); err != nil {
		return MenuData{}, err
	}
	out := MenuData{MenuEntry: entry, Records: []map[string]any{}, Indexes: []int{}, Revision: revisionOf(raw[entry.View.Store])}
	var stored []map[string]any
	if v, ok := raw[entry.View.Store]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &stored); err != nil {
			return MenuData{}, fmt.Errorf("应用存储“%s”不是对象列表：%v", entry.View.Store, err)
		}
	}
	type row struct {
		index   int
		record  map[string]any
		sortKey string
	}
	rows := make([]row, 0, len(stored))
	for i, rec := range stored {
		r := row{index: i, record: map[string]any{}}
		for _, c := range entry.View.Columns {
			if v, ok := rec[c.Key]; ok {
				r.record[c.Key] = v
			}
		}
		if entry.View.Detail {
			for key, v := range rec {
				r.record[key] = v
			}
		}
		if s := entry.View.Sort; s != nil {
			r.sortKey = fmt.Sprint(rec[s.Key])
		}
		rows = append(rows, r)
	}
	if s := entry.View.Sort; s != nil {
		desc := s.Order != "asc"
		sort.SliceStable(rows, func(i, j int) bool {
			if desc {
				return rows[i].sortKey > rows[j].sortKey
			}
			return rows[i].sortKey < rows[j].sortKey
		})
	}
	for _, r := range rows {
		out.Records = append(out.Records, r.record)
		out.Indexes = append(out.Indexes, r.index)
	}
	return out, nil
}

// MenuRefresh starts a menu's refresh action when its records are older than
// the menu allows and no refresh of that menu is running. It reports the
// refresh run that is running or was just started; a menu without a refresh
// action, or one whose records are still fresh, reports nothing.
func (e *Engine) MenuRefresh(app, id string) (MenuRefreshState, error) {
	if !appName.MatchString(app) {
		return MenuRefreshState{}, errors.New("应用名称无效")
	}
	e.mu.Lock()
	list, err := e.menusLocked()
	var refresh *MenuRefresh
	if err == nil {
		entry := menuEntry(list, app, id)
		if entry == nil {
			err = fmt.Errorf("没有菜单“%s/%s”（应用未启用或没有这个菜单）", app, id)
		} else {
			refresh = entry.View.Refresh
		}
	}
	e.mu.Unlock()
	if err != nil {
		return MenuRefreshState{}, err
	}
	if refresh == nil {
		return MenuRefreshState{}, nil
	}
	key := app + "/" + id
	e.refreshMu.Lock()
	defer e.refreshMu.Unlock()
	if e.refreshing == nil {
		e.refreshing, e.refreshedAt, e.refreshErrors = map[string]string{}, map[string]time.Time{}, map[string]string{}
	}
	if runID, ok := e.refreshing[key]; ok {
		run, known := e.runSnapshot(runID)
		if known && run.State == StateRunning {
			return MenuRefreshState{RunID: runID}, nil
		}
		delete(e.refreshing, key)
		if known && run.State == StateSucceeded {
			e.refreshedAt[key] = time.Now()
			e.refreshErrors[key] = ""
		} else if known {
			e.refreshErrors[key] = run.Error
			if e.refreshErrors[key] == "" {
				e.refreshErrors[key] = "刷新没有完成"
			}
		}
	}
	if at, ok := e.refreshedAt[key]; ok && refresh.MaxAgeSeconds > 0 &&
		time.Since(at) < time.Duration(refresh.MaxAgeSeconds)*time.Second {
		return MenuRefreshState{Error: e.refreshErrors[key]}, nil
	}
	run, err := e.StartRun(app, refresh.Action, nil)
	if err != nil {
		return MenuRefreshState{}, err
	}
	e.refreshing[key] = run.ID
	e.refreshErrors[key] = ""
	return MenuRefreshState{RunID: run.ID}, nil
}

// runSnapshot copies one run's current state. A run that is no longer known
// reports false.
func (e *Engine) runSnapshot(id string) (Run, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	r, ok := e.runs[id]
	if !ok {
		return Run{}, false
	}
	return *r, true
}
