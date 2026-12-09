import React, { useEffect, useMemo, useRef, useState } from "react";
import { Check, Copy, FolderOpen, History, LoaderCircle, Play, RefreshCw, Search, Shield, Square, X } from "lucide-react";
import { activeInterfaceLanguage, languages, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { AuditLogModal, PermissionMatrixEditor, TrustBadge, isTrustActive, useAuthzCatalog } from "./authz.jsx";
import { usePageShown } from "./page-cache.mjs";
import { nativeBridge } from "./runtime-env.mjs";
import { BaseProgress, useBase } from "./base-setup";
import { StorageRootEditor } from "./storage-root.jsx";

const tabs = [
  ["general", "常规"],
  ["base", "基础环境"],
  ["mcp", "MCP 服务"],
  ["diagnostics", "诊断与日志"],
];
const validTabs = new Set(tabs.map(([id]) => id));
const displays = [
  ["", "每个实例随机"],
  ["1920x1080", "1920 × 1080"],
  ["2560x1440", "2560 × 1440"],
  ["1600x900", "1600 × 900"],
  ["1366x768", "1366 × 768"],
];
const mcpScopeLabels = {
  read: "只读",
  operate: "实例管理",
  desktop: "浏览器",
  guest: "终端",
  mail: "邮箱管理",
  vault: "密码保险箱",
  admin: "全部",
};
const doctorTitles = {
  version: "版本与平台",
  base: "基础环境",
  proxy: "代理核心",
  instances: "实例状态",
  memory: "主机内存",
  core: "代理核心程序",
  operations: "未完成的操作",
  mcp: "MCP 服务",
};

function formatLogTime(iso, lang) {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString(lang, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

// ---- General Tab ----

function GeneralTab({ hub, onLanguage, onHubChange }) {
  const tr = useTranslation();
  const settings = hub.settings || {};
  const limits = hub.limits || {};
  const minMem = limits.min_memory_gib ?? 1;
  const maxMem = limits.max_memory_gib ?? (hub.default_memory_gib || 8);
  const maxCPUs = limits.max_cpus ?? (hub.default_cpus || 4);
  const minDisk = limits.min_disk_gib ?? 16;
  const maxDisk = limits.max_disk_gib ?? 512;

  const [langBusy, setLangBusy] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [copiedKey, setCopiedKey] = useState("");
  const [editingStorage, setEditingStorage] = useState(false);

  const [memAuto, setMemAuto] = useState(!(settings.default_memory_gib > 0));
  const [memValue, setMemValue] = useState(String(settings.default_memory_gib > 0 ? settings.default_memory_gib : (hub.default_memory_gib ?? 4)));
  const [cpuAuto, setCpuAuto] = useState(!(settings.default_cpus > 0));
  const [cpuValue, setCpuValue] = useState(String(settings.default_cpus > 0 ? settings.default_cpus : (hub.default_cpus ?? 2)));
  const [diskAuto, setDiskAuto] = useState(!(settings.default_disk_gib > 0));
  const [diskValue, setDiskValue] = useState(String(settings.default_disk_gib > 0 ? settings.default_disk_gib : (hub.default_disk_gib ?? 24)));
  const [proxyAutoStart, setProxyAutoStart] = useState(settings.proxy_auto_start !== false);

  useEffect(() => {
    const s = hub.settings || {};
    setMemAuto(!(s.default_memory_gib > 0));
    setMemValue(String(s.default_memory_gib > 0 ? s.default_memory_gib : (hub.default_memory_gib ?? 4)));
    setCpuAuto(!(s.default_cpus > 0));
    setCpuValue(String(s.default_cpus > 0 ? s.default_cpus : (hub.default_cpus ?? 2)));
    setDiskAuto(!(s.default_disk_gib > 0));
    setDiskValue(String(s.default_disk_gib > 0 ? s.default_disk_gib : (hub.default_disk_gib ?? 24)));
    setProxyAutoStart(s.proxy_auto_start !== false);
  }, [hub]);

  const chooseLanguage = async language => {
    setLangBusy(true);
    setError("");
    setNotice("");
    try {
      await onLanguage(await hubApi("/hub/language", { language }));
    } catch (e) {
      setError(e.message);
    } finally {
      setLangBusy(false);
    }
  };

  const patchSettings = async (patch, successText = "") => {
    setSaving(true);
    setError("");
    setNotice("");
    try {
      const updated = await hubApi("/hub/settings", patch, "PUT");
      onHubChange?.(updated);
      if (successText) setNotice(successText);
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };

  const saveDefaults = event => {
    event.preventDefault();
    patchSettings({
      default_memory_gib: memAuto ? 0 : Number(memValue) || 0,
      default_cpus: cpuAuto ? 0 : Number(cpuValue) || 0,
      default_disk_gib: diskAuto ? 0 : Number(diskValue) || 0,
      proxy_auto_start: proxyAutoStart,
    }, tr("已保存默认配置。"));
  };

  const resetAuto = () => {
    setMemAuto(true);
    setCpuAuto(true);
    setDiskAuto(true);
    setProxyAutoStart(true);
    patchSettings({
      default_memory_gib: 0,
      default_cpus: 0,
      default_disk_gib: 0,
      proxy_auto_start: true,
    }, tr("已恢复默认配置。"));
  };

  const copyPath = async (key, text) => {
    if (!text) return;
    setError("");
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey(""), 1500);
    } catch {
      setError(tr("复制失败，请手动选中复制"));
    }
  };

  const openDir = async target => {
    setError("");
    try {
      const native = nativeBridge();
      if (native?.postMessage) {
        const reply = await hubApi("/hub/open-dir", { target, resolve_only: true });
        try {
          await native.postMessage({ action: "openDirectory", path: reply.path });
          return;
        } catch (nativeErr) {
          // Non-Windows shells without an openDirectory handler fall back to the backend opener.
          if (!String(nativeErr?.message || "").includes("未知")) throw nativeErr;
        }
      }
      await hubApi("/hub/open-dir", { target });
    } catch (e) {
      setError(e.message);
    }
  };

  const dirs = [
    { key: "root", label: tr("数据目录"), path: hub.root },
    { key: "instances", label: tr("实例目录"), path: hub.global_config?.instances_root || hub.root },
    { key: "base", label: tr("基础环境"), path: hub.global_config?.base_profile || "" },
    { key: "proxy", label: tr("代理目录"), path: hub.global_config?.proxy_profile || "" },
  ];

  return (
    <div className="sys-tabs-panel">
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      <section className="sys-card">
        <h2>{tr("外观与语言")}</h2>
        <div className="sys-grid">
          <label className="sys-field">
            <span>{tr("界面语言")}</span>
            <select aria-label={tr("界面语言")} value={hub.language} disabled={langBusy} onChange={e => chooseLanguage(e.target.value)}>
              <option value="system">{tr("跟随系统")}</option>
              {languages.map(l => <option key={l.id} value={l.id}>{l.name}</option>)}
            </select>
          </label>
          <label className="sys-field">
            <span>{tr("主题模式")}</span>
            <select
              aria-label={tr("主题模式")}
              value={settings.theme || "system"}
              disabled={saving}
              onChange={e => patchSettings({ theme: e.target.value })}
            >
              <option value="system">{tr("跟随系统")}</option>
              <option value="light">{tr("浅色")}</option>
              <option value="dark">{tr("深色")}</option>
            </select>
          </label>
        </div>
      </section>

      <form className="sys-card" onSubmit={saveDefaults}>
        <div className="hub-section-heading">
          <h2>{tr("默认资源与启动")}</h2>
          <div className="hub-actions">
            <button className="quiet-button" type="button" disabled={saving} onClick={resetAuto}>{tr("恢复自动")}</button>
            <button className="primary" type="submit" disabled={saving}>{tr("保存")}</button>
          </div>
        </div>
        <div className="sys-grid">
          <div className="sys-field">
            <span>{tr("默认内存 (GiB)")}</span>
            <div className="sys-field-row">
              <label className="sys-toggle">
                <input type="checkbox" checked={memAuto} disabled={saving} onChange={e => setMemAuto(e.target.checked)} />
                {tr("自动")}
              </label>
              <input
                type="number"
                aria-label={tr("默认内存 (GiB)")}
                min={minMem}
                max={maxMem}
                disabled={saving || memAuto}
                value={memValue}
                onChange={e => setMemValue(e.target.value)}
              />
            </div>
          </div>
          <div className="sys-field">
            <span>{tr("默认 CPU 核心")}</span>
            <div className="sys-field-row">
              <label className="sys-toggle">
                <input type="checkbox" checked={cpuAuto} disabled={saving} onChange={e => setCpuAuto(e.target.checked)} />
                {tr("自动")}
              </label>
              <input
                type="number"
                aria-label={tr("默认 CPU 核心")}
                min={1}
                max={maxCPUs}
                disabled={saving || cpuAuto}
                value={cpuValue}
                onChange={e => setCpuValue(e.target.value)}
              />
            </div>
          </div>
          <div className="sys-field">
            <span>{tr("默认磁盘 (GiB)")}</span>
            <div className="sys-field-row">
              <label className="sys-toggle">
                <input type="checkbox" checked={diskAuto} disabled={saving} onChange={e => setDiskAuto(e.target.checked)} />
                {tr("自动")}
              </label>
              <input
                type="number"
                aria-label={tr("默认磁盘 (GiB)")}
                min={minDisk}
                max={maxDisk}
                disabled={saving || diskAuto}
                value={diskValue}
                onChange={e => setDiskValue(e.target.value)}
              />
            </div>
          </div>
        </div>
        <label className="sys-toggle">
          <input type="checkbox" checked={proxyAutoStart} disabled={saving} onChange={e => setProxyAutoStart(e.target.checked)} />
          {tr("随管理中心自动启动代理核心")}
        </label>
      </form>

      <section className="sys-card">
        <h2>{tr("存储目录")}</h2>
        <div className="sys-path-list">
          {dirs.map(d => (
            <div className="sys-path-row" key={d.key}>
              <strong>{d.label}</strong>
              <code title={d.path}>{d.path || "—"}</code>
              <div className="hub-actions">
                {d.key === "root" && (
                  <button className="quiet-button" type="button" onClick={() => setEditingStorage(v => !v)}>
                    {editingStorage ? tr("收起") : tr("更改位置")}
                  </button>
                )}
                <button className="quiet-button" type="button" disabled={!d.path} onClick={() => copyPath(d.key, d.path)}>
                  {copiedKey === d.key ? <Check size={14} /> : <Copy size={14} />}
                  {copiedKey === d.key ? tr("已复制") : tr("复制")}
                </button>
                <button className="quiet-button" type="button" disabled={!d.path} onClick={() => openDir(d.key)}>
                  <FolderOpen size={14} />{tr("打开")}
                </button>
              </div>
            </div>
          ))}
        </div>
        {editingStorage && (
          <StorageRootEditor
            currentRoot={hub.root}
            allowMove={true}
            tr={tr}
            onStatus={setNotice}
            onError={setError}
            onCancel={() => setEditingStorage(false)}
          />
        )}
      </section>

      <section className="sys-card">
        <h2>{tr("关于")}</h2>
        <dl className="hub-facts">
          <dt>{tr("版本")}</dt><dd>{hub.version}</dd>
          <dt>{tr("系统")}</dt><dd>{hub.platform}</dd>
          <dt>{tr("当前生效默认")}</dt><dd>{`${hub.default_memory_gib ?? "—"} GiB · ${hub.default_cpus ?? "—"} CPU · ${hub.default_disk_gib ?? "—"} GiB`}</dd>
        </dl>
        <details className="hub-config-json">
          <summary>{tr("查看原始配置 JSON")}</summary>
          <pre>{JSON.stringify(hub.global_config || {}, null, 2)}</pre>
        </details>
      </section>
    </div>
  );
}

// ---- Base Tab ----

function BaseTab() {
  const tr = useTranslation();
  const { base, load } = useBase();
  const [proxies, setProxies] = useState([]), [proxy, setProxy] = useState("");
  const [proxyError, setProxyError] = useState(""), [proxyLoading, setProxyLoading] = useState(true);
  const [display, setDisplay] = useState(""), [webgl, setWebgl] = useState("native"), [canvas, setCanvas] = useState("native");
  const [optBusy, setOptBusy] = useState(false), [optError, setOptError] = useState(""), [optNotice, setOptNotice] = useState("");
  const optsLoaded = useRef(false);

  const loadProxies = async () => {
    setProxyError("");
    setProxyLoading(true);
    try {
      const st = await hubApi("/proxies");
      const usable = (st.proxies || []).filter(p => !p.problem);
      setProxies(usable);
      setProxy(current => usable.some(p => p.id === current) ? current : usable[0]?.id || "");
    } catch (e) {
      setProxyError(e.message);
    } finally {
      setProxyLoading(false);
    }
  };
  useEffect(() => { loadProxies(); }, []);
  useEffect(() => { if (base?.proxy) setProxy(current => current || base.proxy); }, [base?.proxy]);
  useEffect(() => {
    if (!base || optsLoaded.current) return;
    optsLoaded.current = true;
    const o = base.options || {};
    if (o.display_width && o.display_height) setDisplay(`${o.display_width}x${o.display_height}`);
    if (o.webgl) setWebgl(o.webgl);
    if (o.canvas) setCanvas(o.canvas);
  }, [base]);

  const saveOptions = async event => {
    event.preventDefault();
    setOptBusy(true);
    setOptError("");
    setOptNotice("");
    try {
      const [w, h] = display ? display.split("x").map(Number) : [0, 0];
      await hubApi("/base", {
        action: "options",
        options: { display_width: w, display_height: h, browser_width: w, browser_height: h, webgl, canvas },
      });
      await load();
      setOptNotice(tr("已保存默认设备选项。"));
    } catch (e) {
      setOptError(e.message);
    } finally {
      setOptBusy(false);
    }
  };

  return (
    <div className="sys-tabs-panel">
      <section className="sys-card">
        <div className="hub-section-heading">
          <div>
            <h2>{tr("基础环境")}</h2>
            <p className="field-help">{tr("重新构建只影响之后新建或重建磁盘的实例，已有实例保持原样。")}</p>
          </div>
          <label className="sys-field">
            <span>{tr("构建使用的代理")}</span>
            <select value={proxy} disabled={base?.building || proxyLoading} onChange={e => setProxy(e.target.value)}>
              {proxyLoading && <option value="">{tr("正在读取代理…")}</option>}
              {!proxyLoading && proxies.length === 0 && <option value="">{proxyError ? tr("无法读取代理") : tr("还没有可用的代理")}</option>}
              {proxies.map(p => <option key={p.id} value={p.id}>{tr("{0} · 端口 {1}", p.name, p.port)}</option>)}
            </select>
          </label>
        </div>
        {proxyError && (
          <div className="hub-callout">
            <span className="hub-error" role="alert">{tr("无法读取可用代理：{0}", proxyError)}</span>
            <button className="quiet-button" type="button" onClick={loadProxies}>{tr("重试")}</button>
          </div>
        )}
        <BaseProgress base={base} load={load} proxy={proxy} compact />
      </section>

      <form className="sys-card" onSubmit={saveOptions}>
        <div className="hub-section-heading">
          <h2>{tr("默认设备选项")}</h2>
          <button className="primary" type="submit" disabled={optBusy || base?.building}>{tr("保存")}</button>
        </div>
        <div className="sys-grid">
          <label className="sys-field">
            <span>{tr("虚拟显示分辨率")}</span>
            <select value={display} disabled={optBusy} onChange={e => setDisplay(e.target.value)}>
              {displays.map(([v, label]) => <option key={v} value={v}>{tr(label)}</option>)}
            </select>
          </label>
          <label className="sys-field">
            <span>{tr("WebGL")}</span>
            <select value={webgl} disabled={optBusy} onChange={e => setWebgl(e.target.value)}>
              <option value="native">{tr("正常提供")}</option>
              <option value="disabled">{tr("禁用")}</option>
            </select>
          </label>
          <label className="sys-field">
            <span>{tr("Canvas 读取")}</span>
            <select value={canvas} disabled={optBusy} onChange={e => setCanvas(e.target.value)}>
              <option value="native">{tr("正常提供")}</option>
              <option value="blocked">{tr("阻止")}</option>
            </select>
          </label>
        </div>
        {optNotice && <p className="hub-notice" role="status">{optNotice}</p>}
        {optError && <p className="hub-error" role="alert">{localizeBackendMessage(optError, tr)}</p>}
      </form>
    </div>
  );
}

// ---- MCP Tab ----

function MCPTab({ hub, onHubChange, active = true }) {
  const tr = useTranslation();
  const [mcp, setMcp] = useState(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [copied, setCopied] = useState("");
  const [clients, setClients] = useState([]);
  const [clientName, setClientName] = useState("");
  const [issuePreset, setIssuePreset] = useState("browser_auto");
  const [issueTrust, setIssueTrust] = useState("none");
  const [editingClient, setEditingClient] = useState(null);
  const [editPolicies, setEditPolicies] = useState({});
  const [editTrust, setEditTrust] = useState({ mode: "none" });
  const [auditTarget, setAuditTarget] = useState(null);
  const [issued, setIssued] = useState(null);
  const [showConfig, setShowConfig] = useState(false);
  const { catalog } = useAuthzCatalog();

  const runningPort = useMemo(() => {
    try { return mcp?.url ? new URL(mcp.url).port : ""; }
    catch { return ""; }
  }, [mcp?.url]);
  const [mcpPort, setMcpPort] = useState(String(hub?.settings?.mcp_port || 3001));
  const [mcpAutoStart, setMcpAutoStart] = useState(Boolean(hub?.settings?.mcp_auto_start));

  useEffect(() => {
    if (hub?.settings) {
      const nextPort = mcp?.running && !hub.settings.mcp_port_custom && runningPort
        ? runningPort
        : String(hub.settings.mcp_port || 3001);
      setMcpPort(nextPort);
      setMcpAutoStart(Boolean(hub.settings.mcp_auto_start));
    }
  }, [hub?.settings, mcp?.running, runningPort]);

  const config = issued ? JSON.stringify(issued.config, null, 2) : "";
  const loadClients = async () => setClients((await hubApi("/mcp/clients")).clients || []);
  useEffect(() => {
    if (active) loadClients().catch(e => setError(e.message));
    else { setIssued(null); setShowConfig(false); }
  }, [active]);
  useEffect(() => {
    if (!active) return undefined;
    let alive = true;
    const pull = () => hubApi("/mcp")
      .then(value => { if (alive) setMcp(value); })
      .catch(e => { if (alive) setError(e.message); });
    pull();
    const timer = setInterval(pull, 5000);
    return () => { alive = false; clearInterval(timer); };
  }, [active]);

  const act = async action => {
    setBusy(action);
    setError("");
    setNotice("");
    try {
      setMcp(await hubApi("/mcp", { action }));
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };
  const copy = async (kind, value) => {
    setError("");
    try {
      await navigator.clipboard.writeText(value);
      setCopied(kind);
      setTimeout(() => setCopied(""), 1500);
    } catch {
      setError(tr("复制失败，请手动选中复制"));
    }
  };
  const saveMCPConfig = async event => {
    event.preventDefault();
    setBusy("save-mcp");
    setError("");
    setNotice("");
    try {
      const updated = await hubApi("/hub/settings", {
        mcp_port: Number(mcpPort) || 0,
        mcp_auto_start: mcpAutoStart,
      }, "PUT");
      onHubChange?.(updated);
      setMcp(await hubApi("/mcp"));
      setNotice(tr("已保存 MCP 服务设置。"));
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };
  const clientAction = async (action, id = "") => {
    setBusy(action);
    setError("");
    setNotice("");
    try {
      let body = { action, id };
      if (action === "issue") {
        const preset = (catalog?.presets || []).find(p => p.id === issuePreset);
        body = {
          action: "issue",
          name: clientName,
          permissions: preset?.policies || {},
          trust: { mode: issueTrust },
        };
      }
      const reply = await hubApi("/mcp/clients", body);
      if (action === "issue") {
        setClientName("");
        setIssued(reply);
        setShowConfig(false);
      } else if (issued?.client?.id === id) {
        setIssued(null);
        setShowConfig(false);
      }
      await loadClients();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  const openClientPermissions = client => {
    setError("");
    setEditingClient(client);
    setEditPolicies({ ...(client.permissions || {}) });
    setEditTrust(client.trust || { mode: "none" });
  };

  const saveClientPermissions = async () => {
    if (!editingClient) return;
    setBusy("update");
    setError("");
    try {
      await hubApi("/mcp/clients", {
        action: "update",
        id: editingClient.id,
        permissions: editPolicies,
        trust: editTrust,
      });
      setEditingClient(null);
      await loadClients();
      setNotice(tr("已保存 MCP 客户端权限。"));
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="sys-tabs-panel">
      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      <section className="sys-card">
        {!mcp && !error ? (
          <p role="status"><LoaderCircle size={16} className="spin" /> {tr("正在读取…")}</p>
        ) : mcp && (
          <>
            <div className="hub-item-main">
              <span className={`hub-dot ${mcp.running ? "running" : ""}`} aria-hidden="true" />
              <div className="hub-item-info">
                <div className="proxy-core-headline">
                  <strong>{tr("MCP 服务")}</strong>
                  <span className={`hub-badge ${mcp.running ? "passed" : "unknown"}`}>{mcp.running ? tr("运行中") : tr("已停止")}</span>
                  <span className="proxy-core-counts">Streamable HTTP</span>
                  <code>{mcp.url}</code>
                </div>
              </div>
              <div className="hub-actions">
                <button className="quiet-button" type="button" onClick={() => copy("url", mcp.url)}>
                  <Copy size={14} />{copied === "url" ? tr("已复制") : `${tr("复制")} URL`}
                </button>
                {mcp.running ? (
                  <button className="quiet-button" type="button" disabled={Boolean(busy)} onClick={() => act("stop")}>
                    {busy === "stop" ? <LoaderCircle size={14} className="spin" /> : <Square size={14} />}{tr("停止")}
                  </button>
                ) : (
                  <button className="primary" type="button" disabled={Boolean(busy)} onClick={() => act("start")}>
                    {busy === "start" ? <LoaderCircle size={14} className="spin" /> : <Play size={14} />}{tr("启动")}
                  </button>
                )}
              </div>
            </div>
            <form className="sys-mcp-config" onSubmit={saveMCPConfig}>
              <label className="sys-mcp-port">
                <span>{tr("监听端口")}</span>
                <input
                  type="number"
                  aria-label={tr("监听端口")}
                  min={1024}
                  max={65535}
                  disabled={Boolean(busy)}
                  value={mcpPort}
                  onChange={e => setMcpPort(e.target.value)}
                />
              </label>
              <label className="sys-toggle">
                <input type="checkbox" checked={mcpAutoStart} disabled={Boolean(busy)} onChange={e => setMcpAutoStart(e.target.checked)} />
                {tr("随管理中心自动启动")}
              </label>
              <button className="quiet-button" type="submit" disabled={Boolean(busy)}>{tr("保存")}</button>
              {mcp.running && hub?.settings?.mcp_port_custom && !mcp.url?.includes(`:${mcp.configured_port}/`) && (
                <span className="field-help">{tr("新端口将在重启 MCP 服务后生效。")}</span>
              )}
            </form>
          </>
        )}
      </section>

      {mcp && (
        <section className="sys-card">
          <div className="hub-section-heading">
            <h2>{tr("客户端授权")}</h2>
            <button type="button" className="quiet-button" onClick={() => setAuditTarget({ principalType: "mcp", principalID: "", title: tr("MCP 权限审计日志") })}>
              <History size={14} aria-hidden="true" />{tr("审计记录")}
            </button>
          </div>
          <form className="hub-source-form" onSubmit={e => { e.preventDefault(); if (mcp.running && mcp.secured && clientName.trim() && !busy) void clientAction("issue"); }}>
            <div className="hub-row-form">
              <input
                aria-label={tr("客户端名称")}
                placeholder={tr("客户端名称")}
                value={clientName}
                maxLength={60}
                onChange={e => setClientName(e.target.value)}
              />
              <select aria-label={tr("预设模板")} value={issuePreset} disabled={Boolean(busy)} onChange={e => setIssuePreset(e.target.value)}>
                {(catalog?.presets || [
                  { id: "browser_auto", title: "浏览器自动化" },
                  { id: "readonly", title: "只读观察" },
                  { id: "operator", title: "常规操作员" },
                  { id: "ask_all", title: "全部按需询问" },
                ]).map(p => <option key={p.id} value={p.id}>{tr(p.title)}</option>)}
              </select>
              <select aria-label={tr("信任模式")} value={issueTrust} disabled={Boolean(busy)} onChange={e => setIssueTrust(e.target.value)}>
                <option value="none">{tr("不信任")}</option>
                <option value="24h">{tr("信任 24 小时")}</option>
                <option value="always">{tr("永久信任")}</option>
              </select>
              <button type="submit" className="primary" disabled={!mcp.running || !mcp.secured || !clientName.trim() || Boolean(busy)}>{tr("授权")}</button>
              {mcp.running && !mcp.secured && <span className="hub-warning">{tr("需要重启")}</span>}
            </div>
          </form>
          {issued && (
            <div className="hub-config-json">
              <div className="hub-section-heading">
                <strong>MCP JSON · {issued.client.name}</strong>
                <div className="hub-actions">
                  <button className="text-button" type="button" onClick={() => setShowConfig(!showConfig)}>{tr(showConfig ? "隐藏" : "显示")}</button>
                  <button className="text-button" type="button" onClick={() => copy("config", config)}>
                    <Copy size={14} />{copied === "config" ? tr("已复制") : tr("复制")}
                  </button>
                </div>
              </div>
              {showConfig && <pre>{config}</pre>}
            </div>
          )}
          {clients.length > 0 && (
            <ul className="hub-list">
              {clients.map(client => {
                const pols = Object.values(client.permissions || {});
                const allowCount = pols.filter(v => v === "allow").length;
                const askCount = pols.filter(v => v === "ask").length;
                const denyCount = pols.filter(v => v === "deny").length;
                const trusted = isTrustActive(client.trust);
                return (
                  <li className="hub-item proxy-item-compact" key={client.id}>
                    <div className="hub-item-main">
                      <div className="hub-item-info">
                        <div className="proxy-core-headline">
                          <strong>{client.name}</strong>
                          <TrustBadge trust={client.trust} />
                        </div>
                        <span className="hub-meta">
                          {trusted
                            ? tr("自动放行所有 MCP 工具")
                            : pols.length > 0
                              ? tr("允许 {0} · 询问 {1} · 拒绝 {2}", allowCount, askCount, denyCount)
                              : (client.scopes || []).map(scope => tr(mcpScopeLabels[scope] || scope)).join(" / ")}
                        </span>
                      </div>
                      <div className="hub-actions">
                        <button className="quiet-button" type="button" disabled={Boolean(busy)} onClick={() => openClientPermissions(client)}>
                          <Shield size={14} aria-hidden="true" />{tr("权限管理")}
                        </button>
                        <button className="quiet-button" type="button" disabled={Boolean(busy)} onClick={() => setAuditTarget({ principalType: "mcp", principalID: client.id, title: tr("“{0}”审计记录", client.name) })}>
                          <History size={14} aria-hidden="true" />
                        </button>
                        <button className="quiet-button danger" type="button" disabled={Boolean(busy)} onClick={() => clientAction("revoke", client.id)}>{tr("撤销")}</button>
                      </div>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      )}
      {editingClient && (
        <div className="app-modal-backdrop" onMouseDown={e => { if (busy !== "update" && e.target === e.currentTarget) setEditingClient(null); }}>
          <section className="app-modal wide" role="dialog" aria-modal="true" aria-label={tr("“{0}”权限管理", editingClient.name)}>
            <header className="app-modal-header">
              <h2>{tr("“{0}”权限管理", editingClient.name)}</h2>
              <button type="button" className="icon-button" disabled={busy === "update"} aria-label={tr("关闭")} onClick={() => setEditingClient(null)}>
                <X size={18} />
              </button>
            </header>
            <div className="app-modal-body">
              <PermissionMatrixEditor
                catalog={catalog}
                policies={editPolicies}
                onChangePolicies={setEditPolicies}
                trust={editTrust}
                onChangeTrust={setEditTrust}
                busy={busy === "update"}
              />
            </div>
            <footer className="app-modal-footer app-modal-footer-split">
              <span className="field-help">{tr("修改后立即生效，无需重新签发凭证。")}</span>
              <div className="hub-actions">
                <button type="button" className="quiet-button" disabled={busy === "update"} onClick={() => setEditingClient(null)}>{tr("取消")}</button>
                <button type="button" className="primary" disabled={busy === "update"} onClick={saveClientPermissions}>{tr("保存权限")}</button>
              </div>
            </footer>
          </section>
        </div>
      )}
      {auditTarget && (
        <AuditLogModal
          principalType={auditTarget.principalType}
          principalID={auditTarget.principalID}
          title={auditTarget.title}
          onClose={() => setAuditTarget(null)}
        />
      )}
    </div>
  );
}

// ---- Diagnostics & Logs Tab ----

function DiagnosticsTab({ hub, active = true }) {
  const tr = useTranslation();
  const lang = activeInterfaceLanguage();
  const [checks, setChecks] = useState(null);
  const [doctorBusy, setDoctorBusy] = useState(false);
  const [doctorError, setDoctorError] = useState("");
  const [copiedReport, setCopiedReport] = useState(false);

  const [events, setEvents] = useState([]);
  const [level, setLevel] = useState("");
  const [sourceFilter, setSourceFilter] = useState("");
  const [query, setQuery] = useState("");
  const [retention, setRetention] = useState(0);
  const [loading, setLoading] = useState(true);
  const [logError, setLogError] = useState("");

  const runDoctor = async () => {
    setDoctorBusy(true);
    setDoctorError("");
    try {
      const report = await hubApi("/doctor");
      setChecks(report.checks || []);
    } catch (e) {
      setDoctorError(e.message);
    } finally {
      setDoctorBusy(false);
    }
  };

  const loadLogs = async (nextLevel = level, quiet = false) => {
    if (!quiet) {
      setLoading(true);
      setLogError("");
    }
    try {
      const data = await hubApi(nextLevel ? `/logs?level=${nextLevel}` : "/logs");
      setEvents(data.events || []);
      setRetention(data.retention_days || 0);
      if (quiet) setLogError("");
    } catch (e) {
      setLogError(e.message);
    } finally {
      if (!quiet) setLoading(false);
    }
  };
  useEffect(() => { loadLogs(""); }, []);
  usePageShown(active, () => { loadLogs(level, true); });

  const sources = useMemo(
    () => [...new Set(events.map(e => e.source).filter(Boolean))].sort(),
    [events],
  );
  const visibleEvents = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return events.filter(e => {
      if (sourceFilter && e.source !== sourceFilter) return false;
      if (!needle) return true;
      return `${e.source || ""} ${e.message || ""}`.toLowerCase().includes(needle);
    });
  }, [events, sourceFilter, query]);

  const copyReport = async () => {
    setDoctorError("");
    const lines = [
      `Cage ${hub.version} (${hub.platform})`,
      `Root: ${hub.root}`,
    ];
    if (checks?.length) {
      lines.push("", "Doctor:");
      for (const c of checks) lines.push(`- [${c.state}] ${tr(doctorTitles[c.id] || c.id)}: ${c.detail}`);
    }
    const warnOrError = events.filter(e => e.level === "warn" || e.level === "error").slice(-20);
    if (warnOrError.length) {
      lines.push("", "Recent warnings/errors:");
      for (const e of warnOrError) lines.push(`- ${e.time} [${e.level}] ${e.source}: ${e.message}`);
    }
    try {
      await navigator.clipboard.writeText(lines.join("\n"));
      setCopiedReport(true);
      setTimeout(() => setCopiedReport(false), 1500);
    } catch {
      setDoctorError(tr("复制失败，请手动选中复制"));
    }
  };

  return (
    <div className="sys-tabs-panel">
      <section className="sys-card">
        <div className="hub-section-heading">
          <div>
            <h2>{tr("自检")}</h2>
            <p className="field-help">{tr("自检只读取状态，不改动任何东西。")}</p>
          </div>
          <div className="hub-actions">
            <button className="quiet-button" type="button" onClick={copyReport}>
              {copiedReport ? <Check size={14} /> : <Copy size={14} />}
              {copiedReport ? tr("已复制") : tr("复制诊断报告")}
            </button>
            <button className="quiet-button" type="button" disabled={doctorBusy} onClick={runDoctor}>
              {doctorBusy ? <LoaderCircle size={14} className="spin" /> : <Play size={14} />}{tr("运行自检")}
            </button>
          </div>
        </div>
        {doctorError && <p className="hub-error" role="alert">{localizeBackendMessage(doctorError, tr)}</p>}
        {checks && checks.length === 0 && <p className="field-help">{tr("暂无日志")}</p>}
        {checks && checks.length > 0 && (
          <dl className="hub-facts">
            {checks.map(check => (
              <React.Fragment key={check.id}>
                <dt>
                  <span className={`hub-badge ${check.state === "ok" ? "passed" : check.state === "fail" ? "failed" : check.state === "warn" ? "unknown" : ""}`}>{check.state}</span>
                  {tr(doctorTitles[check.id] || check.id)}
                </dt>
                <dd>{check.detail}</dd>
              </React.Fragment>
            ))}
          </dl>
        )}
      </section>

      <section className="sys-card">
        <div className="hub-section-heading">
          <div>
            <h2>{tr("诊断日志")}</h2>
            <p className="field-help">{tr("管理中心最近的诊断记录，写入前已脱敏；保留 {0} 天。", retention || 14)}</p>
          </div>
          <button className="quiet-button" type="button" onClick={() => loadLogs()}>
            <RefreshCw size={14} />{tr("刷新")}
          </button>
        </div>
        <div className="proxy-toolbar">
          <label className="proxy-search-box">
            <Search size={14} aria-hidden="true" />
            <input
              aria-label={tr("搜索日志")}
              placeholder={tr("搜索来源或日志内容")}
              value={query}
              onChange={e => setQuery(e.target.value)}
            />
            {query && (
              <button type="button" className="icon-button proxy-search-clear" aria-label={tr("清空筛选")} onClick={() => setQuery("")}>
                <X size={13} />
              </button>
            )}
          </label>
          <select aria-label={tr("筛选来源")} value={sourceFilter} onChange={e => setSourceFilter(e.target.value)}>
            <option value="">{tr("全部来源")}</option>
            {sources.map(src => <option key={src} value={src}>{src}</option>)}
          </select>
          <select aria-label={tr("诊断日志")} value={level} onChange={e => { setLevel(e.target.value); loadLogs(e.target.value); }}>
            <option value="">{tr("全部")}</option>
            <option value="warn">{tr("警告及以上")}</option>
            <option value="error">{tr("仅错误")}</option>
          </select>
        </div>
        {loading && <p role="status"><LoaderCircle size={16} className="spin" /> {tr("正在读取…")}</p>}
        {logError && <p className="hub-error" role="alert">{localizeBackendMessage(logError, tr)}</p>}
        {!loading && !logError && visibleEvents.length === 0 && <p className="field-help">{tr("暂无日志")}</p>}
        {visibleEvents.length > 0 && (
          <ul className="sys-log-list">
            {visibleEvents.map((event, index) => (
              <li key={`${event.time}-${index}`}>
                <span className={`hub-badge ${event.level === "error" ? "failed" : event.level === "warn" ? "unknown" : "passed"}`}>{event.level}</span>
                <time title={event.time}>{formatLogTime(event.time, lang)}</time>
                <strong>{event.source}</strong>
                <span className="sys-log-msg">{event.message}</span>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}

// ---- SystemPage ----

export function SystemPage({ hub, onLanguage, onHubChange, initialTab = "general", active = true }) {
  const tr = useTranslation();
  const [tab, setTab] = useState(validTabs.has(initialTab) ? initialTab : "general");
  useEffect(() => {
    if (validTabs.has(initialTab)) setTab(initialTab);
  }, [initialTab]);
  const switchTab = id => {
    setTab(id);
    history.pushState(null, "", `#system/${id}`);
  };
  return (
    <div className="hub-panel">
      <div role="tablist" aria-label={tr("系统设置")} className="proxy-tabs hub-tabs">
        {tabs.map(([id, label]) => (
          <button key={id} role="tab" aria-selected={tab === id} onClick={() => switchTab(id)}>{tr(label)}</button>
        ))}
      </div>
      {tab === "general" && <GeneralTab hub={hub} onLanguage={onLanguage} onHubChange={onHubChange} />}
      {tab === "base" && <BaseTab />}
      {tab === "mcp" && <MCPTab hub={hub} onHubChange={onHubChange} active={active && tab === "mcp"} />}
      {tab === "diagnostics" && <DiagnosticsTab hub={hub} active={active && tab === "diagnostics"} />}
    </div>
  );
}
