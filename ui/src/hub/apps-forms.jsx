import React, { useEffect, useMemo, useState } from "react";
import { AppWindow as AppWindowIcon, FolderOpen, Play, Shield, X } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { MarkdownView } from "./markdown";
import {
  EVENT_LABELS,
  PERMISSION_TEXT,
  SOURCE_LABELS,
  WEEKDAY_LABELS,
  fetchInstancesList,
  formatDateTime,
  postAppAction,
  scopeLabel,
  startAppRun,
} from "./apps-api.mjs";

export function AppModal({ title, onClose, size = "", footer = null, busy = false, children }) {
  const tr = useTranslation();
  useEffect(() => {
    const onKey = event => {
      if (event.key === "Escape" && !busy) onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, busy]);
  return (
    <div className="app-modal-backdrop" onMouseDown={e => {
      if (!busy && e.target === e.currentTarget) onClose();
    }}>
      <section className={`app-modal${size ? ` ${size}` : ""}`} role="dialog" aria-modal="true" aria-label={title}>
        <header className="app-modal-header">
          <h2>{title}</h2>
          <button type="button" className="icon-button" disabled={busy} aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}>
            <X size={18} />
          </button>
        </header>
        <div className="app-modal-body">{children}</div>
        {footer}
      </section>
    </div>
  );
}

export function ConfirmModal({ title, message, confirmLabel, onConfirm, onCancel, busy = false }) {
  const tr = useTranslation();
  return (
    <AppModal
      title={title}
      size="narrow"
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
          <button type="button" className="primary danger" disabled={busy} onClick={onConfirm}>{confirmLabel || tr("确认删除")}</button>
        </footer>
      )}
    >
      <p className="field-help">{message}</p>
    </AppModal>
  );
}

export function Permissions({ app }) {
  const tr = useTranslation();
  return (
    <ul className="app-permissions">
      {app.permissions.length === 0 && <li>{tr("不需要任何权限")}</li>}
      {app.permissions.map(p => <li key={p}><code>{p}</code> {tr(PERMISSION_TEXT[p] || p)}</li>)}
      {app.network?.length > 0 && <li>{tr("可访问的网站：{0}", app.network.join("、"))}</li>}
    </ul>
  );
}

export function PermissionSummary({ app, onManage }) {
  const tr = useTranslation();
  if (!app.permissions.length && !(app.network?.length > 0)) {
    return <span className="app-perm-pill">{tr("无需权限")}</span>;
  }
  const grantedPerms = new Set(app.granted ? (app.granted_permissions ?? app.permissions) : []);
  const totalCount = app.permissions.length;
  const activeCount = app.permissions.filter(p => grantedPerms.has(p)).length;
  const hasMCP = app.permissions.includes("mcp");
  const mcpOn = grantedPerms.has("mcp");
  return (
    <div className="app-perm-pills">
      <button type="button" className="app-perm-pill app-perm-summary" onClick={onManage} title={tr("点击管理权限")}>
        <Shield size={11} aria-hidden="true" />
        {app.granted ? tr("权限 {0}/{1}", activeCount, totalCount) : tr("待确认权限")}
      </button>
      {hasMCP && (
        <button type="button" className={`app-perm-pill app-perm-summary danger${mcpOn ? "" : " off"}`} onClick={onManage} title={tr(PERMISSION_TEXT.mcp)}>
          <code>mcp</code>
        </button>
      )}
    </div>
  );
}

