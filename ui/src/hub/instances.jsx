import React, { useCallback, useEffect, useRef, useState } from "react";
import { AppWindow, Cpu, CopyPlus, ExternalLink, HardDrive, Keyboard, LayoutGrid, List, LoaderCircle, MemoryStick, Minus, Monitor, MousePointer2, Network, Pencil, Play, Plus, RefreshCw, Rocket, RotateCw, Search, Send, Server, Settings, Square, Trash2, Upload, X, Zap } from "lucide-react";
import RFB from "../../.generated/novnc/core/rfb.js";
import { runtimeSocketURL } from "../client-context.mjs";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { canBatchSelect, canDeleteInstance, canPreview, copyName, exitOf, filterBatchProxies, filterInstances, formatBytes, instanceActions, instanceLabels, instanceState, nextInstanceName, pollDelay, sortInstances, suggestedProxy, waitOperation } from "../instances-model.mjs";
import { cloneInstanceConfig as clone, estimateFeatures, presetFeatures } from "../instance-config.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi, hubUpload } from "./api.mjs";

function ProxySelect({ proxies, value, onChange, label, allLabel }) {
  const tr = useTranslation();
  return (
    <select aria-label={label} value={value} onChange={e => onChange(e.target.value)}>
      <option value="" disabled={!allLabel}>{allLabel ? tr(allLabel) : tr("选择代理")}</option>
      {proxies.map(p => (
        <option key={p.id} value={p.id} disabled={!allLabel && Boolean(p.problem)}>{p.problem ? tr("{0}（不可用）", p.name) : tr("{0} · 端口 {1}", p.name, p.port)}</option>
      ))}
    </select>
  );
}

function storedViewMode() {
  try { return localStorage.getItem("cage-hub-instance-view") === "grid" ? "grid" : "list"; }
  catch { return "list"; }
}

function SelectBox({ checked, indeterminate = false, disabled, onChange, label }) {
  const input = useRef(null);
  useEffect(() => {
    if (input.current) input.current.indeterminate = indeterminate;
  }, [indeterminate]);
  return <input ref={input} type="checkbox" className="hub-node-check select-box" aria-label={label} title={label}
    checked={checked} disabled={disabled} onChange={onChange} />;
}

function ConfigStepper({ value, min, max, onChange, suffix, disabled, label }) {
  const clamp = next => Math.min(max, Math.max(min, Number(next) || min));
  return (
    <div className={`settings-stepper ${disabled ? "disabled" : ""}`}>
      <button type="button" aria-label="−" disabled={disabled} onClick={() => onChange(clamp(Number(value) - 1))}><Minus size={14} /></button>
      <input type="number" aria-label={label} min={min} max={max} value={value} disabled={disabled} onChange={event => onChange(clamp(event.target.value))} />
      <span>{suffix}</span>
      <button type="button" aria-label="+" disabled={disabled} onClick={() => onChange(clamp(Number(value) + 1))}><Plus size={14} /></button>
    </div>
  );
}

// The same RFB stream as the instance window, with noVNC in view-only mode.
// A covering button prevents pointer events from reaching the RFB surface.
function Preview({ item, visible, onOpen, unavailableLabel = "" }) {
  const tr = useTranslation();
  const available = canPreview(item);
  const container = useRef(null);
  const [inView, setInView] = useState(false);
  const [connection, setConnection] = useState("idle");
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const node = container.current;
    if (!node || !available) return undefined;
    const observer = new IntersectionObserver(entries => {
      setInView(Boolean(entries[0]?.isIntersecting));
    }, { rootMargin: "180px" });
    observer.observe(node);
    return () => observer.disconnect();
  }, [available, item.id]);
  useEffect(() => {
    if (!available || !visible || !inView) {
      setConnection("idle");
      return undefined;
    }
    let disposed = false, client, retryTimer;
    const retry = () => {
      if (disposed) return;
      setConnection("reconnecting");
      clearTimeout(retryTimer);
      retryTimer = setTimeout(() => setAttempt(value => value + 1), Math.min(1000 * 2 ** (attempt % 3), 5000));
    };
    setConnection("connecting");
    (() => {
      try {
        if (disposed || !container.current) return;
        client = new RFB(container.current, runtimeSocketURL(`/instances/${item.id}/preview-vnc`));
        client.viewOnly = true;
        client.focusOnClick = false;
        client.scaleViewport = true;
        client.resizeSession = false;
        client.clipViewport = false;
        client.background = "var(--paper)";
        client.qualityLevel = 8;
        client.compressionLevel = 2;
        client.addEventListener("connect", () => { if (!disposed) setConnection("connected"); });
        client.addEventListener("disconnect", retry);
        client.addEventListener("securityfailure", retry);
      } catch {
        retry();
      }
    })();
    return () => {
      disposed = true;
      clearTimeout(retryTimer);
      client?.disconnect();
    };
  }, [attempt, available, inView, item.id, visible]);
  if (!available) {
    return <div className="hub-preview-shell"><span className="hub-preview hub-preview-empty">{unavailableLabel || tr("未运行")}</span></div>;
  }
  return (
    <div className="hub-live-preview" title={tr("打开工作台")} onClick={event => {
      event.preventDefault();
      if (event.detail <= 1) onOpen(item, true);
    }}>
      <div ref={container} className="hub-live-frame" aria-hidden="true" />
      {connection !== "connected" && (
        <span className="hub-live-status" role="status"><LoaderCircle size={15} className="spin" />{tr("正在连接…")}</span>
      )}
    </div>
  );
}

function desktopQuery(target) {
  const params = new URLSearchParams();
  if (target.target && target.target !== "browser") params.set("target", target.target);
  if (target.id) params.set("id", target.id);
  if (target.plugin) params.set("plugin", target.plugin);
  if (target.app) params.set("app", target.app);
  const text = params.toString();
  return text ? `?${text}` : "";
}

function DesktopPanel({ item, target, setTarget, apps, onClose }) {
  const tr = useTranslation();
  const [tick, setTick] = useState(0), [failed, setFailed] = useState(false), [error, setError] = useState("");
  const [text, setText] = useState("");
  const dimensions = useRef({ width: 0, height: 0 });
  const lastPointer = useRef(0);
  const nextFrame = useRef(null);
  const scheduleFrame = delay => {
    if (nextFrame.current) clearTimeout(nextFrame.current);
    nextFrame.current = setTimeout(() => setTick(value => value + 1), delay);
  };
  useEffect(() => {
    setFailed(false);
    return () => { if (nextFrame.current) clearTimeout(nextFrame.current); };
  }, [target.target, target.id, target.plugin, target.app]);
  const point = event => {
    const bounds = event.currentTarget.getBoundingClientRect();
    const width = dimensions.current.width || event.currentTarget.naturalWidth || bounds.width;
    const height = dimensions.current.height || event.currentTarget.naturalHeight || bounds.height;
    return {
      x: Math.max(0, Math.min(width - 1, Math.round((event.clientX - bounds.left) / bounds.width * width))),
      y: Math.max(0, Math.min(height - 1, Math.round((event.clientY - bounds.top) / bounds.height * height))),
    };
  };
  const send = async body => {
    setError("");
    try {
      await hubApi(`/instances/${item.id}/desktop/input`, { ...target, ...body });
    } catch (e) {
      setError(e.message);
    }
  };
  const move = event => {
    const now = performance.now();
    if (now - lastPointer.current < 90) return;
    lastPointer.current = now;
    send({ action: "pointer", ...point(event), button_mask: 0 });
  };
  const click = event => {
    event.preventDefault();
    send({ action: "click", ...point(event), button_mask: event.button === 2 ? 4 : 1 });
  };
  const wheel = event => {
    event.preventDefault();
    send({ action: "scroll", ...point(event), delta_y: event.deltaY > 0 ? 1 : -1 });
  };
  const chooseTarget = value => {
    if (value === "browser") return setTarget({ target: "browser" });
    if (value === "claude") return setTarget({ target: "claude" });
    const [plugin, app] = value.split("/", 2);
    setTarget({ target: "app", plugin, app });
  };
  const current = target.target === "app" ? `${target.plugin}/${target.app}` : target.target || "browser";
  return (
    <div className="hub-desktop-panel">
      <div className="hub-section-heading">
        <div>
          <h2><Monitor size={17} />{tr("实例桌面")} · {item.name}</h2>
          <p className="field-help">{tr("直接操作实例的图形桌面；点击、移动指针、滚轮和键盘输入都会发送到实例。")}</p>
        </div>
        <button className="icon-button" type="button" title={tr("关闭")} aria-label={tr("关闭")} onClick={onClose}><X size={16} /></button>
      </div>
      <div className="hub-row-form">
        <select aria-label={tr("桌面目标")} value={current} onChange={e => chooseTarget(e.target.value)}>
          <option value="browser">{tr("浏览器桌面")}</option>
          <option value="claude">{tr("Claude Desktop")}</option>
          {apps.map(app => <option key={`${app.plugin}/${app.id}`} value={`${app.plugin}/${app.id}`}>{app.title}</option>)}
        </select>
        <button className="quiet-button" type="button" onClick={() => setTick(value => value + 1)}><RefreshCw size={14} />{tr("刷新画面")}</button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-desktop-frame">
        <img
          className={failed ? "is-unavailable" : ""}
          alt={tr("{0} 的桌面", item.name)}
          src={`/api/instances/${item.id}/desktop${desktopQuery(target)}${desktopQuery(target) ? "&" : "?"}t=${tick}`}
          onLoad={event => {
            dimensions.current = { width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight };
            setFailed(false);
            scheduleFrame(1500);
          }}
          onError={() => {
            setFailed(true);
            scheduleFrame(2000);
          }}
          onMouseMove={move}
          onClick={click}
          onContextMenu={event => { event.preventDefault(); click(event); }}
          onWheel={wheel}
        />
        {failed && <div className="hub-desktop-empty"><Monitor size={28} /><span>{tr("这个桌面当前不可用，正在自动重试。确认目标应用已启动后再试。")}</span><button className="quiet-button" type="button" onClick={() => { setFailed(false); setTick(value => value + 1); }}><RefreshCw size={14} />{tr("立即重试")}</button></div>}
      </div>
      <div className="hub-desktop-controls">
        <Keyboard size={15} />
        <input aria-label={tr("发送文字到桌面")} placeholder={tr("输入文字并发送到当前焦点窗口")} value={text}
          onChange={e => setText(e.target.value)}
          onKeyDown={e => { if (e.key === "Enter" && text) { e.preventDefault(); send({ action: "text", text }); setText(""); } }} />
        <button className="primary" type="button" disabled={!text} onClick={() => { send({ action: "text", text }); setText(""); }}><Send size={14} />{tr("发送")}</button>
        {["Enter", "Tab", "Escape", "Backspace", "Delete"].map(key => (
          <button className="quiet-button" type="button" key={key} onClick={() => send({ action: "key", key })}>{key}</button>
        ))}
        <button className="quiet-button" type="button" title="Ctrl+C" onClick={() => send({ action: "key", key: "c", modifiers: ["ctrl"] })}>Ctrl+C</button>
        <button className="quiet-button" type="button" title="Ctrl+V" onClick={() => send({ action: "key", key: "v", modifiers: ["ctrl"] })}>Ctrl+V</button>
      </div>
      <p className="field-help"><MousePointer2 size={12} />{tr("画面会自动刷新；操作延迟时先点一次“刷新画面”，状态会在下一帧显示。")}</p>
    </div>
  );
}

