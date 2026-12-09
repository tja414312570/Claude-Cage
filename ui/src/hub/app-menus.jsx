import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  AppWindow as AppWindowIcon,
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Check,
  CheckCircle2,
  Copy,
  Database,
  Download,
  Eye,
  EyeOff,
  FileJson,
  FileText,
  FileUp,
  KeyRound,
  LoaderCircle,
  Mail,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Search,
  Shield,
  Sparkles,
  Table2,
  Trash2,
  Upload,
  Users,
  X,
  XCircle,
} from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { copyToClipboard } from "./clipboard.mjs";
import { InputField, openAppWindow } from "./apps";
import { addBackgroundRun } from "./app-background.mjs";
import { usePageShown } from "./page-cache.mjs";
import { hostClientMode } from "./runtime-env.mjs";
import "./app-menus.css";

// Menus an app adds to the Hub (contributes.menus in app.json). The Hub polls
// the enabled apps' menu list; useAppMenus is the single source every nav
// item and page reads, so enabling, disabling or hot-reloading an app's
// app.json is reflected within one poll without a Hub restart.
const icons = { users: Users, key: KeyRound, database: Database, table: Table2, mail: Mail, shield: Shield };
const actionIcons = { upload: Upload, refresh: RefreshCw, sparkles: Sparkles, download: Download, play: Play };

export function useAppMenus(enabled = true) {
  const [menus, setMenus] = useState([]);
  const [ready, setReady] = useState(false);
  const revisionRef = React.useRef("");
  useEffect(() => {
    if (!enabled) return undefined;
    let stopped = false;
    const poll = async () => {
      try {
        const got = await hubApi("/apps/menus");
        if (stopped) return;
        setReady(true);
        if (got.revision === revisionRef.current) return;
        revisionRef.current = got.revision;
        setMenus(got.menus);
      } catch {
        // Session loss or a stopped Hub surfaces elsewhere; a menu poll stays quiet.
      }
    };
    poll();
    const timer = setInterval(poll, 4000);
    window.addEventListener("cage-app-menus-change", poll);
    return () => {
      stopped = true;
      clearInterval(timer);
      window.removeEventListener("cage-app-menus-change", poll);
    };
  }, [enabled]);
  return { menus, ready };
}

export function menuIcon(id) {
  return icons[id] || Table2;
}

function ActionIcon({ name, size = 14 }) {
  const Icon = actionIcons[name] || Play;
  return <Icon size={size} aria-hidden="true" />;
}

const isEmpty = value => value === undefined || value === null || value === "";
const pad = n => String(n).padStart(2, "0");

function formatDateTime(value) {
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return null;
  return {
    text: `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`,
    title: d.toLocaleString(),
  };
}

function Dash() {
  return <span className="app-menu-dash" aria-hidden="true">—</span>;
}

function SelectCheck({ checked, indeterminate = false, disabled, onChange, label }) {
  const ref = useRef(null);
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate;
  }, [indeterminate]);
  return <input ref={ref} type="checkbox" checked={checked} disabled={disabled} onChange={onChange} aria-label={label} />;
}

function SecretCell({ value }) {
  const tr = useTranslation();
  const [shown, setShown] = useState(false);
  const [copied, setCopied] = useState(false);
  if (isEmpty(value)) return <Dash />;
  const copy = async event => {
    event?.stopPropagation();
    if (await copyToClipboard(value)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }
  };
  return (
    <span className={`app-menu-secret ${shown ? "shown" : ""}`}>
      <code>{shown ? String(value) : "••••••••"}</code>
      <button type="button" className="icon-button" onClick={e => { e.stopPropagation(); setShown(s => !s); }}
        aria-label={shown ? tr("隐藏") : tr("显示")} title={shown ? tr("隐藏") : tr("显示")}>
        {shown ? <EyeOff size={14} /> : <Eye size={14} />}
      </button>
      <button type="button" className="icon-button" onClick={copy}
        aria-label={tr("复制")} title={copied ? tr("已复制") : tr("复制")}>
        {copied ? <Check size={14} /> : <Copy size={14} />}
      </button>
    </span>
  );
}

function CopyButton({ value, label }) {
  const tr = useTranslation();
  const [copied, setCopied] = useState(false);
  if (isEmpty(value)) return null;
  const copy = async event => {
    event.stopPropagation();
    if (await copyToClipboard(String(value))) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1400);
    }
  };
  return (
    <button type="button" className="icon-button app-menu-copy-btn" onClick={copy}
      aria-label={label || tr("复制")} title={copied ? tr("已复制") : (label || tr("复制"))}>
      {copied ? <Check size={13} /> : <Copy size={13} />}
    </button>
  );
}

function Cell({ column, value, inDrawer = false }) {
  const tr = useTranslation();
  if (isEmpty(value)) return <Dash />;
  if (column.secret) return <SecretCell value={value} />;
  if (typeof value === "object") return <code className="app-menu-json">{JSON.stringify(value)}</code>;
  if (column.kind === "bool") {
    if (column.tone === "danger") {
      return value
        ? <span className="app-menu-bool danger" title={tr("是")}><AlertTriangle size={13} aria-hidden="true" />{inDrawer && <span>{tr("是")}</span>}</span>
        : (inDrawer ? <span className="app-menu-muted">{tr("否")}</span> : <Dash />);
    }
    return value
      ? <span className="app-menu-bool" title={tr("是")}><Check size={14} aria-hidden="true" /></span>
      : <span className="app-menu-bool off" title={tr("否")}><X size={14} aria-hidden="true" /></span>;
  }
  if (column.tone === "danger") {
    const label = String(value);
    if (label === "无") return <span className="app-menu-muted">{tr("无")}</span>;
    return (
      <span className="app-menu-danger-pill" title={label}>
        <AlertTriangle size={12} aria-hidden="true" />
        <span>{label}</span>
      </span>
    );
  }
  if (column.kind === "datetime") {
    const time = formatDateTime(value);
    return time ? <time className="app-menu-time" dateTime={String(value)} title={time.title}>{time.text}</time> : <span className="app-menu-text">{String(value)}</span>;
  }
  const text = String(value) + (column.suffix || "");
  if (column.kind === "url" && /^https?:\/\//i.test(String(value))) {
    return (
      <span className="app-menu-cell-wrap">
        <a className="app-menu-link" href={String(value)} target="_blank" rel="noreferrer" title={text} onClick={e => e.stopPropagation()}>{text}</a>
        {(column.copyable || inDrawer) && <CopyButton value={text} />}
      </span>
    );
  }
  return (
    <span className="app-menu-cell-wrap">
      <span className="app-menu-text" title={text}>{text}</span>
      {column.copyable && <CopyButton value={text} />}
    </span>
  );
}

function detailFields(columns, record) {
  const declared = new Map(columns.map(c => [c.key, c]));
  const keys = [...columns.map(c => c.key), ...Object.keys(record).filter(k => !declared.has(k)).sort()];
  return keys.map(key => ({ key, column: declared.get(key) || { key, title: key }, value: record[key] }));
}

