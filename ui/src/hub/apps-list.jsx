import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AppWindow as AppWindowIcon,
  Ban,
  Check,
  CheckCircle2,
  CircleAlert,
  Copy,
  FolderOpen,
  LoaderCircle,
  Pause,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  Upload,
  X,
  XCircle,
} from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { copyToClipboard } from "./clipboard.mjs";
import {
  EVENT_LABELS,
  PROVIDER_PRESETS,
  STATE_TEXT,
  WEEKDAY_LABELS,
  answerAppRun,
  cancelAppRun,
  clearAppRuns,
  deleteAppRun,
  fetchAppRunDetail,
  fetchAppRuns,
  fetchAutomation,
  fetchExtensions,
  fetchInstancesList,
  fetchProviders,
  formatDateTime,
  formatTime,
  openInstanceSettingsFromApps,
  pauseAppRun,
  postAutomation,
  postProviders,
  resumeAppRun,
  scopeLabel,
  seconds,
} from "./apps-api.mjs";
import { AppModal, AutomationFormModal, ConfirmModal, PermissionSummary, Permissions } from "./apps-forms.jsx";
import {
  QuestionFieldsForm,
  QuestionMarkdown,
  buildInitialFieldValues,
  formatQuestionSubmission,
  validateRequiredFields,
} from "./apps-question-form.jsx";
import { openQuestionActionInNewTab } from "./browser-action-modal.jsx";
import { isDesktopHost } from "./runtime-env.mjs";

const runIcons = { running: LoaderCircle, succeeded: CheckCircle2, failed: XCircle, canceled: Ban, interrupted: CircleAlert };