export function PermissionManagerModal({ app, onDone, onCancel }) {
  const tr = useTranslation();
  const [perms, setPerms] = useState(() => new Set(
    app.granted ? (app.granted_permissions ?? app.permissions) : app.permissions,
  ));
  const [network, setNetwork] = useState(() => new Set(
    app.granted ? (app.granted_network ?? app.network ?? []) : (app.network || []),
  ));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const hasMCP = app.permissions.includes("mcp");

  const togglePerm = p => {
    setPerms(current => {
      const next = new Set(current);
      if (next.has(p)) {
        next.delete(p);
      } else {
        next.add(p);
        if (p === "network" && network.size === 0 && app.network?.length) {
          setNetwork(new Set(app.network));
        }
      }
      return next;
    });
  };

  const toggleHost = host => {
    setNetwork(current => {
      const next = new Set(current);
      if (next.has(host)) {
        next.delete(host);
      } else {
        next.add(host);
        setPerms(p => new Set([...p, "network"]));
      }
      return next;
    });
  };

  const grantAll = () => {
    setPerms(new Set(app.permissions));
    setNetwork(new Set(app.network || []));
  };

  const clearAll = () => {
    setPerms(new Set());
    setNetwork(new Set());
  };

  const save = async () => {
    setBusy(true);
    setError("");
    try {
      const updated = await postAppAction({
        action: "permissions",
        name: app.name,
        permissions: [...perms],
        network: perms.has("network") ? [...network] : [],
      });
      onDone(updated);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setBusy(false);
    }
  };

  return (
    <AppModal
      title={tr("“{0}”权限管理", app.title)}
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer app-modal-footer-split">
          <div className="hub-actions">
            <button type="button" className="quiet-button" disabled={busy} onClick={grantAll}>{tr("全部授予")}</button>
            <button type="button" className="quiet-button" disabled={busy} onClick={clearAll}>{tr("全部取消")}</button>
          </div>
          <div className="hub-actions">
            <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
            <button type="button" className="primary" disabled={busy} onClick={save}>{tr(app.granted ? "保存权限" : "确认并启用")}</button>
          </div>
        </footer>
      )}
    >
      {hasMCP
        ? <p className="hub-warning">{tr("此应用申请了 MCP 权限，开启后可执行 Cage 的全部管理与敏感操作，请谨慎授权。")}</p>
        : <p className="field-help">{tr("按需开启或关闭权限；未开启的权限在运行时会向你动态申请。")}</p>}
      <div className="app-perm-list">
        {app.permissions.length === 0 && <p className="field-help">{tr("不需要任何权限")}</p>}
        {app.permissions.map(p => (
          <div key={p}>
            <label className="app-perm-row">
              <input type="checkbox" checked={perms.has(p)} disabled={busy} onChange={() => togglePerm(p)} />
              <span className="app-perm-row-body">
                <span className="app-perm-row-head">
                  <code>{p}</code>
                  {p === "mcp" && <span className="hub-badge warn">{tr("高风险")}</span>}
                </span>
                <span className="hub-meta">{tr(PERMISSION_TEXT[p] || p)}</span>
              </span>
            </label>
            {p === "network" && app.network?.length > 0 && (
              <div className="app-perm-hosts">
                {app.network.map(host => (
                  <label key={host} className="app-check">
                    <input type="checkbox" checked={perms.has("network") && network.has(host)} disabled={busy} onChange={() => toggleHost(host)} />
                    <code>{host}</code>
                  </label>
                ))}
              </div>
            )}
          </div>
        ))}
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
    </AppModal>
  );
}

