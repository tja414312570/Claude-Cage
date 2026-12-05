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
	maxMenus       = 5
	maxMenuColumns = 30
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
}

// MenuColumn is one field of a record. Secret fields are hidden until the
// person asks to see them. Suffix is appended to the shown value (a user name
// plus "@proton.me" is the address).
type MenuColumn struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Kind   string `json:"kind,omitempty"`
	Secret bool   `json:"secret,omitempty"`
	Suffix string `json:"suffix,omitempty"`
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
		}
		seen[c.Key] = true
	}
	if s := m.View.Sort; s != nil {
		if !seen[s.Key] {
			return fmt.Errorf("sort.key“%s”不在 columns 里", s.Key)
		}
		if s.Order != "" && s.Order != "asc" && s.Order != "desc" {
			return errors.New("sort.order 只能是 asc 或 desc")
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
	ids := map[string]bool{}
	for _, m := range c.Menus {
		if err := m.validate(); err != nil {
			return fmt.Errorf("菜单“%s”：%w", m.ID, err)
		}
		if ids[m.ID] {
			return fmt.Errorf("菜单“%s”重复", m.ID)
		}
		ids[m.ID] = true
	}
	return nil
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
			out.Menus = append(out.Menus, MenuEntry{App: name, AppTitle: m.Title(), Menu: menu})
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