function RunQuestion({ runId, question }) {
  const tr = useTranslation();
  const [text, setText] = useState("");
  const [filter, setFilter] = useState("");
  const [fieldValues, setFieldValues] = useState(() => buildInitialFieldValues(question.fields));
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const fields = question.fields || [];
  const hasFields = fields.length > 0;
  useEffect(() => {
    setFieldValues(buildInitialFieldValues(question.fields));
    setText("");
    setError("");
  }, [question.id]);
  const answer = async (value, { skipValidation = false, isTextSubmit = false } = {}) => {
    if (hasFields && !skipValidation) {
      const lower = String(value || "").toLowerCase();
      const isAbort = lower === "canceled" || lower === "cancel" || lower === "skip" || lower === "abort" || lower === "pause";
      if (!isAbort) {
        const missing = validateRequiredFields(fields, fieldValues);
        if (missing.length > 0) {
          setError(`${tr("请填写必填项")}: ${missing.join(", ")}`);
          return;
        }
      }
    }
    setBusy(true);
    setError("");
    try {
      if (value === "opened" && question.action && !isDesktopHost()) {
        const res = await openQuestionActionInNewTab(question.action);
        if (res.blocked) {
          setError(tr("浏览器阻止了自动打开新标签页，请允许本页打开新标签页后重试。"));
          setBusy(false);
          return;
        }
      }
      const payload = hasFields
        ? formatQuestionSubmission({
            option: isTextSubmit ? "" : value,
            fields,
            values: fieldValues,
            text: isTextSubmit ? value : text,
          })
        : value;
      await answerAppRun(runId, payload);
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
      {question.message && <p className="field-help">{localizeBackendMessage(question.message, tr)}</p>}
      {question.markdown && <QuestionMarkdown content={question.markdown} />}
      {error && <p className="hub-error" role="alert">{error}</p>}
      <QuestionFieldsForm
        questionId={question.id}
        fields={fields}
        values={fieldValues}
        onChange={setFieldValues}
        disabled={busy}
        tr={tr}
      />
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
        {shown.length === 0 && options.length > 0 && <p className="field-help">{tr("没有匹配的记录")}</p>}
      </div>
      {hasFields && options.length === 0 && !question.text && (
        <div className="hub-field">
          <button type="button" className="primary" disabled={busy} onClick={() => answer("submit")}>
            {tr("提交")}
          </button>
        </div>
      )}
      {question.text && (
        <div className="hub-field">
          <label htmlFor={`app-answer-${question.id}`}>{tr("填写回答")}</label>
          <input id={`app-answer-${question.id}`} value={text} onChange={e => setText(e.target.value)} />
          <button className="primary" disabled={busy || !text.trim()} onClick={() => answer(text, { isTextSubmit: true })}>{tr("提交")}</button>
        </div>
      )}
    </div>
  );
}

export function RunDetail({ id, onBack, backLabel, onFinished, onState }) {
  const tr = useTranslation();
  const [run, setRun] = useState(null), [logs, setLogs] = useState([]), [error, setError] = useState("");
  const [logLevel, setLogLevel] = useState("all");
  const [copied, setCopied] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const after = useRef(0);
  const finished = useRef(false);
  const onFinishedRef = useRef(onFinished);
  const onStateRef = useRef(onState);
  useEffect(() => { onFinishedRef.current = onFinished; onStateRef.current = onState; }, [onFinished, onState]);
  useEffect(() => {
    let live = true, timer;
    after.current = 0;
    finished.current = false;
    setLogs([]);
    setConfirmDelete(false);
    const poll = async () => {
      try {
        const d = await fetchAppRunDetail(id, after.current);
        if (!live) return;
        if (d.log_lines.length) {
          after.current = d.log_lines[d.log_lines.length - 1].seq;
          setLogs(current => [...current, ...d.log_lines].slice(-3000));
        }
        setRun(d);
        if (onStateRef.current) onStateRef.current(d);
        if (d.state !== "running" && !finished.current) {
          finished.current = true;
          if (onFinishedRef.current) onFinishedRef.current(d);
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
    try { await cancelAppRun(id); } catch (e) { setError(e.message); }
  };
  const togglePause = async () => {
    try {
      if (run?.paused) await resumeAppRun(id);
      else await pauseAppRun(id);
      const latest = await fetchAppRunDetail(id, after.current);
      setRun(latest);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  };
  const remove = async () => {
    try {
      await deleteAppRun(id);
      setConfirmDelete(false);
      if (onBack) onBack();
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setConfirmDelete(false);
    }
  };
  const filteredLogs = useMemo(() => {
    if (logLevel === "error") return logs.filter(l => l.level === "error");
    if (logLevel === "warn") return logs.filter(l => l.level === "warn" || l.level === "error");
    return logs;
  }, [logs, logLevel]);
  const warnCount = useMemo(() => logs.filter(l => l.level === "warn" || l.level === "error").length, [logs]);
  const errCount = useMemo(() => logs.filter(l => l.level === "error").length, [logs]);
  const copyLogs = async () => {
    const text = filteredLogs.map(l => `[${formatTime(l.time)}] [${l.level}] ${l.text}`).join("\n");
    if (await copyToClipboard(text)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }
  };
  if (!run) return <p className="field-help">{error || <><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</>}</p>;
  const Icon = runIcons[run.state] || CircleAlert;
  const inputEntries = Object.entries(run.inputs || {});
  return (
    <div className="app-run">
      <div className="hub-item-main">
        <span className={`hub-op-icon ${run.state}`} aria-hidden="true"><Icon size={17} className={run.state === "running" && !run.paused ? "spin" : undefined} /></span>
        <div className="hub-item-info">
          <strong>{run.app_title} · {run.action_title}</strong>
          <span className="hub-meta">{tr(run.paused ? "已暂停" : STATE_TEXT[run.state] || run.state)} · {formatDateTime(run.started)} · {seconds(run)}s{run.instances?.length ? ` · ${run.instances.join("、")}` : ""}</span>
          <span className="hub-op-id">{run.id}</span>
        </div>
        <div className="hub-actions">
          {run.state === "running" && (
            <button className="quiet-button" onClick={togglePause}>
              {run.paused ? <Play size={14} /> : <Pause size={14} />}
              {tr(run.paused ? "继续运行" : "暂停运行")}
            </button>
          )}
          {run.state === "running" && <button className="quiet-button" onClick={cancel}><Ban size={14} />{tr("停止运行")}</button>}
          {run.state !== "running" && onBack && !backLabel && (
            <button className="icon-button hub-delete" aria-label={tr("删除记录")} title={tr("删除记录")} onClick={() => setConfirmDelete(true)}><Trash2 size={15} /></button>
          )}
          {onBack && <button className="quiet-button" onClick={onBack} disabled={backLabel && run.state === "running"}>{backLabel || tr("返回")}</button>}
        </div>
      </div>
      {confirmDelete && (
        <ConfirmModal
          title={tr("删除记录")}
          message={tr("确定删除这条运行记录及其日志？")}
          onConfirm={remove}
          onCancel={() => setConfirmDelete(false)}
        />
      )}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {inputEntries.length > 0 && (
        <div className="app-inputs-summary">
          {inputEntries.map(([k, v]) => <code key={k}>{k}: {typeof v === "object" ? JSON.stringify(v) : String(v)}</code>)}
        </div>
      )}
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
      <div className="app-log-toolbar">
        <div className="app-log-filters">
          <button type="button" className={`app-filter-chip${logLevel === "all" ? " active" : ""}`} onClick={() => setLogLevel("all")}>{tr("全部日志")} ({logs.length})</button>
          <button type="button" className={`app-filter-chip${logLevel === "warn" ? " active" : ""}`} onClick={() => setLogLevel("warn")}>{tr("警告及以上")} ({warnCount})</button>
          <button type="button" className={`app-filter-chip${logLevel === "error" ? " active" : ""}`} onClick={() => setLogLevel("error")}>{tr("仅错误")} ({errCount})</button>
        </div>
        <button type="button" className="quiet-button" disabled={filteredLogs.length === 0} onClick={copyLogs}>
          {copied ? <Check size={14} /> : <Copy size={14} />}{copied ? tr("已复制") : tr("复制日志")}
        </button>
      </div>
      <div className="app-log" role="log" aria-label={tr("运行日志")}>
        {filteredLogs.length === 0 && <span className="hub-meta">{tr("还没有日志。")}</span>}
        {filteredLogs.map(l => <div key={l.seq} className={`app-log-${l.level}`}><time>{formatTime(l.time)}</time> {l.text}</div>)}
      </div>
    </div>
  );
}

function RunsTab({ apps, openRun }) {
  const tr = useTranslation();
  const [runs, setRuns] = useState(null), [error, setError] = useState("");
  const [query, setQuery] = useState(""), [appFilter, setAppFilter] = useState(""), [stateFilter, setStateFilter] = useState("all");
  const [confirmClear, setConfirmClear] = useState(false), [confirmId, setConfirmId] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const r = await fetchAppRuns(appFilter);
      setRuns(r.runs || []);
      setError("");
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  }, [appFilter, tr]);

  useEffect(() => {
    let live = true, timer;
    const tick = async () => {
      if (!live) return;
      await load();
      if (live) timer = setTimeout(tick, 3000);
    };
    tick();
    return () => { live = false; clearTimeout(timer); };
  }, [load]);

  const appOptions = useMemo(() => {
    const map = new Map();
    for (const a of apps || []) map.set(a.name, a.title || a.name);
    for (const r of runs || []) if (!map.has(r.app)) map.set(r.app, r.app_title || r.app);
    return [...map.entries()];
  }, [apps, runs]);

  const shown = useMemo(() => {
    const list = runs || [];
    const needle = query.trim().toLowerCase();
    return list.filter(r => {
      if (stateFilter !== "all" && r.state !== stateFilter) return false;
      if (!needle) return true;
      return `${r.app_title} ${r.action_title} ${r.id} ${r.error || ""}`.toLowerCase().includes(needle);
    });
  }, [runs, stateFilter, query]);

  const deleteRun = async id => {
    setBusy(true);
    setError("");
    try {
      await deleteAppRun(id);
      setConfirmId("");
      await load();
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  const clearRuns = async () => {
    setBusy(true);
    setError("");
    try {
      await clearAppRuns(appFilter);
      setConfirmClear(false);
      await load();
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  const finishedCount = (runs || []).filter(r => r.state !== "running").length;

  return (
    <div className="hub-section">
      <div className="app-toolbar">
        <div className="app-search">
          <Search size={14} aria-hidden="true" />
          <input type="search" value={query} placeholder={tr("搜索运行记录")} aria-label={tr("搜索运行记录")} onChange={e => setQuery(e.target.value)} />
          {query && <button type="button" className="icon-button app-search-clear" aria-label={tr("清空搜索")} onClick={() => setQuery("")}><X size={13} /></button>}
        </div>
        <select aria-label={tr("按应用筛选")} value={appFilter} onChange={e => setAppFilter(e.target.value)}>
          <option value="">{tr("全部应用")}</option>
          {appOptions.map(([id, title]) => <option key={id} value={id}>{title}</option>)}
        </select>
        <select aria-label={tr("按状态筛选")} value={stateFilter} onChange={e => setStateFilter(e.target.value)}>
          <option value="all">{tr("全部状态")}</option>
          <option value="running">{tr("进行中")}</option>
          <option value="succeeded">{tr("已完成")}</option>
          <option value="failed">{tr("失败")}</option>
          <option value="canceled">{tr("已取消")}</option>
          <option value="interrupted">{tr("已中断")}</option>
        </select>
        <div className="app-toolbar-actions">
          {finishedCount > 0 && (
            <button type="button" className="quiet-button" disabled={busy} onClick={() => setConfirmClear(true)}>
              <Trash2 size={14} />{tr("清理历史")}
            </button>
          )}
          <button type="button" className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </div>
      {confirmClear && (
        <ConfirmModal
          title={tr("清理历史")}
          message={appFilter ? tr("清理所选应用的已结束运行记录？进行中的任务会保留。") : tr("清理全部已结束的运行记录？进行中的任务会保留。")}
          confirmLabel={tr("确认清理")}
          busy={busy}
          onConfirm={clearRuns}
          onCancel={() => setConfirmClear(false)}
        />
      )}
      {confirmId && (
        <ConfirmModal
          title={tr("删除记录")}
          message={tr("确定删除这条运行记录？")}
          busy={busy}
          onConfirm={() => deleteRun(confirmId)}
          onCancel={() => setConfirmId("")}
        />
      )}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {!runs && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>}
      {runs && shown.length === 0 && <p className="field-help">{runs.length === 0 ? tr("还没有运行记录。") : tr("没有匹配的记录")}</p>}
      {shown.length > 0 && (
        <ul className="hub-list">
          {shown.map(r => {
            const Icon = runIcons[r.state] || CircleAlert;
            return (
              <li key={r.id} className="hub-item">
                <div className="hub-item-main">
                  <button type="button" className="app-run-row" onClick={() => openRun(r.id)}>
                    <span className={`hub-op-icon ${r.state}`} aria-hidden="true"><Icon size={16} className={r.state === "running" ? "spin" : undefined} /></span>
                    <span className="hub-item-info">
                      <strong>{r.app_title} · {r.action_title}</strong>
                      <span className="hub-meta">{tr(STATE_TEXT[r.state] || r.state)} · {formatDateTime(r.started)} · {seconds(r)}s{r.error ? ` · ${localizeBackendMessage(r.error, tr)}` : ""}</span>
                      {r.trigger && <span className="hub-meta">{tr("由自动化触发")}：{r.trigger.name || r.trigger.id}</span>}
                    </span>
                  </button>
                  {r.state !== "running" && (
                    <div className="hub-actions">
                      <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")}
                        onClick={() => setConfirmId(r.id)}><Trash2 size={15} /></button>
                    </div>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

function AutomationTab({ apps, openRun }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [instances, setInstances] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [editor, setEditor] = useState(null);
  const [confirmDelete, setConfirmDelete] = useState(null);

  const readyApps = useMemo(() => (apps || []).filter(a => a.enabled && a.granted), [apps]);

  const load = useCallback(async () => {
    try {
      const [auto, inst] = await Promise.all([
        fetchAutomation(),
        fetchInstancesList().catch(() => ({ instances: [] })),
      ]);
      setData(auto);
      setInstances(inst.instances || inst || []);
      setError("");
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    }
  }, [tr]);
  useEffect(() => { load(); }, [load]);

  const act = async (body, closeEditor = false) => {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await postAutomation(body);
      await load();
      if (closeEditor) setEditor(null);
      setConfirmDelete(null);
      setNotice(tr("已保存。"));
      return true;
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      return false;
    } finally {
      setBusy(false);
    }
  };

  if (!data) {
    return error
      ? <p className="hub-error" role="alert">{error}</p>
      : <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>;
  }
  const schedules = data.schedules || [];
  const subscriptions = data.subscriptions || [];
  const events = data.events || Object.keys(EVENT_LABELS);

  const when = item => {
    if (item.trigger?.type === "daily") {
      const days = item.trigger.weekdays?.length
        ? ` (${item.trigger.weekdays.map(d => tr(WEEKDAY_LABELS.find(([n]) => n === d)?.[1] || String(d))).join("、")})`
        : "";
      return `${tr("每天时间（HH:MM）")} ${item.trigger.at}${days}`;
    }
    return `${tr("间隔（分钟）")} ${item.trigger?.minutes}`;
  };

  const renderRow = (kind, item) => {
    const key = `${kind}-${item.id}`;
    const appObj = (apps || []).find(a => a.name === item.app);
    const actionObj = appObj?.actions.find(a => a.id === item.action);
    const matchText = [item.match?.instance, item.match?.group, item.match?.tag].filter(Boolean).join(" / ");
    return (
      <li key={key} className="hub-item">
        <div className="hub-item-main">
          <div className="hub-item-info">
            <strong>
              {item.name}
              <span className={`hub-badge ${item.enabled ? "ok" : "unknown"}`}>{tr(item.enabled ? "已启用" : "已停用")}</span>
            </strong>
            <span className="hub-meta">
              {appObj?.title || item.app} · {actionObj?.title || item.action} · {kind === "schedule" ? when(item) : `${tr(EVENT_LABELS[item.event] || item.event)}${matchText ? ` (${matchText})` : ""}`}
              {kind === "schedule" && item.enabled && item.next_at ? ` · ${tr("下次运行")} ${formatDateTime(item.next_at)}` : ""}
              {item.last_state ? ` · ${tr(STATE_TEXT[item.last_state] || item.last_state)}` : ""}
              {item.last_error ? ` · ${localizeBackendMessage(item.last_error, tr)}` : ""}
            </span>
          </div>
          <div className="hub-actions">
            <button type="button" className="quiet-button" disabled={busy} onClick={() => act({ action: "run-now", kind, id: item.id })}>{tr("立即运行")}</button>
            {item.last_run_id && (
              <button type="button" className="quiet-button" onClick={() => openRun(item.last_run_id)}>{tr("查看记录")}</button>
            )}
            <button type="button" className="quiet-button" disabled={busy} onClick={() => setEditor({ kind, initial: item })}><Pencil size={14} />{tr("编辑")}</button>
            <button type="button" className="quiet-button" disabled={busy} onClick={() => act({ action: item.enabled ? "disable" : "enable", kind, id: item.id })}>
              {item.enabled ? tr("停用") : tr("启用")}
            </button>
            <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")}
              onClick={() => setConfirmDelete({ kind, id: item.id, name: item.name })}><Trash2 size={15} /></button>
          </div>
        </div>
      </li>
    );
  };

  return (
    <div className="hub-section">
      <div className="app-toolbar">
        <div className="hub-actions">
          <button type="button" className="quiet-button" onClick={() => setEditor({ kind: "schedule", initial: null })}>
            <Plus size={14} />{tr("新建定时任务")}
          </button>
          <button type="button" className="quiet-button" onClick={() => setEditor({ kind: "subscription", initial: null })}>
            <Plus size={14} />{tr("新建事件订阅")}
          </button>
        </div>
        <div className="app-toolbar-actions">
          <button type="button" className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {editor && (
        <AutomationFormModal
          key={`${editor.kind}-${editor.initial?.id || "new"}`}
          kind={editor.kind}
          initial={editor.initial}
          apps={readyApps}
          events={events}
          instances={instances}
          busy={busy}
          onSave={body => act(body, true)}
          onCancel={() => setEditor(null)}
        />
      )}
      {confirmDelete && (
        <ConfirmModal
          title={tr("删除")}
          message={tr("确定删除自动化“{0}”？", confirmDelete.name)}
          busy={busy}
          onConfirm={() => act({ action: "delete", kind: confirmDelete.kind, id: confirmDelete.id })}
          onCancel={() => setConfirmDelete(null)}
        />
      )}
      {schedules.length === 0 && subscriptions.length === 0 && <p className="field-help">{tr("还没有自动化。")}</p>}
      {schedules.length > 0 && (
        <>
          <h2>{tr("定时任务")}</h2>
          <ul className="hub-list">{schedules.map(item => renderRow("schedule", item))}</ul>
        </>
      )}
      {subscriptions.length > 0 && (
        <>
          <h2>{tr("事件订阅")}</h2>
          <ul className="hub-list">{subscriptions.map(item => renderRow("subscription", item))}</ul>
        </>
      )}
    </div>
  );
}

export function LegacyInstancePlugins({ active }) {
  const tr = useTranslation();
  const [plugins, setPlugins] = useState([]);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!active) return;
    fetchExtensions()
      .then(d => {
        setPlugins((d.extensions || []).filter(item => item.kind === "plugin"));
        setError("");
      })
      .catch(() => {});
  }, [active]);

  if (plugins.length === 0) return null;

  return (
    <details className="app-legacy-plugins">
      <summary>{tr("实例内置插件 ({0})", plugins.length)}</summary>
      {error && <p className="hub-error" role="alert">{error}</p>}
      <ul className="hub-list">
        {plugins.map((item, index) => {
          const instance = item.scope?.startsWith("instance:") ? item.scope.slice("instance:".length) : "";
          return (
            <li key={`${item.scope}-${item.id || index}`} className="hub-item">
              <div className="hub-item-main">
                <div className="hub-item-info">
                  <strong>{item.title || item.id}</strong>
                  <span className="hub-meta">
                    {item.owner ? item.owner : tr("实例")}
                    {item.version ? ` · ${item.version}` : ""}
                    {item.problem ? "" : ` · ${item.enabled ? tr("已启用") : tr("已停用")}`}
                  </span>
                </div>
                {instance && (
                  <div className="hub-actions">
                    <button type="button" className="quiet-button" onClick={() => openInstanceSettingsFromApps(instance).catch(e => setError(localizeBackendMessage(e.message, tr)))}>
                      {tr("打开实例设置")}
                    </button>
                  </div>
                )}
              </div>
            </li>
          );
        })}
      </ul>
    </details>
  );
}

export function OpsTab({ apps, subtab, onSubtabChange, runId, setRunId, openRun }) {
  const tr = useTranslation();
  const declared = useMemo(() => {
    const rows = [];
    for (const app of apps || []) {
      if (!app.has_triggers || !app.triggers) continue;
      for (const s of app.triggers.schedules || []) {
        const timing = s.every_minutes > 0 ? tr("每 {0} 分钟", s.every_minutes) : `${tr("每天")} ${s.at}`;
        rows.push({ key: `${app.name}:sch:${s.id}`, kind: "schedule", app, title: s.title, detail: timing });
      }
      for (const ev of app.triggers.events || []) {
        rows.push({ key: `${app.name}:ev:${ev.id}`, kind: "event", app, title: ev.title, detail: tr(EVENT_LABELS[ev.event] || ev.event) });
      }
    }
    return rows;
  }, [apps, tr]);

  return (
    <div className="hub-section">
      <div className="app-ops-switch" role="tablist" aria-label={tr("调度与日志")}>
        <button type="button" role="tab" aria-selected={subtab === "automation"} className={`app-filter-chip${subtab === "automation" ? " active" : ""}`} onClick={() => onSubtabChange("automation")}>
          {tr("定时与事件")}
        </button>
        <button type="button" role="tab" aria-selected={subtab === "runs"} className={`app-filter-chip${subtab === "runs" ? " active" : ""}`} onClick={() => onSubtabChange("runs")}>
          {tr("运行记录")}
        </button>
      </div>
      {subtab === "automation" && (
        <>
          {declared.length > 0 && (
            <div className="app-declared-triggers">
              <h2>{tr("应用声明的触发器")}</h2>
              <ul className="hub-list">
                {declared.map(item => (
                  <li key={item.key} className="hub-item">
                    <div className="hub-item-main">
                      <div className="hub-item-info">
                        <strong>
                          {item.title}
                          <span className={`hub-badge ${item.app.enabled && item.app.granted ? "ok" : "unknown"}`}>
                            {tr(item.app.enabled && item.app.granted ? "已启用" : "已停用")}
                          </span>
                        </strong>
                        <span className="hub-meta">{item.app.title} · {item.detail}</span>
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}
          <AutomationTab apps={apps} openRun={openRun} />
        </>
      )}
      {subtab === "runs" && (runId ? <RunDetail id={runId} onBack={() => setRunId("")} /> : <RunsTab apps={apps} openRun={setRunId} />)}
    </div>
  );
}

export function ProvidersTab() {
  const tr = useTranslation();
  const [providers, setProviders] = useState(null), [form, setForm] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [testing, setTesting] = useState(""), [testResults, setTestResults] = useState({});
  const [confirmAction, setConfirmAction] = useState(null);
  const [saving, setSaving] = useState(false);

  const load = useCallback(async () => {
    try { setProviders((await fetchProviders()).providers); } catch (e) { setError(localizeBackendMessage(e.message, tr)); }
  }, [tr]);
  useEffect(() => { load(); }, [load]);

  const send = async body => {
    setSaving(true);
    setError("");
    setNotice("");
    try {
      setProviders((await postProviders(body)).providers);
      setForm(null);
      setConfirmAction(null);
      setNotice(tr("已保存。"));
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setSaving(false);
    }
  };

  const testProvider = async id => {
    setTesting(id);
    setError("");
    try {
      const res = await postProviders({ action: "test", id });
      setTestResults(current => ({ ...current, [id]: res }));
    } catch (e) {
      setTestResults(current => ({ ...current, [id]: { ok: false, message: localizeBackendMessage(e.message, tr) } }));
    } finally {
      setTesting("");
    }
  };

  const formId = "app-provider-modal-form";

  return (
    <div className="hub-section">
      <div className="app-toolbar">
        <p className="field-help">{tr("API Key 仅保存在本机，应用脚本无法直接读取。")}</p>
        <div className="app-toolbar-actions">
          <button type="button" className="quiet-button" onClick={() => setForm({ id: "", name: "", base_url: "https://", model: "", api_key: "", isNew: true })}>
            <Plus size={14} />{tr("添加 AI 服务")}
          </button>
        </div>
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && !form && <p className="hub-error" role="alert">{error}</p>}
      {!providers && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>}
      <ul className="hub-list">
        {(providers || []).map(p => {
          const testRes = testResults[p.id];
          return (
            <li key={p.id} className="hub-item">
              <div className="hub-item-main">
                <div className="hub-item-info">
                  <strong>{p.name} <span className={`hub-badge ${p.has_key ? "ok" : "unknown"}`}>{tr(p.has_key ? "已填写 Key" : "未填写 Key")}</span></strong>
                  <span className="hub-meta">{p.base_url} · {p.model} · {p.id}</span>
                  {testRes && (
                    <span className={testRes.ok ? "app-test-ok" : "app-test-fail"}>
                      {testRes.ok
                        ? `${tr("连接正常")} (${testRes.latency_ms} ms)`
                        : localizeBackendMessage(testRes.message, tr)}
                    </span>
                  )}
                </div>
                <div className="hub-actions">
                  {p.has_key && (
                    <button type="button" className="quiet-button" disabled={testing === p.id} onClick={() => testProvider(p.id)}>
                      {testing === p.id ? <LoaderCircle size={14} className="spin" /> : null}
                      {tr("测试连接")}
                    </button>
                  )}
                  <button type="button" className="quiet-button" onClick={() => { setError(""); setForm({ ...p, api_key: "" }); }}>{tr("编辑")}</button>
                  {p.has_key && (
                    <button type="button" className="quiet-button" onClick={() => setConfirmAction({ id: p.id, action: "clear-key", name: p.name })}>{tr("清除 Key")}</button>
                  )}
                  <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")}
                    onClick={() => setConfirmAction({ id: p.id, action: "remove", name: p.name })}><Trash2 size={15} /></button>
                </div>
              </div>
            </li>
          );
        })}
      </ul>
      {confirmAction && (
        <ConfirmModal
          title={confirmAction.action === "clear-key" ? tr("清除 Key") : tr("删除")}
          message={confirmAction.action === "clear-key"
            ? tr("确定清除“{0}”的 API Key？", confirmAction.name)
            : tr("确定删除 AI 服务“{0}”？", confirmAction.name)}
          confirmLabel={tr("确认")}
          busy={saving}
          onConfirm={() => send({ action: confirmAction.action, id: confirmAction.id })}
          onCancel={() => setConfirmAction(null)}
        />
      )}
      {form && (
        <AppModal
          title={tr(form.isNew ? "添加 AI 服务" : "编辑 AI 服务")}
          busy={saving}
          onClose={() => { setForm(null); setError(""); }}
          footer={(
            <footer className="app-modal-footer">
              <button type="button" className="quiet-button" disabled={saving} onClick={() => { setForm(null); setError(""); }}>{tr("取消")}</button>
              <button type="submit" form={formId} className="primary" disabled={saving}>{tr("保存")}</button>
            </footer>
          )}
        >
          <form id={formId} className="app-action-form" onSubmit={e => {
            e.preventDefault();
            const { isNew, has_key, ...provider } = form;
            void isNew; void has_key;
            send({ action: "save", provider });
          }}>
            {form.isNew && (
              <div className="app-presets">
                <span className="hub-meta">{tr("常用预设：")}</span>
                {PROVIDER_PRESETS.map(preset => (
                  <button key={preset.id} type="button" className="app-filter-chip" onClick={() => setForm({ ...form, ...preset })}>
                    {preset.id === "siliconflow" ? tr("硅基流动") : preset.name}
                  </button>
                ))}
              </div>
            )}
            {[["id", "标识"], ["name", "名称"], ["base_url", "接口地址"], ["model", "默认模型"]].map(([key, label]) => (
              <div className="hub-field" key={key}>
                <label htmlFor={`provider-${key}`}>{tr(label)}</label>
                <input id={`provider-${key}`} value={form[key]} disabled={key === "id" && !form.isNew} onChange={e => setForm({ ...form, [key]: e.target.value })} />
                {key === "id" && form.isNew && <p className="field-help">{tr("仅支持小写字母、数字和连字符")}</p>}
              </div>
            ))}
            <div className="hub-field">
              <label htmlFor="provider-key">API Key</label>
              <input id="provider-key" type="password" autoComplete="off" value={form.api_key} placeholder={form.has_key ? tr("已保存；留空则不修改") : ""}
                onChange={e => setForm({ ...form, api_key: e.target.value })} />
            </div>
            {error && <p className="hub-error" role="alert">{error}</p>}
          </form>
        </AppModal>
      )}
    </div>
  );
}

export function InstalledAppsList({
  data, error, apps, filteredApps, appQuery, setAppQuery, appFilter, setAppFilter,
  fileInput, upload, busy, openLinkModal, load, bridge, active,
  handlePrimaryRun, setPanel, setError, exportApp, openSettings, act, setConfirmRemoveApp,
}) {
  const tr = useTranslation();
  return (
    <div className="hub-section">
      <div className="app-toolbar">
        <div className="app-search">
          <Search size={14} aria-hidden="true" />
          <input type="search" value={appQuery} placeholder={tr("搜索应用名称或描述")} aria-label={tr("搜索应用名称或描述")} onChange={e => setAppQuery(e.target.value)} />
          {appQuery && <button type="button" className="icon-button app-search-clear" aria-label={tr("清空搜索")} onClick={() => setAppQuery("")}><X size={13} /></button>}
        </div>
        <select aria-label={tr("按状态筛选")} value={appFilter} onChange={e => setAppFilter(e.target.value)}>
          <option value="all">{tr("全部 ({0})", apps.length)}</option>
          <option value="enabled">{tr("已启用")}</option>
          <option value="disabled">{tr("已停用")}</option>
          <option value="pending">{tr("待确认权限")}</option>
          <option value="launch">{tr("有运行入口")}</option>
          <option value="instance">{tr("实例扩展")}</option>
          <option value="triggers">{tr("定时/事件")}</option>
        </select>
        <div className="app-toolbar-actions">
          <input ref={fileInput} type="file" accept=".zip,application/zip" hidden onChange={e => upload(e.target.files?.[0])} />
          <button type="button" className="quiet-button" disabled={busy === "upload"} onClick={() => fileInput.current?.click()}><Upload size={14} />{tr("从文件安装")}</button>
          <button type="button" className="quiet-button" disabled={!!busy} onClick={openLinkModal}>{tr("热加载目录")}</button>
          <button type="button" className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </div>

      {!data && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>}
      {data && apps.length === 0 && <p className="field-help">{tr("还没有安装应用。可以在市场安装，或从 zip 文件安装。")}</p>}
      {data && apps.length > 0 && filteredApps.length === 0 && <p className="field-help">{tr("没有匹配的记录")}</p>}
      {filteredApps.length > 0 && (
        <ul className="hub-list">
          {filteredApps.map(app => {
            const canRun = app.has_launch && app.granted && app.enabled;
            const launchAction = app.entries?.launch?.action ? app.actions.find(a => a.id === app.entries.launch.action) : null;
            const launchIsWindow = Boolean(app.entries?.launch?.page || launchAction?.window);
            return (
              <li key={app.name} className="hub-item">
                <div className="app-card">
                  <div className="app-card-head">
                    <div className="app-card-title">
                      {app.icon_url && <img className="app-card-icon" src={app.icon_url} alt="" />}
                      <strong>{app.title}</strong>
                      <span className="hub-meta-inline">{app.version}</span>
                      {!app.granted && !app.error && <span className="hub-badge unknown">{tr("待确认权限")}</span>}
                      {app.granted && !app.enabled && <span className="hub-badge unknown">{tr("已停用")}</span>}
                      {app.linked && <span className="hub-badge ok" title={app.linked}>{tr("热加载")}</span>}
                    </div>
                    <div className="hub-actions">
                      {canRun && (
                        <button type="button" className="primary" onClick={() => handlePrimaryRun(app)}>
                          {launchIsWindow ? <AppWindowIcon size={14} /> : <Play size={14} />}
                          {tr("运行")}
                        </button>
                      )}
                      {!app.granted && !app.error && (
                        <button type="button" className="primary" onClick={() => setPanel({ kind: "permissions", name: app.name })}>{tr("确认权限")}</button>
                      )}
                    </div>
                  </div>
                  {app.description && <p className="app-card-desc">{app.description}</p>}
                  {app.integrity && <span className="hub-warning">{localizeBackendMessage(app.integrity, tr)}</span>}
                  {app.error && <span className="hub-warning">{app.error}</span>}
                  <div className="app-card-foot">
                    <div className="app-card-meta">
                      {!app.error && (
                        <PermissionSummary app={app} onManage={() => setPanel({ kind: "permissions", name: app.name })} />
                      )}
                      {app.has_launch && <span className="app-cap-chip">{tr("运行入口")}</span>}
                      {app.menu_titles?.length > 0 && <span className="app-cap-chip">{tr("侧边栏")}</span>}
                      {app.status_bar?.length > 0 && <span className="app-cap-chip">{tr("状态栏")}</span>}
                      {app.has_instance && <span className="app-cap-chip">{tr("实例扩展")} · {scopeLabel(app.scope, tr)}</span>}
                      {app.has_triggers && <span className="app-cap-chip">{tr("定时/事件")}</span>}
                      {app.permissions?.includes("ui.window") && <span className="app-cap-chip">{tr("主动弹窗")}</span>}
                      {app.permissions?.includes("ui.topmost") && <span className="app-cap-chip">{tr("可置顶")}</span>}
                      {app.linked && (
                        <span className="app-linked-chip" title={app.linked}>
                          <code>{app.linked}</code>
                          {bridge && (
                            <button type="button" className="icon-button" aria-label={tr("打开目录")} title={tr("打开目录")}
                              onClick={() => bridge.postMessage({ action: "openDirectory", path: app.linked }).catch(e => setError(localizeBackendMessage(e.message, tr)))}>
                              <FolderOpen size={14} />
                            </button>
                          )}
                        </span>
                      )}
                    </div>
                    <div className="app-card-actions">
                      <button type="button" className="quiet-button" onClick={() => setPanel({ kind: "detail", name: app.name })}>{tr("详情")}</button>
                      {!app.error && (
                        <button type="button" className="quiet-button" disabled={!!busy} onClick={() => exportApp(app)}>{tr("导出")}</button>
                      )}
                      {app.has_instance && app.granted && !app.error && (
                        <button type="button" className="quiet-button" onClick={() => setPanel({ kind: "scope", name: app.name })}>{tr("实例范围")}</button>
                      )}
                      {app.granted && !app.error && (
                        <button type="button" className="quiet-button" onClick={() => setPanel({ kind: "permissions", name: app.name })}>{tr("权限管理")}</button>
                      )}
                      {app.has_settings && (
                        <button type="button" className="quiet-button" onClick={() => openSettings(app)}>{tr("设置")}</button>
                      )}
                      {app.granted && (
                        <button type="button" className="quiet-button" disabled={!!busy} onClick={() => act(app.name, app.enabled ? "disable" : "enable")}>
                          {tr(app.enabled ? "停用" : "启用")}
                        </button>
                      )}
                      <button type="button" className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy}
                        onClick={() => setConfirmRemoveApp(app)}><Trash2 size={15} /></button>
                    </div>
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      )}
      <LegacyInstancePlugins active={active} />
    </div>
  );
}

export function CatalogAppsList({ data, error, filteredCatalog, catQuery, setCatQuery, busy, act }) {
  const tr = useTranslation();
  return (
    <div className="hub-section">
      <div className="app-toolbar">
        <div className="app-search">
          <Search size={14} aria-hidden="true" />
          <input type="search" value={catQuery} placeholder={tr("搜索市场")} aria-label={tr("搜索市场")} onChange={e => setCatQuery(e.target.value)} />
          {catQuery && <button type="button" className="icon-button app-search-clear" aria-label={tr("清空搜索")} onClick={() => setCatQuery("")}><X size={13} /></button>}
        </div>
      </div>
      {!data && !error && <p className="field-help"><LoaderCircle size={15} className="spin" /> {tr("正在读取…")}</p>}
      {data && filteredCatalog.length === 0 && <p className="field-help">{tr("没有匹配的记录")}</p>}
      <ul className="hub-list">
        {filteredCatalog.map(c => (
          <li key={c.name} className="hub-item">
            <div className="app-card">
              <div className="app-card-head">
                <div className="app-card-title">
                  <strong>{c.title}</strong>
                  <span className="hub-meta-inline">{c.version}</span>
                  {c.installed && c.installed !== c.version && (
                    <span className="hub-badge warn">{tr("已装 {0}", c.installed)}</span>
                  )}
                </div>
                <div className="hub-actions">
                  {c.installed === c.version
                    ? <span className="hub-badge ok">{tr("已安装")}</span>
                    : <button type="button" className="primary" disabled={!!busy} onClick={() => act(c.name, "install")}>{tr(c.installed ? "更新" : "安装")}</button>}
                </div>
              </div>
              {c.description && <p className="app-card-desc">{c.description}</p>}
              {c.permissions.length > 0 && (
                <details className="app-perm-details">
                  <summary>{tr("所需权限 ({0})", c.permissions.length)}</summary>
                  <Permissions app={c} />
                </details>
              )}
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}