export function AppDetailModal({ app, onClose, onManagePermissions, onOpenSettings, onManageScope }) {
  const tr = useTranslation();
  const statusText = app.error
    ? tr("加载异常")
    : !app.granted
      ? tr("待确认权限")
      : app.enabled
        ? tr("已启用")
        : tr("已停用");
  const capabilities = [];
  if (app.has_launch) capabilities.push(tr("运行入口"));
  if (app.menu_titles?.length > 0) capabilities.push(`${tr("侧边栏")} (${app.menu_titles.join("、")})`);
  if (app.status_bar?.length > 0) capabilities.push(`${tr("状态栏")} (${app.status_bar.map(s => s.title).join("、")})`);
  if (app.has_instance) capabilities.push(`${tr("实例扩展")} · ${scopeLabel(app.scope, tr)}`);
  if (app.has_triggers) capabilities.push(tr("定时/事件"));
  if (app.permissions?.includes("ui.window")) capabilities.push(tr("主动弹窗"));

  return (
    <AppModal
      title={tr("“{0}”详情", app.title)}
      size="wide"
      onClose={onClose}
      footer={(
        <footer className="app-modal-footer app-modal-footer-split">
          <div className="hub-actions">
            {app.has_instance && app.granted && !app.error && (
              <button type="button" className="quiet-button" onClick={onManageScope}>{tr("实例范围")}</button>
            )}
            {!app.error && (
              <button type="button" className="quiet-button" onClick={onManagePermissions}>{tr("权限管理")}</button>
            )}
            {app.has_settings && (
              <button type="button" className="quiet-button" onClick={onOpenSettings}>{tr("设置")}</button>
            )}
          </div>
          <button type="button" className="primary" onClick={onClose}>{tr("关闭")}</button>
        </footer>
      )}
    >
      <div className="app-detail-section">
        <h3 className="app-detail-heading">{tr("基本信息")}</h3>
        <dl className="app-detail-grid">
          <dt>{tr("名称")}</dt>
          <dd><strong>{app.title}</strong></dd>
          <dt>{tr("标识")}</dt>
          <dd><code>{app.name}</code></dd>
          <dt>{tr("版本")}</dt>
          <dd>{app.version || "—"}</dd>
          <dt>{tr("状态")}</dt>
          <dd>{statusText}</dd>
          <dt>{tr("作者")}</dt>
          <dd>{app.author || "—"}</dd>
          <dt>{tr("安装来源")}</dt>
          <dd>{app.source ? tr(SOURCE_LABELS[app.source] || app.source) : "—"}</dd>
          <dt>{tr("安装时间")}</dt>
          <dd>{app.installed_at ? formatDateTime(app.installed_at) : "—"}</dd>
          <dt>{tr("更新时间")}</dt>
          <dd>{app.updated_at ? formatDateTime(app.updated_at) : "—"}</dd>
          {app.linked && (
            <>
              <dt>{tr("热加载路径")}</dt>
              <dd><code>{app.linked}</code></dd>
            </>
          )}
          <dt>{tr("简短描述")}</dt>
          <dd>{app.description || "—"}</dd>
          <dt>{tr("注册能力")}</dt>
          <dd>
            {capabilities.length > 0
              ? <div className="app-detail-caps">{capabilities.map(c => <span key={c} className="app-cap-chip">{c}</span>)}</div>
              : "—"}
          </dd>
          <dt>{tr("权限")}</dt>
          <dd><Permissions app={app} /></dd>
        </dl>
      </div>

      <div className="app-detail-section app-detail-rich">
        <h3 className="app-detail-heading">{tr("应用介绍")}</h3>
        {app.readme
          ? <MarkdownView content={app.readme} />
          : <p className="field-help">{tr("该应用未提供详细图文介绍。")}</p>}
      </div>
    </AppModal>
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

export function RunForm({ app, onStarted, onCancel, formId = "", onBusyChange = null }) {
  const tr = useTranslation();
  const [actionId, setActionId] = useState(app.actions[0]?.id || "");
  const action = app.actions.find(a => a.id === actionId) || app.actions[0];
  const defaults = a => Object.fromEntries((a?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
  const [values, setValues] = useState(() => defaults(action));
  const [instances, setInstances] = useState(null), [busy, setBusy] = useState(false), [error, setError] = useState("");
  useEffect(() => {
    if (action?.inputs?.some(i => i.type === "instances")) fetchInstancesList().then(r => setInstances(r.instances || r || [])).catch(() => setInstances([]));
  }, [action]);
  useEffect(() => {
    if (onBusyChange) onBusyChange(busy);
  }, [busy, onBusyChange]);
  const start = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      onStarted(await startAppRun(app.name, action.id, values));
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setBusy(false);
    }
  };
  const body = (
    <form id={formId || undefined} className="app-action-form" onSubmit={start}>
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
      {!formId && (
        <div className="hub-actions">
          <button className="primary" type="submit" disabled={busy}><Play size={14} />{tr("开始运行")}</button>
          <button className="quiet-button" type="button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
        </div>
      )}
    </form>
  );
  return formId ? body : <div className="app-panel">{body}</div>;
}

export function RunModal({ app, actions = null, onStarted, onCancel, onOpenWindow }) {
  const tr = useTranslation();
  const list = actions || app.actions;
  const windowActions = useMemo(() => list.filter(a => a.window), [list]);
  const panelActions = useMemo(() => list.filter(a => !a.window), [list]);
  const [winError, setWinError] = useState("");
  const [busy, setBusy] = useState(false);
  const formId = "app-run-modal-form";

  return (
    <AppModal
      title={tr("运行“{0}”", app.title)}
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
          {panelActions.length > 0 && (
            <button type="submit" form={formId} className="primary" disabled={busy}>
              <Play size={14} />{tr("开始运行")}
            </button>
          )}
        </footer>
      )}
    >
      {windowActions.length > 0 && (
        <div className={panelActions.length > 0 ? "app-window-actions" : undefined}>
          {windowActions.map(a => (
            <div key={a.id} className="app-window-action-row">
              <div className="hub-item-info">
                <strong>{a.title}</strong>
                {a.description && <span className="hub-meta">{a.description}</span>}
              </div>
              <button type="button" className="primary" onClick={() => onOpenWindow(app, a).then(onCancel).catch(e => setWinError(localizeBackendMessage(e.message, tr)))}>
                <AppWindowIcon size={14} />{tr("打开独立窗口")}
              </button>
            </div>
          ))}
          {winError && <p className="hub-error" role="alert">{winError}</p>}
        </div>
      )}
      {panelActions.length > 0 && (
        <RunForm app={{ ...app, actions: panelActions }} formId={formId} onStarted={onStarted} onCancel={onCancel} onBusyChange={setBusy} />
      )}
    </AppModal>
  );
}

