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
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Search,
  Shield,
  Trash2,
  Upload,
  X,
  XCircle,
} from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { translate } from "../message-catalog.mjs";
import { hubApi, hubUpload } from "./api.mjs";
import { addBackgroundRun } from "./app-background.mjs";
import { copyToClipboard } from "./clipboard.mjs";
import { MarkdownView } from "./markdown";
import { usePageShown } from "./page-cache.mjs";
import "./apps.css";

const tabs = [
  ["installed", "已安装"],
  ["catalog", "市场"],
  ["ops", "调度与日志"],
  ["ai", "AI 服务"],
];

function normalizeAppsTab(initialTab) {
  if (initialTab === "runs" || initialTab === "automation") return "ops";
  if (initialTab === "extensions") return "installed";
  return tabs.some(([id]) => id === initialTab) ? initialTab : "installed";
}

const permissionText = {
  "instances.read": "读取实例列表和状态",
  "instances.manage": "启动和停止实例",
  "browser.control": "控制实例里的浏览器：打开网页、点击、输入和截图",
  network: "访问应用列出的网站",
  ai: "使用你配置的 AI 服务",
  mcp: "通过 MCP 使用 Cage 的全部功能，包括敏感和破坏性操作",
  "ui.window": "允许在运行时主动弹出应用窗口",
  "ui.topmost": "在应用窗口标题栏显示置顶按钮（仅由用户点击控制）",
  "instance.inject": "向匹配的实例注入扩展能力",
};

const eventLabels = {
  "instance.started": "实例启动",
  "instance.stopped": "实例停止",
  "instance.operation_failed": "实例操作失败",
  "app.run_succeeded": "应用运行成功",
  "app.run_failed": "应用运行失败",
};

const weekdayLabels = [
  [0, "周日"],
  [1, "周一"],
  [2, "周二"],
  [3, "周三"],
  [4, "周四"],
  [5, "周五"],
  [6, "周六"],
];

const providerPresets = [
  { id: "deepseek", name: "DeepSeek", base_url: "https://api.deepseek.com", model: "deepseek-chat" },
  { id: "openai", name: "OpenAI", base_url: "https://api.openai.com/v1", model: "gpt-4o-mini" },
  { id: "openrouter", name: "OpenRouter", base_url: "https://openrouter.ai/api/v1", model: "openai/gpt-4o-mini" },
  { id: "siliconflow", name: "硅基流动", base_url: "https://api.siliconflow.cn/v1", model: "deepseek-ai/DeepSeek-V3" },
];

const runIcons = { running: LoaderCircle, succeeded: CheckCircle2, failed: XCircle, canceled: Ban, interrupted: CircleAlert };
const stateText = { running: "进行中", succeeded: "已完成", failed: "失败", canceled: "已取消", interrupted: "已中断" };

function nativeBridge() {
  return window.cageNativeBridge || window.webkit?.messageHandlers?.cage || null;
}

function formatDateTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleString(activeInterfaceLanguage() || undefined);
}

function formatTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleTimeString(activeInterfaceLanguage() || undefined);
}

function seconds(run) {
  const end = run.ended ? new Date(run.ended) : new Date();
  return Math.max(0, Math.round((end - new Date(run.started)) / 1000));
}

function uploadZip(file) {
  return hubUpload("/apps/upload", file, "application/zip");
}

function AppModal({ title, onClose, size = "", footer = null, busy = false, children }) {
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

function ConfirmModal({ title, message, confirmLabel, onConfirm, onCancel, busy = false }) {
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

function PermissionSummary({ app, onManage }) {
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
        <button type="button" className={`app-perm-pill app-perm-summary danger${mcpOn ? "" : " off"}`} onClick={onManage} title={tr(permissionText.mcp)}>
          <code>mcp</code>
        </button>
      )}
    </div>
  );
}