function groupFields(fields, defaultGroup, otherGroup) {
  const groups = new Map();
  for (const field of fields) {
    const group = field.column.group || (field.column.title === field.key && !field.column.kind ? otherGroup : defaultGroup);
    if (!groups.has(group)) groups.set(group, []);
    groups.get(group).push(field);
  }
  return [...groups.entries()];
}

const searchable = (columns, record) => columns
  .filter(c => !c.secret)
  .map(c => {
    const value = record[c.key];
    if (isEmpty(value)) return "";
    if (c.kind === "bool") return value === true ? `${c.title}\n是` : "";
    if (c.kind === "datetime") return formatDateTime(value)?.text || String(value);
    return String(value) + (c.suffix || "");
  })
  .join("\n")
  .toLowerCase();

const valuesOf = (columns, record) => Object.fromEntries(columns.map(c => {
  if (c.secret) return [c.key, ""];
  const value = record?.[c.key];
  if (c.kind === "bool") return [c.key, value === true];
  return [c.key, isEmpty(value) ? "" : String(value)];
}));

function compareRecords(a, b, col, order) {
  const va = a.record[col.key];
  const vb = b.record[col.key];
  const ea = isEmpty(va);
  const eb = isEmpty(vb);
  if (ea && eb) return 0;
  if (ea) return 1;
  if (eb) return -1;
  let cmp = 0;
  if (col.kind === "bool") {
    cmp = Number(Boolean(va)) - Number(Boolean(vb));
  } else if (col.kind === "datetime") {
    const ta = Date.parse(va);
    const tb = Date.parse(vb);
    cmp = (Number.isNaN(ta) ? 0 : ta) - (Number.isNaN(tb) ? 0 : tb);
  } else if (typeof va === "number" && typeof vb === "number") {
    cmp = va - vb;
  } else if (/^-?\d+(\.\d+)?$/.test(String(va)) && /^-?\d+(\.\d+)?$/.test(String(vb))) {
    cmp = Number(va) - Number(vb);
  } else {
    cmp = String(va).localeCompare(String(vb), undefined, { numeric: true, sensitivity: "base" });
  }
  return order === "asc" ? cmp : -cmp;
}

function escapeCSVCell(value) {
  let s = value === undefined || value === null ? "" : String(value);
  if (/^[=+\-@\t\r]/.test(s)) {
    s = "'" + s;
  }
  return /[",\n\r]/.test(s) ? `"${s.replace(/"/g, "\"\"")}"` : s;
}

function downloadBlob(filename, blob) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function exportRowsCSV(filename, columns, rows) {
  const cols = columns.filter(c => !c.secret);
  const header = cols.map(c => escapeCSVCell(c.title)).join(",");
  const lines = rows.map(({ record }) => cols.map(c => {
    const val = record[c.key];
    if (isEmpty(val)) return "";
    if (c.kind === "datetime") return escapeCSVCell(formatDateTime(val)?.text || val);
    return escapeCSVCell(String(val) + (c.suffix || ""));
  }).join(","));
  const csv = "\uFEFF" + [header, ...lines].join("\r\n");
  downloadBlob(filename, new Blob([csv], { type: "text/csv;charset=utf-8" }));
}

function exportRowsJSON(filename, columns, rows) {
  const secretKeys = new Set((columns || []).filter(c => c.secret).map(c => c.key));
  const records = rows.map(({ record }) => {
    if (secretKeys.size === 0) return record;
    const cleaned = {};
    for (const [key, val] of Object.entries(record || {})) {
      if (!secretKeys.has(key)) cleaned[key] = val;
    }
    return cleaned;
  });
  const json = JSON.stringify(records, null, 2) + "\n";
  downloadBlob(filename, new Blob([json], { type: "application/json;charset=utf-8" }));
}

function primaryKeyOf(column, record) {
  if (!column) return "";
  const raw = record?.[column.key];
  if (isEmpty(raw)) return "";
  let text = String(raw).trim();
  if (column.suffix && text.endsWith(column.suffix)) {
    text = text.slice(0, -column.suffix.length);
  }
  return text.toLowerCase();
}

function normalizeImportValue(col, rawVal) {
  if (rawVal === undefined || rawVal === null) return undefined;
  if (col.kind === "bool") {
    if (typeof rawVal === "boolean") return rawVal;
    const low = String(rawVal).trim().toLowerCase();
    if (!low || low === "—" || low === "-") return undefined;
    if (low === "true" || low === "是" || low === "1" || low === "yes") return true;
    if (low === "false" || low === "否" || low === "0" || low === "no") return false;
    return undefined;
  }
  if (typeof rawVal === "string") {
    if (rawVal === "" || rawVal.trim() === "—") return undefined;
    if (col.suffix && rawVal.endsWith(col.suffix)) {
      return rawVal.slice(0, -col.suffix.length);
    }
    return rawVal;
  }
  return rawVal;
}

function buildColumnLookup(columns, tr) {
  const byExact = new Map();
  const byLower = new Map();
  for (const col of columns) {
    const names = [col.key, col.title, tr(col.title)].filter(Boolean);
    for (const name of names) {
      if (!byExact.has(name)) byExact.set(name, col);
      const low = String(name).trim().toLowerCase();
      if (low && !byLower.has(low)) byLower.set(low, col);
    }
  }
  return name => byExact.get(name) || byLower.get(String(name || "").trim().toLowerCase()) || null;
}

function parseCSVRows(rawText) {
  const text = String(rawText || "").replace(/^\uFEFF/, "");
  const rows = [];
  let row = [];
  let cell = "";
  let inQuotes = false;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i];
    if (inQuotes) {
      if (ch === "\"") {
        if (text[i + 1] === "\"") {
          cell += "\"";
          i += 1;
        } else {
          inQuotes = false;
        }
      } else {
        cell += ch;
      }
      continue;
    }
    if (ch === "\"") {
      inQuotes = true;
    } else if (ch === ",") {
      row.push(cell);
      cell = "";
    } else if (ch === "\r" || ch === "\n") {
      if (ch === "\r" && text[i + 1] === "\n") i += 1;
      row.push(cell);
      if (row.some(v => v !== "")) rows.push(row);
      row = [];
      cell = "";
    } else {
      cell += ch;
    }
  }
  row.push(cell);
  if (inQuotes) return { rows: [], unclosedQuote: true };
  if (row.some(v => v !== "")) rows.push(row);
  return { rows, unclosedQuote: false };
}