export function SettingsModal({ app, onSaved, onCancel }) {
  const tr = useTranslation();
  const [values, setValues] = useState(() => Object.fromEntries(app.settings.filter(s => s.type !== "secret").map(s => [s.id, s.value || ""])));
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const formId = "app-settings-modal-form";
  const save = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      onSaved(await postAppAction({ action: "settings", name: app.name, settings: values }));
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setBusy(false);
    }
  };
  return (
    <AppModal
      title={tr("“{0}”设置", app.title)}
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
          <button type="submit" form={formId} className="primary" disabled={busy}>{tr("保存")}</button>
        </footer>
      )}
    >
      <form id={formId} className="app-action-form" onSubmit={save}>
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
      </form>
    </AppModal>
  );
}

export function ScopeModal({ app, onDone, onCancel }) {
  const tr = useTranslation();
  const initialMode = app.scope?.mode || "none";
  const [mode, setMode] = useState(initialMode);
  const [selected, setSelected] = useState(() => new Set(app.scope?.instances || []));
  const [instances, setInstances] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    fetchInstancesList().then(d => setInstances(d.instances || d || [])).catch(() => {});
  }, []);

  const toggle = id => {
    setSelected(current => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const save = async () => {
    setBusy(true);
    setError("");
    try {
      const updated = await postAppAction({
        action: "scope",
        name: app.name,
        scope: { mode, instances: mode === "selected" ? [...selected] : [] },
      });
      onDone(updated);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
      setBusy(false);
    }
  };

  return (
    <AppModal
      title={tr("“{0}”实例范围", app.title)}
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
          <button type="button" className="primary" disabled={busy} onClick={save}>{tr("保存")}</button>
        </footer>
      )}
    >
      <p className="field-help">{tr("选择向哪些实例注入这个应用声明的扩展能力。")}</p>
      <div className="app-perm-list">
        {[
          ["all", "全部实例", "所有运行中或新建的实例都会生效"],
          ["selected", "指定实例", "仅在选中的实例中生效"],
          ["none", "停用注入", "暂不向任何实例注入"],
        ].map(([value, label, hint]) => (
          <label key={value} className="app-perm-row">
            <input type="radio" name="app-scope-mode" checked={mode === value} onChange={() => setMode(value)} />
            <div className="app-perm-row-body">
              <strong>{tr(label)}</strong>
              <span className="field-help">{tr(hint)}</span>
            </div>
          </label>
        ))}
      </div>
      {mode === "selected" && (
        <div className="app-perm-hosts">
          {instances.length === 0
            ? <p className="field-help">{tr("当前没有可选实例。")}</p>
            : instances.map(inst => (
              <label key={inst.id} className="app-check">
                <input type="checkbox" checked={selected.has(inst.id)} onChange={() => toggle(inst.id)} />
                <span>{inst.name}</span>
              </label>
            ))}
        </div>
      )}
      {error && <p className="hub-error" role="alert">{error}</p>}
    </AppModal>
  );
}

