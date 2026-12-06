import React, { useCallback, useEffect, useRef, useState } from "react";
import { AppWindow as AppWindowIcon, Ban, CheckCircle2, CircleAlert, LoaderCircle, Play, Plus, RefreshCw, Trash2, Upload, XCircle } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { translate } from "../message-catalog.mjs";
import { hubApi } from "./api.mjs";
import { addBackgroundRun } from "./app-background.mjs";
import { usePageShown } from "./page-cache.mjs";
import "./apps.css";

const tabs = [["installed", "已安装"], ["catalog", "离线市场"], ["runs", "运行记录"], ["automation", "自动化"], ["extensions", "扩展"], ["ai", "AI 服务"]];

const permissionText = {
  "instances.read": "读取实例列表和状态",
  "instances.manage": "启动和停止实例",
  "browser.control": "控制实例里的浏览器：打开网页、点击、输入和截图",
  network: "访问应用列出的网站",
  ai: "使用你配置的 AI 服务",
  mcp: "通过 MCP 使用 Cage 的全部功能，包括敏感和破坏性操作",
};

const runIcons = { running: LoaderCircle, succeeded: CheckCircle2, failed: XCircle, canceled: Ban, interrupted: CircleAlert };

function seconds(run) {
  const end = run.ended ? new Date(run.ended) : new Date();
  return Math.max(0, Math.round((end - new Date(run.started)) / 1000));
}

