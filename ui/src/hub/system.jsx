import React, { useEffect, useState } from "react";
import { Copy, LoaderCircle, Play, Square } from "lucide-react";
import { languages, useTranslation } from "../interface-language.mjs";
import { hubApi } from "./api.mjs";
import { usePageShown } from "./page-cache.mjs";
import { BaseProgress, useBase } from "./base-setup";

// BaseSection is the base environment every instance is copied from: its
// state, and a rebuild that new instances use (existing ones keep theirs).
function BaseSection() {
  const tr = useTranslation();
  const { base, load } = useBase();
  const [proxies, setProxies] = useState([]), [proxy, setProxy] = useState("");
  const [proxyError, setProxyError] = useState(""), [proxyLoading, setProxyLoading] = useState(true);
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
  return (
    <section className="hub-section">
      <h2>{tr("基础环境")}</h2>
      <p className="field-help">{tr("所有实例都从基础环境复制系统和开发工具。重新构建只影响之后新建或重建磁盘的实例，已有实例保持原样。")}</p>
      <label className="hub-field">{tr("构建基础环境使用的代理")}
        <select value={proxy} disabled={base?.building || proxyLoading} onChange={e => setProxy(e.target.value)}>
          {proxyLoading && <option value="">{tr("正在读取代理…")}</option>}
          {!proxyLoading && proxies.length === 0 && <option value="">{proxyError ? tr("无法读取代理") : tr("还没有可用的代理")}</option>}
          {proxies.map(p => <option key={p.id} value={p.id}>{tr("{0} · 端口 {1}", p.name, p.port)}</option>)}
        </select>
      </label>
      {proxyError && (
        <div className="hub-callout">
          <span className="hub-error" role="alert">{tr("无法读取可用代理：{0}", proxyError)}</span>
          <button className="quiet-button" onClick={loadProxies}>{tr("重试")}</button>
        </div>
      )}
      <BaseProgress base={base} load={load} proxy={proxy} />
    </section>
  );
}