function AppsPanel({ item, apps, loading, error, onLoad, onOpenDesktop }) {
  const tr = useTranslation();
  const [busy, setBusy] = useState(""), [actionError, setActionError] = useState("");
  const claude = apps?.claude || null;
  const act = async (kind, app, action) => {
    const key = `${kind}:${app?.plugin || ""}:${app?.id || ""}:${action}`;
    setBusy(key);
    setActionError("");
    try {
      const path = kind === "claude"
        ? `/instances/${item.id}/claude-desktop/${action}`
        : `/instances/${item.id}/apps/${app.plugin}/${app.id}/${action}`;
      await hubApi(path, {});
      await onLoad();
    } catch (e) {
      setActionError(e.message);
    } finally {
      setBusy("");
    }
  };
  return (
    <div className="hub-apps-panel">
      <div className="hub-section-heading">
        <div>
          <h2><AppWindow size={17} />{tr("应用与桌面")} · {item.name}</h2>
          <p className="field-help">{tr("启动插件应用或 Claude Desktop，并直接查看各自的桌面画面。")}</p>
        </div>
        <button className="quiet-button" type="button" onClick={onLoad} disabled={loading}><RefreshCw size={14} className={loading ? "spin" : ""} />{tr("刷新")}</button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {actionError && <p className="hub-error" role="alert">{actionError}</p>}
      {loading && !apps && <p className="field-help"><LoaderCircle size={14} className="spin" />{tr("正在读取应用状态…")}</p>}
      {apps?.problem && <p className="hub-warning">{apps.problem}</p>}
      {apps && (
        <div className="hub-apps-list">
          <div className="hub-app-row">
            <div><strong>Claude Desktop</strong><span className="hub-meta">{claude?.installed ? `${claude.version || ""}${claude.running ? ` · ${tr("运行中")}` : ""}` : tr("未安装")}{claude?.failure_reason ? ` · ${claude.failure_reason}` : ""}</span></div>
            <div className="hub-actions">
              {!claude?.installed && <button className="primary" disabled={Boolean(busy)} onClick={() => act("claude", null, "install")}>{tr("安装")}</button>}
              {claude?.installed && !claude.running && <button className="primary" disabled={Boolean(busy)} onClick={() => act("claude", null, "start")}>{tr("启动")}</button>}
              {claude?.running && <button className="quiet-button" disabled={Boolean(busy)} onClick={() => act("claude", null, "stop")}>{tr("停止")}</button>}
              {claude?.installed && <button className="quiet-button" onClick={() => onOpenDesktop({ target: "claude" })}><Monitor size={14} />{tr("打开桌面")}</button>}
            </div>
          </div>
          {(apps.apps || []).map(app => (
            <div className="hub-app-row" key={`${app.plugin}/${app.id}`}>
              <div><strong>{app.title}</strong><span className="hub-meta">{app.plugin} · {app.installed ? app.version || tr("已安装") : tr("未安装")}{app.running ? ` · ${tr("运行中")}` : ""}{app.busy ? ` · ${app.message || tr("处理中")}` : ""}</span></div>
              <div className="hub-actions">
                {!app.installed && <button className="primary" disabled={Boolean(busy)} onClick={() => act("app", app, "install")}>{tr("安装")}</button>}
                {app.installed && !app.running && <button className="primary" disabled={Boolean(busy)} onClick={() => act("app", app, "start")}>{tr("启动")}</button>}
                {app.running && <button className="quiet-button" disabled={Boolean(busy)} onClick={() => act("app", app, "stop")}>{tr("停止")}</button>}
                {app.installed && <button className="quiet-button" onClick={() => onOpenDesktop({ target: "app", plugin: app.plugin, app: app.id })}><Monitor size={14} />{tr("打开桌面")}</button>}
              </div>
            </div>
          ))}
          {!apps.apps?.length && <p className="field-help">{tr("这个实例没有启用带桌面应用的插件。")}</p>}
        </div>
      )}
    </div>
  );
}