function PermissionManagerModal({ app, onDone, onCancel }) {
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
      const updated = await hubApi("/apps", {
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
                <span className="hub-meta">{tr(permissionText[p] || p)}</span>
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

const sourceLabels = {
  catalog: "市场安装",
  link: "热加载目录",
  file: "文件导入",
  folder: "本地目录",
};

function AppDetailModal({ app, onClose, onManagePermissions, onOpenSettings, onManageScope }) {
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
          <dd>{app.source ? tr(sourceLabels[app.source] || app.source) : "—"}</dd>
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

function RunForm({ app, onStarted, onCancel, formId = "", onBusyChange = null }) {
  const tr = useTranslation();
  const [actionId, setActionId] = useState(app.actions[0]?.id || "");
  const action = app.actions.find(a => a.id === actionId) || app.actions[0];
  const defaults = a => Object.fromEntries((a?.inputs || []).filter(i => i.default !== undefined).map(i => [i.id, i.default]));
  const [values, setValues] = useState(() => defaults(action));
  const [instances, setInstances] = useState(null), [busy, setBusy] = useState(false), [error, setError] = useState("");
  useEffect(() => {
    if (action?.inputs?.some(i => i.type === "instances")) hubApi("/instances").then(r => setInstances(r.instances || r || [])).catch(() => setInstances([]));
  }, [action]);
  useEffect(() => {
    if (onBusyChange) onBusyChange(busy);
  }, [busy, onBusyChange]);
  const start = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      onStarted(await hubApi("/apps/run", { name: app.name, action: action.id, inputs: values }));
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

function RunModal({ app, actions = null, onStarted, onCancel, onOpenWindow }) {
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

function SettingsModal({ app, onSaved, onCancel }) {
  const tr = useTranslation();
  const [values, setValues] = useState(() => Object.fromEntries(app.settings.filter(s => s.type !== "secret").map(s => [s.id, s.value || ""])));
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const formId = "app-settings-modal-form";
  const save = async event => {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      onSaved(await hubApi("/apps", { action: "settings", name: app.name, settings: values }));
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

function canAppPinWindow(app) {
  return Boolean(app?.granted && (app?.granted_permissions || []).includes("ui.topmost"));
}

async function loadWindowIconData(url) {
  if (!url) return "";
  try {
    const resp = await fetch(url);
    if (!resp.ok) return "";
    const blob = await resp.blob();
    const objectUrl = URL.createObjectURL(blob);
    try {
      const img = await new Promise((resolve, reject) => {
        const el = new Image();
        el.onload = () => resolve(el);
        el.onerror = reject;
        el.src = objectUrl;
      });
      const canvas = document.createElement("canvas");
      canvas.width = 64;
      canvas.height = 64;
      const ctx = canvas.getContext("2d");
      if (!ctx) return "";
      ctx.clearRect(0, 0, 64, 64);
      ctx.drawImage(img, 0, 0, 64, 64);
      return canvas.toDataURL("image/png");
    } finally {
      URL.revokeObjectURL(objectUrl);
    }
  } catch {
    return "";
  }
}

export async function openAppWindow(app, action, runId = "") {
  const path = `/#app-window/${encodeURIComponent(app.name)}/${encodeURIComponent(action.id)}${runId ? `/${encodeURIComponent(runId)}` : ""}`;
  const { width = 520, height = 720 } = action.window || {};
  const key = action.window?.key || `app:${app.name}`;
  const bridge = nativeBridge();
  if (bridge) {
    const canPin = canAppPinWindow(app);
    const iconData = await loadWindowIconData(app.window_icon_url || app.icon_url);
    return bridge.postMessage({ action: "openAppWindow", path, key, title: app.title, width, height, canPin, iconData });
  }
  const popup = window.open(path, `cage-app-${app.name}`, `popup,width=${width},height=${height}`);
  if (!popup) throw new Error(translate("浏览器阻止了弹出窗口，请允许本页打开弹出窗口后重试。"));
  popup.focus();
  return { opened: true };
}

export async function openAppPage(app, spec) {
  const cleanPage = String(spec.page || "").replace(/^\/+/, "");
  const path = `/api/apps/pages/${encodeURIComponent(app.name)}/${cleanPage.split("/").map(encodeURIComponent).join("/")}`;
  const width = spec.width || 620;
  const height = spec.height || 680;
  const title = spec.title || app.title;
  const key = spec.key || `app:${app.name}`;
  const bridge = nativeBridge();
  if (bridge) {
    const canPin = canAppPinWindow(app);
    const iconData = await loadWindowIconData(app.window_icon_url || app.icon_url);
    return bridge.postMessage({ action: "openAppWindow", path, key, title, width, height, canPin, iconData });
  }
  const popup = window.open(path, `cage-app-${app.name}`, `popup,width=${width},height=${height}`);
  if (!popup) throw new Error(translate("浏览器阻止了弹出窗口，请允许本页打开弹出窗口后重试。"));
  popup.focus();
  return { opened: true };
}

function ScopeModal({ app, onDone, onCancel }) {
  const tr = useTranslation();
  const initialMode = app.scope?.mode || "none";
  const [mode, setMode] = useState(initialMode);
  const [selected, setSelected] = useState(() => new Set(app.scope?.instances || []));
  const [instances, setInstances] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    hubApi("/instances").then(d => setInstances(d.instances || d || [])).catch(() => {});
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
      const updated = await hubApi("/apps", {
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

function scopeLabel(scope, tr) {
  const mode = scope?.mode || "none";
  if (mode === "all") return tr("全部实例");
  if (mode === "selected") return tr("指定 {0} 个实例", scope?.instances?.length || 0);
  return tr("停用注入");
}

export function AppWindowPage({ name, actionId, runId: givenRun = "" }) {
  const tr = useTranslation();
  const [app, setApp] = useState(null), [error, setError] = useState(""), [ownRun, setOwnRun] = useState("");
  const [generation, setGeneration] = useState(0), [notice, setNotice] = useState("");
  const [closeAsk, setCloseAsk] = useState(false);
  const runRef = useRef("");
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
  const started = useRef(-1);
  useEffect(() => {
    if (givenRun) return;
    if (noForm && started.current !== generation) { started.current = generation; start(); }
    else if (!noForm && generation > 0) setOwnRun("");
  }, [noForm, start, generation, givenRun]);
  useEffect(() => { if (app) document.title = app.title; }, [app]);
  const forceClose = useCallback(() => {
    const bridge = nativeBridge();
    if (window.chrome?.webview) window.chrome.webview.postMessage({ action: "closeAppWindow" });
    else if (bridge) bridge.postMessage({ action: "closeAppWindow" }).catch(() => window.close());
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
        {app.icon_url && <img className="app-window-icon" src={app.icon_url} alt="" />}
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
      {question.message && <p className="field-help">{localizeBackendMessage(question.message, tr)}</p>}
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
        const d = await hubApi(`/apps/runs/${id}?after=${after.current}`);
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
    try { await hubApi(`/apps/runs/${id}/cancel`, {}); } catch (e) { setError(e.message); }
  };
  const remove = async () => {
    try {
      await hubApi(`/apps/runs/${id}`, undefined, "DELETE");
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
        <span className={`hub-op-icon ${run.state}`} aria-hidden="true"><Icon size={17} className={run.state === "running" ? "spin" : undefined} /></span>
        <div className="hub-item-info">
          <strong>{run.app_title} · {run.action_title}</strong>
          <span className="hub-meta">{tr(stateText[run.state] || run.state)} · {formatDateTime(run.started)} · {seconds(run)}s{run.instances?.length ? ` · ${run.instances.join("、")}` : ""}</span>
          <span className="hub-op-id">{run.id}</span>
        </div>
        <div className="hub-actions">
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
      const q = appFilter ? `?app=${encodeURIComponent(appFilter)}` : "";
      const r = await hubApi(`/apps/runs${q}`);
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
      await hubApi(`/apps/runs/${id}`, undefined, "DELETE");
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
      await hubApi("/apps/runs/clear", { app: appFilter });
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
                      <span className="hub-meta">{tr(stateText[r.state] || r.state)} · {formatDateTime(r.started)} · {seconds(r)}s{r.error ? ` · ${localizeBackendMessage(r.error, tr)}` : ""}</span>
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

function AutomationFormModal({ kind, initial, apps, events, instances, onSave, onCancel, busy }) {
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
                  {events.map(ev => <option key={ev} value={ev}>{tr(eventLabels[ev] || ev)} ({ev})</option>)}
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
              {weekdayLabels.map(([day, label]) => (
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

function AutomationTab({ apps, openRun }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [instances, setInstances] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [editor, setEditor] = useState(null);
  const [confirmDelete, setConfirmDelete] = useState(null); // { kind, id, name }

  const readyApps = useMemo(() => (apps || []).filter(a => a.enabled && a.granted), [apps]);

  const load = useCallback(async () => {
    try {
      const [auto, inst] = await Promise.all([
        hubApi("/automation"),
        hubApi("/instances").catch(() => ({ instances: [] })),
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
      await hubApi("/automation", body);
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
  const events = data.events || Object.keys(eventLabels);

  const when = item => {
    if (item.trigger?.type === "daily") {
      const days = item.trigger.weekdays?.length
        ? ` (${item.trigger.weekdays.map(d => tr(weekdayLabels.find(([n]) => n === d)?.[1] || String(d))).join("、")})`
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
              {appObj?.title || item.app} · {actionObj?.title || item.action} · {kind === "schedule" ? when(item) : `${tr(eventLabels[item.event] || item.event)}${matchText ? ` (${matchText})` : ""}`}
              {kind === "schedule" && item.enabled && item.next_at ? ` · ${tr("下次运行")} ${formatDateTime(item.next_at)}` : ""}
              {item.last_state ? ` · ${tr(stateText[item.last_state] || item.last_state)}` : ""}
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

function LegacyInstancePlugins({ active }) {
  const tr = useTranslation();
  const [plugins, setPlugins] = useState([]);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!active) return;
    hubApi("/extensions")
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
                    <button type="button" className="quiet-button" onClick={() => hubApi(`/instances/${instance}/settings/window`, {}).catch(e => setError(localizeBackendMessage(e.message, tr)))}>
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

function OpsTab({ apps, subtab, onSubtabChange, runId, setRunId, openRun }) {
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
        rows.push({ key: `${app.name}:ev:${ev.id}`, kind: "event", app, title: ev.title, detail: tr(eventLabels[ev.event] || ev.event) });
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

function ProvidersTab() {
  const tr = useTranslation();
  const [providers, setProviders] = useState(null), [form, setForm] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [testing, setTesting] = useState(""), [testResults, setTestResults] = useState({});
  const [confirmAction, setConfirmAction] = useState(null);
  const [saving, setSaving] = useState(false);

  const load = useCallback(async () => {
    try { setProviders((await hubApi("/apps/providers")).providers); } catch (e) { setError(localizeBackendMessage(e.message, tr)); }
  }, [tr]);
  useEffect(() => { load(); }, [load]);

  const send = async body => {
    setSaving(true);
    setError("");
    setNotice("");
    try {
      setProviders((await hubApi("/apps/providers", body)).providers);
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
      const res = await hubApi("/apps/providers", { action: "test", id });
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
                {providerPresets.map(preset => (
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

export function AppsPage({ initialTab, active = true }) {
  const tr = useTranslation();
  const [tab, setTab] = useState(() => normalizeAppsTab(initialTab));
  const [opsSubtab, setOpsSubtab] = useState(() => (initialTab === "runs" ? "runs" : "automation"));
  const [data, setData] = useState(null), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [panel, setPanel] = useState(null); // { kind: "run" | "permissions" | "settings" | "scope", name, actions? }
  const [confirmRemoveApp, setConfirmRemoveApp] = useState(null);
  const [runId, setRunId] = useState("");
  const [busy, setBusy] = useState("");
  const [linking, setLinking] = useState(null);
  const [linkError, setLinkError] = useState("");
  const [appQuery, setAppQuery] = useState("");
  const [appFilter, setAppFilter] = useState("all");
  const [catQuery, setCatQuery] = useState("");
  const fileInput = useRef(null);
  const bridge = nativeBridge();

  useEffect(() => {
    setTab(normalizeAppsTab(initialTab));
    if (initialTab === "runs") setOpsSubtab("runs");
    else if (initialTab === "automation") setOpsSubtab("automation");
    setRunId("");
    setPanel(null);
    setNotice("");
    setError("");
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
    setNotice("");
    setError("");
    setConfirmRemoveApp(null);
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
        setPanel(app.granted ? null : { kind: "permissions", name });
      }
      if (action === "remove") setConfirmRemoveApp(null);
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
      setPanel(app.granted ? null : { kind: "permissions", name: app.name });
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
      if (fileInput.current) fileInput.current.value = "";
    }
  };

  const exportApp = async app => {
    setBusy(`${app.name}:export`);
    setError("");
    setNotice("");
    try {
      const resp = await fetch(`/api/apps/export/${encodeURIComponent(app.name)}`);
      if (!resp.ok) {
        const text = await resp.text();
        let msg = text;
        try { msg = JSON.parse(text)?.message || JSON.parse(text)?.error || text; } catch {}
        throw new Error(msg || tr("导出失败"));
      }
      const disp = resp.headers.get("Content-Disposition") || "";
      const match = disp.match(/filename="?([^"]+)"?/i);
      const filename = match?.[1] || `${app.name}-${app.version || "app"}.zip`;
      if (bridge) {
        const bytes = new Uint8Array(await resp.arrayBuffer());
        let binary = "";
        const chunk = 0x8000;
        for (let i = 0; i < bytes.length; i += chunk) {
          binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
        }
        const res = await bridge.postMessage({ action: "saveZipFile", filename, dataBase64: btoa(binary) });
        if (res?.saved) setNotice(tr("已导出 {0}", filename));
      } else {
        const blob = await resp.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
        setNotice(tr("已开始导出 {0}", filename));
      }
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  const pickLinkDir = async () => {
    if (!bridge) return;
    try {
      const res = await bridge.postMessage({ action: "pickDirectory" });
      if (res && !res.canceled && res.path) setLinking(res.path);
    } catch (e) {
      setLinkError(localizeBackendMessage(e.message, tr));
    }
  };

  const openRun = id => {
    setTab("ops");
    setOpsSubtab("runs");
    setRunId(id);
    setPanel(null);
    setNotice("");
    setError("");
  };

  const openTargetEntry = (app, entry, fallbackPanel) => {
    setError("");
    if (entry?.page) {
      openAppPage(app, entry).catch(e => setError(localizeBackendMessage(e.message, tr)));
      return;
    }
    if (entry?.action) {
      const target = app.actions.find(a => a.id === entry.action);
      if (target?.window) {
        openAppWindow(app, target).catch(e => setError(localizeBackendMessage(e.message, tr)));
        return;
      }
      if (target) {
        setPanel({ kind: "run", name: app.name, actions: [target] });
        return;
      }
    }
    fallbackPanel();
  };

  const handlePrimaryRun = app => openTargetEntry(app, app.entries?.launch, () => {
    if (app.actions.length === 1 && app.actions[0].window) {
      openAppWindow(app, app.actions[0]).catch(e => setError(localizeBackendMessage(e.message, tr)));
      return;
    }
    setPanel({ kind: "run", name: app.name });
  });

  const openSettings = app => openTargetEntry(app, app.entries?.settings, () => {
    setPanel({ kind: "settings", name: app.name });
  });

  const apps = useMemo(() => data?.apps || [], [data]);
  const panelApp = panel && apps.find(a => a.name === panel.name);

  const filteredApps = useMemo(() => {
    const needle = appQuery.trim().toLowerCase();
    return apps.filter(app => {
      if (appFilter === "enabled" && (!app.granted || !app.enabled)) return false;
      if (appFilter === "disabled" && (!app.granted || app.enabled)) return false;
      if (appFilter === "pending" && app.granted) return false;
      if (appFilter === "launch" && !app.has_launch) return false;
      if (appFilter === "instance" && !app.has_instance) return false;
      if (appFilter === "triggers" && !app.has_triggers) return false;
      if (!needle) return true;
      return `${app.title} ${app.name} ${app.description || ""}`.toLowerCase().includes(needle);
    });
  }, [apps, appFilter, appQuery]);

  const filteredCatalog = useMemo(() => {
    const list = data?.catalog || [];
    const needle = catQuery.trim().toLowerCase();
    if (!needle) return list;
    return list.filter(c => `${c.title} ${c.name} ${c.description || ""}`.toLowerCase().includes(needle));
  }, [data, catQuery]);

  const linkFormId = "app-link-modal-form";

  return (
    <div className="hub-panel">
      <div role="tablist" aria-label={tr("应用中心")} className="hub-tabs">
        {tabs.map(([id, label]) => <button key={id} role="tab" aria-selected={tab === id} onClick={() => go(id)}>{tr(label)}</button>)}
      </div>
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      {tab === "installed" && (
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
              <button type="button" className="quiet-button" disabled={!!busy} onClick={() => { setLinkError(""); setLinking(""); }}>{tr("热加载目录")}</button>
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

          <LegacyInstancePlugins active={active && tab === "installed"} />

          {linking !== null && (
            <AppModal
              title={tr("热加载目录")}
              busy={busy === "link"}
              onClose={() => { setLinking(null); setLinkError(""); }}
              footer={(
                <footer className="app-modal-footer">
                  <button type="button" className="quiet-button" disabled={busy === "link"} onClick={() => { setLinking(null); setLinkError(""); }}>{tr("取消")}</button>
                  <button type="submit" form={linkFormId} className="primary" disabled={busy === "link" || !linking.trim()}>{tr("加载")}</button>
                </footer>
              )}
            >
              <form id={linkFormId} className="app-action-form" onSubmit={async e => {
                e.preventDefault();
                setBusy("link");
                setLinkError("");
                try {
                  const app = await hubApi("/apps", { action: "link", path: linking.trim() });
                  await load();
                  setLinking(null);
                  setPanel(app.granted ? null : { kind: "permissions", name: app.name });
                } catch (err) {
                  setLinkError(localizeBackendMessage(err.message, tr));
                } finally {
                  setBusy("");
                }
              }}>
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
          )}

          {confirmRemoveApp && (
            <ConfirmModal
              title={tr("删除")}
              message={tr("删除应用“{0}”？它的设置和存储会一并删除，运行记录保留。", confirmRemoveApp.title)}
              busy={!!busy}
              onConfirm={() => act(confirmRemoveApp.name, "remove", tr("已删除。"))}
              onCancel={() => setConfirmRemoveApp(null)}
            />
          )}

          {panelApp && panel.kind === "detail" && (
            <AppDetailModal
              app={panelApp}
              onClose={() => setPanel(null)}
              onManagePermissions={() => setPanel({ kind: "permissions", name: panelApp.name })}
              onOpenSettings={() => {
                setPanel(null);
                openSettings(panelApp);
              }}
              onManageScope={() => setPanel({ kind: "scope", name: panelApp.name })}
            />
          )}
          {panelApp && panel.kind === "permissions" && (
            <PermissionManagerModal app={panelApp} onCancel={() => setPanel(null)} onDone={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
          {panelApp && panel.kind === "scope" && (
            <ScopeModal app={panelApp} onCancel={() => setPanel(null)} onDone={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
          {panelApp && panel.kind === "run" && (
            <RunModal app={panelApp} actions={panel.actions || null} onCancel={() => setPanel(null)} onStarted={run => { setPanel(null); openRun(run.id); }} onOpenWindow={openAppWindow} />
          )}
          {panelApp && panel.kind === "settings" && (
            <SettingsModal app={panelApp} onCancel={() => setPanel(null)} onSaved={async () => { await load(); setPanel(null); setNotice(tr("已保存。")); }} />
          )}
        </div>
      )}

      {tab === "catalog" && (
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
      )}

      {tab === "ops" && (
        <OpsTab
          apps={apps}
          subtab={opsSubtab}
          onSubtabChange={next => {
            setOpsSubtab(next);
            setRunId("");
          }}
          runId={runId}
          setRunId={setRunId}
          openRun={openRun}
        />
      )}
      {tab === "ai" && <ProvidersTab />}
    </div>
  );
}