export function AutomationFormModal({ kind, initial, apps, events, instances, onSave, onCancel, busy }) {
  const tr = useTranslation();
  const [form, setForm] = useState(() => {
    const defaultApp = initial?.app || apps[0]?.name || "";
    const appObj = apps.find(a => a.name === defaultApp);
    const defaultAction = initial?.action || appObj?.actions[0]?.id || "";
    const actionObj = appObj?.actions.find(a => a.id === defaultAction);
    const defaultInputs = Object.fromEntries((actionObj?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
    return {
      id: initial?.id || "",
      name: initial?.name || "",
      enabled: initial ? initial.enabled : true,
      app: defaultApp,
      action: defaultAction,
      inputs: { ...defaultInputs, ...(initial?.inputs || {}) },
      type: initial?.trigger?.type || "interval",
      minutes: String(initial?.trigger?.minutes || 60),
      at: initial?.trigger?.at || "09:00",
      weekdays: initial?.trigger?.weekdays || [],
      event: initial?.event || events[0] || "instance.started",
      group: initial?.match?.group || "",
      tag: initial?.match?.tag || "",
      instance: initial?.match?.instance || "",
      cooldown: String(initial?.cooldown_seconds ?? 0),
      retries: String(initial?.retry?.max_attempts ?? 0),
    };
  });

  const selectedApp = apps.find(a => a.name === form.app);
  const actions = selectedApp?.actions || [];
  const selectedAction = actions.find(a => a.id === form.action);
  const formId = "app-automation-modal-form";

  const changeApp = nextAppName => {
    const appObj = apps.find(a => a.name === nextAppName);
    const firstAction = appObj?.actions[0];
    const defaults = Object.fromEntries((firstAction?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
    setForm(current => ({ ...current, app: nextAppName, action: firstAction?.id || "", inputs: defaults }));
  };

  const changeAction = nextActionId => {
    const actionObj = actions.find(a => a.id === nextActionId);
    const defaults = Object.fromEntries((actionObj?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
    setForm(current => ({ ...current, action: nextActionId, inputs: defaults }));
  };

  const toggleWeekday = day => {
    setForm(current => {
      const next = current.weekdays.includes(day) ? current.weekdays.filter(d => d !== day) : [...current.weekdays, day].sort((a, b) => a - b);
      return { ...current, weekdays: next };
    });
  };

  const submit = event => {
    event.preventDefault();
    const retry = { max_attempts: Number(form.retries) || 0, backoff_seconds: 60 };
    if (kind === "schedule") {
      onSave({
        action: "save",
        kind: "schedule",
        schedule: {
          ...(form.id ? { id: form.id } : {}),
          name: form.name.trim(),
          enabled: form.enabled,
          app: form.app,
          action: form.action.trim(),
          inputs: form.inputs,
          trigger: form.type === "daily"
            ? { type: "daily", at: form.at, ...(form.weekdays.length ? { weekdays: form.weekdays } : {}) }
            : { type: "interval", minutes: Number(form.minutes) || 0 },
          retry,
        },
      });
    } else {
      onSave({
        action: "save",
        kind: "subscription",
        subscription: {
          ...(form.id ? { id: form.id } : {}),
          name: form.name.trim(),
          enabled: form.enabled,
          event: form.event,
          match: {
            ...(form.group.trim() ? { group: form.group.trim() } : {}),
            ...(form.tag.trim() ? { tag: form.tag.trim() } : {}),
            ...(form.instance.trim() ? { instance: form.instance.trim() } : {}),
          },
          app: form.app,
          action: form.action.trim(),
          inputs: form.inputs,
          cooldown_seconds: Number(form.cooldown) || 0,
          retry,
        },
      });
    }
  };

  return (
    <AppModal
      title={tr(form.id ? (kind === "schedule" ? "编辑定时任务" : "编辑事件订阅") : (kind === "schedule" ? "新建定时任务" : "新建事件订阅"))}
      size="wide"
      busy={busy}
      onClose={onCancel}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onCancel}>{tr("取消")}</button>
          <button type="submit" form={formId} className="primary" disabled={busy || !form.name.trim() || !form.app || !form.action.trim()}>
            {tr(form.id ? "保存" : "创建")}
          </button>
        </footer>
      )}
    >
      <form id={formId} className="app-action-form" onSubmit={submit}>
        <div className="app-auto-grid">
          <div className="hub-field">
            <label htmlFor="auto-name">{tr("任务名称")}</label>
            <input id="auto-name" value={form.name} placeholder={tr("例如：每日巡检")} onChange={e => setForm({ ...form, name: e.target.value })} />
          </div>
          <div className="hub-field">
            <label htmlFor="auto-app">{tr("应用")}</label>
            <select id="auto-app" value={form.app} onChange={e => changeApp(e.target.value)}>
              {apps.length === 0 && <option value="">{tr("没有可用应用")}</option>}
              {form.app && !apps.some(a => a.name === form.app) && <option value={form.app}>{form.app}</option>}
              {apps.map(a => <option key={a.name} value={a.name}>{a.title || a.name}</option>)}
            </select>
          </div>
          <div className="hub-field">
            <label htmlFor="auto-action">{tr("操作")}</label>
            {actions.length > 0 ? (
              <select id="auto-action" value={form.action} onChange={e => changeAction(e.target.value)}>
                {form.action && !actions.some(a => a.id === form.action) && <option value={form.action}>{form.action}</option>}
                {actions.map(a => <option key={a.id} value={a.id}>{a.title} ({a.id})</option>)}
              </select>
            ) : (
              <input id="auto-action" placeholder={tr("操作 ID")} value={form.action} onChange={e => setForm({ ...form, action: e.target.value })} />
            )}
          </div>
          <div className="hub-field">
            <label htmlFor="auto-retries">{tr("失败重试次数")}</label>
            <input id="auto-retries" type="number" min="0" max="10" value={form.retries} onChange={e => setForm({ ...form, retries: e.target.value })} />
          </div>

          {kind === "schedule" ? (
            <>
              <div className="hub-field">
                <label htmlFor="auto-trigger-type">{tr("触发方式")}</label>
                <select id="auto-trigger-type" value={form.type} onChange={e => setForm({ ...form, type: e.target.value })}>
                  <option value="interval">{tr("间隔（分钟）")}</option>
                  <option value="daily">{tr("每天时间（HH:MM）")}</option>
                </select>
              </div>
              {form.type === "daily" ? (
                <div className="hub-field">
                  <label htmlFor="auto-at">{tr("执行时间")}</label>
                  <input id="auto-at" type="time" value={form.at} onChange={e => setForm({ ...form, at: e.target.value })} />
                </div>
              ) : (
                <div className="hub-field">
                  <label htmlFor="auto-minutes">{tr("间隔（分钟）")}</label>
                  <input id="auto-minutes" type="number" min="1" max="10080" value={form.minutes} onChange={e => setForm({ ...form, minutes: e.target.value })} />
                </div>
              )}
            </>
          ) : (
            <>
              <div className="hub-field">
                <label htmlFor="auto-event">{tr("触发事件")}</label>
                <select id="auto-event" value={form.event} onChange={e => setForm({ ...form, event: e.target.value })}>
                  {events.map(ev => <option key={ev} value={ev}>{tr(EVENT_LABELS[ev] || ev)} ({ev})</option>)}
                </select>
              </div>
              <div className="hub-field">
                <label htmlFor="auto-cooldown">{tr("冷却时间（秒）")}</label>
                <input id="auto-cooldown" type="number" min="0" max="86400" value={form.cooldown} onChange={e => setForm({ ...form, cooldown: e.target.value })} />
              </div>
              {form.event.startsWith("instance.") && (
                <>
                  <div className="hub-field">
                    <label htmlFor="auto-match-instance">{tr("限定实例（可选）")}</label>
                    <select id="auto-match-instance" value={form.instance} onChange={e => setForm({ ...form, instance: e.target.value })}>
                      <option value="">{tr("全部实例")}</option>
                      {(instances || []).map(i => <option key={i.id} value={i.id}>{i.name}</option>)}
                    </select>
                  </div>
                  <div className="hub-field">
                    <label htmlFor="auto-match-group">{tr("限定分组（可选）")}</label>
                    <input id="auto-match-group" value={form.group} placeholder={tr("留空不限制")} onChange={e => setForm({ ...form, group: e.target.value })} />
                  </div>
                  <div className="hub-field">
                    <label htmlFor="auto-match-tag">{tr("限定标签（可选）")}</label>
                    <input id="auto-match-tag" value={form.tag} placeholder={tr("留空不限制")} onChange={e => setForm({ ...form, tag: e.target.value })} />
                  </div>
                </>
              )}
            </>
          )}
        </div>

        {kind === "schedule" && form.type === "daily" && (
          <div className="hub-field">
            <span>{tr("限定星期（不选则每天执行）")}</span>
            <div className="app-weekdays">
              {WEEKDAY_LABELS.map(([day, label]) => (
                <button key={day} type="button" className={`app-weekday${form.weekdays.includes(day) ? " active" : ""}`}
                  onClick={() => toggleWeekday(day)}>{tr(label)}</button>
              ))}
            </div>
          </div>
        )}

        {(selectedAction?.inputs || []).map(input => (
          <InputField key={input.id} input={input} value={form.inputs[input.id]} instances={instances}
            onChange={v => setForm(current => ({ ...current, inputs: { ...current.inputs, [input.id]: v } }))} />
        ))}
      </form>
    </AppModal>
  );
}

export function LinkDirectoryModal({ linking, setLinking, linkError, busy, bridge, pickLinkDir, onSubmit, onClose }) {
  const tr = useTranslation();
  const linkFormId = "app-link-modal-form";
  return (
    <AppModal
      title={tr("热加载目录")}
      busy={busy}
      onClose={onClose}
      footer={(
        <footer className="app-modal-footer">
          <button type="button" className="quiet-button" disabled={busy} onClick={onClose}>{tr("取消")}</button>
          <button type="submit" form={linkFormId} className="primary" disabled={busy || !linking.trim()}>{tr("加载")}</button>
        </footer>
      )}
    >
      <form id={linkFormId} className="app-action-form" onSubmit={onSubmit}>
        <div className="hub-field">
          <label htmlFor="app-link-path">{tr("应用目录")}</label>
          <div className="app-path-row">
            <input id="app-link-path" value={linking} placeholder="D:\\apps\\my-app" onChange={e => setLinking(e.target.value)} />
            {bridge && (
              <button type="button" className="quiet-button" onClick={pickLinkDir}>
                <FolderOpen size={14} />{tr("选择目录")}
              </button>
            )}
          </div>
          <p className="field-help">{tr("保存目录中的代码即可生效，无需重新安装。")}</p>
        </div>
        {linkError && <p className="hub-error" role="alert">{linkError}</p>}
      </form>
    </AppModal>
  );
}