async function uploadZip(file) {
  let response;
  try {
    response = await fetch("/api/apps/upload", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/zip" }, body: file });
  } catch {
    throw new Error(translate("管理中心服务没有响应。请运行 cage hub 重新打开。"));
  }
  if (!response.ok) throw new Error(localizeBackendMessage((await response.text()).trim(), translate));
  return response.json();
}

function Permissions({ app }) {
  const tr = useTranslation();
  return (
    <ul className="app-permissions">
      {app.permissions.length === 0 && <li>{tr("不需要任何权限")}</li>}
      {app.permissions.map(p => <li key={p}><code>{p}</code> {tr(permissionText[p] || p)}</li>)}
      {app.network?.length > 0 && <li>{tr("可访问的网站：{0}", app.network.join("、"))}</li>}
    </ul>
  );
}

function GrantPanel({ app, onDone, onCancel }) {
  const tr = useTranslation();
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const grant = async () => {
    setBusy(true);
    try {
      onDone(await hubApi("/apps", { action: "grant", name: app.name }));
    } catch (e) {
      setError(e.message);
      setBusy(false);
    }
  };
  return (
    <div className="app-panel" role="dialog" aria-label={tr("确认权限")}>
      <strong>{tr("“{0}”需要以下权限", app.title)}</strong>
      <Permissions app={app} />
      <p className="field-help">{tr("应用以脚本运行，只能通过这些权限操作 Cage。保险箱、账户和删除实例不会开放给应用。")}</p>
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-actions">
        <button className="primary" disabled={busy} onClick={grant}>{tr("确认并启用")}</button>
        <button className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
      </div>
    </div>
  );
}

export function InputField({ input, value, onChange, instances }) {
  const tr = useTranslation();
  const id = `app-input-${input.id}`;
  if (input.type === "boolean") {
    return <label className="app-check"><input type="checkbox" checked={Boolean(value)} onChange={e => onChange(e.target.checked)} />{input.title}</label>;
  }
  let control;
  if (input.type === "instances") {
    const mode = Array.isArray(value) ? "pick" : value || "running";
    const picked = Array.isArray(value) ? value : [];
    control = (
      <div className="app-instances">
        <select id={id} value={mode} onChange={e => onChange(e.target.value === "pick" ? [] : e.target.value)}>
          <option value="running">{tr("所有运行中的实例")}</option>
          <option value="all">{tr("所有实例")}</option>
          <option value="pick">{tr("指定实例")}</option>
        </select>
        {mode === "pick" && (
          <div className="app-instance-list">
            {(instances || []).map(i => (
              <label key={i.id} className="app-check">
                <input type="checkbox" checked={picked.includes(i.id)}
                  onChange={e => onChange(e.target.checked ? [...picked, i.id] : picked.filter(x => x !== i.id))} />
                {i.name}
              </label>
            ))}
          </div>
        )}
      </div>
    );
  } else if (input.type === "choice") {
    control = <select id={id} value={value ?? ""} onChange={e => onChange(e.target.value)}>{input.choices.map(c => <option key={c} value={c}>{c}</option>)}</select>;
  } else if (input.type === "number" || input.type === "integer") {
    control = <input id={id} type="number" value={value ?? ""} min={input.minimum} max={input.maximum} step={input.type === "integer" ? 1 : "any"}
      onChange={e => onChange(e.target.value === "" ? undefined : Number(e.target.value))} />;
  } else if (input.type === "text") {
    control = <textarea id={id} rows={4} value={value ?? ""} onChange={e => onChange(e.target.value)} />;
  } else if (input.secret) {
    // A secret input is never written into the run record; it only reaches
    // the script.
    control = <input id={id} type="password" autoComplete="off" value={value ?? ""} onChange={e => onChange(e.target.value)} />;
  } else {
    control = <input id={id} value={value ?? ""} onChange={e => onChange(e.target.value)} />;
  }
  return (
    <div className="hub-field">
      <label htmlFor={id}>{input.title}{input.required && <span className="app-required" aria-hidden="true"> *</span>}</label>
      {control}
      {input.description && <p className="field-help">{input.description}</p>}
    </div>
  );
}

function RunForm({ app, onStarted, onCancel }) {
  const tr = useTranslation();
  const [actionId, setActionId] = useState(app.actions[0]?.id || "");
  const action = app.actions.find(a => a.id === actionId) || app.actions[0];
  const defaults = a => Object.fromEntries((a?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
  const [values, setValues] = useState(() => defaults(action));
  const [instances, setInstances] = useState(null), [busy, setBusy] = useState(false), [error, setError] = useState("");
  useEffect(() => {
    if (action?.inputs?.some(i => i.type === "instances")) hubApi("/instances").then(r => setInstances(r.instances || r || [])).catch(() => setInstances([]));
  }, [action]);
  const start = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      onStarted(await hubApi("/apps/run", { name: app.name, action: action.id, inputs: values }));
    } catch (e) {
      setError(e.message);
      setBusy(false);
    }
  };
  return (
    <form className="app-panel" onSubmit={start}>
      {app.actions.length > 1 && (
        <div className="hub-field">
          <label htmlFor="app-action">{tr("操作")}</label>
          <select id="app-action" value={actionId} onChange={e => { setActionId(e.target.value); setValues(defaults(app.actions.find(a => a.id === e.target.value))); }}>
            {app.actions.map(a => <option key={a.id} value={a.id}>{a.title}</option>)}
          </select>
        </div>
      )}
      {action?.description && <p className="field-help">{action.description}</p>}
      {(action?.inputs || []).map(input => (
        <InputField key={input.id} input={input} value={values[input.id]} instances={instances}
          onChange={v => setValues(current => ({ ...current, [input.id]: v }))} />
      ))}
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-actions">
        <button className="primary" type="submit" disabled={busy}><Play size={14} />{tr("开始运行")}</button>
        <button className="quiet-button" type="button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
      </div>
    </form>
  );
}

function SettingsForm({ app, onSaved, onCancel }) {
  const tr = useTranslation();
  const [values, setValues] = useState(() => Object.fromEntries(app.settings.filter(s => s.type !== "secret").map(s => [s.id, s.value || ""])));
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const save = async event => {
    event.preventDefault();
    setBusy(true);
    try {
      onSaved(await hubApi("/apps", { action: "settings", name: app.name, settings: values }));
    } catch (e) {
      setError(e.message);
      setBusy(false);
    }
  };
  return (
    <form className="app-panel" onSubmit={save}>
      {app.settings.map(s => (
        <div className="hub-field" key={s.id}>
          <label htmlFor={`app-setting-${s.id}`}>{s.title}{s.required ? " *" : ""}</label>
          <input id={`app-setting-${s.id}`} type={s.type === "secret" ? "password" : "text"} autoComplete="off" value={values[s.id] || ""}
            placeholder={s.type === "secret" && s.set ? tr("已保存；留空则不修改") : ""}
            onChange={e => setValues(current => ({ ...current, [s.id]: e.target.value }))} />
          {s.description && <p className="field-help">{s.description}</p>}
        </div>
      ))}
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-actions">
        <button className="primary" type="submit" disabled={busy}>{tr("保存")}</button>
        <button className="quiet-button" type="button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
      </div>
    </form>
  );
}

// openAppWindow shows an action in its own small, independent window: a
// native one in the Cage shell, a popup in a browser. With a runId the
// window shows that run's live state instead of a form.
export async function openAppWindow(app, action, runId = "") {
  const path = `/#app-window/${encodeURIComponent(app.name)}/${encodeURIComponent(action.id)}${runId ? `/${encodeURIComponent(runId)}` : ""}`;
  const { width = 520, height = 720, topmost } = action.window || {};
  const bridge = window.webkit?.messageHandlers?.cage;
  if (bridge) {
    return bridge.postMessage({ action: "openAppWindow", path, key: `app:${app.name}:${action.id}`, title: app.title, width, height, topmost: Boolean(topmost) });
  }
  const popup = window.open(path, `cage-app-${app.name}-${action.id}`, `popup,width=${width},height=${height}`);
  if (!popup) throw new Error(translate("浏览器阻止了弹出窗口，请允许本页打开弹出窗口后重试。"));
  popup.focus();
  return { opened: true };
}

// AppWindowPage is the content of an app's own window. With a runId it shows
// that run (started elsewhere, e.g. from a menu dialog); otherwise it runs
// the action itself.
export function AppWindowPage({ name, actionId, runId: givenRun = "" }) {
  const tr = useTranslation();
  const [app, setApp] = useState(null), [error, setError] = useState(""), [ownRun, setOwnRun] = useState("");
  const [generation, setGeneration] = useState(0), [notice, setNotice] = useState("");
  const [closeAsk, setCloseAsk] = useState(false);
  const runRef = useRef("");
  // The latest run the window shows, for the close question.
  const latestRun = useRef(null);
  const noteRun = useCallback(run => { latestRun.current = run; }, []);
  useEffect(() => { runRef.current = ownRun; }, [ownRun]);
  useEffect(() => {
    hubApi("/apps").then(d => {
      const found = d.apps.find(a => a.name === name);
      if (!found) throw new Error(tr("没有安装这个应用。"));
      setApp(found);
    }).catch(e => setError(e.message));
  }, [name, tr, generation]);
  // Hot reload: when the app's files change, stop the current run, reload
  // the app and run it again. Nothing needs reinstalling or restarting.
  // A run started elsewhere is only watched, never restarted.
  useEffect(() => {
    if (givenRun) return;
    let live = true, timer, revision = null;
    const poll = async () => {
      try {
        const r = await hubApi(`/apps/revision/${encodeURIComponent(name)}`);
        if (revision !== null && r.revision !== revision) {
          const running = runRef.current;
          if (running) await hubApi(`/apps/runs/${running}/cancel`, {}).catch(() => {});
          setNotice(tr("代码已更新，已重新加载。"));
          setGeneration(g => g + 1);
        }
        revision = r.revision;
      } catch { /* the next poll retries */ }
      if (live) timer = setTimeout(poll, 1000);
    };
    poll();
    return () => { live = false; clearTimeout(timer); };
  }, [name, tr, givenRun]);
  const action = app?.actions.find(a => a.id === actionId) || app?.actions[0];
  const ready = app && action && app.granted && app.enabled;
  const noForm = ready && !(action.inputs || []).length;
  const start = useCallback(async () => {
    setError("");
    try { setOwnRun((await hubApi("/apps/run", { name: app.name, action: action.id, inputs: {} })).id); }
    catch (e) { setError(e.message); }
  }, [app, action]);
  // An action without inputs runs as soon as its window opens, and again
  // after each hot reload.
  const started = useRef(-1);
  useEffect(() => {
    if (givenRun) return;
    if (noForm && started.current !== generation) { started.current = generation; start(); }
    else if (!noForm && generation > 0) setOwnRun("");
  }, [noForm, start, generation, givenRun]);
  useEffect(() => { if (app) document.title = app.title; }, [app]);
  // Closing the window asks first while a run is live: keep it running in
  // the background (the Hub's status bar shows it), or end it. The native
  // close button calls this hook; without a live run the window just closes.
  const forceClose = useCallback(() => {
    if (window.chrome?.webview) window.chrome.webview.postMessage({ action: "closeAppWindow" });
    else window.close();
  }, []);
  useEffect(() => {
    window.__cageCloseRequested = () => {
      if (latestRun.current?.state === "running") setCloseAsk(true);
      else forceClose();
      return true;
    };
    return () => { delete window.__cageCloseRequested; };
  }, [forceClose]);
  const closeToBackground = () => {
    const run = latestRun.current;
    if (run && app) addBackgroundRun({ app: name, action: actionId, runId: run.id, title: app.title, actionTitle: action?.title || "", window: action?.window || null });
    setCloseAsk(false);
    forceClose();
  };
  const closeAndCancel = async () => {
    const run = latestRun.current;
    if (run) await hubApi(`/apps/runs/${run.id}/cancel`, {}).catch(() => {});
    setCloseAsk(false);
    forceClose();
  };
  if (error) return <main className="app-window"><p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p></main>;
  if (!app) return <main className="app-window"><p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p></main>;
  return (
    <main className="app-window">
      <header className="app-window-head">
        <strong>{app.title}</strong>
        <span className="hub-meta-inline">{app.version}</span>
        {app.linked && <span className="hub-badge ok" title={app.linked}>{tr("热加载")}</span>}
      </header>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {!ready
        ? <p className="hub-warning">{tr("请先在管理中心的应用中心里确认权限并启用这个应用。")}</p>
        : givenRun
          ? <RunDetail key={givenRun} id={givenRun} onState={noteRun} />
          : ownRun
            ? <RunDetail key={ownRun} id={ownRun} onBack={noForm ? start : () => setOwnRun("")} backLabel={tr("再次运行")} onState={noteRun} />
            : noForm
              ? <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>
              : <RunForm app={{ ...app, actions: [action] }} onStarted={run => setOwnRun(run.id)} onCancel={forceClose} />}
      {closeAsk && (
        <div className="app-window-close">
          <section className="app-panel" role="dialog" aria-modal="true" aria-label={tr("关闭窗口")}>
            <strong>{tr("任务还在运行")}</strong>
            <p className="field-help">{tr("关闭窗口后，任务可以继续在后台运行，也可以结束它。")}</p>
            <div className="hub-actions">
              <button className="primary" onClick={closeToBackground}>{tr("后台运行")}</button>
              <button className="quiet-button" onClick={closeAndCancel}>{tr("结束任务")}</button>
              <button className="quiet-button" onClick={() => setCloseAsk(false)}>{tr("取消")}</button>
            </div>
          </section>
        </div>
      )}
    </main>
  );
}

// RunQuestion is what a running app asks the person who started it. The run
// waits until one of the answers is sent. Every option shows its whole
// description in the row, and a long list can be filtered, so choosing never
// depends on hovering over a button.
function RunQuestion({ runId, question }) {
  const tr = useTranslation();
  const [text, setText] = useState("");
  const [filter, setFilter] = useState("");
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const answer = async value => {
    setBusy(true);
    setError("");
    try {
      await hubApi(`/apps/runs/${runId}/answer`, { value });
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setBusy(false);
    }
  };
  const options = question.options || [];
  const needle = filter.trim().toLowerCase();
  const shown = needle
    ? options.filter(option => `${option.label} ${option.description || ""}`.toLowerCase().includes(needle))
    : options;
  return (
    <div className="app-panel" role="dialog" aria-label={tr("应用需要你选择")}>
      <strong>{tr(question.title)}</strong>
      {question.message && <p className="field-help">{tr(question.message)}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {options.length > 3 && (
        <div className="hub-field">
          <label htmlFor={`app-question-filter-${question.id}`}>{tr("搜索")}</label>
          <input id={`app-question-filter-${question.id}`} type="search" value={filter} placeholder={tr("搜索")}
            onChange={e => setFilter(e.target.value)} />
        </div>
      )}
      <div className="app-question-list">
        {shown.map(option => (
          <button key={option.value} type="button" className="app-question-row" disabled={busy} onClick={() => answer(option.value)}>
            <span className="app-question-label">{tr(option.label)}</span>
            {option.description && <span className="app-question-detail">{tr(option.description)}</span>}
          </button>
        ))}
        {shown.length === 0 && <p className="field-help">{tr("没有匹配的记录")}</p>}
      </div>
      {question.text && (
        <div className="hub-field">
          <label htmlFor={`app-answer-${question.id}`}>{tr("填写回答")}</label>
          <input id={`app-answer-${question.id}`} value={text} onChange={e => setText(e.target.value)} />
          <button className="primary" disabled={busy || !text.trim()} onClick={() => answer(text)}>{tr("提交")}</button>
        </div>
      )}
    </div>
  );
}

export function RunDetail({ id, onBack, backLabel, onFinished, onState }) {
  const tr = useTranslation();
  const [run, setRun] = useState(null), [logs, setLogs] = useState([]), [error, setError] = useState("");
  const after = useRef(0);
  const finished = useRef(false);
  useEffect(() => {
    let live = true, timer;
    after.current = 0;
    finished.current = false;
    setLogs([]);
    const poll = async () => {
      try {
        const d = await hubApi(`/apps/runs/${id}?after=${after.current}`);
        if (!live) return;
        if (d.log_lines.length) {
          after.current = d.log_lines[d.log_lines.length - 1].seq;
          setLogs(current => [...current, ...d.log_lines].slice(-3000));
        }
        setRun(d);
        if (onState) onState(d);
        if (d.state !== "running" && !finished.current) {
          finished.current = true;
          if (onFinished) onFinished(d);
        }
        if (d.state === "running" || d.log_lines.length === 1000) timer = setTimeout(poll, 1000);
      } catch (e) {
        if (live) setError(e.message);
      }
    };
    poll();
    return () => { live = false; clearTimeout(timer); };
  }, [id]);
  const cancel = async () => {
    try { await hubApi(`/apps/runs/${id}/cancel`, {}); } catch (e) { setError(e.message); }
  };
  if (!run) return <p className="field-help">{error || <><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</>}</p>;
  const Icon = runIcons[run.state] || CircleAlert;
  return (
    <div className="app-run">
      <div className="hub-item-main">
        <span className={`hub-op-icon ${run.state}`} aria-hidden="true"><Icon size={17} className={run.state === "running" ? "spin" : undefined} /></span>
        <div className="hub-item-info">
          <strong>{run.app_title} · {run.action_title}</strong>
          <span className="hub-meta">{tr(stateText[run.state] || run.state)} · {new Date(run.started).toLocaleString()} · {seconds(run)}s{run.instances?.length ? ` · ${run.instances.join("、")}` : ""}</span>
          <span className="hub-op-id">{run.id}</span>
        </div>
        <div className="hub-actions">
          {run.state === "running" && <button className="quiet-button" onClick={cancel}><Ban size={14} />{tr("停止运行")}</button>}
          {onBack && <button className="quiet-button" onClick={onBack} disabled={backLabel && run.state === "running"}>{backLabel || tr("返回")}</button>}
        </div>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {run.state === "running" && run.question && <RunQuestion runId={run.id} question={run.question} />}
      {run.state === "running" && run.status && <p className="app-status" role="status"><LoaderCircle size={16} className="spin" aria-hidden="true" />{run.status}</p>}
      {run.error && <p className="hub-error" role="alert">{localizeBackendMessage(run.error, tr)}</p>}
      {run.logs_truncated && <p className="hub-warning">{tr("日志已达到 64 MB，后续日志没有保存。运行本身不受影响。")}</p>}
      {run.stack && <details className="hub-op-output"><summary>{tr("错误位置")}</summary><pre>{run.stack}</pre></details>}
      {run.steps.length > 0 && (
        <ol className="app-steps">
          {run.steps.map(s => {
            const StepIcon = runIcons[s.state] || CircleAlert;
            return (
              <li key={s.id} className={s.state}>
                <StepIcon size={14} className={s.state === "running" ? "spin" : undefined} aria-hidden="true" />
                <span>{s.name}</span>
                {s.ended && <span className="hub-meta">{Math.max(0, (new Date(s.ended) - new Date(s.started)) / 1000).toFixed(1)}s</span>}
                {s.error && <span className="hub-warning">{s.error}</span>}
              </li>
            );
          })}
        </ol>
      )}
      {run.artifacts.length > 0 && (
        <div className="app-artifacts">
          {run.artifacts.map(a => {
            const href = `/api/apps/runs/${run.id}/artifacts/${encodeURIComponent(a.name)}`;
            return (
              <a key={a.name} href={href} target="_blank" rel="noreferrer" className="app-artifact">
                {a.mime.startsWith("image/") ? <img src={href} alt={a.name} loading="lazy" /> : <span className="app-file">{a.mime}</span>}
                <span>{a.name}</span>
              </a>
            );
          })}
        </div>
      )}
      {run.result && <details className="hub-op-output" open><summary>{tr("返回值")}</summary><pre>{JSON.stringify(run.result, null, 2)}</pre></details>}
      <div className="app-log" role="log" aria-label={tr("运行日志")}>
        {logs.length === 0 && <span className="hub-meta">{tr("还没有日志。")}</span>}
        {logs.map(l => <div key={l.seq} className={`app-log-${l.level}`}><time>{new Date(l.time).toLocaleTimeString()}</time> {l.text}</div>)}
      </div>
    </div>
  );
}

const stateText = { running: "进行中", succeeded: "已完成", failed: "失败", canceled: "已取消", interrupted: "已中断" };

function RunsTab({ openRun }) {
  const tr = useTranslation();
  const [runs, setRuns] = useState(null), [error, setError] = useState("");
  useEffect(() => {
    let live = true, timer;
    const load = async () => {
      try {
        const r = await hubApi("/apps/runs");
        if (live) { setRuns(r.runs); setError(""); }
      } catch (e) {
        if (live) setError(e.message);
      }
      if (live) timer = setTimeout(load, 3000);
    };
    load();
    return () => { live = false; clearTimeout(timer); };
  }, []);
  if (error) return <p className="hub-error" role="alert">{error}</p>;
  if (!runs) return <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>;
  if (runs.length === 0) return <p className="field-help">{tr("还没有运行记录。")}</p>;
  return (
    <ul className="hub-list">
      {runs.map(r => {
        const Icon = runIcons[r.state] || CircleAlert;
        return (
          <li key={r.id} className="hub-item">
            <button className="app-run-row" onClick={() => openRun(r.id)}>
              <span className={`hub-op-icon ${r.state}`} aria-hidden="true"><Icon size={16} className={r.state === "running" ? "spin" : undefined} /></span>
              <span className="hub-item-info">
                <strong>{r.app_title} · {r.action_title}</strong>
                <span className="hub-meta">{tr(stateText[r.state] || r.state)} · {new Date(r.started).toLocaleString()} · {seconds(r)}s{r.error ? ` · ${localizeBackendMessage(r.error, tr)}` : ""}</span>
                {r.trigger && <span className="hub-meta">{tr("由自动化触发")}：{r.trigger.name || r.trigger.id}</span>}
              </span>
            </button>
          </li>
        );
      })}
    </ul>
  );
}

// AutomationTab lists what runs an app action without a person: timers and
// event subscriptions, both kept by the Hub.
function AutomationTab() {
  const tr = useTranslation();
  const [data, setData] = useState(null), [apps, setApps] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState("");
  // form: { name, app, action, type, minutes, at, retries }
  const [form, setForm] = useState(null);
  const load = useCallback(async () => {
    try {
      const [auto, list] = await Promise.all([hubApi("/automation"), hubApi("/apps")]);
      setData(auto);
      setApps((list.apps || []).filter(a => a.enabled && a.granted));
      setError("");
    } catch (e) {
      setError(e.message);
    }
  }, []);
  useEffect(() => { load(); }, [load]);
  const act = async body => {
    setError(""); setNotice("");
    try {
      await hubApi("/automation", body);
      await load();
      setNotice(tr("已保存"));
      return true;
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      return false;
    }
  };
  const create = async event => {
    event.preventDefault();
    if (!form) return;
    const schedule = {
      name: form.name.trim(), enabled: true, app: form.app, action: form.action.trim(),
      trigger: form.type === "daily" ? { type: "daily", at: form.at } : { type: "interval", minutes: Number(form.minutes) || 0 },
      retry: { max_attempts: Number(form.retries) || 0, backoff_seconds: 60 },
    };
    if (await act({ action: "save", kind: "schedule", schedule })) setForm(null);
  };
  if (!data) return error
    ? <p className="hub-error" role="alert">{error}</p>
    : <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>;
  const schedules = data.schedules || [], subscriptions = data.subscriptions || [];
  const when = item => item.trigger?.type === "daily"
    ? `${tr("每天时间（HH:MM）")} ${item.trigger.at}`
    : `${tr("间隔（分钟）")} ${item.trigger?.minutes}`;
  const row = (kind, item) => (
    <li key={`${kind}-${item.id}`} className="hub-item">
      <div className="hub-item-info">
        <strong>{item.name}</strong>
        <span className="hub-meta">
          {item.app} · {item.action} · {kind === "schedule" ? when(item) : item.event}
          {item.last_state ? ` · ${tr(stateText[item.last_state] || item.last_state)}` : ""}
          {item.last_error ? ` · ${localizeBackendMessage(item.last_error, tr)}` : ""}
        </span>
      </div>
      <div className="hub-actions">
        <button className="quiet-button" onClick={() => act({ action: "run-now", kind, id: item.id })}>{tr("立即运行")}</button>
        <button className="quiet-button" onClick={() => act({ action: item.enabled ? "disable" : "enable", kind, id: item.id })}>
          {item.enabled ? tr("停用") : tr("启用")}
        </button>
        <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} onClick={() => act({ action: "delete", kind, id: item.id })}><Trash2 size={15} /></button>
      </div>
    </li>
  );
  return (
    <div className="hub-section">
      <p className="field-help">{tr("定时运行应用的操作，或在实例与应用运行结束时运行。")}</p>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-intro-actions">
        <button className="quiet-button" onClick={() => setForm({ name: "", app: apps[0]?.name || "", action: "", type: "interval", minutes: "60", at: "09:00", retries: "0" })}>
          <Plus size={14} />{tr("新建定时任务")}
        </button>
      </div>
      {form && (
        <form className="hub-row-form" onSubmit={create}>
          <input aria-label={tr("名称")} placeholder={tr("名称")} value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} />
          <select aria-label={tr("应用")} value={form.app} onChange={e => setForm({ ...form, app: e.target.value })}>
            {apps.map(a => <option key={a.name} value={a.name}>{a.title || a.name}</option>)}
          </select>
          <input aria-label={tr("操作")} placeholder={tr("操作")} value={form.action} onChange={e => setForm({ ...form, action: e.target.value })} />
          <select aria-label={tr("触发方式")} value={form.type} onChange={e => setForm({ ...form, type: e.target.value })}>
            <option value="interval">{tr("间隔（分钟）")}</option>
            <option value="daily">{tr("每天时间（HH:MM）")}</option>
          </select>
          {form.type === "daily"
            ? <input aria-label={tr("每天时间（HH:MM）")} placeholder="09:00" value={form.at} onChange={e => setForm({ ...form, at: e.target.value })} />
            : <input aria-label={tr("间隔（分钟）")} type="number" min="1" value={form.minutes} onChange={e => setForm({ ...form, minutes: e.target.value })} />}
          <input aria-label={tr("重试次数")} type="number" min="0" max="10" value={form.retries} onChange={e => setForm({ ...form, retries: e.target.value })} />
          <button className="primary" type="submit" disabled={!form.name.trim() || !form.app || !form.action.trim()}>{tr("创建")}</button>
          <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
        </form>
      )}
      {schedules.length === 0 && subscriptions.length === 0 && <p className="field-help">{tr("还没有自动化。")}</p>}
      {schedules.length > 0 && (
        <>
          <h2>{tr("定时任务")}</h2>
          <ul className="hub-list">{schedules.map(item => row("schedule", item))}</ul>
        </>
      )}
      {subscriptions.length > 0 && (
        <>
          <h2>{tr("事件订阅")}</h2>
          <ul className="hub-list">{subscriptions.map(item => row("subscription", item))}</ul>
        </>
      )}
    </div>
  );
}

