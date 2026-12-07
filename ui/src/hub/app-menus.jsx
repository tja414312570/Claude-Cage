import React, { useEffect, useMemo, useRef, useState } from "react";
import { AppWindow as AppWindowIcon, Check, CheckCircle2, Copy, Database, Eye, EyeOff, FileText, KeyRound, LoaderCircle, Mail, Pencil, Play, Plus, RefreshCw, Search, Shield, Table2, Trash2, Users, X, XCircle } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { copyToClipboard } from "./clipboard.mjs";
import { InputField, openAppWindow } from "./apps";
import { addBackgroundRun } from "./app-background.mjs";
import { usePageShown } from "./page-cache.mjs";
import "./app-menus.css";

// Menus an app adds to the Hub (contributes.menus in app.json). The Hub polls
// the enabled apps' menu list; useAppMenus is the single source every nav
// item and page reads, so enabling, disabling or hot-reloading an app's
// app.json is reflected within one poll without a Hub restart.
const icons = { users: Users, key: KeyRound, database: Database, table: Table2, mail: Mail, shield: Shield };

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
    if (await copyToClipboard(value)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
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
  if (typeof value === "object") return <code className="app-menu-json">{JSON.stringify(value)}</code>;
  if (column.kind === "bool") {
    // A known false is not the same as a value the record does not have, so
    // it gets its own mark instead of the dash an empty value shows.
    return value
      ? <span className="app-menu-bool"><Check size={14} aria-hidden="true" /></span>
      : <span className="app-menu-bool off"><X size={14} aria-hidden="true" /></span>;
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

// Every field of one record for the details dialog: the declared columns
// first, then whatever else the record holds, named by its key.
function detailFields(columns, record) {
  const declared = new Map(columns.map(c => [c.key, c]));
  const keys = [...columns.map(c => c.key), ...Object.keys(record).filter(k => !declared.has(k)).sort()];
  return keys.map(key => ({ key, column: declared.get(key) || { key, title: key }, value: record[key] }));
}

function DetailDialog({ fields, onClose }) {
  const tr = useTranslation();
  useEffect(() => {
    const close = event => { if (event.key === "Escape") onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose]);
  return (
    <div className="app-menu-dialog-backdrop" onMouseDown={event => {
      if (event.target === event.currentTarget) onClose();
    }}>
      <section className="app-menu-dialog" role="dialog" aria-modal="true" aria-label={tr("详情")}>
        <header className="app-menu-dialog-header">
          <h2>{tr("详情")}</h2>
          <button type="button" className="icon-button" aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={18} /></button>
        </header>
        <dl className="app-menu-detail">
          {fields.map(field => (
            <div key={field.key} className="app-menu-detail-row">
              <dt>{tr(field.column.title)}</dt>
              <dd><Cell column={field.column} value={field.value} /></dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}

// What the search box matches: every declared column except the secrets.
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

// MenuActionDialog runs one of the app's own actions from the menu's toolbar.
// The form is filled here; the run itself is shown in the app's own window,
// while this dialog only waits for the outcome: success is acknowledged with
// OK, failure offers another try. Once submitted, clicking the backdrop no
// longer dismisses it; the run can be sent to the background instead.
function MenuActionDialog({ app, action, onClose, onFinished }) {
  const tr = useTranslation();
  const [values, setValues] = useState(() => Object.fromEntries((action.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default])));
  const [instances, setInstances] = useState(null);
  const [appInfo, setAppInfo] = useState(null);
  const [runId, setRunId] = useState(""), [busy, setBusy] = useState(false), [error, setError] = useState("");
  const [run, setRun] = useState(null);
  const finishedRef = useRef(onFinished);
  useEffect(() => { finishedRef.current = onFinished; }, [onFinished]);
  useEffect(() => {
    if (!(action.inputs || []).some(i => i.type === "instances")) return;
    hubApi("/instances").then(r => setInstances(r.instances || r || [])).catch(() => setInstances([]));
  }, [action]);
  // The app's own record: the action's description and its window settings.
  useEffect(() => {
    hubApi("/apps").then(d => {
      setAppInfo((d.apps || []).find(a => a.name === app) || null);
    }).catch(() => setAppInfo(null));
  }, [app, action]);
  const description = appInfo?.actions?.find(a => a.id === action.action)?.description || "";
  const openWindow = async id => {
    const target = appInfo?.actions?.find(a => a.id === action.action);
    try {
      await openAppWindow(appInfo || { name: app, title: action.title }, target || { id: action.action }, id);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  };
  const start = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    setRun(null);
    setRunId("");
    try {
      const id = (await hubApi("/apps/run", { name: app, action: action.action, inputs: values })).id;
      setRunId(id);
      await openWindow(id);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };
  // Watch the run's state; the app window shows the whole process.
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
      } catch { /* the next poll retries */ }
      if (live) timer = setTimeout(poll, 1500);
    };
    poll();
    return () => { live = false; clearTimeout(timer); };
  }, [runId]);
  const running = Boolean(runId) && (!run || run.state === "running");
  const toBackground = () => {
    if (runId) addBackgroundRun({ app, action: action.action, runId, title: appInfo?.title || action.title, actionTitle: action.title, window: appInfo?.actions?.find(a => a.id === action.action)?.window || null });
    onClose();
  };
  return (
    <div className="app-menu-dialog-backdrop" onMouseDown={event => {
      if (event.target === event.currentTarget && !runId) onClose();
    }}>
      <section className="app-menu-dialog app-action-dialog" role="dialog" aria-modal="true" aria-label={tr(action.title)}>
        <header className="app-menu-dialog-header">
          <div className="app-action-heading">
            <h2>{tr(action.title)}</h2>
            {description && <p className="app-action-description">{tr(description)}</p>}
          </div>
          <button type="button" className="icon-button" aria-label={tr("关闭")} title={tr("关闭")} onClick={running ? toBackground : onClose}><X size={18} /></button>
        </header>
        {error && <p className="hub-error app-action-error" role="alert">{error}</p>}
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
            : (
              <form className="app-action-form" onSubmit={start}>
                <div className="app-action-body">
                  {(action.inputs || []).map(input => (
                    <InputField key={input.id} input={input} value={values[input.id]} instances={instances}
                      onChange={v => setValues(current => ({ ...current, [input.id]: v }))} />
                  ))}
                </div>
                <footer className="app-action-footer">
                  <button className="quiet-button" type="button" onClick={onClose}>{tr("取消")}</button>
                  <button className="primary" type="submit" disabled={busy}><Play size={14} />{tr("开始运行")}</button>
                </footer>
              </form>
            )}
      </section>
    </div>
  );
}

// AppMenuPage shows one menu's records from the app's own store and lets the
// person add, change and remove them; the app's code never runs here.
export function AppMenuPage({ app, menu, active = true }) {
  const tr = useTranslation();
  const [state, setState] = useState({ loading: true, data: null, error: "" });
  const [query, setQuery] = useState("");
  // form: { index, values, deleting }; index null adds a record.
  const [form, setForm] = useState(null);
  // detail is the row whose every field is listed in a dialog.
  const [detail, setDetail] = useState(null);
  // action is the toolbar button whose form and run are open in a dialog.
  const [action, setAction] = useState(null);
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
  useEffect(() => { setQuery(""); setForm(null); setDetail(null); setAction(null); setSelected(new Set()); setBatchConfirm(false); setError(""); setNotice(""); }, [app, menu]);
  // Coming back to the menu shows what is already there and refreshes behind it.
  usePageShown(active, load);
  // A menu may be bringing its records up to date; keep reading until the run
  // it started is over.
  const refreshing = state.data?.refreshing || "";
  useEffect(() => {
    if (!active || !refreshing) return;
    const timer = setInterval(load, 2000);
    return () => clearInterval(timer);
  }, [active, refreshing, load]);

  const columns = state.data?.view.columns || [];
  const visible = useMemo(() => columns.filter(c => !c.hidden), [columns]);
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
    if (await act({ action: "delete", index: form.index, revision: state.data.revision }, () => { setForm(null); setSelected(new Set()); })) {
      setNotice(tr("已删除。"));
    }
  };
  const visibleIndexes = useMemo(() => rows.map(r => r.index), [rows]);
  const allVisibleSelected = visibleIndexes.length > 0 && visibleIndexes.every(idx => selected.has(idx));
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
  const removeSelected = async () => {
    if (!selected.size || !state.data) return;
    setBusy(true); setError(""); setNotice("");
    try {
      let revision = state.data.revision;
      let latest = state.data;
      const targets = [...selected].sort((a, b) => b - a);
      for (const index of targets) {
        latest = await hubApi(`/apps/menus/${encodeURIComponent(app)}/${encodeURIComponent(menu)}`, { action: "delete", index, revision });
        revision = latest.revision;
      }
      setState({ loading: false, data: latest, error: "" });
      setSelected(new Set());
      setBatchConfirm(false);
      setNotice(tr("已删除 {0} 条记录。", targets.length));
    } catch (e) {
      if (e.status === 409) {
        setError(tr("记录已变化，请刷新后重试"));
        await load();
      } else {
        setError(localizeBackendMessage(e.message, tr));
      }
      setBatchConfirm(false);
    } finally {
      setBusy(false);
    }
  };

  if (state.loading) return <div className="hub-panel app-menu-panel"><p className="app-menu-status">{tr("正在加载…")}</p></div>;
  if (state.error) return <div className="hub-panel"><div className="hub-callout error">{state.error}</div></div>;
  const { data } = state;
  const total = data.records.length;
  const colSpan = visible.length + 2;
  // A run that rewrites the store and a change from here must not overlap.
  const locked = busy || Boolean(data.refreshing);
  return (
    <div className="hub-panel app-menu-panel">
      <div className="app-menu-toolbar">
        <div className="app-menu-meta">
          <span className="hub-badge">{tr("{0} 条记录", query.trim() ? rows.length : total)}</span>
          <span className="app-menu-source" title={data.view.store}>{data.app_title}</span>
        </div>
        <div className="app-menu-actions">
          <label className="app-menu-search">
            <Search size={14} aria-hidden="true" />
            <input type="search" value={query} onChange={e => setQuery(e.target.value)}
              placeholder={tr("搜索")} aria-label={tr("搜索")} />
          </label>
          {(data.view.actions || []).map(item => (
            <button key={item.id} type="button" className="quiet-button" disabled={locked} onClick={() => setAction(item)}>
              <Play size={14} />{tr(item.title)}
            </button>
          ))}
          <button type="button" className="quiet-button" disabled={locked}
            onClick={() => setForm({ index: null, values: valuesOf(visible, null) })}>
            <Plus size={14} />{tr("添加")}
          </button>
          <button type="button" className="icon-button" onClick={load} aria-label={tr("刷新")} title={tr("刷新")}><RefreshCw size={16} /></button>
        </div>
      </div>
      {data.refreshing && <p className="hub-notice" role="status">{tr("正在检测…")}</p>}
      {data.refresh_error && <p className="hub-error" role="alert">{localizeBackendMessage(data.refresh_error, tr)}</p>}
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {selected.size > 0 && (
        <div className="app-menu-batch">
          <span>{tr("已选择 {0} 项", selected.size)}</span>
          <div className="hub-actions">
            {batchConfirm ? (
              <>
                <button type="button" className="quiet-button" disabled={locked} onClick={() => setBatchConfirm(false)}>{tr("取消")}</button>
                <button type="button" className="primary danger" disabled={locked} onClick={removeSelected}>{tr("确认删除")}</button>
              </>
            ) : (
              <>
                <button type="button" className="quiet-button" disabled={locked} onClick={() => setSelected(new Set())}>{tr("取消选择")}</button>
                <button type="button" className="quiet-button" disabled={locked} onClick={() => setBatchConfirm(true)}><Trash2 size={14} />{tr("批量删除")}</button>
              </>
            )}
          </div>
        </div>
      )}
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
                <th scope="col" className="app-menu-check-col">
                  <input type="checkbox" checked={allVisibleSelected} onChange={toggleAll} disabled={locked || rows.length === 0} aria-label={tr("全选")} />
                </th>
                {visible.map(c => <th key={c.key} scope="col">{tr(c.title)}</th>)}
                <th scope="col" className="app-menu-actions-col">{tr("操作")}</th>
              </tr>
            </thead>
            <tbody>
              {form && form.index === null && (
                <tr className="app-menu-form-row">
                  <td colSpan={colSpan}>
                    <RecordForm columns={visible} form={form} setForm={setForm} title={tr("新增记录")}
                      onSubmit={submit} onCancel={() => setForm(null)} busy={busy} />
                  </td>
                </tr>
              )}
              {rows.map(row => (
                <React.Fragment key={row.index}>
                  <tr>
                    <td className="app-menu-check-col">
                      <input type="checkbox" checked={selected.has(row.index)} onChange={() => toggleOne(row.index)} disabled={locked} aria-label={tr("选择")} />
                    </td>
                    {visible.map(c => <td key={c.key}><Cell column={c} value={row.record[c.key]} /></td>)}
                    <td>
                      <div className="app-menu-row-actions">
                        <button type="button" className="icon-button" aria-label={tr("查看")} title={tr("查看")}
                          onClick={() => setDetail(row.record)}>
                          <FileText size={14} />
                        </button>
                        <button type="button" className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={locked}
                          onClick={() => setForm({ index: row.index, values: valuesOf(visible, row.record) })}>
                          <Pencil size={14} />
                        </button>
                        <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={locked}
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
                        <RecordForm columns={visible} form={form} setForm={setForm} title={tr("编辑")}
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
      {detail && <DetailDialog fields={detailFields(columns, detail)} onClose={() => setDetail(null)} />}
      {action && (
        <MenuActionDialog app={app} action={action} onClose={() => setAction(null)} onFinished={load} />
      )}
    </div>
  );
}
