package apps

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrMenuStale is returned when the store changed since it was read, so the
// caller must read it again before writing.
var ErrMenuStale = errors.New("记录已变化，请刷新后重试")

// maxMenuValueBytes caps one written text value; the whole store is capped at
// 1 MB like an app's own cage.store.set.
const maxMenuValueBytes = 4096

// MenuWrite changes one or more records of a menu's store from the Hub.
type MenuWrite struct {
	// Action is "insert", "insert-many", "update", "delete", or "delete-many".
	Action string `json:"action"`
	// Index is the record's position in the app's stored array, as
	// MenuData.Indexes gives it. Insert, insert-many and delete-many ignore it.
	Index int `json:"index"`
	// Indexes lists record positions in the stored array for "delete-many".
	Indexes []int `json:"indexes,omitempty"`
	// Items holds records to insert in one batch for "insert-many".
	Items []map[string]any `json:"items,omitempty"`
	// Revision is the MenuData.Revision the change was made from.
	Revision string `json:"revision"`
	// Values holds the declared columns to set; null or "" clears a column.
	Values map[string]any `json:"values,omitempty"`
}

// WriteMenuRecords inserts, updates or deletes one record of an enabled app's
// menu. Fields the menu does not declare and the store's other keys are kept
// as they are. The app must not be running: a run rewrites the whole store
// from its own copy and would drop the change.
func (e *Engine) WriteMenuRecords(app, id string, w MenuWrite) (MenuData, error) {
	if !appName.MatchString(app) {
		return MenuData{}, errors.New("应用名称无效")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.load()
	if e.appBusyLocked(app) {
		return MenuData{}, errors.New("应用正在运行，请等它结束后再修改")
	}
	list, err := e.menusLocked()
	if err != nil {
		return MenuData{}, err
	}
	entry := menuEntry(list, app, id)
	if entry == nil {
		return MenuData{}, fmt.Errorf("没有菜单“%s/%s”（应用未启用或没有这个菜单）", app, id)
	}
	path := e.dir("store", app+".json")
	raw := map[string]json.RawMessage{}
	if err := readJSONFile(path, &raw); err != nil {
		return MenuData{}, err
	}
	if revisionOf(raw[entry.View.Store]) != w.Revision {
		return MenuData{}, ErrMenuStale
	}
	var records []map[string]json.RawMessage
	if v, ok := raw[entry.View.Store]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &records); err != nil {
			return MenuData{}, fmt.Errorf("应用存储“%s”不是对象列表：%v", entry.View.Store, err)
		}
	}
	switch w.Action {
	case "insert":
		record := map[string]json.RawMessage{}
		if err := applyMenuValues(entry, record, w.Values); err != nil {
			return MenuData{}, err
		}
		records = append(records, record)
	case "insert-many":
		if len(w.Items) == 0 {
			return MenuData{}, errors.New("没有可导入的记录")
		}
		if len(w.Items) > 500 {
			return MenuData{}, errors.New("单次最多导入 500 条记录")
		}
		for i, item := range w.Items {
			record := map[string]json.RawMessage{}
			if err := setMenuValues(entry, record, item, true); err != nil {
				return MenuData{}, fmt.Errorf("第 %d 条记录：%w", i+1, err)
			}
			if len(record) == 0 {
				return MenuData{}, fmt.Errorf("第 %d 条记录没有可导入的有效字段", i+1)
			}
			records = append(records, record)
		}
	case "update":
		if w.Index < 0 || w.Index >= len(records) {
			return MenuData{}, errors.New("记录不存在，请刷新后重试")
		}
		if err := applyMenuValues(entry, records[w.Index], w.Values); err != nil {
			return MenuData{}, err
		}
	case "delete":
		if w.Index < 0 || w.Index >= len(records) {
			return MenuData{}, errors.New("记录不存在，请刷新后重试")
		}
		records = append(records[:w.Index], records[w.Index+1:]...)
	case "delete-many":
		if len(w.Indexes) == 0 {
			return MenuData{}, errors.New("请选择要删除的记录")
		}
		remove := make(map[int]bool, len(w.Indexes))
		for _, idx := range w.Indexes {
			if idx < 0 || idx >= len(records) {
				return MenuData{}, errors.New("记录不存在，请刷新后重试")
			}
			remove[idx] = true
		}
		kept := make([]map[string]json.RawMessage, 0, len(records)-len(remove))
		for i, rec := range records {
			if !remove[i] {
				kept = append(kept, rec)
			}
		}
		records = kept
	default:
		return MenuData{}, errors.New("未知操作")
	}
	if records == nil {
		records = []map[string]json.RawMessage{}
	}
	encodedRecords, err := json.Marshal(records)
	if err != nil {
		return MenuData{}, err
	}
	raw[entry.View.Store] = encodedRecords
	encoded, err := json.Marshal(raw)
	if err != nil {
		return MenuData{}, err
	}
	if len(encoded) > 1<<20 {
		return MenuData{}, errors.New("应用存储超过 1 MB")
	}
	if err := writePrivate(path, encoded); err != nil {
		return MenuData{}, err
	}
	return e.menuDataLocked(*entry)
}

// applyMenuValues sets the given declared columns on one stored record.
func applyMenuValues(entry *MenuEntry, record map[string]json.RawMessage, values map[string]any) error {
	return setMenuValues(entry, record, values, false)
}

func setMenuValues(entry *MenuEntry, record map[string]json.RawMessage, values map[string]any, allowImport bool) error {
	byKey := map[string]MenuColumn{}
	for _, c := range entry.View.Columns {
		byKey[c.Key] = c
	}
	for key, value := range values {
		column, ok := byKey[key]
		if !ok {
			if allowImport {
				continue
			}
			return fmt.Errorf("未知列“%s”", key)
		}
		if column.ReadOnly && !allowImport {
			return fmt.Errorf("列“%s”为只读字段", column.Title)
		}
		encoded, err := menuValue(column, value, allowImport)
		if err != nil {
			return err
		}
		if encoded == nil {
			delete(record, key)
			continue
		}
		record[key] = encoded
	}
	return nil
}

// menuValue validates one value for a column and encodes it; nil clears it.
func menuValue(column MenuColumn, value any, allowImport bool) (json.RawMessage, error) {
	if value == nil {
		return nil, nil
	}
	switch column.Kind {
	case "bool":
		if allowImport {
			if s, ok := value.(string); ok && strings.TrimSpace(s) == "" {
				return nil, nil
			}
		}
		flag, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("列“%s”需要布尔值", column.Title)
		}
		return json.Marshal(flag)
	case "datetime":
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("列“%s”需要时间", column.Title)
		}
		if text == "" {
			return nil, nil
		}
		if _, err := time.Parse(time.RFC3339, text); err != nil {
			return nil, fmt.Errorf("列“%s”需要 RFC3339 时间，例如 2026-01-01T00:00:00Z", column.Title)
		}
		return json.Marshal(text)
	default:
		if allowImport {
			if n, ok := value.(float64); ok {
				return json.Marshal(n)
			}
		}
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("列“%s”需要文本", column.Title)
		}
		if allowImport && column.Suffix != "" {
			text = strings.TrimSuffix(text, column.Suffix)
		}
		if text == "" {
			return nil, nil
		}
		if len(text) > maxMenuValueBytes {
			return nil, fmt.Errorf("列“%s”超过 %d 字节", column.Title, maxMenuValueBytes)
		}
		if column.Kind == "url" {
			u, err := url.Parse(text)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, fmt.Errorf("列“%s”需要 http 或 https 地址", column.Title)
			}
		}
		return json.Marshal(text)
	}
}
