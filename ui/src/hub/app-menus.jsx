import React, { useEffect, useMemo, useState } from "react";
import { Check, Copy, Database, Eye, EyeOff, KeyRound, Mail, Pencil, Plus, RefreshCw, Search, Shield, Table2, Trash2, Users } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import "./app-menus.css";

// Menus an app adds to the Hub (contributes.menus in app.json). The Hub polls
// the enabled apps' menu list; useAppMenus is the single source every nav
// item and page reads, so enabling, disabling or hot-reloading an app's
// app.json is reflected within one poll without a Hub restart.
const icons = { users: Users, key: KeyRound, database: Database, table: Table2, mail: Mail, shield: Shield };

export function useAppMenus() {
  const [menus, setMenus] = useState([]);
  const [ready, setReady] = useState(false);
  const revisionRef = React.useRef("");
  useEffect(() => {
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
  }, []);
  return { menus, ready };
}

export function menuIcon(id) {
  return icons[id] || Table2;
}

const isEmpty = value => value === undefined || value === null || value === "";
const pad = n => String(n).padStart(2, "0");

// A stored time shown as "2026-12-05 19:38"; the full local time is the title.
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

// A secret stays hidden until asked for, and can be copied without showing it.
function SecretCell({ value }) {
  const tr = useTranslation();
  const [shown, setShown] = useState(false);
  const [copied, setCopied] = useState(false);
  if (isEmpty(value)) return <Dash />;
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(String(value));
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard access can be refused; the eye still shows the value.
    }
  };
  return (
    <span className={`app-menu-secret ${shown ? "shown" : ""}`}>
      <code>{shown ? String(value) : "••••••••"}</code>
      <button type="button" className="icon-button" onClick={() => setShown(s => !s)}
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

function Cell({ column, value }) {
  if (isEmpty(value)) return <Dash />;
  if (column.secret) return <SecretCell value={value} />;
  if (column.kind === "bool") {
    return value
      ? <span className="app-menu-bool"><Check size={14} aria-hidden="true" /></span>
      : <Dash />;
  }
  if (column.kind === "datetime") {
    const time = formatDateTime(value);
    return time ? <time className="app-menu-time" dateTime={String(value)} title={time.title}>{time.text}</time> : <span className="app-menu-text">{String(value)}</span>;
  }
  const text = String(value) + (column.suffix || "");
  // Only http(s) addresses become links; anything else stays plain text.
  if (column.kind === "url" && /^https?:\/\//i.test(String(value))) {
    return <a className="app-menu-link" href={String(value)} target="_blank" rel="noreferrer" title={text}>{text}</a>;
  }
  return <span className="app-menu-text" title={text}>{text}</span>;
}

// What the search box matches: every shown column except the secrets.
const searchable = (columns, record) => columns
  .filter(c => !c.secret)
  .map(c => {
    const value = record[c.key];
    if (isEmpty(value)) return "";
    if (c.kind === "datetime") return formatDateTime(value)?.text || String(value);
    return String(value) + (c.suffix || "");
  })
  .join("\n")
  .toLowerCase();

// The form values of one record: booleans as booleans, everything else as text.
const valuesOf = (columns, record) => Object.fromEntries(columns.map(c => {
  const value = record?.[c.key];
  if (c.kind === "bool") return [c.key, value === true];
  return [c.key, isEmpty(value) ? "" : String(value)];
}));

function RecordForm({ columns, form, setForm, title, onSubmit, onCancel, busy }) {
  const tr = useTranslation();
  const set = (key, value) => setForm({ ...form, values: { ...form.values, [key]: value } });
  return (
    <form className="app-menu-form" onSubmit={onSubmit}>
      <p className="app-menu-form-title">{title}</p>
      {columns.map(c => (
        <label key={c.key} className="app-menu-field">
          <span>{tr(c.title)}</span>
          {c.kind === "bool" ? (
            <input type="checkbox" checked={form.values[c.key] === true} onChange={e => set(c.key, e.target.checked)} />
          ) : (
            <input type={c.secret ? "password" : "text"} autoComplete="off" value={form.values[c.key] ?? ""}
              onChange={e => set(c.key, e.target.value)} />
          )}
        </label>
      ))}
      <div className="hub-form-actions">
        <button className="quiet-button" type="button" onClick={onCancel}>{tr("取消")}</button>
        <button className="primary" type="submit" disabled={busy}>{tr("保存")}</button>
      </div>
    </form>
  );
}

// AppMenuPage shows one menu's records from the app's own store and lets the
// person add, change and remove them; the app's code never runs here.
export function AppMenuPage({ app, menu }) {
  const tr = useTranslation();
  const [state, setState] = useState({ loading: true, data: null, error: "" });
  const [query, setQuery] = useState("");
  // form: { index, values, deleting }; index null adds a record.
  const [form, setForm] = useState(null);
  const [busy, setBusy] = useState(false);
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
  useEffect(() => { setQuery(""); setForm(null); setError(""); setNotice(""); }, [app, menu]);

  const columns = state.data?.view.columns || [];
  const rows = useMemo(() => {
    const data = state.data;
    if (!data) return [];
    const all = data.records.map((record, i) => ({ record, index: data.indexes?.[i] ?? i }));
    const needle = query.trim().toLowerCase();
    return needle ? all.filter(r => searchable(columns, r.record).includes(needle)) : all;
  }, [state.data, columns, query]);

  const act = async (body, done) => {
    setBusy(true); setError(""); setNotice("");
    try {
      const reply = await hubApi(`/apps/menus/${encodeURIComponent(app)}/${encodeURIComponent(menu)}`, body);
      setState({ loading: false, data: reply, error: "" });
      if (done) done();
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
  const submit = async event => {
    event.preventDefault();
    if (!form) return;
    const body = { action: form.index === null ? "insert" : "update", revision: state.data.revision, values: form.values };
    if (form.index !== null) body.index = form.index;
    if (await act(body, () => setForm(null))) setNotice(tr("已保存"));
  };
  const remove = async () => {
    if (!form || form.index === null) return;
    if (await act({ action: "delete", index: form.index, revision: state.data.revision }, () => setForm(null))) {
      setNotice(tr("已删除。"));
    }
  };

  if (state.loading) return <div className="hub-panel app-menu-panel"><p className="app-menu-status">{tr("正在加载…")}</p></div>;
  if (state.error) return <div className="hub-panel"><div className="hub-callout error">{state.error}</div></div>;
  const { data } = state;
  const total = data.records.length;
  const colSpan = columns.length + 1;
  return (
    <div className="hub-panel app-menu-panel">
      <div className="app-menu-toolbar">
        <div className="app-menu-meta">
          <span className="hub-badge">{tr("{0} 条记录", query.trim() ? rows.length : total)}</span>
          <span className="app-menu-source">
            {data.app_title} · <code>{data.view.store}</code>
          </span>
        </div>
        <div className="app-menu-actions">
          <label className="app-menu-search">
            <Search size={14} aria-hidden="true" />
            <input type="search" value={query} onChange={e => setQuery(e.target.value)}
              placeholder={tr("搜索")} aria-label={tr("搜索")} />
          </label>
          <button type="button" className="quiet-button" disabled={busy}
            onClick={() => setForm({ index: null, values: valuesOf(columns, null) })}>
            <Plus size={14} />{tr("添加")}
          </button>
          <button type="button" className="icon-button" onClick={load} aria-label={tr("刷新")} title={tr("刷新")}><RefreshCw size={16} /></button>
        </div>
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {total === 0 && !form ? (
        <div className="app-menu-empty">
          <Table2 size={22} aria-hidden="true" />
          <p>{data.view.empty || tr("还没有数据")}</p>
        </div>
      ) : rows.length === 0 && !form ? (
        <div className="app-menu-empty">
          <Search size={22} aria-hidden="true" />
          <p>{tr("没有匹配的记录")}</p>
        </div>
      ) : (
        <div className="app-menu-table-wrap">
          <table className="app-menu-table">
            <thead>
              <tr>
                {columns.map(c => <th key={c.key} scope="col">{tr(c.title)}</th>)}
                <th scope="col" className="app-menu-actions-col">{tr("操作")}</th>
              </tr>
            </thead>
            <tbody>
              {form && form.index === null && (
                <tr className="app-menu-form-row">
                  <td colSpan={colSpan}>
                    <RecordForm columns={columns} form={form} setForm={setForm} title={tr("新增记录")}
                      onSubmit={submit} onCancel={() => setForm(null)} busy={busy} />
                  </td>
                </tr>
              )}
              {rows.map(row => (
                <React.Fragment key={row.index}>
                  <tr>
                    {columns.map(c => <td key={c.key}><Cell column={c} value={row.record[c.key]} /></td>)}
                    <td>
                      <div className="app-menu-row-actions">
                        <button type="button" className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={busy}
                          onClick={() => setForm({ index: row.index, values: valuesOf(columns, row.record) })}>
                          <Pencil size={14} />
                        </button>
                        <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={busy}
                          onClick={() => setForm({ index: row.index, deleting: true })}>
                          <Trash2 size={14} />
                        </button>
                      </div>
                    </td>
                  </tr>
                  {form && form.index === row.index && form.deleting && (
                    <tr className="app-menu-form-row">
                      <td colSpan={colSpan}>
                        <div className="hub-item-form app-menu-confirm">
                          <p className="field-help">{tr("删除这条记录？")}</p>
                          <div className="hub-form-actions">
                            <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                            <button className="primary danger" type="button" disabled={busy} onClick={remove}>{tr("确认删除")}</button>
                          </div>
                        </div>
                      </td>
                    </tr>
                  )}
                  {form && form.index === row.index && !form.deleting && (
                    <tr className="app-menu-form-row">
                      <td colSpan={colSpan}>
                        <RecordForm columns={columns} form={form} setForm={setForm} title={tr("编辑")}
                          onSubmit={submit} onCancel={() => setForm(null)} busy={busy} />
                      </td>
                    </tr>
                  )}
                </React.Fragment>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