// ExtensionsTab lists everything that extends Cage in one place: the Hub's
// own apps and the plugins inside each instance. It only reads; installing
// and configuring stay where each kind lives.
function ExtensionsTab() {
  const tr = useTranslation();
  const [data, setData] = useState(null), [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      setData(await hubApi("/extensions"));
      setError("");
    } catch (e) {
      setError(e.message);
    }
  }, []);
  useEffect(() => { load(); }, [load]);
  const openSettings = async id => {
    setError("");
    try {
      await hubApi(`/instances/${id}/settings/window`, {});
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  };
  if (!data) return error
    ? <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>
    : <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>;
  const items = data.extensions || [];
  return (
    <div className="hub-section">
      <section className="hub-intro">
        <p className="field-help">{tr("应用与实例里的插件都在这里列出；安装和配置仍在各自的位置进行。")}</p>
        <div className="hub-intro-actions">
          <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </section>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {data.unreadable > 0 && <p className="field-help">{tr("有 {0} 个实例的插件未能读取（实例未运行或控制器不可用）。", data.unreadable)}</p>}
      {items.length === 0 && <p className="field-help">{tr("还没有扩展。")}</p>}
      <ul className="hub-list">
        {items.map((item, index) => {
          const instance = item.scope?.startsWith("instance:") ? item.scope.slice("instance:".length) : "";
          return (
            <li key={`${item.kind}-${item.scope}-${item.id || index}`} className="hub-item">
              <div className="hub-item-info">
                <strong>{item.title || item.id}</strong>
                <span className="hub-meta">
                  {item.kind === "app" ? tr("应用") : tr("插件")}
                  {item.owner ? ` · ${item.owner}` : ""}
                  {item.version ? ` · ${item.version}` : ""}
                  {item.problem ? "" : ` · ${item.enabled ? tr("已启用") : tr("已停用")}`}
                  {item.secrets_set > 0 ? ` · ${tr("已设置 {0} 个密钥", item.secrets_set)}` : ""}
                  {item.needs_settings ? ` · ${tr("缺少必填设置")}` : ""}
                </span>
                {item.problem && <span className="hub-meta">{localizeBackendMessage(item.problem, tr)}</span>}
              </div>
              <div className="hub-actions">
                {instance && <button className="quiet-button" onClick={() => openSettings(instance)}>{tr("打开实例设置")}</button>}
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function ProvidersTab() {
  const tr = useTranslation();
  const [providers, setProviders] = useState(null), [form, setForm] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const load = useCallback(async () => {
    try { setProviders((await hubApi("/apps/providers")).providers); } catch (e) { setError(e.message); }
  }, []);
  useEffect(() => { load(); }, [load]);
  const send = async body => {
    setError("");
    setNotice("");
    try {
      setProviders((await hubApi("/apps/providers", body)).providers);
      setForm(null);
      setNotice(tr("已保存。"));
    } catch (e) {
      setError(e.message);
    }
  };
  return (
    <div className="hub-section">
      <p className="field-help">{tr("应用调用 cage.ai.chat 时使用这里的服务。API Key 只保存在这台电脑上，应用的脚本拿不到它。支持 DeepSeek 等兼容 OpenAI 接口的服务。")}</p>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      <ul className="hub-list">
        {(providers || []).map(p => (
          <li key={p.id} className="hub-item">
            <div className="hub-item-main">
              <div className="hub-item-info">
                <strong>{p.name} <span className={`hub-badge ${p.has_key ? "ok" : "unknown"}`}>{tr(p.has_key ? "已填写 Key" : "未填写 Key")}</span></strong>
                <span className="hub-meta">{p.base_url} · {p.model} · {p.id}</span>
              </div>
              <div className="hub-actions">
                <button className="quiet-button" onClick={() => setForm({ ...p, api_key: "" })}>{tr("编辑")}</button>
                {p.has_key && <button className="quiet-button" onClick={() => send({ action: "clear-key", id: p.id })}>{tr("清除 Key")}</button>}
                <button className="icon-button" aria-label={tr("删除")} title={tr("删除")} onClick={() => send({ action: "remove", id: p.id })}><Trash2 size={15} /></button>
              </div>
            </div>
          </li>
        ))}
      </ul>
      {!form && <button className="quiet-button app-add" onClick={() => setForm({ id: "", name: "", base_url: "https://", model: "", api_key: "", isNew: true })}>{tr("添加 AI 服务")}</button>}
      {form && (
        <form className="app-panel" onSubmit={e => { e.preventDefault(); const { isNew, has_key, ...provider } = form; void isNew; void has_key; send({ action: "save", provider }); }}>
          {[["id", "标识"], ["name", "名称"], ["base_url", "接口地址"], ["model", "默认模型"]].map(([key, label]) => (
            <div className="hub-field" key={key}>
              <label htmlFor={`provider-${key}`}>{tr(label)}</label>
              <input id={`provider-${key}`} value={form[key]} disabled={key === "id" && !form.isNew} onChange={e => setForm({ ...form, [key]: e.target.value })} />
            </div>
          ))}
          <div className="hub-field">
            <label htmlFor="provider-key">API Key</label>
            <input id="provider-key" type="password" autoComplete="off" value={form.api_key} placeholder={form.has_key ? tr("已保存；留空则不修改") : ""}
              onChange={e => setForm({ ...form, api_key: e.target.value })} />
          </div>
          <div className="hub-actions">
            <button className="primary" type="submit">{tr("保存")}</button>
            <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
          </div>
        </form>
      )}
    </div>
  );
}

export function AppsPage({ initialTab, active = true }) {
  const tr = useTranslation();
  const [tab, setTab] = useState(tabs.some(([id]) => id === initialTab) ? initialTab : "installed");
  const [data, setData] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [panel, setPanel] = useState(null); // { kind: "run" | "grant" | "settings", name }
  const [runId, setRunId] = useState("");
  const [busy, setBusy] = useState("");
  const [linking, setLinking] = useState(null);
  const fileInput = useRef(null);
  useEffect(() => {
    if (!tabs.some(([id]) => id === initialTab)) return;
    setTab(initialTab);
    setRunId("");
    setPanel(null);
  }, [initialTab]);
  const load = useCallback(async () => {
    try {
      setData(await hubApi("/apps"));
      setError("");
      window.dispatchEvent(new Event("cage-app-menus-change"));
    } catch (e) {
      setError(e.message);
    }
  }, []);
  useEffect(() => { load(); }, [load]);
  usePageShown(active, load);
  const go = next => {
    setTab(next);
    setRunId("");
    setPanel(null);
    history.pushState(null, "", `#apps/${next}`);
  };
  const act = async (name, action, label) => {
    setBusy(name + action);
    setError("");
    setNotice("");
    try {
      const app = await hubApi("/apps", { action, name });
      await load();
      if (action === "install") {
        setTab("installed");
        setPanel(app.granted ? null : { kind: "grant", name });
      }
      if (label) setNotice(label);
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };
  const upload = async file => {
    if (!file) return;
    setBusy("upload");
    setError("");
    try {
      const app = await uploadZip(file);
      await load();
      setTab("installed");
      setPanel(app.granted ? null : { kind: "grant", name: app.name });
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
      if (fileInput.current) fileInput.current.value = "";
    }
  };
  const openRun = id => { setTab("runs"); setRunId(id); setPanel(null); };
  const apps = data?.apps || [];
  const panelApp = panel && apps.find(a => a.name === panel.name);

  return (
    <div className="hub-panel">
      <div role="tablist" aria-label={tr("应用中心")} className="hub-tabs">
        {tabs.map(([id, label]) => <button key={id} role="tab" aria-selected={tab === id} onClick={() => go(id)}>{tr(label)}</button>)}
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      {tab === "installed" && (
        <div className="hub-section">
          <section className="hub-intro">
            <p className="field-help">{tr("应用是用 JavaScript 或 TypeScript 写的脚本，可以批量操作实例和实例里的浏览器，也可以调用 AI 服务。每次运行都在独立的进程里执行。")}</p>
            <div className="hub-intro-actions">
              <input ref={fileInput} type="file" accept=".zip,application/zip" hidden onChange={e => upload(e.target.files?.[0])} />
              <button className="quiet-button" disabled={busy === "upload"} onClick={() => fileInput.current?.click()}><Upload size={14} />{tr("从文件安装")}</button>
              <button className="quiet-button" disabled={!!busy} onClick={() => setLinking(linking === null ? "" : null)}>{tr("从文件夹加载（热加载）")}</button>
              <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
            </div>
          </section>
          {linking !== null && (
            <form className="app-panel" onSubmit={async e => {
              e.preventDefault();
              setBusy("link");
              setError("");
              try {
                const app = await hubApi("/apps", { action: "link", path: linking.trim() });
                await load();
                setLinking(null);
                setPanel(app.granted ? null : { kind: "grant", name: app.name });
              } catch (err) {
                setError(err.message);
              } finally {
                setBusy("");
              }
            }}>
              <div className="hub-field">
                <label htmlFor="app-link-path">{tr("应用目录")}</label>
                <input id="app-link-path" value={linking} placeholder="D:\\apps\\my-app" onChange={e => setLinking(e.target.value)} />
                <p className="field-help">{tr("应用直接从这个目录运行。修改代码后保存即可生效，不需要重新安装或重启 Cage。")}</p>
              </div>
              <div className="hub-actions">
                <button className="primary" type="submit" disabled={busy === "link" || !linking.trim()}>{tr("加载")}</button>
                <button className="quiet-button" type="button" onClick={() => setLinking(null)}>{tr("取消")}</button>
              </div>
            </form>
          )}
          {!data && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>}
          {data && apps.length === 0 && <p className="field-help">{tr("还没有安装应用。可以在离线市场安装，或从 zip 文件安装。")}</p>}
          <ul className="hub-list">
            {apps.map(app => (
              <li key={app.name} className="hub-item">
                <div className="hub-item-main">
                  <div className="hub-item-info">
                    <strong>{app.title} <span className="hub-meta-inline">{app.version}</span>
                      {!app.granted && !app.error && <span className="hub-badge unknown">{tr("待确认权限")}</span>}
                      {app.granted && !app.enabled && <span className="hub-badge unknown">{tr("已停用")}</span>}
                      {app.linked && <span className="hub-badge ok" title={app.linked}>{tr("热加载")}</span>}
                    </strong>
                    <span className="hub-meta">{app.description}</span>
                    {app.integrity && <span className="hub-warning">{localizeBackendMessage(app.integrity, tr)}</span>}
                    {app.error && <span className="hub-warning">{app.error}</span>}
                  </div>
                  <div className="hub-actions">
                    {app.granted && app.enabled && app.actions.filter(a => a.window).map(a => (
                      <button key={a.id} className="primary" onClick={() => openAppWindow(app, a).catch(e => setError(e.message))}><AppWindowIcon size={14} />{tr("运行")}</button>
                    ))}
                    {app.granted && app.enabled && app.actions.some(a => !a.window) && <button className="primary" onClick={() => setPanel({ kind: "run", name: app.name })}><Play size={14} />{tr("运行")}</button>}
                    {!app.granted && !app.error && <button className="primary" onClick={() => setPanel({ kind: "grant", name: app.name })}>{tr("确认权限")}</button>}
                    {app.settings.length > 0 && <button className="quiet-button" onClick={() => setPanel({ kind: "settings", name: app.name })}>{tr("设置")}</button>}
                    {app.granted && <button className="quiet-button" disabled={!!busy} onClick={() => act(app.name, app.enabled ? "disable" : "enable")}>{tr(app.enabled ? "停用" : "启用")}</button>}
                    {app.granted && <button className="quiet-button" disabled={!!busy}
                      onClick={() => { if (confirm(tr("撤销“{0}”的权限？它会停用，重新确认权限后才能再次运行。", app.title))) act(app.name, "revoke", tr("已撤销权限。")); }}>{tr("撤销权限")}</button>}
                    <button className="icon-button" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy}
                      onClick={() => { if (confirm(tr("删除应用“{0}”？它的设置和存储会一并删除，运行记录保留。", app.title))) act(app.name, "remove", tr("已删除。")); }}><Trash2 size={15} /></button>
                  </div>
                </div>
                {panelApp?.name === app.name && panel.kind === "grant" && <GrantPanel app={app} onCancel={() => setPanel(null)} onDone={async () => { await load(); setPanel(null); }} />}
                {panelApp?.name === app.name && panel.kind === "run" && <RunForm app={{ ...app, actions: app.actions.filter(a => !a.window) }} onCancel={() => setPanel(null)} onStarted={run => openRun(run.id)} />}
                {panelApp?.name === app.name && panel.kind === "settings" && <SettingsForm app={app} onCancel={() => setPanel(null)} onSaved={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />}
                {panelApp?.name !== app.name && <Permissions app={app} />}
              </li>
            ))}
          </ul>
        </div>
      )}

      {tab === "catalog" && (
        <div className="hub-section">
          <p className="field-help">{tr("离线市场里的应用随 Cage 一起提供，安装时不联网。")}</p>
          <ul className="hub-list">
            {(data?.catalog || []).map(c => (
              <li key={c.name} className="hub-item">
                <div className="hub-item-main">
                  <div className="hub-item-info">
                    <strong>{c.title} <span className="hub-meta-inline">{c.version}</span></strong>
                    <span className="hub-meta">{c.description}</span>
                  </div>
                  <div className="hub-actions">
                    {c.installed === c.version
                      ? <span className="hub-badge ok">{tr("已安装")}</span>
                      : <button className="primary" disabled={!!busy} onClick={() => act(c.name, "install")}>{tr(c.installed ? "更新" : "安装")}</button>}
                  </div>
                </div>
                <Permissions app={c} />
              </li>
            ))}
          </ul>
        </div>
      )}

      {tab === "runs" && (runId ? <RunDetail id={runId} onBack={() => setRunId("")} /> : <RunsTab openRun={setRunId} />)}
      {tab === "automation" && <AutomationTab />}
      {tab === "extensions" && <ExtensionsTab />}
      {tab === "ai" && <ProvidersTab />}
    </div>
  );
}