function parseFileImportText(rawText, columns, fileName = "", tr = s => s) {
  const trimmed = String(rawText || "").replace(/^\uFEFF/, "").trim();
  if (!trimmed) return { items: [], errorKey: "" };
  const lookup = buildColumnLookup(columns, tr);
  const looksJSON = fileName.toLowerCase().endsWith(".json") || trimmed.startsWith("[") || trimmed.startsWith("{");
  if (looksJSON) {
    let parsed;
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return { items: [], errorKey: "文件格式无效" };
    }
    let list = null;
    if (Array.isArray(parsed)) {
      list = parsed;
    } else if (parsed && typeof parsed === "object") {
      if (Array.isArray(parsed.records)) list = parsed.records;
      else if (Array.isArray(parsed.accounts)) list = parsed.accounts;
      else if (Array.isArray(parsed.items)) list = parsed.items;
      else list = [parsed];
    }
    if (!list) return { items: [], errorKey: "文件格式无效" };
    const byKey = new Map(columns.map(c => [c.key, c]));
    const items = [];
    for (const raw of list) {
      if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
      const cleaned = {};
      for (const [k, v] of Object.entries(raw)) {
        const col = byKey.get(k) || lookup(k);
        if (!col) continue;
        const normalized = normalizeImportValue(col, v);
        if (normalized !== undefined) cleaned[col.key] = normalized;
      }
      if (Object.keys(cleaned).length > 0) items.push(cleaned);
    }
    if (items.length === 0) return { items: [], errorKey: "未在文件中找到有效记录" };
    return { items, errorKey: "" };
  }

  const { rows, unclosedQuote } = parseCSVRows(trimmed);
  if (unclosedQuote || rows.length < 2) {
    return { items: [], errorKey: "文件格式无效" };
  }
  const headerCols = rows[0].map(h => lookup(h));
  if (!headerCols.some(Boolean)) {
    return { items: [], errorKey: "未在文件中找到有效记录" };
  }
  const items = [];
  for (let r = 1; r < rows.length; r += 1) {
    const cleaned = {};
    for (let c = 0; c < headerCols.length; c += 1) {
      const col = headerCols[c];
      if (!col) continue;
      const normalized = normalizeImportValue(col, rows[r][c] ?? "");
      if (normalized !== undefined) cleaned[col.key] = normalized;
    }
    if (Object.keys(cleaned).length > 0) items.push(cleaned);
  }
  if (items.length === 0) return { items: [], errorKey: "未在文件中找到有效记录" };
  return { items, errorKey: "" };
}