function MCPSection({ active = true }) {
  const tr = useTranslation();
  const [mcp, setMcp] = useState(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [copied, setCopied] = useState("");
  const config = mcp ? JSON.stringify(mcp.config, null, 2) : "";
  useEffect(() => {
    // A hidden page does not poll; coming back to it reads the state at once.
    if (!active) return undefined;
    let alive = true;
    const pull = () => hubApi("/mcp")
      .then(value => { if (alive) { setMcp(value); setError(""); } })
      .catch(e => { if (alive) setError(e.message); });
    pull();
    const timer = setInterval(pull, 5000);
    return () => { alive = false; clearInterval(timer); };
  }, [active]);
  const act = async action => {
    setBusy(action);
    setError("");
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
  return (
    <section className="hub-section">
      <div className="hub-section-heading">
        <div>
          <h2>MCP · Streamable HTTP</h2>
          <p className="field-help">{tr("MCP 工具")} · 127.0.0.1</p>
        </div>
        {mcp && <span className={`hub-badge ${mcp.running ? "passed" : "unknown"}`}>{mcp.running ? tr("运行中") : tr("已停止")}</span>}
      </div>
      {!mcp && !error && <p role="status"><LoaderCircle size={16} className="spin" />{tr("正在读取…")}</p>}
      {mcp && (
        <>
          <dl className="hub-facts">
            <dt>{tr("协议")}</dt><dd>Streamable HTTP · 127.0.0.1</dd>
            <dt>URL</dt><dd><code>{mcp.url}</code></dd>
          </dl>
          <div className="hub-form-actions">
            {mcp.running
              ? <button className="quiet-button" disabled={Boolean(busy)} onClick={() => act("stop")}>{busy === "stop" ? <LoaderCircle size={14} className="spin" /> : <Square size={14} />}{tr("停止")}</button>
              : <button className="primary" disabled={Boolean(busy)} onClick={() => act("start")}>{busy === "start" ? <LoaderCircle size={14} className="spin" /> : <Play size={14} />}{tr("启动")}</button>}
            <button className="quiet-button" type="button" onClick={() => copy("url", mcp.url)}><Copy size={14} />{copied === "url" ? tr("已复制") : `${tr("复制")} URL`}</button>
          </div>
          <div className="hub-config-json">
            <div className="hub-section-heading">
              <strong>MCP JSON</strong>
              <button className="text-button" type="button" onClick={() => copy("config", config)}><Copy size={14} />{copied === "config" ? tr("已复制") : tr("复制")}</button>
            </div>
            <pre>{config}</pre>
          </div>
          <p className="field-help"><code>cage mcp start|status|stop</code></p>
        </>
      )}
      {error && <p className="hub-error" role="alert">{error}</p>}
    </section>
  );
}

// DoctorSection runs the Hub's own health check and lists what it found.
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

function DoctorSection() {
  const tr = useTranslation();
  const [checks, setChecks] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      const report = await hubApi("/doctor");
      setChecks(report.checks || []);
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="hub-section">
      <div className="hub-section-heading">
        <div>
          <h2>{tr("自检")}</h2>
          <p className="field-help">{tr("自检只读取状态，不改动任何东西。")}</p>
        </div>
        <button className="quiet-button" type="button" disabled={busy} onClick={run}>
          {busy ? <LoaderCircle size={14} className="spin" /> : <Play size={14} />}{tr("运行自检")}
        </button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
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
  );
}

// LogsSection shows the Hub's own diagnostic records. They are redacted
// before they are written, so they are safe to read here.
function LogsSection({ active = true }) {
  const tr = useTranslation();
  const [events, setEvents] = useState([]);
  const [level, setLevel] = useState("");
  const [retention, setRetention] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const load = async (nextLevel = level, quiet = false) => {
    if (!quiet) {
      setLoading(true);
      setError("");
    }
    try {
      const data = await hubApi(nextLevel ? `/logs?level=${nextLevel}` : "/logs");
      setEvents(data.events || []);
      setRetention(data.retention_days || 0);
      if (quiet) setError("");
    } catch (e) {
      setError(e.message);
    } finally {
      if (!quiet) setLoading(false);
    }
  };
  useEffect(() => { load(""); }, []);
  // Coming back to the page reads the records again behind what is shown.
  usePageShown(active, () => { load(level, true); });
  return (
    <section className="hub-section">
      <div className="hub-section-heading">
        <div>
          <h2>{tr("诊断日志")}</h2>
          <p className="field-help">{tr("管理中心最近的诊断记录，写入前已脱敏；保留 {0} 天。", retention || 14)}</p>
        </div>
        <div className="hub-intro-actions">
          <select value={level} aria-label={tr("诊断日志")} onChange={e => { setLevel(e.target.value); load(e.target.value); }}>
            <option value="">{tr("全部")}</option>
            <option value="warn">{tr("警告及以上")}</option>
            <option value="error">{tr("仅错误")}</option>
          </select>
          <button className="quiet-button" type="button" onClick={() => load()}>{tr("刷新")}</button>
        </div>
      </div>
      {loading && <p role="status"><LoaderCircle size={16} className="spin" />{tr("正在读取…")}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {!loading && !error && events.length === 0 && <p className="field-help">{tr("暂无日志")}</p>}
      {events.length > 0 && (
        <ul className="hub-log-list">
          {events.map((event, index) => (
            <li key={`${event.time}-${index}`}>
              <span className={`hub-badge ${event.level === "error" ? "failed" : event.level === "warn" ? "unknown" : "passed"}`}>{event.level}</span>
              <code>{event.time}</code>
              <strong>{event.source}</strong>
              <p>{event.message}</p>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

export function SystemPage({ hub, onLanguage, active = true }) {
  const tr = useTranslation();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const choose = async language => {
    setSaving(true);
    setError("");
    try {
      await onLanguage(await hubApi("/hub/language", { language }));
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="hub-panel">
      <section className="hub-section">
        <h2>{tr("界面语言")}</h2>
        <label className="hub-field">
          <span>{tr("界面语言")}</span>
          <select value={hub.language} disabled={saving} onChange={e => choose(e.target.value)}>
            <option value="system">{tr("跟随系统")}</option>
            {languages.map(l => <option key={l.id} value={l.id}>{l.name}</option>)}
          </select>
        </label>
        <p className="field-help">{tr("管理中心与 Cage 桌面应用使用同一个界面语言设置。")}</p>
        {error && <p className="hub-error" role="alert">{error}</p>}
      </section>
      <section className="hub-section">
        <h2>{tr("默认配置")}</h2>
        <dl className="hub-facts">
          <dt>Instances</dt><dd><code>{hub.global_config?.instances_root || hub.root}</code></dd>
          <dt>Base</dt><dd><code>{hub.global_config?.base_profile || "—"}</code></dd>
          <dt>Proxy</dt><dd><code>{hub.global_config?.proxy_profile || "—"}</code></dd>
          <dt>RAM</dt><dd>{hub.default_memory_gib ?? "—"} GiB</dd>
          <dt>CPU</dt><dd>{hub.default_cpus ?? "—"}</dd>
        </dl>
        <details className="hub-config-json">
          <summary>JSON</summary>
          <pre>{JSON.stringify(hub.global_config || {}, null, 2)}</pre>
        </details>
        <p className="field-help">Hub global paths and default compute resources.</p>
      </section>
      <BaseSection />
      <MCPSection active={active} />
      <DoctorSection />
      <LogsSection active={active} />
      <section className="hub-section">
        <h2>{tr("关于")}</h2>
        <dl className="hub-facts">
          <dt>{tr("版本")}</dt><dd>{hub.version}</dd>
          <dt>{tr("数据目录")}</dt><dd><code>{hub.root}</code></dd>
          <dt>{tr("系统")}</dt><dd>{hub.platform}</dd>
        </dl>
        <p className="field-help">{tr("每个实例的虚拟机、指纹和登录状态互相独立；所有实例共用代理管理中的节点库和代理核心。")}</p>
      </section>
    </div>
  );
}