export function InstancesPage({ onProxies, active = true }) {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [items, setItems] = useState(null), [proxies, setProxies] = useState([]);
  const [baseVersions, setBaseVersions] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [sending, setSending] = useState(false);
  const [listError, setListError] = useState("");
  const [openingId, setOpeningId] = useState("");
  const [openReady, setOpenReady] = useState(null);
  const [filterName, setFilterName] = useState(""), [filterProxy, setFilterProxy] = useState(""), [filterStatus, setFilterStatus] = useState("");
  const [filterGroup, setFilterGroup] = useState(""), [filterTag, setFilterTag] = useState("");
  const [batchGroup, setBatchGroup] = useState(""), [batchTags, setBatchTags] = useState("");
  const [sortOrder, setSortOrder] = useState("");
  const [viewMode, setViewMode] = useState(storedViewMode);
  const [creating, setCreating] = useState(false);
  const [newName, setNewName] = useState(""), [newProxy, setNewProxy] = useState("");
  const [newBase, setNewBase] = useState("");
  const [batchCreating, setBatchCreating] = useState(false);
  const [batchProxies, setBatchProxies] = useState([]);
  const [batchCount, setBatchCount] = useState("1"), [batchPrefix, setBatchPrefix] = useState("cage");
  const [batchBase, setBatchBase] = useState("");
  const [importingOpen, setImportingOpen] = useState(false), [importing, setImporting] = useState(false);
  const [importFile, setImportFile] = useState(null), [importName, setImportName] = useState(""), [importProxy, setImportProxy] = useState("");
  const [selectedInstances, setSelectedInstances] = useState(new Set());
  const [batchDeleteConfirm, setBatchDeleteConfirm] = useState(false);
  const [batchDeleteProgress, setBatchDeleteProgress] = useState("");
  const [batchProxy, setBatchProxy] = useState("");
  const [proxyQuery, setProxyQuery] = useState("");
  const [proxyCountry, setProxyCountry] = useState("");
  const [verifiedOnly, setVerifiedOnly] = useState(false);
  const [exitInfo, setExitInfo] = useState({});
  const [verifying, setVerifying] = useState(false);
  const [verifyProgress, setVerifyProgress] = useState({ done: 0, total: 0 });
  const [coreRunning, setCoreRunning] = useState(false);
  const [ensuringCount, setEnsuringCount] = useState(0);
  const ensuringRef = useRef(new Set());
  const [batchActionProgress, setBatchActionProgress] = useState("");
  const [createConfig, setCreateConfig] = useState(null);
  const [configDefaults, setConfigDefaults] = useState(null);
  const [configDraft, setConfigDraft] = useState(null);
  const [configApplying, setConfigApplying] = useState(false);
  const [networkId, setNetworkId] = useState("");
  const [network, setNetwork] = useState(null);
  const [networkError, setNetworkError] = useState("");
  const [networkChecking, setNetworkChecking] = useState(false);
  const [networkRates, setNetworkRates] = useState({ up: 0, down: 0 });
  const [dnsDraft, setDnsDraft] = useState(""), [dnsSaving, setDnsSaving] = useState(false);
  const [portDraft, setPortDraft] = useState([]), [portSaving, setPortSaving] = useState(false);
  const [appsPanelId, setAppsPanelId] = useState("");
  const [appsData, setAppsData] = useState(null);
  const [appsLoading, setAppsLoading] = useState(false);
  const [appsError, setAppsError] = useState("");
  const [desktopView, setDesktopView] = useState(null);
  // The one row with an open form: { id, kind: rename | clone | set-proxy | reinitialize | delete, value, proxy }.
  const [form, setForm] = useState(null);
  const latest = useRef([]), inflight = useRef(false), mounted = useRef(true);
  const traffic = useRef(null);

  useEffect(() => {
    try { localStorage.setItem("cage-hub-instance-view", viewMode); } catch {}
  }, [viewMode]);

  // ensureProxyExit asks the hub for one proxy's exit measurement. The hub
  // measures only exits whose current configuration has no measurement yet,
  // and shares its cache with every page, so opening another page does not
  // measure again. force re-measures even a fresh exit (the refresh control).
  const ensureProxyExit = useCallback(async (proxy, force = false) => {
    if (!proxy || proxy.problem || ensuringRef.current.has(proxy.id)) return;
    const state = proxy.exit?.state;
    if (!force && state && state !== "missing" && state !== "stale") return;
    ensuringRef.current.add(proxy.id);
    setEnsuringCount(count => count + 1);
    try {
      const info = force
        ? { state: "fresh", verification: await hubApi("/proxies", { action: "verify", proxy: proxy.id }) }
        : await hubApi("/proxies", { action: "ensure-exit", proxy: proxy.id });
      if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: info }));
    } catch (e) {
      if (mounted.current) setExitInfo(current => ({
        ...current,
        [proxy.id]: { state: "failed", reason: e.message, verification: current[proxy.id]?.verification || proxy.exit?.verification },
      }));
    } finally {
      ensuringRef.current.delete(proxy.id);
      if (mounted.current) setEnsuringCount(count => count - 1);
    }
  }, []);

  const load = useCallback(async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      const [list, status, base] = await Promise.all([hubApi("/instances"), hubApi("/proxies"), hubApi("/base/versions")]);
      if (!mounted.current) return;
      latest.current = list.instances || [];
      setItems(latest.current);
      setProxies(status.proxies || []);
      setCoreRunning(Boolean(status.running));
      setBaseVersions((base.versions || []).filter(version => version.ready));
      setListError("");
      // Fetch the exit IP of every bound proxy as soon as the list is read;
      // the hub skips proxies another page already measured.
      if (status.running) {
        const bound = new Set(latest.current.map(item => item.proxy).filter(Boolean));
        for (const proxy of status.proxies || []) {
          if (bound.has(proxy.id)) void ensureProxyExit(proxy);
        }
      }
    } catch (e) {
      if (mounted.current) setListError(tr("无法读取实例列表：{0}", e.message));
    } finally {
      inflight.current = false;
    }
  }, [tr, ensureProxyExit]);

  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => {
    // A hidden page does not poll; coming back to it reads the list at once.
    if (!visible || !active) return undefined;
    let stopped = false, timer;
    const run = async () => {
      await load();
      if (!stopped) timer = setTimeout(run, pollDelay(latest.current, true));
    };
    run();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, active, load]);
  useEffect(() => {
    const available = proxies.some(proxy => proxy.id === newProxy && !proxy.problem);
    if (creating && !available && proxies.length) setNewProxy(suggestedProxy(proxies));
  }, [creating, proxies, newProxy]);

  const send = async body => {
    setSending(true);
    setError("");
    setNotice("");
    setOpenReady(null);
    try {
      const reply = await hubApi("/instances", { request_id: crypto.randomUUID(), ...body });
      await load();
      return reply || {};
    } catch (e) {
      if (mounted.current) setError(e.message);
      return null;
    } finally {
      if (mounted.current) setSending(false);
    }
  };

  const create = async event => {
    event.preventDefault();
    const name = newName.trim();
    if (!name || !newProxy) return;
    await openCreateConfig({ mode: "single", name, proxy: newProxy, base: newBase, total: 1 });
  };

  const openCreate = () => {
    setError("");
    setNotice("");
    setNewName(nextInstanceName(items || []));
    setNewBase(baseVersions.find(version => version.active)?.id || "");
    setCreating(true);
    if (!newProxy && proxies.length) setNewProxy(suggestedProxy(proxies));
  };

  const openCreateConfig = async spec => {
    setError("");
    setNotice("");
    try {
      const defaults = await hubApi("/instance-defaults");
      setConfigDefaults(defaults);
      setConfigDraft({
        resources: {
          automatic: true,
          memory_gib: defaults.memory_gib,
          cpus: defaults.cpus,
          disk_gib: defaults.disk_gib,
        },
        features: clone(defaults.features),
      });
      setCreateConfig({ ...spec, requestId: crypto.randomUUID?.() || `${Date.now()}-${Math.random()}` });
    } catch (e) {
      setError(e.message);
    }
  };

  const cancelCreateConfig = () => {
    if (configApplying) return;
    setCreateConfig(null);
    setConfigDraft(null);
    setError("");
  };

  const setConfigResource = (key, value) => {
    setConfigDraft(current => ({
      ...current,
      resources: { ...current.resources, automatic: false, [key]: value },
    }));
  };

  const updateConfigFeature = (path, value) => {
    setConfigDraft(current => {
      const next = clone(current);
      let target = next.features;
      for (const key of path.slice(0, -1)) target = target[key];
      target[path[path.length - 1]] = value;
      next.features.preset = "custom";
      return next;
    });
  };

  const confirmCreateConfig = async () => {
    if (!createConfig || !configDraft) return;
    setConfigApplying(true);
    setError("");
    setNotice("");
    try {
      let count = 0;
      let failures = [];
      const spec = { resources: configDraft.resources, features: configDraft.features };
      if (createConfig.mode === "single") {
        const reply = await hubApi("/instances", {
          action: "create", request_id: createConfig.requestId, name: createConfig.name, proxy: createConfig.proxy, base: createConfig.base, ...spec,
        });
        if (reply?.id) count = 1;
      } else {
        const reply = await hubApi("/instances", {
          action: "batch-create", request_id: createConfig.requestId, proxies: createConfig.proxies, count: createConfig.count,
          prefix: createConfig.prefix, base: createConfig.base, ...spec,
        });
        count = (reply?.created || []).length;
        failures = reply?.failed || [];
      }
      const presetLabel = configDraft.features.preset === "browser" ? tr("轻量浏览器") : configDraft.features.preset === "workbench" ? tr("完整工作台") : tr("自定义");
      if (failures.length) {
        setNotice(count ? tr("已创建 {0} 个实例，并统一应用“{1} · {2} GiB · {3} vCPU”。", count, presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus) : "");
        setError(failures.map(item => `${item.name || item.proxy}: ${localizeBackendMessage(item.error, tr)}`).join("\n"));
      } else if (createConfig.mode === "single") {
        setNotice(tr("已创建实例并应用“{0} · {1} GiB · {2} vCPU”。", presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus));
        setCreating(false);
        setNewName("");
      } else {
        setNotice(tr("已创建 {0} 个实例，并统一应用“{1} · {2} GiB · {3} vCPU”。", count, presetLabel, configDraft.resources.memory_gib, configDraft.resources.cpus));
        setBatchCreating(false);
      }
      setCreateConfig(null);
      if (count) await load();
    } catch (e) {
      setError(e.message);
    } finally {
      if (mounted.current) setConfigApplying(false);
    }
  };

  const openBatchCreate = () => {
    setError("");
    setNotice("");
    setBatchProxies([]);
    setBatchCount("1");
    setBatchPrefix("cage");
    setBatchBase(baseVersions.find(version => version.active)?.id || "");
    setProxyQuery("");
    setProxyCountry("");
    setVerifiedOnly(false);
    setBatchCreating(true);
  };

  const openImport = () => {
    setError("");
    setNotice("");
    setImportFile(null);
    setImportName(nextInstanceName(items || []));
    setImportProxy(suggestedProxy(proxies));
    setImportingOpen(true);
  };

  const importInstance = async event => {
    event.preventDefault();
    if (!importFile || !importProxy || !importName.trim()) return;
    setImporting(true);
    setError("");
    setNotice("");
    try {
      const query = new URLSearchParams({ name: importName.trim(), proxy: importProxy });
      const reply = await hubUpload(`/instances/import?${query}`, importFile);
      setImportingOpen(false);
      setImportFile(null);
      setNotice(tr("已导入实例“{0}”。导入的虚拟机会在首次启动时使用新的机器标识和当前代理。", reply.name || importName.trim()));
      await load();
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setImporting(false);
    }
  };

  const createBatch = async event => {
    event.preventDefault();
    const count = Number(batchCount) || 1;
    await openCreateConfig({
      mode: "batch",
      proxies: batchProxies,
      count,
      prefix: batchPrefix.trim() || "cage",
      base: batchBase,
      total: batchProxies.length * count,
    });
  };

  const deleteSelectedInstances = async () => {
    const ids = [...selectedInstances];
    if (!ids.length) return;
    setBatchDeleteConfirm(false);
    setSending(true);
    setError("");
    setNotice("");
    const failures = [];
    let completed = 0;
    try {
      for (const id of ids) {
        const item = (items || []).find(other => other.id === id);
        if (!item) { completed++; continue; }
        try {
          if (!canDeleteInstance(item)) throw new Error("请先停止该实例");
          const deleted = await hubApi("/instances", { action: "delete", instance: id });
          if (!deleted?.operation_id) throw new Error("删除未开始");
          await waitOperation(deleted.operation_id, op => hubApi(`/v1/operations/${op}`));
        } catch (e) {
          failures.push(`${item.name}: ${e.message}`);
        }
        completed++;
        if (mounted.current) setBatchDeleteProgress(`${completed} / ${ids.length}`);
        await load();
      }
    } finally {
      if (mounted.current) {
        setSending(false);
        setBatchDeleteProgress("");
        setSelectedInstances(new Set());
        if (failures.length) setError(failures.join("\n"));
        else setNotice(`已删除 ${ids.length} 个实例。`);
      }
    }
  };

  const runBatch = async action => {
    const ids = [...selectedInstances];
    if (!ids.length) return;
    setSending(true);
    setError("");
    setNotice("");
    setBatchActionProgress("");
    try {
      if (action === "set-proxy") {
        const proxy = batchProxy || usableProxies[0]?.id || "";
        if (!proxy) throw new Error("没有可用代理");
        const reply = await hubApi("/instances", { action: "batch-set-proxy", instances: ids, proxy });
        const failures = reply?.failed || [];
        if (failures.length) setError(failures.map(item => `${item.name || item.proxy}: ${item.error}`).join("\n"));
        else setNotice(`已切换 ${reply?.updated?.length || 0} 个实例的代理。`);
      } else {
        const reply = await hubApi("/instances", { action: `batch-${action}`, instances: ids });
        const operations = reply?.operations || [];
        const failures = [...(reply?.failed || [])];
        let completed = 0;
        await Promise.all(operations.map(async op => {
          try {
            await waitOperation(op.operation_id, id => hubApi(`/v1/operations/${id}`));
          } catch (e) {
            failures.push({ name: op.instance, error: e.message });
          } finally {
            completed++;
            if (mounted.current) setBatchActionProgress(`${completed} / ${operations.length}`);
          }
        }));
        if (failures.length) setError(failures.map(item => `${item.name || item.proxy}: ${item.error}`).join("\n"));
        else setNotice(`已完成 ${operations.length} 个实例的批量操作。`);
      }
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) {
        setSending(false);
        setBatchActionProgress("");
      }
      await load();
    }
  };

  const showNetwork = async item => {
    if (networkId === item.id) {
      setNetworkId("");
      setNetwork(null);
      setNetworkError("");
      return;
    }
    setAppsPanelId("");
    setDesktopView(null);
    setNetworkId(item.id);
    setNetwork(null);
    setNetworkError("");
    traffic.current = null;
    setNetworkRates({ up: 0, down: 0 });
    setDnsDraft("");
    try {
      const next = await hubApi(`/instances/${item.id}/network`);
      applyNetwork(next);
      setDnsDraft(next.dns_url || "");
      setPortDraft((next.port_forwards || []).map(forward => ({
        host_ip: forward.host_ip || "127.0.0.1", host_port: String(forward.host_port || ""),
        guest_ip: forward.guest_ip || "127.0.0.1", guest_port: String(forward.guest_port || ""), proto: forward.proto || "tcp",
      })));
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    }
  };

  const saveDNS = async item => {
    setDnsSaving(true);
    setNetworkError("");
    try {
      const reply = await hubApi(`/instances/${item.id}/network`, { action: "set-dns", dns_url: dnsDraft });
      setNetwork(current => current ? { ...current, dns_url: reply.dns_url } : current);
      setDnsDraft(reply.dns_url);
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    } finally {
      if (mounted.current) setDnsSaving(false);
    }
  };

  const savePortForwards = async item => {
    setPortSaving(true);
    setNetworkError("");
    try {
      const forwards = portDraft.map(forward => ({
        host_ip: forward.host_ip.trim(), host_port: Number(forward.host_port),
        guest_ip: forward.guest_ip.trim(), guest_port: Number(forward.guest_port), proto: forward.proto,
      }));
      const reply = await hubApi(`/instances/${item.id}/network`, { action: "set-port-forwards", port_forwards: forwards });
      setNetwork(current => current ? { ...current, port_forwards: reply.port_forwards } : current);
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    } finally {
      if (mounted.current) setPortSaving(false);
    }
  };

  const checkNetwork = async item => {
    setNetworkChecking(true);
    setNetworkError("");
    try {
      await hubApi(`/instances/${item.id}/network-check`, {});
      applyNetwork(await hubApi(`/instances/${item.id}/network`));
    } catch (e) {
      if (mounted.current) setNetworkError(e.message);
    } finally {
      if (mounted.current) setNetworkChecking(false);
    }
  };

  const applyNetwork = next => {
    const now = performance.now();
    if (traffic.current && next) {
      const seconds = Math.max(0.2, (now - traffic.current.at) / 1000);
      const upload = next.guest_stats_available ? next.guest_upload_total : next.upload_total;
      const download = next.guest_stats_available ? next.guest_download_total : next.download_total;
      setNetworkRates({
        up: Math.max(0, (upload - traffic.current.up) / seconds),
        down: Math.max(0, (download - traffic.current.down) / seconds),
      });
    }
    if (next) {
      traffic.current = {
        at: now,
        up: Number(next.guest_stats_available ? next.guest_upload_total : next.upload_total) || 0,
        down: Number(next.guest_stats_available ? next.guest_download_total : next.download_total) || 0,
      };
    }
    setNetwork(next);
  };

  useEffect(() => {
    if (!visible || !networkId) return undefined;
    let stopped = false;
    const timer = setInterval(async () => {
      try {
        const next = await hubApi(`/instances/${networkId}/network`);
        if (!stopped && mounted.current) applyNetwork(next);
      } catch {
        // Keep the last reading; the next tick retries.
      }
    }, 3000);
    return () => { stopped = true; clearInterval(timer); };
  }, [visible, networkId]);

  const loadApps = async item => {
    setAppsLoading(true);
    setAppsError("");
    try {
      const reply = await hubApi(`/instances/${item.id}/apps`);
      if (mounted.current) setAppsData(reply);
      return reply;
    } catch (e) {
      if (mounted.current) setAppsError(e.message);
      return null;
    } finally {
      if (mounted.current) setAppsLoading(false);
    }
  };

  const showApps = async item => {
    if (appsPanelId === item.id) {
      setAppsPanelId("");
      return;
    }
    setDesktopView(null);
    setAppsPanelId(item.id);
    setAppsData(null);
    await loadApps(item);
  };

  const showDesktop = async (item, target = { target: "browser" }) => {
    setAppsPanelId("");
    setDesktopView({ id: item.id, target });
    if (!appsData) await loadApps(item);
  };

  const open = async (item, browserView = false) => {
    if (openingId) return;
    setOpeningId(item.id);
    setOpenReady(null);
    try {
      const reply = await hubApi("/instances", { action: "open", instance: item.id, ...(browserView && { browser_view: true }) });
      if (reply?.url) {
        const view = window.open(reply.url, "_blank");
        if (!view) setOpenReady({ url: reply.url, name: item.name });
      }
    } catch (error) {
      if (mounted.current) setError(error.message);
    } finally {
      if (mounted.current) setOpeningId("");
    }
  };

  const openSettings = async item => {
    try {
      const lease = await hubApi("/instance-settings/lease");
      const holder = lease.holder;
      if (holder?.dirty && holder.instance !== item.id) {
        const holderName = items.find(other => other.id === holder.instance)?.name || holder.instance;
        if (!window.confirm(tr("实例“{0}”的设置尚未保存。放弃修改并打开“{1}”的设置？", holderName, item.name))) return;
        await hubApi("/instance-settings/lease", { instance: "", session: holder.session, force: true });
      } else if (holder && holder.instance !== item.id) {
        await hubApi("/instance-settings/lease", { instance: "", session: holder.session, force: true });
      }
      await hubApi(`/instances/${item.id}/settings/window`, {});
    } catch (e) {
      setError(e.message);
    }
  };

  const submitForm = async event => {
    event.preventDefault();
    const body = { action: form.kind, instance: form.id };
    if (form.kind === "rename" || form.kind === "clone") body.name = form.value.trim();
    if (form.kind === "clone" || form.kind === "set-proxy") body.proxy = form.proxy;
    if (form.kind === "delete") {
      const current = items.find(item => item.id === form.id);
      if (current && !canDeleteInstance(current)) {
        setError(tr("删除只支持已停止实例，请先停止运行中的实例。"));
        return;
      }
    }
    if (form.kind === "reinitialize") {
      const reply = await send(body);
      if (!reply?.operation_id) return;
      setSending(true);
      try {
        await waitOperation(reply.operation_id, id => hubApi(`/v1/operations/${id}`));
        if (mounted.current) setNotice(tr("实例已重新初始化，代理保持不变。启动后将使用当前基础环境。"));
        if (mounted.current) setForm(null);
      } catch (e) {
        if (mounted.current) setError(tr("重新初始化失败：{0}", e.message));
      } finally {
        if (mounted.current) setSending(false);
        await load();
      }
      return;
    }
    if (await send(body)) setForm(null);
  };

  const run = item => action => {
    if (action === "open") return open(item);
    if (action === "rename") return setForm({ id: item.id, kind: action, value: item.name });
    if (action === "clone") return setForm({
      id: item.id,
      kind: action,
      value: copyName(item.name, items),
      proxy: proxies.some(proxy => proxy.id === item.proxy && !proxy.problem) ? item.proxy : suggestedProxy(proxies),
    });
    if (action === "set-proxy") return setForm({
      id: item.id,
      kind: action,
      proxy: proxies.some(proxy => proxy.id === item.proxy && !proxy.problem) ? item.proxy : suggestedProxy(proxies),
    });
    if (action === "delete") return setForm({ id: item.id, kind: action, value: "" });
    if (action === "reinitialize") return setForm({ id: item.id, kind: action, value: "" });
    if (action === "start") {
      // The start request returns as soon as the durable operation is
      // recorded. Open the native window immediately after it so the user
      // watches the instance come up instead of waiting on the Hub page.
      return (async () => {
        const reply = await send({ action, instance: item.id });
        if (!reply) return;
        let opened = null;
        try {
          if (mounted.current) setOpeningId(item.id);
          opened = await hubApi("/instances", { action: "open", instance: item.id, browser_view: true });
          if (opened?.url) setOpenReady({ url: opened.url, name: item.name });
        } catch (e) {
          if (mounted.current) setError(e.message);
        } finally {
          if (mounted.current) setOpeningId("");
        }
        try {
          await waitOperation(reply.operation_id, id => hubApi(`/v1/operations/${id}`));
        } catch (e) {
          if (mounted.current) setError(e.message);
        } finally {
          await load();
        }
        if (!opened) {
          try {
            if (mounted.current) setOpeningId(item.id);
            opened = await hubApi("/instances", { action: "open", instance: item.id, browser_view: true });
            if (opened?.url) setOpenReady({ url: opened.url, name: item.name });
          } catch (e) {
            if (mounted.current) setError(e.message);
          } finally {
            if (mounted.current) setOpeningId("");
          }
        }
      })();
    }
    return send({ action, instance: item.id });
  };

  const stateLabels = {
    running: tr("运行中"), service: tr("仅后台服务运行"), stopped: tr("已停止"),
    reinitializing: tr("重新初始化中，或上次初始化没有完成"),
    cloning: tr("复制中，或上次复制没有完成"), deleting: tr("正在删除，或上次删除没有完成"), unknown: tr("状态未知"),
  };
  const busyLabels = {
    start: tr("正在启动…"), stop: tr("正在停止…"), restart: tr("正在重启…"), clone: tr("正在复制…"), delete: tr("正在删除…"), reinitialize: tr("正在重新初始化…"),
  };
  const noProxy = proxies.length === 0;
  const usableProxies = proxies.filter(p => !p.problem);
  const usableProxyIDs = new Set(proxies.filter(p => !p.problem).map(p => p.id));
  const noUsableProxy = usableProxyIDs.size === 0;
  const countryNames = {};
  for (const proxy of usableProxies) {
    const info = exitOf(proxy, exitInfo).verification || {};
    const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
    if (code) countryNames[code] = info.country || code;
  }
  const countryOptions = Object.entries(countryNames).sort(([a], [b]) => a.localeCompare(b));
  const filteredBatchProxies = filterBatchProxies(usableProxies, exitInfo, {
    query: proxyQuery, country: proxyCountry, verifiedOnly,
  });
  const allFilteredSelected = filteredBatchProxies.length > 0 && filteredBatchProxies.every(proxy => batchProxies.includes(proxy.id));
  const someFilteredSelected = filteredBatchProxies.some(proxy => batchProxies.includes(proxy.id));
  const configEstimate = configDraft ? estimateFeatures(configDraft.features) : 0;
  const configPresetLabel = configDraft?.features.preset === "browser" ? tr("轻量浏览器")
    : configDraft?.features.preset === "workbench" ? tr("完整工作台") : tr("自定义");
  const filtered = sortInstances(filterInstances(items || [], filterName, filterProxy, filterStatus, filterGroup, filterTag), sortOrder);
  const labels = instanceLabels(items || []);
  const selectableInstances = filtered.filter(canBatchSelect);
  const allSelected = selectableInstances.length > 0 && selectableInstances.every(item => selectedInstances.has(item.id));
  const someSelected = selectedInstances.size > 0;
  const selectedCanDelete = selectedInstances.size > 0 && [...selectedInstances].every(id => {
    const item = (items || []).find(other => other.id === id);
    return item && canDeleteInstance(item);
  });
  const filtering = Boolean(filterName.trim() || filterProxy || filterStatus || filterGroup || filterTag);
  const clearFilters = () => { setFilterName(""); setFilterProxy(""); setFilterStatus(""); setFilterGroup(""); setFilterTag(""); };
  const setLabels = async (action, extra) => {
    const ids = [...selectedInstances];
    if (!ids.length || sending) return;
    setSending(true); setError(""); setNotice("");
    try {
      const reply = await hubApi("/instances", { action, instances: ids, ...extra });
      const failed = reply.failed || [];
      if (failed.length) setError(failed.map(item => `${item.name || item.instance}: ${localizeBackendMessage(item.error, tr)}`).join("\n"));
      await load();
      setNotice(tr("已保存"));
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setSending(false);
    }
  };
  const toggleAll = () => setSelectedInstances(allSelected ? new Set() : new Set(selectableInstances.map(item => item.id)));
  const toggleProxy = id => setBatchProxies(current => current.includes(id) ? current.filter(value => value !== id) : [...current, id]);
  const toggleFilteredProxies = () => {
    const ids = filteredBatchProxies.map(proxy => proxy.id);
    setBatchProxies(current => {
      const next = new Set(current);
      if (allFilteredSelected) for (const id of ids) next.delete(id);
      else for (const id of ids) next.add(id);
      return [...next];
    });
  };
  const verifyBatchExits = async () => {
    const targets = [...filteredBatchProxies];
    if (!targets.length || verifying) return;
    setVerifying(true);
    setVerifyProgress({ done: 0, total: targets.length });
    let cursor = 0, done = 0;
    try {
      const worker = async () => {
        for (;;) {
          const index = cursor++;
          if (index >= targets.length) return;
          const proxy = targets[index];
          try {
            const verification = await hubApi("/proxies", { action: "verify", proxy: proxy.id });
            if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: { state: "fresh", verification } }));
          } catch (e) {
            if (mounted.current) setExitInfo(current => ({ ...current, [proxy.id]: { state: "failed", reason: e.message, verification: current[proxy.id]?.verification } }));
          }
          done++;
          if (mounted.current) setVerifyProgress({ done, total: targets.length });
        }
      };
      await Promise.all(Array.from({ length: Math.min(6, targets.length) }, worker));
    } finally {
      if (mounted.current) setVerifying(false);
    }
  };

  // The manual control: re-measure the exit of every bound proxy, even one
  // the hub already considers fresh.
  const refreshExits = () => {
    const bound = new Set((items || []).map(item => item.proxy).filter(Boolean));
    for (const proxy of proxies) {
      if (bound.has(proxy.id)) void ensureProxyExit(proxy, true);
    }
  };

  return (
    <div className="hub-panel">
      <section className="instances-overview">
        <p className="instances-subtitle">{tr("独立虚拟机、指纹和登录状态；每个实例绑定一个代理。")}</p>
        <div className="instances-primary-actions">
          <button className="primary" onClick={openCreate} disabled={sending}><Plus size={15} />{tr("新建实例")}</button>
          <button className="quiet-button" onClick={openBatchCreate} disabled={sending || usableProxies.length === 0}><CopyPlus size={15} />{tr("批量新建")}</button>
          <button className="quiet-button" onClick={openImport} disabled={sending || usableProxies.length === 0}><Upload size={15} />{tr("导入")}</button>
          <button className="quiet-button" onClick={refreshExits} disabled={sending || !coreRunning || ensuringCount > 0 || !(items || []).some(item => item.proxy)}>
            {ensuringCount > 0 ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}
            {ensuringCount > 0 ? tr("出口检测中…") : tr("刷新出口")}
          </button>
          <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
      </section>

      {noProxy && items !== null && (
        <div className="hub-callout">
          <span>{tr("新建实例前，请先在代理管理中导入节点并新建一个代理。")}</span>
          <button className="primary" onClick={onProxies}><Network size={14} />{tr("前往代理管理")}</button>
        </div>
      )}

      <div className="instances-filterbar" role="search">
        <SelectBox checked={allSelected} indeterminate={someSelected && !allSelected}
          disabled={!selectableInstances.length} onChange={toggleAll} label={tr("全选")} />
        <label className="instances-search">
          <Search size={15} aria-hidden="true" />
          <input aria-label={tr("筛选实例名称")} placeholder={tr("搜索实例")} value={filterName} onChange={e => setFilterName(e.target.value)} />
        </label>
        <ProxySelect proxies={proxies} value={filterProxy} onChange={setFilterProxy} label={tr("按代理筛选")} allLabel="全部代理" />
        <select aria-label={tr("状态")} value={filterStatus} onChange={e => setFilterStatus(e.target.value)}>
          <option value="">{tr("全部")}</option>
          <option value="running">{stateLabels.running}</option>
          <option value="stopped">{stateLabels.stopped}</option>
          <option value="service">{stateLabels.service}</option>
          <option value="busy">{tr("处理中")}</option>
          <option value="unknown">{stateLabels.unknown}</option>
        </select>
        <select aria-label={tr("排序")} value={sortOrder} onChange={e => setSortOrder(e.target.value)}>
          <option value="">{tr("默认")}</option>
          <option value="name">{tr("按名称")}</option>
          <option value="state">{tr("按状态")}</option>
          <option value="proxy">{tr("按代理")}</option>
          <option value="created">{tr("按创建时间")}</option>
        </select>
        <select aria-label={tr("按分组筛选")} value={filterGroup} onChange={e => setFilterGroup(e.target.value)}>
          <option value="">{tr("全部分组")}</option>
          {labels.groups.map(group => <option key={group} value={group}>{group}</option>)}
        </select>
        <select aria-label={tr("按标签筛选")} value={filterTag} onChange={e => setFilterTag(e.target.value)}>
          <option value="">{tr("全部标签")}</option>
          {labels.tags.map(tag => <option key={tag} value={tag}>{tag}</option>)}
        </select>
        {filtering && <button className="icon-button" type="button" aria-label={tr("清除筛选")} title={tr("清除筛选")} onClick={clearFilters}><X size={15} /></button>}
        <div className="hub-view-toggle" role="group" aria-label="View">
          <button className="icon-button" type="button" title="List" aria-label="List" aria-pressed={viewMode === "list"} onClick={() => setViewMode("list")}><List size={16} /></button>
          <button className="icon-button" type="button" title="Grid" aria-label="Grid" aria-pressed={viewMode === "grid"} onClick={() => setViewMode("grid")}><LayoutGrid size={16} /></button>
        </div>
      </div>

      {creating && !createConfig && (
        <form className="hub-create-form" onSubmit={create}>
          <div className="hub-section-heading">
            <div>
              <h2>{tr("新建实例")}</h2>
              <p className="field-help">{tr("名称用于区分实例；代理可在之后更换。")}</p>
            </div>
            <button className="quiet-button" type="button" onClick={() => setCreating(false)}>{tr("取消")}</button>
          </div>
          <div className="hub-row-form">
            <input aria-label={tr("实例名称")} placeholder={tr("实例名称")} maxLength={40} autoFocus value={newName} onChange={e => setNewName(e.target.value)} />
            <ProxySelect proxies={proxies} value={newProxy} onChange={setNewProxy} label={tr("代理")} />
            {baseVersions.length > 0 && <select aria-label={tr("基础模板版本")} value={newBase} onChange={e => setNewBase(e.target.value)}>
              <option value="">{tr("当前版本（{0}）", baseVersions.find(version => version.active)?.label || tr("最新"))}</option>
              {baseVersions.map(version => <option key={version.id} value={version.id}>{version.label || version.id}</option>)}
            </select>}
            <button className="primary" type="submit" disabled={sending || !newName.trim() || !newProxy}>
              {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("下一步")}
            </button>
          </div>
        </form>
      )}

      {batchCreating && !createConfig && (
        <form className="hub-create-form" onSubmit={createBatch}>
          <div className="hub-section-heading">
            <div>
              <h2>{tr("新建实例")} × N</h2>
              <p className="field-help">选择代理；每个代理创建 1–20 个自动编号的实例。</p>
            </div>
            <button className="quiet-button" type="button" onClick={() => setBatchCreating(false)}>{tr("取消")}</button>
          </div>
          <div className="batch-proxy-toolbar">
            <label className="batch-proxy-search">
              <Search size={15} aria-hidden="true" />
              <input aria-label={tr("筛选代理")} placeholder={tr("名称 / IP / 国家 / 端口")} value={proxyQuery} onChange={e => setProxyQuery(e.target.value)} />
            </label>
            <select aria-label={tr("国家")} value={proxyCountry} onChange={e => setProxyCountry(e.target.value)}>
              <option value="">{tr("全部国家")}</option>
              {countryOptions.map(([code, name]) => <option key={code} value={code}>{name === code ? code : `${name} (${code})`}</option>)}
            </select>
            <label className="batch-verified-only"><input type="checkbox" checked={verifiedOnly} onChange={e => setVerifiedOnly(e.target.checked)} />{tr("仅看已验证")}</label>
            <button className="quiet-button" type="button" disabled={verifying || !filteredBatchProxies.length} onClick={verifyBatchExits}>
              {verifying ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}
              {verifying ? tr("验证中 {0}/{1}", verifyProgress.done, verifyProgress.total) : tr("验证出口")}
            </button>
          </div>
          <div className="batch-proxy-list">
            <div className="batch-proxy-head">
              <SelectBox checked={allFilteredSelected} indeterminate={someFilteredSelected && !allFilteredSelected} disabled={!filteredBatchProxies.length} onChange={toggleFilteredProxies} label={tr("全选筛选结果")} />
              <span>{tr("代理")}</span><span>{tr("端口")}</span><span>{tr("国家")}</span><span>{tr("出口")}</span>
            </div>
            {filteredBatchProxies.map(proxy => {
              const ex = exitOf(proxy, exitInfo);
              const info = ex.verification || {};
              const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
              const selected = batchProxies.includes(proxy.id);
              return (
                <label key={proxy.id} className={`batch-proxy-row ${selected ? "selected" : ""}`}>
                  <SelectBox checked={selected} onChange={() => toggleProxy(proxy.id)} label={proxy.name} />
                  <span className="batch-proxy-name"><strong>{proxy.name}</strong>{proxy.used_by?.length > 0 && <small>{tr("被 {0} 个实例使用", proxy.used_by.length)}</small>}</span>
                  <span className="batch-proxy-port">{proxy.port}</span>
                  <span className="batch-proxy-country">{code ? <><b>{code}</b><small>{info.country || ""}</small></> : <small>—</small>}</span>
                  <span className="batch-proxy-exit">
                    {info.ip ? <><code>{info.ip}</code><small>{[info.city, info.region].filter(Boolean).join(" · ") || tr("已验证")}</small></>
                      : ex.state === "failed" ? <small className="error">{tr("验证失败")}</small>
                      : <small>{tr("未验证")}</small>}
                  </span>
                </label>
              );
            })}
            {!filteredBatchProxies.length && <div className="batch-proxy-empty">{tr("没有匹配的代理")}</div>}
          </div>
          <div className="batch-proxy-selection">
            <span>{tr("已选择 {0} 个代理", batchProxies.length)}</span>
            <button className="quiet-button" type="button" disabled={!batchProxies.length} onClick={() => setBatchProxies([])}>{tr("清空选择")}</button>
          </div>
          <div className="hub-row-form">
            <label className="hub-field">Instances per proxy
              <input className="hub-port-input" inputMode="numeric" value={batchCount}
                onChange={e => setBatchCount(e.target.value.replace(/\D/g, "").slice(0, 2))} />
            </label>
            <label className="hub-field">Name prefix
              <input maxLength={32} value={batchPrefix} onChange={e => setBatchPrefix(e.target.value)} />
            </label>
            {baseVersions.length > 0 && <label className="hub-field">{tr("基础模板")}
              <select value={batchBase} onChange={e => setBatchBase(e.target.value)}>
                <option value="">{tr("当前版本")}</option>
                {baseVersions.map(version => <option key={version.id} value={version.id}>{version.label || version.id}</option>)}
              </select>
            </label>}
          </div>
          <p className="field-help">× {batchProxies.length * Math.max(1, Number(batchCount) || 1)}</p>
          <div className="hub-form-actions">
            <button className="primary" type="submit" disabled={sending || batchProxies.length === 0 || Number(batchCount) < 1 || Number(batchCount) > 20}>
              {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建实例")} ×
            </button>
          </div>
        </form>
      )}

      {importingOpen && (
        <form className="hub-create-form" onSubmit={importInstance}>
          <div className="hub-section-heading">
            <div>
              <h2>{tr("导入实例")}</h2>
              <p className="field-help">{tr("选择以前导出的 .cageenv 文件。导入会创建独立实例，并重新生成机器标识和代理绑定。")}</p>
            </div>
            <button className="quiet-button" type="button" disabled={importing} onClick={() => setImportingOpen(false)}>{tr("取消")}</button>
          </div>
          <div className="hub-row-form">
            <input type="file" accept=".cageenv,application/x-cageenv" aria-label={tr("实例文件")} onChange={e => setImportFile(e.target.files?.[0] || null)} />
            <input aria-label={tr("导入后的实例名称")} value={importName} maxLength={40} onChange={e => setImportName(e.target.value)} />
            <ProxySelect proxies={proxies} value={importProxy} onChange={setImportProxy} label={tr("代理")} />
            <button className="primary" type="submit" disabled={importing || !importFile || !importProxy || !importName.trim()}>
              {importing ? <LoaderCircle size={14} className="spin" /> : null}{tr("开始导入")}
            </button>
          </div>
          {importing && <p className="field-help" role="status">{tr("正在读取实例磁盘并创建新实例；大磁盘可能需要几分钟。")}</p>}
        </form>
      )}

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {openReady && (
        <div className="hub-callout" role="status">
          <span>{tr("“{0}”的工作台已就绪。浏览器阻止了自动打开，请手动继续。", openReady.name)}</span>
          <a className="primary button-link" href={openReady.url} target="_blank" rel="noopener noreferrer" onClick={() => setOpenReady(null)}>{tr("打开工作台")}</a>
        </div>
      )}
      {(error || listError) && <p className="hub-error" role="alert">{error || listError}</p>}
      {items === null && !error && <p className="field-help">{tr("正在读取实例…")}</p>}

      {items && items.length === 0 && (
        <div className="instances-empty">
          <div className="instances-empty-icon"><Server size={24} /></div>
          <h3>{tr("还没有实例")}</h3>
          <p>{tr("创建一个独立环境，然后从所选代理联网。")}</p>
          <button className="primary" onClick={openCreate}><Plus size={15} />{tr("新建实例")}</button>
        </div>
      )}
      {items && items.length > 0 && filtered.length === 0 && (
        <div className="instances-empty compact">
          <div className="instances-empty-icon"><Search size={22} /></div>
          <h3>{tr("没有匹配的实例")}</h3>
          <button className="quiet-button" onClick={clearFilters}>{tr("清除筛选")}</button>
        </div>
      )}
      {someSelected && (
        <div className="instances-batchbar">
          <div className="instances-batch-count">
            <strong>{selectedInstances.size}</strong>
            <span>{tr("已选择")}</span>
            {(batchActionProgress || batchDeleteProgress) && <small>{batchActionProgress || batchDeleteProgress}</small>}
          </div>
          <div className="instances-batch-actions">
            <button type="button" disabled={!selectedCanDelete || sending} title={!selectedCanDelete ? tr("批量删除只支持已停止实例，请先停止选中的运行实例。") : ""} onClick={() => setBatchDeleteConfirm(true)}><Trash2 size={14} />{tr("删除")}</button>
            <button type="button" disabled={sending} onClick={() => runBatch("start")}><Play size={14} />{tr("启动")}</button>
            <button type="button" disabled={sending} onClick={() => runBatch("stop")}><Square size={14} />{tr("停止")}</button>
            <button type="button" disabled={sending} onClick={() => runBatch("restart")}><RotateCw size={14} />{tr("重启")}</button>
          </div>
          <div className="instances-batch-labels">
            <input aria-label={tr("分组名称")} placeholder={tr("分组名称")} value={batchGroup} onChange={e => setBatchGroup(e.target.value)} />
            <button type="button" disabled={sending} onClick={() => setLabels("batch-set-group", { group: batchGroup })}>{tr("设分组")}</button>
            <input aria-label={tr("标签，用逗号分隔")} placeholder={tr("标签，用逗号分隔")} value={batchTags} onChange={e => setBatchTags(e.target.value)} />
            <button type="button" disabled={sending} onClick={() => setLabels("batch-set-tags", { tags: batchTags.split(",").map(tag => tag.trim()).filter(Boolean) })}>{tr("设标签")}</button>
          </div>
          <button className="instances-batch-clear" type="button" aria-label={tr("清空选择")} title={tr("清空选择")} onClick={() => setSelectedInstances(new Set())}><X size={15} /></button>
        </div>
      )}
      {batchDeleteConfirm && (
        <div className="hub-callout">
          <span>将删除 {selectedInstances.size} 个实例，无法恢复。</span>
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" onClick={() => setBatchDeleteConfirm(false)}>{tr("取消")}</button>
            <button className="primary danger" type="button" disabled={sending} onClick={deleteSelectedInstances}>{tr("确认删除")}</button>
          </div>
        </div>
      )}
      {batchDeleteProgress && <p className="hub-notice" role="status">{batchDeleteProgress}</p>}
      {createConfig && configDraft && configDefaults && (
        <div className="instance-config-backdrop">
          <section className="instance-config-dialog" role="dialog" aria-modal="true" aria-labelledby="create-config-title"
            onKeyDown={event => {
              if (event.key === "Escape") { event.preventDefault(); cancelCreateConfig(); }
              if (event.key !== "Tab") return;
              const controls = [...event.currentTarget.querySelectorAll("button:not(:disabled), input:not(:disabled)")].filter(node => !node.closest("[inert]"));
              const edge = event.shiftKey ? controls.at(0) : controls.at(-1);
              if (edge && edge === document.activeElement) {
                event.preventDefault();
                (event.shiftKey ? controls.at(-1) : controls.at(0))?.focus();
              }
            }}>
            <header className="instance-config-header">
              <div>
                <h2 id="create-config-title">{createConfig.mode === "single" ? tr("配置新实例") : tr("配置 {0} 个新实例", createConfig.total)}</h2>
                <p>{tr("所有实例将统一使用下面的计算资源和启动项。")}</p>
              </div>
              <button className="icon-button" type="button" autoFocus aria-label={tr("取消")} title={tr("取消")} disabled={configApplying} onClick={cancelCreateConfig}><X size={18} /></button>
            </header>

            <div className="instance-config-body" inert={configApplying || undefined}>
              {error && <p className="hub-error" role="alert">{error}</p>}
              <section className="instance-config-section">
                <div className="instance-config-section-head">
                  <MemoryStick size={18} />
                  <div><h3>{tr("计算资源")}</h3><p>{tr("创建时写入资源上限，首次启动立即生效。")}</p></div>
                </div>
                <label className="instance-config-auto">
                  <span><strong>{tr("自动分配")}</strong><small>{tr("启动时按主机可用内存决定。")}</small></span>
                  <input type="checkbox" checked={configDraft.resources.automatic} onChange={event => setConfigDraft({
                    ...configDraft,
                    resources: { ...configDraft.resources, automatic: event.target.checked },
                  })} />
                </label>
                <div className="instance-config-resources">
                  <div><span>{tr("内存")}</span><ConfigStepper label={tr("内存")} value={configDraft.resources.memory_gib} min={configDefaults.min_memory_gib} max={configDefaults.max_memory_gib} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("memory_gib", value)} suffix="GiB" /></div>
                  <div><span>{tr("CPU 核心")}</span><ConfigStepper label={tr("CPU 核心")} value={configDraft.resources.cpus} min={1} max={configDefaults.max_cpus} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("cpus", value)} suffix="vCPU" /></div>
                  <div><span>{tr("硬盘")}</span><ConfigStepper label={tr("硬盘")} value={configDraft.resources.disk_gib} min={configDefaults.min_disk_gib} max={configDefaults.max_disk_gib} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("disk_gib", value)} suffix="GiB" /></div>
                </div>
              </section>

              <section className="instance-config-section">
                <div className="instance-config-section-head">
                  <Settings size={18} />
                  <div><h3>{tr("启动项")}</h3><p>{tr("选择完整工作台、轻量浏览器，或自行调整。")}</p></div>
                </div>
                <div className="instance-config-presets">
                  <button type="button" className={configDraft.features.preset === "workbench" ? "selected" : ""} onClick={() => setConfigDraft({ ...configDraft, features: presetFeatures("workbench", configDraft.features) })}>
                    <Rocket size={18} /><span><strong>{tr("完整工作台")}</strong><small>{tr("保留全部现有能力")}</small></span>
                  </button>
                  <button type="button" className={configDraft.features.preset === "browser" ? "selected" : ""} onClick={() => setConfigDraft({ ...configDraft, features: presetFeatures("browser", configDraft.features) })}>
                    <Zap size={18} /><span><strong>{tr("轻量浏览器")}</strong><small>{tr("关闭音频、升级与多余终端")}</small></span>
                  </button>
                </div>
                <div className="instance-config-toggles">
                  <label><span>{tr("恢复上次标签页")}</span><input type="checkbox" checked={configDraft.features.browser.restore_tabs} onChange={event => updateConfigFeature(["browser", "restore_tabs"], event.target.checked)} /></label>
                  <div className="instance-config-inline"><span>{tr("浏览器渲染进程上限")}</span><ConfigStepper label={tr("浏览器渲染进程上限")} value={configDraft.features.browser.renderer_limit} min={0} max={8} onChange={value => updateConfigFeature(["browser", "renderer_limit"], value)} suffix={tr("个")} /></div>
                  <label><span>{tr("虚拟音频")}</span><input type="checkbox" checked={configDraft.features.services.audio} onChange={event => updateConfigFeature(["services", "audio"], event.target.checked)} /></label>
                  <label><span>{tr("无人值守系统升级")}</span><input type="checkbox" checked={configDraft.features.services.unattended_upgrades} onChange={event => updateConfigFeature(["services", "unattended_upgrades"], event.target.checked)} /></label>
                  <label><span>{tr("额外 TTY 与串口登录")}</span><input type="checkbox" checked={configDraft.features.services.extra_ttys} onChange={event => updateConfigFeature(["services", "extra_ttys"], event.target.checked)} /></label>
                  <label><span>{tr("显示节流")}</span><input type="checkbox" checked={configDraft.features.services.display_governor} onChange={event => updateConfigFeature(["services", "display_governor"], event.target.checked)} /></label>
                </div>
              </section>
            </div>

            <footer className="instance-config-footer">
              <div className="instance-config-estimate">
                <MemoryStick size={17} />
                <div>
                  <strong>{configPresetLabel} · {configDraft.resources.memory_gib} GiB · {configDraft.resources.cpus} vCPU</strong>
                  <small>{tr("预计最低约 {0} GiB；将应用于 {1} 个实例。", configEstimate.toFixed(2), createConfig.total)}</small>
                </div>
              </div>
              <div className="instance-config-actions">
                <button className="quiet-button" type="button" disabled={configApplying} onClick={cancelCreateConfig}>{tr("取消")}</button>
                <button className="primary" type="button" disabled={configApplying} onClick={confirmCreateConfig}>
                  {configApplying ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}
                  {configApplying ? tr("正在创建并应用配置…") : createConfig.mode === "single" ? tr("创建实例") : tr("创建 {0} 个实例", createConfig.total)}
                </button>
              </div>
            </footer>
          </section>
        </div>
      )}
      {filtered.length > 0 && (
        <ul className={`hub-list ${viewMode === "grid" ? "hub-grid" : ""}`}>
          {filtered.map(item => {
            const state = instanceState(item), op = item.operation, actions = instanceActions(item), act = run(item);
            const editing = form?.id === item.id ? form : null;
            const source = items.find(other => other.id === item.cloned_from);
            const stateLabel = op?.phase === "queued" ? tr("排队中")
              : op?.running ? busyLabels[op.kind] || tr("正在处理…") : stateLabels[state];
            const expandedCard = networkId === item.id || appsPanelId === item.id || desktopView?.id === item.id || Boolean(editing);
            const ex = exitOf(proxies.find(p => p.id === item.proxy), exitInfo);
            const ev = ex.verification || {};
            const exitPlace = [ev.country, ev.region, ev.city].filter(Boolean).join(" · ");
            return (
              <li className={`hub-item ${viewMode === "grid" ? "hub-card" : ""} ${expandedCard ? "hub-card-expanded" : ""}`} key={item.id}>
                {viewMode === "grid" && <Preview item={item} visible={visible} onOpen={open} unavailableLabel={stateLabel} />}
                <div className={`hub-item-main ${viewMode === "grid" ? "hub-card-body" : ""}`}>
                  <SelectBox
                    checked={selectedInstances.has(item.id)}
                    label={tr("选择 {0}", item.name)}
                    disabled={sending || !canBatchSelect(item)}
                    onChange={() => setSelectedInstances(current => {
                      const next = new Set(current);
                      if (next.has(item.id)) next.delete(item.id); else next.add(item.id);
                      return next;
                    })} />
                  <span className={`hub-dot ${op?.running || openingId === item.id ? "busy" : state}`} aria-hidden="true" />
                  <div className="hub-item-info">
                    <strong>{item.name}</strong>
                    {(item.group || (item.tags || []).length > 0) && (
                      <span className="hub-meta instance-labels">
                        {item.group && <span className="hub-badge">{item.group}</span>}
                        {(item.tags || []).map(tag => <span key={tag} className="hub-badge">{tag}</span>)}
                      </span>
                    )}
                    <span className="hub-meta">
                      {stateLabel}
                      {state === "running" && !op?.running && ["needs_update", "browser_unready"].includes(item.readiness) &&
                        ` · ${tr("浏览器连接暂时不可用")}`}
                      {item.proxy_name ? ` · ${tr("代理 {0}", item.proxy_name)}` : ""}
                      {item.cloned_from ? ` · ${tr("复制自 {0}", source?.name || item.cloned_from)}` : ""}
                    </span>
                    {item.proxy && (
                      <span className="hub-meta instance-exit" title={ex.state === "failed" && ex.reason ? localizeBackendMessage(ex.reason, tr) : undefined}>
                        <Network size={12} aria-hidden="true" />
                        {ev.ip
                          ? <>{tr("出口")} <code>{ev.ip}</code>{exitPlace ? ` · ${exitPlace}` : ""}{ex.state === "failed" ? ` · ${tr("验证失败")}` : ""}</>
                          : (ex.state === "missing" || ex.state === "stale") && coreRunning ? tr("出口检测中…") : tr("出口未知")}
                      </span>
                    )}
                    <span className="hub-meta hub-usage">
                      <HardDrive size={12} aria-hidden="true" title="Disk" />{formatBytes(item.disk_bytes)}
                      {state === "running" && item.ram_total_bytes > 0 && (
                        <>
                          <MemoryStick size={12} aria-hidden="true" title="RAM" />{formatBytes(item.ram_bytes)} / {formatBytes(item.ram_total_bytes)}
                          <Cpu size={12} aria-hidden="true" />{`CPU ${Number(item.cpu_percent || 0).toFixed(0)}%`}
                        </>
                      )}
                    </span>
                    {item.proxy_problem && <span className="hub-warning">{localizeBackendMessage(item.proxy_problem, tr)}</span>}
                  </div>
                  <div className="hub-actions">
                    {op?.running && <LoaderCircle size={16} className="spin" aria-hidden="true" />}
                    {actions.includes("open") && <button className="quiet-button" disabled={Boolean(openingId)} onClick={() => act("open")}>{openingId === item.id ? <LoaderCircle size={14} className="spin" /> : <ExternalLink size={14} />}{tr("打开工作台")}</button>}
                    {actions.includes("start") && <button className="primary" disabled={sending} onClick={() => act("start")}><Play size={14} />{tr("启动")}</button>}
                    {actions.includes("stop") && <button className="quiet-button" disabled={sending} onClick={() => act("stop")}><Square size={14} />{tr("停止")}</button>}
                    {(state === "running" || state === "stopped") && <button className="quiet-button" disabled={sending} onClick={() => showNetwork(item)}><Network size={14} />网络</button>}
                    <button className="quiet-button" aria-label={tr("实例设置")} title={tr("实例设置")} disabled={sending || !["running", "stopped", "service"].includes(state)} onClick={() => openSettings(item)}><Settings size={14} />{tr("设置")}</button>
                    {actions.includes("delete") && <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={sending} onClick={() => act("delete")}><Trash2 size={15} /></button>}
                    {op && !op.running && op.error && ["start", "stop", "restart"].includes(op.kind) && <button className="quiet-button" disabled={sending} onClick={() => act(op.kind)}>{tr("重试")}</button>}
                  </div>
                </div>
                {viewMode === "list" && canPreview(item) && <Preview item={item} visible={visible} onOpen={open} />}
                {networkId === item.id && (
                  <div className="hub-network-panel">
                    {networkError && <p className="hub-error" role="alert">{networkError}</p>}
                    {!network && !networkError && <p className="field-help">正在读取网络状态…</p>}
                    {network && (
                      <>
                        <div className="hub-network-grid">
                          <span>Public IP</span><strong>{network.public_ip || "—"}</strong>
                          <span>Guest IP</span><span>{network.guest_ip || "—"}</span>
                          <span>Exit</span><span>{[network.country, network.region, network.city].filter(Boolean).join(" · ") || "—"}</span>
                          <span>Status</span><span>{network.network_paused ? "已暂停" : network.network_open ? "已放行" : "未放行"}{network.network_error ? ` · ${network.network_error}` : ""}</span>
                          <span>Proxy</span><span>{network.proxy_name ? `${network.proxy_name} · ${network.proxy_port}` : "—"} {network.proxy_running ? "· 运行中" : ""}</span>
                          <span>{tr("实例流量")}</span><span>{network.guest_stats_available ? `↑ ${formatBytes(network.guest_upload_total)} · ↓ ${formatBytes(network.guest_download_total)}` : tr("当前环境控制器不支持实例流量统计")}</span>
                          <span>{tr("实例速率")}</span><span>↑ {formatBytes(networkRates.up)}/s · ↓ {formatBytes(networkRates.down)}/s</span>
                          <span>{tr("代理累计（共用）")}</span><span>↑ {formatBytes(network.upload_total)} · ↓ {formatBytes(network.download_total)}</span>
                          <span>DNS</span><span>{network.dns_url || "—"}{network.dns_fallback?.length ? ` · ${network.dns_fallback.join(", ")}` : ""}</span>
                          <span>Port forwards</span><span>{network.port_forwards?.length ? network.port_forwards.map(p => `${p.host_ip || "127.0.0.1"}:${p.host_port} → ${p.guest_ip || "guest"}:${p.guest_port}${p.proto ? `/${p.proto}` : ""}`).join("；") : "—"}</span>
                        </div>
                        {network.controller_error && <p className="hub-warning">{network.controller_error}</p>}
                        <div className="hub-dns-edit">
                          <label className="hub-field">DNS over HTTPS
                            <input value={dnsDraft} onChange={e => setDnsDraft(e.target.value)} placeholder="https://1.1.1.1/dns-query" />
                          </label>
                          <button className="quiet-button" type="button" disabled={dnsSaving || !dnsDraft.trim() || dnsDraft === network.dns_url} onClick={() => saveDNS(item)}>{dnsSaving ? <LoaderCircle size={14} className="spin" /> : null}{tr("保存 DNS（下次启动生效）")}</button>
                        </div>
                        {state === "stopped" && (
                          <div className="hub-port-editor">
                            <div className="hub-port-head"><strong>{tr("端口转发")}</strong><button className="quiet-button" type="button" onClick={() => setPortDraft(current => [...current, { host_ip: "127.0.0.1", host_port: "", guest_ip: "127.0.0.1", guest_port: "", proto: "tcp" }])}>{tr("添加端口")}</button></div>
                            {portDraft.length === 0 && <p className="field-help">{tr("没有端口转发。")}</p>}
                            {portDraft.map((forward, index) => (
                              <div className="hub-port-row" key={index}>
                                <input aria-label={tr("监听 IP")} value={forward.host_ip} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, host_ip: e.target.value } : row))} />
                                <span>:</span>
                                <input aria-label={tr("主机端口")} inputMode="numeric" value={forward.host_port} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, host_port: e.target.value.replace(/\D/g, "").slice(0, 5) } : row))} />
                                <span>→</span>
                                <input aria-label={tr("客机 IP")} value={forward.guest_ip} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, guest_ip: e.target.value } : row))} />
                                <span>:</span>
                                <input aria-label={tr("客机端口")} inputMode="numeric" value={forward.guest_port} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, guest_port: e.target.value.replace(/\D/g, "").slice(0, 5) } : row))} />
                                <select aria-label={tr("协议")} value={forward.proto} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, proto: e.target.value } : row))}><option value="tcp">TCP</option><option value="udp">UDP</option></select>
                                <button className="icon-button hub-delete" type="button" title={tr("删除此端口")} onClick={() => setPortDraft(current => current.filter((_, i) => i !== index))}><Trash2 size={14} /></button>
                              </div>
                            ))}
                            <div className="hub-form-actions">
                              <button className="quiet-button" type="button" disabled={portSaving || portDraft.some(row => !row.host_port || !row.guest_port)} onClick={() => savePortForwards(item)}>{portSaving ? <LoaderCircle size={14} className="spin" /> : null}{tr("保存端口转发（下次启动生效）")}</button>
                            </div>
                          </div>
                        )}
                        <div className="hub-form-actions">
                          <button className="quiet-button" type="button" onClick={() => showNetwork(item)}>{tr("关闭")}</button>
                          <button className="primary" type="button" disabled={networkChecking || state !== "running"} onClick={() => checkNetwork(item)}>{networkChecking ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}连通性测试</button>
                        </div>
                      </>
                    )}
                  </div>
                )}
                {appsPanelId === item.id && (
                  <AppsPanel item={item} apps={appsData} loading={appsLoading} error={appsError}
                    onLoad={() => loadApps(item)}
                    onOpenDesktop={target => showDesktop(item, target)} />
                )}
                {desktopView?.id === item.id && (
                  <DesktopPanel item={item} target={desktopView.target}
                    setTarget={target => setDesktopView(view => ({ ...view, target }))}
                    apps={appsData?.apps || []}
                    onClose={() => setDesktopView(null)} />
                )}
                {op && !op.running && op.error && <p className="hub-error" role="alert">{tr("操作失败：{0}", localizeBackendMessage(op.error, tr))}</p>}
                {editing && (
                  <form className="hub-item-form" onSubmit={submitForm}>
                    {editing.kind === "delete" && (
                      <>
                        <p className="field-help">{tr("将永久删除实例“{0}”的虚拟机磁盘、登录状态和配置，无法恢复。", item.name)}</p>
                        {!canDeleteInstance(item) && <p className="field-help">{tr("删除只支持已停止实例。请先回到实例列表停止它。")}</p>}
                      </>
                    )}
                    {editing.kind === "reinitialize" && (
                      <>
                        <p className="field-help">{tr("将保留实例编号、名称、创建位置和代理“{0}”，删除当前虚拟机、登录状态、配置和应用数据，然后按当前基础环境重新生成。实例会保持停止。", item.proxy_name || item.proxy || "—")}</p>
                        <p className="field-help">{tr("旧数据只在初始化期间作为恢复点；成功后会删除。外部存储目录不会被删除，但会从这个实例解除。")}</p>
                      </>
                    )}
                    {(editing.kind === "rename" || editing.kind === "clone") && (
                      <input aria-label={editing.kind === "clone" ? tr("副本名称") : tr("新名称")} maxLength={40} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
                    )}
                    {editing.kind === "clone" && <p className="field-help">{tr("复制需要原实例已停止。副本有新的机器标识，经所选代理联网。")}</p>}
                    {editing.kind === "set-proxy" && <p className="field-help">{tr("实例下次启动时经新代理联网，并重新检查网络。")}</p>}
                    {(editing.kind === "clone" || editing.kind === "set-proxy") && (
                      <ProxySelect proxies={proxies} value={editing.proxy} onChange={proxy => setForm({ ...editing, proxy })} label={tr("代理")} />
                    )}
                    <div className="hub-form-actions">
                      <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                      {editing.kind === "delete" || editing.kind === "reinitialize"
                        ? <button className="primary danger" type="submit" disabled={sending || (editing.kind === "delete" && !canDeleteInstance(item))} autoFocus>{tr(editing.kind === "delete" ? "确认删除" : "确认重新初始化")}</button>
                        : <button className="primary" type="submit" disabled={sending || (editing.kind !== "set-proxy" && !editing.value.trim()) || ((editing.kind === "clone" || editing.kind === "set-proxy") && !usableProxyIDs.has(editing.proxy))}>
                          {editing.kind === "clone" ? tr("开始复制") : tr("保存")}
                        </button>}
                    </div>
                  </form>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