function DetailDrawer({ columns, primaryColumn, record, locked, busy, deleting, rowActions = [], onRunRowAction, onAskDelete, onCancelDelete, onConfirmDelete, onEdit, onClose }) {
  const tr = useTranslation();
  const fields = useMemo(() => detailFields(columns, record), [columns, record]);
  const populated = useMemo(() => fields.filter(f => !isEmpty(f.value)), [fields]);
  const empty = useMemo(() => fields.filter(f => isEmpty(f.value)), [fields]);
  const groups = useMemo(() => groupFields(populated, tr("基本信息"), tr("其他信息")), [populated, tr]);
  const primaryText = primaryColumn && !isEmpty(record[primaryColumn.key])
    ? String(record[primaryColumn.key]) + (primaryColumn.suffix || "")
    : tr("详情");

  useEffect(() => {
    const close = event => { if (event.key === "Escape" && !busy) onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose, busy]);

  return (
    <div className="app-menu-drawer-backdrop" onMouseDown={e => { if (!busy && e.target === e.currentTarget) onClose(); }}>
      <aside className="app-menu-drawer" role="dialog" aria-modal="true" aria-label={primaryText}>
        <header className="app-menu-drawer-header">
          <div className="app-menu-drawer-title">
            <h2>{primaryText}</h2>
            {primaryColumn && !isEmpty(record[primaryColumn.key]) && <CopyButton value={primaryText} label={tr("复制")} />}
          </div>
          <div className="app-menu-drawer-head-actions">
            {rowActions.map(action => (
              <button
                key={action.id}
                type="button"
                className="quiet-button"
                disabled={locked}
                onClick={() => onRunRowAction?.(action, record)}
              >
                <ActionIcon name={action.icon} />
                {tr(action.title)}
              </button>
            ))}
            <button type="button" className="quiet-button" disabled={locked} onClick={onEdit}><Pencil size={13} />{tr("编辑")}</button>
            <button type="button" className="icon-button hub-delete" disabled={locked} aria-label={tr("删除")} title={tr("删除")} onClick={onAskDelete}><Trash2 size={15} /></button>
            <button type="button" className="icon-button" disabled={busy} aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={18} /></button>
          </div>
        </header>
        {deleting && (
          <div className="app-menu-drawer-confirm">
            <span>{tr("删除这条记录？")}</span>
            <div className="hub-actions">
              <button type="button" className="quiet-button" disabled={busy} onClick={onCancelDelete}>{tr("取消")}</button>
              <button type="button" className="primary danger" disabled={busy} onClick={onConfirmDelete}>{tr("确认删除")}</button>
            </div>
          </div>
        )}
        <div className="app-menu-drawer-body">
          {groups.map(([group, items]) => (
            <section key={group} className="app-menu-drawer-group">
              <h3>{tr(group)}</h3>
              <dl className="app-menu-detail">
                {items.map(field => (
                  <div key={field.key} className="app-menu-detail-row">
                    <dt>{tr(field.column.title)}</dt>
                    <dd><Cell column={field.column} value={field.value} inDrawer /></dd>
                  </div>
                ))}
              </dl>
            </section>
          ))}
          {empty.length > 0 && (
            <details className="app-menu-empty-fields">
              <summary>{tr("未填写字段 ({0})", empty.length)}</summary>
              <dl className="app-menu-detail">
                {empty.map(field => (
                  <div key={field.key} className="app-menu-detail-row">
                    <dt>{tr(field.column.title)}</dt>
                    <dd><Dash /></dd>
                  </div>
                ))}
              </dl>
            </details>
          )}
        </div>
      </aside>
    </div>
  );
}

function RecordDrawer({ columns, mode, values, onChange, onSubmit, onClose, busy, error }) {
  const tr = useTranslation();
  const title = mode === "add" ? tr("新增记录") : tr("编辑");
  const groups = useMemo(() => {
    const map = new Map();
    for (const c of columns) {
      const g = c.group || tr("基本信息");
      if (!map.has(g)) map.set(g, []);
      map.get(g).push(c);
    }
    return [...map.entries()];
  }, [columns, tr]);

  useEffect(() => {
    const close = event => { if (event.key === "Escape" && !busy) onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose, busy]);

  const handleTextChange = (column, raw) => {
    let next = raw;
    if (column.suffix && next.endsWith(column.suffix)) {
      next = next.slice(0, -column.suffix.length);
    }
    onChange(column.key, next);
  };

  return (
    <div className="app-menu-drawer-backdrop" onMouseDown={e => { if (!busy && e.target === e.currentTarget) onClose(); }}>
      <aside className="app-menu-drawer" role="dialog" aria-modal="true" aria-label={title}>
        <header className="app-menu-drawer-header">
          <div className="app-menu-drawer-title"><h2>{title}</h2></div>
          <button type="button" className="icon-button" disabled={busy} aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={18} /></button>
        </header>
        <form className="app-menu-drawer-form" onSubmit={onSubmit}>
          <div className="app-menu-drawer-body">
            {error && <p className="hub-error" role="alert">{error}</p>}
            {groups.map(([group, items]) => (
              <section key={group} className="app-menu-drawer-group">
                <h3>{tr(group)}</h3>
                <div className="app-menu-drawer-fields">
                  {items.map(c => (
                    <label key={c.key} className={`app-menu-field${c.kind === "bool" ? " inline" : ""}`}>
                      <span>{tr(c.title)}</span>
                      {c.kind === "bool" ? (
                        <input type="checkbox" checked={values[c.key] === true} disabled={busy} onChange={e => onChange(c.key, e.target.checked)} />
                      ) : c.suffix ? (
                        <span className="app-menu-input-suffix-wrap">
                          <input type="text" value={values[c.key] ?? ""} disabled={busy} onChange={e => handleTextChange(c, e.target.value)} />
                          <span className="app-menu-input-suffix">{c.suffix}</span>
                        </span>
                      ) : (
                        <input
                          type={c.secret ? "password" : "text"}
                          autoComplete="off"
                          placeholder={c.secret && mode === "edit" ? tr("已保存；留空则不修改") : ""}
                          value={values[c.key] ?? ""}
                          disabled={busy}
                          onChange={e => onChange(c.key, e.target.value)}
                        />
                      )}
                    </label>
                  ))}
                </div>
              </section>
            ))}
          </div>
          <footer className="app-menu-drawer-footer">
            <button className="quiet-button" type="button" disabled={busy} onClick={onClose}>{tr("取消")}</button>
            <button className="primary" type="submit" disabled={busy}>{tr("保存")}</button>
          </footer>
        </form>
      </aside>
    </div>
  );
}

function FileImportForm({ columns, primaryColumn, existingRecords, onImport, onClose, busy }) {
  const tr = useTranslation();
  const [text, setText] = useState("");
  const [fileName, setFileName] = useState("");
  const [skipDuplicates, setSkipDuplicates] = useState(true);
  const fileRef = useRef(null);

  const parsed = useMemo(() => parseFileImportText(text, columns, fileName, tr), [text, columns, fileName, tr]);
  const existingKeys = useMemo(() => {
    const set = new Set();
    if (!primaryColumn) return set;
    for (const rec of existingRecords || []) {
      const k = primaryKeyOf(primaryColumn, rec);
      if (k) set.add(k);
    }
    return set;
  }, [existingRecords, primaryColumn]);

  const candidates = useMemo(() => {
    if (!skipDuplicates || !primaryColumn) return parsed.items;
    const seen = new Set(existingKeys);
    const filtered = [];
    for (const item of parsed.items) {
      const k = primaryKeyOf(primaryColumn, item);
      if (k && seen.has(k)) continue;
      if (k) seen.add(k);
      filtered.push(item);
    }
    return filtered;
  }, [parsed.items, skipDuplicates, primaryColumn, existingKeys]);

  const handleFile = async file => {
    if (!file) return;
    setFileName(file.name);
    setText(await file.text());
  };

  const submit = event => {
    event.preventDefault();
    if (candidates.length === 0) return;
    onImport(candidates);
  };

  return (
    <form className="app-action-form" onSubmit={submit}>
      <div className="app-action-body">
        <p className="field-help app-menu-import-hint">{tr("支持上传或粘贴 JSON / CSV 文件（CSV 可直接导入本页导出的文件）")}</p>
        <div className="app-menu-json-file-row">
          <input ref={fileRef} type="file" accept=".json,.csv,application/json,text/csv" hidden onChange={e => handleFile(e.target.files?.[0])} />
          <button type="button" className="quiet-button" disabled={busy} onClick={() => fileRef.current?.click()}>
            <FileUp size={14} />{tr("选择文件 (JSON / CSV)")}
          </button>
          {fileName && <span className="app-menu-source">{fileName}</span>}
        </div>
        <div className="hub-field">
          <textarea
            className="app-menu-json-input"
            rows={8}
            value={text}
            disabled={busy}
            placeholder={'[{"username": "alice@proton.me", "password": "..."}]'}
            onChange={e => { setText(e.target.value); if (fileName && !e.target.value.trim()) setFileName(""); }}
          />
        </div>
        {primaryColumn && (
          <label className="app-menu-field inline">
            <span>{tr("跳过重复记录")}</span>
            <input type="checkbox" checked={skipDuplicates} disabled={busy} onChange={e => setSkipDuplicates(e.target.checked)} />
          </label>
        )}
        {text.trim() && parsed.errorKey && (
          <p className="hub-error" role="alert">{tr(parsed.errorKey)}</p>
        )}
        {parsed.items.length > 0 && (
          <p className="field-help">{tr("解析到 {0} 条记录（新增 {1} 条）", parsed.items.length, candidates.length)}</p>
        )}
      </div>
      <footer className="app-action-footer">
        <button type="button" className="quiet-button" disabled={busy} onClick={onClose}>{tr("取消")}</button>
        <button type="submit" className="primary" disabled={busy || candidates.length === 0}>
          <FileUp size={14} />{tr("确认导入")}
        </button>
      </footer>
    </form>
  );
}

function FileImportDialog({ columns, primaryColumn, existingRecords, onImport, onClose, busy, error }) {
  const tr = useTranslation();
  useEffect(() => {
    const close = event => { if (event.key === "Escape" && !busy) onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose, busy]);

  return (
    <div className="app-menu-dialog-backdrop" onMouseDown={e => { if (!busy && e.target === e.currentTarget) onClose(); }}>
      <section className="app-menu-dialog app-action-dialog" role="dialog" aria-modal="true" aria-label={tr("从文件导入")}>
        <header className="app-menu-dialog-header">
          <div className="app-action-heading">
            <h2>{tr("从文件导入")}</h2>
          </div>
          <button type="button" className="icon-button" disabled={busy} aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={18} /></button>
        </header>
        {error && <p className="hub-error app-action-error" role="alert">{error}</p>}
        <FileImportForm
          columns={columns}
          primaryColumn={primaryColumn}
          existingRecords={existingRecords}
          onImport={onImport}
          onClose={onClose}
          busy={busy}
        />
      </section>
    </div>
  );
}

// MenuActionDialog runs one of the app's own actions from the menu's toolbar or batch bar.
function MenuActionDialog({ app, action, initialValues = null, fileImport = null, onClose, onFinished }) {
  const tr = useTranslation();
  const [mode, setMode] = useState("manual");
  const [values, setValues] = useState(() => ({
    ...Object.fromEntries((action.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default])),
    ...(initialValues || {}),
  }));
  const [instances, setInstances] = useState(null);
  const [appInfo, setAppInfo] = useState(null);
  const [runId, setRunId] = useState(""), [busy, setBusy] = useState(false), [error, setError] = useState("");
  const [run, setRun] = useState(null);
  const finishedRef = useRef(onFinished);
  useEffect(() => { finishedRef.current = onFinished; }, [onFinished]);
  useEffect(() => {
    const close = event => { if (event.key === "Escape" && !busy && !fileImport?.busy && !runId) onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose, busy, fileImport, runId]);
  useEffect(() => {
    if (!(action.inputs || []).some(i => i.type === "instances")) return;
    hubApi("/instances").then(r => setInstances(r.instances || r || [])).catch(() => setInstances([]));
  }, [action]);
  useEffect(() => {
    hubApi("/apps").then(d => {
      setAppInfo((d.apps || []).find(a => a.name === app) || null);
    }).catch(() => setAppInfo(null));
  }, [app, action]);
  const description = action.description || appInfo?.actions?.find(a => a.id === action.action)?.description || "";
  const openWindow = async id => {
    const target = appInfo?.actions?.find(a => a.id === action.action);
    try {
      await openAppWindow(appInfo || { name: app, title: action.title }, target || { id: action.action }, id);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  };
  const start = async event => {
    if (event) event.preventDefault();
    setBusy(true);
    setError("");
    setRun(null);
    setRunId("");
    try {
      const id = (await hubApi("/apps/run", { name: app, action: action.action, inputs: values, client_mode: hostClientMode() })).id;
      setRunId(id);
      await openWindow(id);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };
  useEffect(() => {
    if (!runId) return;
    let live = true, timer;
    const poll = async () => {
      try {
        const d = await hubApi("/apps/runs");
        if (!live) return;
        const found = (d.runs || []).find(r => r.id === runId);
        if (found) {
          setRun(found);
          if (found.state !== "running") {
            if (finishedRef.current) finishedRef.current(found);
            return;
          }
        }
      } catch {
      }
      if (live) timer = setTimeout(poll, 1500);
    };
    poll();
    return () => { live = false; clearTimeout(timer); };
  }, [runId]);
  const running = Boolean(runId) && (!run || run.state === "running");
  const canSwitchFile = Boolean(fileImport) && !running && !run;
  const shownError = mode === "file" ? (fileImport?.error || "") : error;
  const toBackground = () => {
    if (runId) addBackgroundRun({ app, action: action.action, runId, title: appInfo?.title || action.title, actionTitle: action.title, window: appInfo?.actions?.find(a => a.id === action.action)?.window || null });
    onClose();
  };
  return (
    <div className="app-menu-dialog-backdrop" onMouseDown={event => {
      if (event.target === event.currentTarget && !runId && !busy && !fileImport?.busy) onClose();
    }}>
      <section className="app-menu-dialog app-action-dialog" role="dialog" aria-modal="true" aria-label={tr(action.title)}>
        <header className="app-menu-dialog-header">
          <div className="app-action-heading">
            <h2>{tr(action.title)}</h2>
            {description && <p className="app-action-description">{tr(description)}</p>}
          </div>
          <button type="button" className="icon-button" disabled={busy || Boolean(fileImport?.busy)} aria-label={tr("关闭")} title={tr("关闭")} onClick={running ? toBackground : onClose}><X size={18} /></button>
        </header>
        {canSwitchFile && (
          <div className="app-action-tabs" role="tablist">
            <button type="button" role="tab" aria-selected={mode === "manual"} className={`app-action-tab${mode === "manual" ? " active" : ""}`}
              disabled={busy || Boolean(fileImport?.busy)} onClick={() => setMode("manual")}>
              {tr("手动填写")}
            </button>
            <button type="button" role="tab" aria-selected={mode === "file"} className={`app-action-tab${mode === "file" ? " active" : ""}`}
              disabled={busy || Boolean(fileImport?.busy)} onClick={() => setMode("file")}>
              <FileUp size={13} aria-hidden="true" />{tr("从文件导入")}
            </button>
          </div>
        )}
        {shownError && <p className="hub-error app-action-error" role="alert">{shownError}</p>}
        {running
          ? (
            <>
              <div className="app-action-body app-action-waiting">
                <p className="app-status" role="status"><LoaderCircle size={16} className="spin" aria-hidden="true" />{tr("等待执行中…")}</p>
                {run?.question
                  ? <p className="field-help">{tr("应用正在等待回答：{0}", tr(run.question.title))}</p>
                  : run?.status ? <p className="field-help">{run.status}</p> : null}
                <p className="field-help">{tr("执行过程在应用窗口中显示。")}</p>
              </div>
              <footer className="app-action-footer">
                <button className="quiet-button" type="button" onClick={toBackground}>{tr("后台运行")}</button>
                <button className="primary" type="button" onClick={() => openWindow(runId)}><AppWindowIcon size={14} />{tr("打开应用窗口")}</button>
              </footer>
            </>
          )
          : run
            ? (
              <>
                <div className="app-action-body app-action-result">
                  {run.state === "succeeded"
                    ? <p className="app-action-success"><CheckCircle2 size={18} aria-hidden="true" />{tr("执行成功")}</p>
                    : <p className="hub-error" role="alert"><XCircle size={16} aria-hidden="true" />{localizeBackendMessage(run.error || tr("执行失败"), tr)}</p>}
                </div>
                <footer className="app-action-footer">
                  {run.state === "succeeded"
                    ? <button className="primary" type="button" onClick={onClose}>{tr("确定")}</button>
                    : (
                      <>
                        <button className="quiet-button" type="button" onClick={onClose}>{tr("关闭")}</button>
                        <button className="primary" type="button" disabled={busy} onClick={start}><RefreshCw size={14} />{tr("再试一次")}</button>
                      </>
                    )}
                </footer>
              </>
            )
            : mode === "file" && fileImport
              ? (
                <FileImportForm
                  columns={fileImport.columns}
                  primaryColumn={fileImport.primaryColumn}
                  existingRecords={fileImport.existingRecords}
                  onImport={fileImport.onImport}
                  onClose={onClose}
                  busy={fileImport.busy}
                />
              )
              : (
                <form className="app-action-form" onSubmit={start}>
                  {(action.inputs || []).length > 0 && (
                    <div className="app-action-body">
                      {(action.inputs || []).map(input => (
                        <InputField key={input.id} input={input} value={values[input.id]} instances={instances}
                          onChange={v => setValues(current => ({ ...current, [input.id]: v }))} />
                      ))}
                    </div>
                  )}
                  <footer className="app-action-footer">
                    <button className="quiet-button" type="button" onClick={onClose}>{tr("取消")}</button>
                    <button className="primary" type="submit" disabled={busy}><ActionIcon name={action.icon} size={14} />{tr("开始运行")}</button>
                  </footer>
                </form>
              )}
      </section>
    </div>
  );
}

// AppMenuPage shows one menu's records with a two-tier control hierarchy:
// 1. Page Action Bar (metadata + create/import/refresh)
// 2. Unified Table Control Bar (switches in-place between search+filter+export and batch actions).
export function AppMenuPage({ app, menu, active = true }) {
  const tr = useTranslation();
  const [state, setState] = useState({ loading: true, data: null, error: "" });
  const [query, setQuery] = useState("");
  const [filters, setFilters] = useState({});
  const [sortState, setSortState] = useState(null);
  const [drawer, setDrawer] = useState(null);
  const [importOpen, setImportOpen] = useState(false);
  const [actionModal, setActionModal] = useState(null);
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState(() => new Set());
  const [batchConfirm, setBatchConfirm] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const load = React.useCallback(async () => {
    try {
      const data = await hubApi(`/apps/menus/${encodeURIComponent(app)}/${encodeURIComponent(menu)}`);
      setState({ loading: false, data, error: "" });
    } catch (e) {
      setState({ loading: false, data: null, error: e.message });
    }
  }, [app, menu]);
  useEffect(() => { load(); }, [load]);
  useEffect(() => {
    setQuery("");
    setFilters({});
    setSortState(null);
    setDrawer(null);
    setImportOpen(false);
    setActionModal(null);
    setSelected(new Set());
    setBatchConfirm(false);
    setError("");
    setNotice("");
  }, [app, menu]);
  usePageShown(active, load);

  const refreshing = state.data?.refreshing || "";
  useEffect(() => {
    if (!active || !refreshing) return undefined;
    const timer = setInterval(load, 2000);
    return () => clearInterval(timer);
  }, [active, refreshing, load]);

  const columns = useMemo(() => state.data?.view.columns || [], [state.data]);
  const visible = useMemo(() => columns.filter(c => !c.hidden), [columns]);
  const editableColumns = useMemo(() => {
    const list = columns.filter(c => !c.readonly && (!c.hidden || c.editable));
    return list.length > 0 ? list : columns.filter(c => !c.readonly);
  }, [columns]);
  const filterColumns = useMemo(() => columns.filter(c => c.filterable), [columns]);
  const toolbarActions = useMemo(() => (state.data?.view.actions || []).filter(a => a.scope !== "batch"), [state.data]);
  const batchActions = useMemo(() => (state.data?.view.actions || []).filter(a => a.scope === "batch"), [state.data]);
  const hasMergedFileImport = useMemo(() => toolbarActions.some(a => a.file_import), [toolbarActions]);
  const primaryColumn = visible[0] || columns[0] || null;

  const filterOptions = useMemo(() => {
    const records = state.data?.records || [];
    const out = {};
    for (const c of filterColumns) {
      if (c.kind === "bool") continue;
      const declared = Array.isArray(c.filter_options)
        ? c.filter_options.map(v => String(v).trim()).filter(Boolean)
        : [];
      const declaredSet = new Set(declared);
      const extra = new Set();
      for (const r of records) {
        if (isEmpty(r[c.key])) continue;
        const val = String(r[c.key]);
        if (!declaredSet.has(val)) extra.add(val);
      }
      out[c.key] = [
        ...declared,
        ...[...extra].sort((a, b) => a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" })),
      ];
    }
    return out;
  }, [filterColumns, state.data]);

  const summaryStats = useMemo(() => {
    const records = state.data?.records || [];
    return filterColumns
      .filter(c => c.kind === "bool" || c.tone === "danger")
      .map(c => ({
        column: c,
        count: records.filter(r => (c.kind === "bool" ? r[c.key] === true : !isEmpty(r[c.key]) && String(r[c.key]) !== "无")).length,
      }))
      .filter(item => item.column.tone !== "danger" || item.count > 0);
  }, [filterColumns, state.data]);

  const rows = useMemo(() => {
    const data = state.data;
    if (!data) return [];
    let list = data.records.map((record, i) => ({ record, index: data.indexes?.[i] ?? i }));
    const needle = query.trim().toLowerCase();
    if (needle) {
      list = list.filter(r => searchable(columns, r.record).includes(needle));
    }
    for (const c of filterColumns) {
      const f = filters[c.key];
      if (!f) continue;
      if (c.kind === "bool") {
        list = list.filter(r => (f === "true" ? r.record[c.key] === true : r.record[c.key] !== true));
      } else {
        list = list.filter(r => String(r.record[c.key] ?? "") === f);
      }
    }
    if (sortState) {
      const col = columns.find(c => c.key === sortState.key);
      if (col) {
        list = [...list].sort((a, b) => compareRecords(a, b, col, sortState.order));
      }
    }
    return list;
  }, [state.data, columns, query, filterColumns, filters, sortState]);

  const visibleIndexes = useMemo(() => rows.map(r => r.index), [rows]);
  const visibleIndexSet = useMemo(() => new Set(visibleIndexes), [visibleIndexes]);
  useEffect(() => {
    setSelected(current => {
      if (current.size === 0) return current;
      const pruned = new Set([...current].filter(idx => visibleIndexSet.has(idx)));
      return pruned.size === current.size ? current : pruned;
    });
  }, [visibleIndexSet]);

  const act = async (body, done) => {
    setBusy(true); setError(""); setNotice("");
    try {
      const reply = await hubApi(`/apps/menus/${encodeURIComponent(app)}/${encodeURIComponent(menu)}`, body);
      setState({ loading: false, data: reply, error: "" });
      if (done) done(reply);
      return true;
    } catch (e) {
      if (e.status === 409) {
        setError(tr("记录已变化，请刷新后重试"));
        await load();
      } else {
        setError(localizeBackendMessage(e.message, tr));
      }
      return false;
    } finally {
      setBusy(false);
    }
  };

  const openAddDrawer = () => {
    setError("");
    setDrawer({ mode: "add", index: null, values: valuesOf(editableColumns, null), deleting: false });
  };

  const openEditDrawer = (index, record) => {
    setError("");
    setDrawer({ mode: "edit", index, values: valuesOf(editableColumns, record), deleting: false });
  };

  const openDetailDrawer = index => {
    setError("");
    setDrawer({ mode: "detail", index, values: null, deleting: false });
  };

  const submitRecord = async event => {
    event.preventDefault();
    if (!drawer || !state.data) return;
    const payload = {};
    for (const c of editableColumns) {
      const val = drawer.values[c.key];
      if (c.secret && drawer.mode === "edit" && isEmpty(val)) {
        continue;
      }
      payload[c.key] = val;
    }
    const body = { action: drawer.mode === "add" ? "insert" : "update", revision: state.data.revision, values: payload };
    if (drawer.mode === "edit") body.index = drawer.index;
    if (await act(body, () => setDrawer(null))) {
      setNotice(tr("已保存"));
    }
  };

  const submitFileImport = async items => {
    if (!state.data || !items.length) return;
    if (await act({ action: "insert-many", revision: state.data.revision, items }, () => { setImportOpen(false); setActionModal(null); })) {
      setNotice(tr("已导入 {0} 条记录。", items.length));
    }
  };

  const removeOne = async index => {
    if (!state.data) return;
    if (await act({ action: "delete", index, revision: state.data.revision }, () => { setDrawer(null); setSelected(new Set()); })) {
      setNotice(tr("已删除。"));
    }
  };

  const removeSelected = async () => {
    if (!selected.size || !state.data) return;
    const targets = [...selected].filter(idx => visibleIndexSet.has(idx));
    if (!targets.length) return;
    if (await act({ action: "delete-many", indexes: targets, revision: state.data.revision }, () => {
      setSelected(new Set());
      setBatchConfirm(false);
    })) {
      setNotice(tr("已删除 {0} 条记录。", targets.length));
    } else {
      setBatchConfirm(false);
    }
  };

  const selectedRows = useMemo(() => rows.filter(r => selected.has(r.index)), [rows, selected]);

  const runBatchAction = action => {
    const initialValues = {};
    if (action.selection_input && action.selection_field) {
      initialValues[action.selection_input] = selectedRows
        .map(r => r.record[action.selection_field])
        .filter(v => !isEmpty(v))
        .map(String);
    }
    setActionModal({ action, initialValues });
  };

  const copySelected = async () => {
    if (!primaryColumn) return;
    const text = selectedRows
      .map(r => r.record[primaryColumn.key])
      .filter(v => !isEmpty(v))
      .map(v => String(v) + (primaryColumn.suffix || ""))
      .join("\n");
    if (!text) return;
    if (await copyToClipboard(text)) {
      setNotice(tr("已复制"));
    }
  };

  const toggleSort = key => {
    setSortState(current => {
      if (!current || current.key !== key) return { key, order: "desc" };
      if (current.order === "desc") return { key, order: "asc" };
      return null;
    });
  };

  const allVisibleSelected = visibleIndexes.length > 0 && visibleIndexes.every(idx => selected.has(idx));
  const someVisibleSelected = visibleIndexes.some(idx => selected.has(idx));
  const toggleAll = () => {
    setSelected(current => {
      const next = new Set(current);
      if (allVisibleSelected) {
        visibleIndexes.forEach(idx => next.delete(idx));
      } else {
        visibleIndexes.forEach(idx => next.add(idx));
      }
      return next;
    });
  };
  const toggleOne = index => {
    setSelected(current => {
      const next = new Set(current);
      if (next.has(index)) next.delete(index);
      else next.add(index);
      return next;
    });
  };

  if (state.loading) return <div className="hub-panel app-menu-panel"><p className="app-menu-status">{tr("正在加载…")}</p></div>;
  if (state.error) return <div className="hub-panel"><div className="hub-callout error">{state.error}</div></div>;
  const { data } = state;
  const total = data.records.length;
  const hasFilters = Boolean(query.trim()) || Object.values(filters).some(Boolean);
  const locked = busy || Boolean(data.refreshing);
  const detailRecord = drawer?.mode === "detail"
    ? data.records.find((_, i) => (data.indexes?.[i] ?? i) === drawer.index) || null
    : null;
  const exportTargetRows = selected.size > 0 ? selectedRows : rows;

  return (
    <div className="hub-panel app-menu-panel">
      {/* Tier 1: Page Action Bar */}
      <div className="app-menu-header-bar">
        <div className="app-menu-meta">
          <span className="hub-badge">{tr("{0} 条记录", hasFilters ? `${rows.length} / ${total}` : total)}</span>
          <span className="app-menu-source" title={data.view.store}>{data.app_title}</span>
          {total > 0 && summaryStats.map(({ column, count }) => (
            <span key={column.key} className={`app-menu-stat-tag${column.tone === "danger" ? " danger" : ""}`}>
              <span>{tr(column.title)}</span>
              <strong>{count}</strong>
            </span>
          ))}
        </div>
        <div className="app-menu-actions">
          {toolbarActions.map(item => (
            <button key={item.id} type="button" className={item.primary ? "primary" : "quiet-button"} disabled={locked}
              onClick={() => { setError(""); setActionModal({ action: item, initialValues: null }); }}>
              <ActionIcon name={item.icon} size={14} />{tr(item.title)}
            </button>
          ))}
          {!hasMergedFileImport && (
            <button type="button" className="quiet-button" disabled={locked} onClick={() => { setError(""); setImportOpen(true); }}>
              <FileUp size={14} />{tr("从文件导入")}
            </button>
          )}
          {data.view.creatable !== false && (
            <button type="button" className="quiet-button" disabled={locked} onClick={openAddDrawer}>
              <Plus size={14} />{tr("添加")}
            </button>
          )}
          <button type="button" className="icon-button" onClick={load} aria-label={tr("刷新")} title={tr("刷新")}><RefreshCw size={16} /></button>
        </div>
      </div>

      {data.refreshing && <p className="hub-notice" role="status">{tr("正在检测…")}</p>}
      {data.refresh_error && <p className="hub-error" role="alert">{localizeBackendMessage(data.refresh_error, tr)}</p>}
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && !drawer && !importOpen && !actionModal?.action?.file_import && <p className="hub-error" role="alert">{error}</p>}

      {/* Tier 2: Unified Table Control Bar (Search/Filter/Export <-> Batch Actions in place) */}
      {(total > 0 || selected.size > 0) && (
        selected.size > 0 ? (
          <div className="app-menu-control-bar is-batch">
            <div className="app-menu-control-left">
              <strong className="app-menu-batch-count">{tr("已选择 {0} 项", selected.size)}</strong>
              <button type="button" className="quiet-button" disabled={locked} onClick={() => { setSelected(new Set()); setBatchConfirm(false); }}>
                {tr("取消选择")}
              </button>
            </div>
            <div className="app-menu-control-right">
              {batchConfirm ? (
                <>
                  <button type="button" className="quiet-button" disabled={locked} onClick={() => setBatchConfirm(false)}>{tr("取消")}</button>
                  <button type="button" className="primary danger" disabled={locked} onClick={removeSelected}>{tr("确认删除")}</button>
                </>
              ) : (
                <>
                  {batchActions.map(item => (
                    <button key={item.id} type="button" className="primary" disabled={locked} onClick={() => runBatchAction(item)}>
                      <ActionIcon name={item.icon} size={14} />{tr(item.title)}
                    </button>
                  ))}
                  {primaryColumn && (
                    <button type="button" className="quiet-button" disabled={locked} onClick={copySelected}>
                      <Copy size={14} />{tr("复制账号")}
                    </button>
                  )}
                  <button type="button" className="quiet-button" disabled={locked} onClick={() => exportRowsJSON(`${app}-${menu}.json`, data.view.columns, exportTargetRows)}>
                    <FileJson size={14} />{tr("导出 JSON")}
                  </button>
                  <button type="button" className="quiet-button" disabled={locked} onClick={() => exportRowsCSV(`${app}-${menu}.csv`, visible, exportTargetRows)}>
                    <Download size={14} />{tr("导出 CSV")}
                  </button>
                  <button type="button" className="quiet-button" disabled={locked} onClick={() => setBatchConfirm(true)}>
                    <Trash2 size={14} />{tr("批量删除")}
                  </button>
                </>
              )}
            </div>
          </div>
        ) : (
          <div className="app-menu-control-bar">
            <div className="app-menu-control-left">
              <label className="app-menu-search">
                <Search size={14} aria-hidden="true" />
                <input type="search" value={query} onChange={e => setQuery(e.target.value)}
                  placeholder={tr("搜索")} aria-label={tr("搜索")} />
              </label>
              {filterColumns.map(c => {
                const activeFilter = Boolean(filters[c.key]);
                return (
                  <label key={c.key} className={`app-menu-filter${activeFilter ? " is-active" : ""}`}>
                    <span>{tr(c.title)}</span>
                    <select aria-label={tr(c.title)} value={filters[c.key] || ""} onChange={e => setFilters(cur => ({ ...cur, [c.key]: e.target.value }))}>
                      <option value="">{tr("全部")}</option>
                      {c.kind === "bool" ? (
                        <>
                          <option value="true">{tr("是")}</option>
                          <option value="false">{tr("否")}</option>
                        </>
                      ) : (filterOptions[c.key] || []).map(opt => (
                        <option key={opt} value={opt}>{opt}{c.suffix || ""}</option>
                      ))}
                    </select>
                  </label>
                );
              })}
              {hasFilters && (
                <button type="button" className="quiet-button" onClick={() => { setQuery(""); setFilters({}); }}>
                  {tr("清除筛选")}
                </button>
              )}
            </div>
            <div className="app-menu-control-right">
              <button type="button" className="quiet-button" disabled={exportTargetRows.length === 0} onClick={() => exportRowsJSON(`${app}-${menu}.json`, data.view.columns, exportTargetRows)}>
                <FileJson size={14} />{tr("导出 JSON")}
              </button>
              <button type="button" className="quiet-button" disabled={exportTargetRows.length === 0} onClick={() => exportRowsCSV(`${app}-${menu}.csv`, visible, exportTargetRows)}>
                <Download size={14} />{tr("导出 CSV")}
              </button>
            </div>
          </div>
        )
      )}

      {total === 0 ? (
        <div className="app-menu-empty">
          <Table2 size={22} aria-hidden="true" />
          <p>{data.view.empty || tr("还没有数据")}</p>
        </div>
      ) : rows.length === 0 ? (
        <div className="app-menu-empty">
          <Search size={22} aria-hidden="true" />
          <p>{tr("没有匹配的记录")}</p>
        </div>
      ) : (
        <div className="app-menu-table-wrap">
          <table className="app-menu-table">
            <thead>
              <tr>
                <th scope="col" className="app-menu-check-col">
                  <SelectCheck
                    checked={allVisibleSelected}
                    indeterminate={someVisibleSelected && !allVisibleSelected}
                    onChange={toggleAll}
                    disabled={locked || rows.length === 0}
                    label={tr("全选")}
                  />
                </th>
                {visible.map(c => {
                  const sorted = sortState?.key === c.key ? sortState.order : "";
                  return (
                    <th key={c.key} scope="col">
                      <button type="button" className={`app-menu-sort-btn${sorted ? " active" : ""}`} onClick={() => toggleSort(c.key)}>
                        <span>{tr(c.title)}</span>
                        {sorted === "asc" ? <ArrowUp size={12} aria-hidden="true" />
                          : sorted === "desc" ? <ArrowDown size={12} aria-hidden="true" />
                          : <ArrowUpDown size={12} aria-hidden="true" />}
                      </button>
                    </th>
                  );
                })}
                <th scope="col" className="app-menu-actions-col">{tr("操作")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map(row => (
                <tr
                  key={row.index}
                  className={selected.has(row.index) ? "is-selected" : undefined}
                  onClick={event => {
                    if (event.target.closest("button, a, input, select, textarea, label")) return;
                    openDetailDrawer(row.index);
                  }}
                >
                  <td className="app-menu-check-col">
                    <SelectCheck checked={selected.has(row.index)} onChange={() => toggleOne(row.index)} disabled={locked} label={tr("选择")} />
                  </td>
                  {visible.map(c => <td key={c.key}><Cell column={c} value={row.record[c.key]} /></td>)}
                  <td className="app-menu-actions-col">
                    <div className="app-menu-row-actions">
                      <button type="button" className="icon-button" aria-label={tr("查看")} title={tr("查看")}
                        onClick={() => openDetailDrawer(row.index)}>
                        <FileText size={14} />
                      </button>
                      <button type="button" className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={locked}
                        onClick={() => openEditDrawer(row.index, row.record)}>
                        <Pencil size={14} />
                      </button>
                      <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={locked}
                        onClick={() => { setError(""); setDrawer({ mode: "detail", index: row.index, values: null, deleting: true }); }}>
                        <Trash2 size={14} />
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {detailRecord && (
        <DetailDrawer
          columns={columns}
          primaryColumn={primaryColumn}
          record={detailRecord}
          locked={locked}
          busy={busy}
          deleting={Boolean(drawer.deleting)}
          rowActions={batchActions}
          onRunRowAction={(action, rec) => {
            const initialValues = {};
            if (action.selection_input && action.selection_field && !isEmpty(rec?.[action.selection_field])) {
              initialValues[action.selection_input] = [String(rec[action.selection_field])];
            }
            setDrawer(null);
            setActionModal({ action, initialValues });
          }}
          onAskDelete={() => setDrawer(cur => (cur ? { ...cur, deleting: true } : cur))}
          onCancelDelete={() => setDrawer(cur => (cur ? { ...cur, deleting: false } : cur))}
          onConfirmDelete={() => removeOne(drawer.index)}
          onEdit={() => openEditDrawer(drawer.index, detailRecord)}
          onClose={() => setDrawer(null)}
        />
      )}

      {(drawer?.mode === "add" || drawer?.mode === "edit") && (
        <RecordDrawer
          columns={editableColumns}
          mode={drawer.mode}
          values={drawer.values}
          onChange={(key, value) => setDrawer(cur => (cur ? { ...cur, values: { ...cur.values, [key]: value } } : cur))}
          onSubmit={submitRecord}
          onClose={() => setDrawer(null)}
          busy={busy}
          error={error}
        />
      )}

      {importOpen && (
        <FileImportDialog
          columns={columns}
          primaryColumn={primaryColumn}
          existingRecords={data.records}
          onImport={submitFileImport}
          onClose={() => setImportOpen(false)}
          busy={busy}
          error={error}
        />
      )}

      {actionModal && (
        <MenuActionDialog
          app={app}
          action={actionModal.action}
          initialValues={actionModal.initialValues}
          fileImport={actionModal.action.file_import ? {
            columns,
            primaryColumn,
            existingRecords: data.records,
            onImport: submitFileImport,
            busy,
            error,
          } : null}
          onClose={() => setActionModal(null)}
          onFinished={load}
        />
      )}
    </div>
  );
}
