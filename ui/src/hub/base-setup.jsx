import React, { useCallback, useEffect, useRef, useState } from "react";
import { Check, ChevronLeft, Clock3, Copy, History, LoaderCircle, Play, Save, ShieldCheck, Square, Terminal, Trash2 } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { ProxiesPage } from "./proxies";
import { StorageRootEditor } from "./storage-root.jsx";
import { Modal } from "../modal";
import logo from "../logo.png";
import "../initialization.css";

const steps = [["system", "系统与存储"], ["proxy", "网络代理"], ["install", "安装与检查"]];
const displays = [["", "每个实例随机"], ["1920x1080", "1920 × 1080"], ["2560x1440", "2560 × 1440"], ["1600x900", "1600 × 900"], ["1366x768", "1366 × 768"]];

function formatBytes(n) {
  if (!n) return "0 MB";
  return `${(n / (1 << 20)).toFixed(0)} MB`;
}

function formatRate(n) {
  if (!Number.isFinite(n) || n <= 0) return "";
  if (n < 1 << 20) return `${(n / 1024).toFixed(0)} KB/s`;
  return `${(n / (1 << 20)).toFixed(1)} MB/s`;
}

function formatDuration(seconds) {
  const total = Math.max(0, Math.floor(Number(seconds) || 0));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor(total % 3600 / 60);
  const rest = total % 60;
  if (hours) return `${hours}:${String(minutes).padStart(2, "0")}:${String(rest).padStart(2, "0")}`;
  return `${minutes}:${String(rest).padStart(2, "0")}`;
}

// useBase follows the base environment while a page shows it.
export function useBase() {
  const [base, setBase] = useState(null), [error, setError] = useState("");
  const alive = useRef(true);
  const load = useCallback(async () => {
    try {
      const next = await hubApi("/base");
      if (alive.current) { setBase(next); setError(""); }
      return next;
    } catch (e) {
      if (alive.current) setError(e.message);
      return null;
    }
  }, []);
  useEffect(() => {
    alive.current = true;
    let timer;
    const run = async () => {
      const next = await load();
      if (alive.current) timer = setTimeout(run, next?.building ? 2000 : 8000);
    };
    run();
    return () => { alive.current = false; clearTimeout(timer); };
  }, [load]);
  return { base, error, load };
}

// BaseProgress shows the build of the base environment and its controls.
export function BaseProgress({ base, load, proxy, onReady, compact = false }) {
  const tr = useTranslation();
  const [busy, setBusy] = useState(false), [error, setError] = useState("");
  const [showLog, setShowLog] = useState(Boolean(base?.building)), [copied, setCopied] = useState(false);
  const [confirmRebuild, setConfirmRebuild] = useState(false);
  const [versionBusy, setVersionBusy] = useState(""), [versionError, setVersionError] = useState("");
  const [confirmDeleteVersion, setConfirmDeleteVersion] = useState("");
  const logRef = useRef(null);
  useEffect(() => {
    if (base?.building) setShowLog(true);
  }, [base?.building]);
  useEffect(() => {
    if (showLog && logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [base?.log, showLog]);
  const act = async body => {
    setBusy(true); setError("");
    try { await hubApi("/base", body); await load(); }
    catch (e) { setError(e.message); }
    finally { setBusy(false); }
  };
  const progress = base?.progress;
  const received = Number(progress?.received) || 0;
  const total = Number(progress?.total) || 0;
  const percent = total > 0 ? Math.min(100, Math.max(0, received / total * 100)) : 0;
  const rate = formatRate(Number(progress?.bytes_per_second));
  const copyLog = async () => {
    if (!base?.log) return;
    try {
      await navigator.clipboard.writeText(base.log);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      setError(tr("复制失败，请手动选中复制"));
    }
  };
  const versionAction = async (action, revision = "") => {
    setVersionBusy(revision || action);
    setVersionError("");
    try {
      await hubApi("/base", {
        action,
        revision,
        label: action === "snapshot" ? `手动版本 ${new Date().toLocaleString()}` : "",
      });
      await load();
    } catch (e) {
      setVersionError(e.message);
    } finally {
      setVersionBusy("");
    }
  };
  if (!base) return <p role="status"><LoaderCircle size={16} className="spin" /> {tr("正在读取基础环境…")}</p>;
  return (
    <div className="hub-base">
      {base.ready && !base.building ? (
        compact ? (
          <div className="proxy-core-bar">
            <div className="hub-item-main">
              <span className="hub-dot running" aria-hidden="true" />
              <div className="hub-item-info">
                <div className="proxy-core-headline">
                  <strong>{tr("基础环境已就绪")}</strong>
                  {base.built && <span className="proxy-core-counts">{tr("构建于 {0}", new Date(base.built).toLocaleString(activeInterfaceLanguage()))}</span>}
                </div>
              </div>
              <div className="hub-actions">
                <button className="quiet-button" type="button" disabled={busy || !proxy} title={proxy ? undefined : tr("请先选择代理")} onClick={() => setConfirmRebuild(true)}>
                  <Play size={14} />{tr("重新构建基础环境")}
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="initialization-ready"><ShieldCheck size={36} /><h2>{tr("基础环境已就绪")}</h2>
            <p>{tr("新建实例时会复制这个基础环境，并为每个实例生成新的机器标识；启动后直接进入工作台。")}</p>
            {base.built && <p className="field-help">{tr("构建于 {0}", new Date(base.built).toLocaleString(activeInterfaceLanguage()))}</p>}
          </div>
        )
      ) : base.building ? (
        <div className="initialization-operation hub-build-operation" role="status">
          <div className="hub-build-status-row">
            <LoaderCircle size={22} className="spin" />
            <div className="hub-build-status-copy">
              <strong>{localizeBackendMessage(progress?.label || base.message || "", tr)}</strong>
              {progress?.label && base.message && progress.label !== base.message && <p>{localizeBackendMessage(base.message, tr)}</p>}
            </div>
          </div>
          {progress && <div className={`hub-build-bar ${total > 0 ? "" : "indeterminate"}`} aria-label={total > 0 ? `${percent.toFixed(0)}%` : undefined}><span style={total > 0 ? { width: `${percent}%` } : undefined} /></div>}
          <div className="hub-build-metrics">
            {total > 0 && <span>{formatBytes(received)} / {formatBytes(total)} · {percent.toFixed(0)}%</span>}
            {rate && <span>{rate}</span>}
            {base.elapsed_seconds != null && <span><Clock3 size={13} /> {formatDuration(base.elapsed_seconds)}</span>}
            {base.phase && <code>{base.phase}</code>}
          </div>
        </div>
      ) : (
        <p>{base.error ? "" : tr("构建会下载 Debian 13 系统并安装开发工具，经所选代理联网，首次大约需要十几分钟。")}</p>
      )}
      {base.error && !base.building && <div className="initialization-notice" role="alert"><p>{localizeBackendMessage(base.error, tr)}</p></div>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {!base.building && (base.build_ready || base.ready) && (
        <section className="hub-versions" aria-label={tr("基础模板版本")}>
          <div className="hub-section-heading">
            <div>
              <h2><History size={17} />{tr("基础模板版本")}</h2>
              <p className="field-help">{tr("新建实例默认使用当前版本。已有可用模板的实例继续使用原版本。")}</p>
            </div>
            <button className="quiet-button" type="button" disabled={Boolean(versionBusy)} onClick={() => versionAction("snapshot")}>
              {versionBusy === "snapshot" ? <LoaderCircle size={14} className="spin" /> : <Save size={14} />}{tr("保存当前为版本")}
            </button>
          </div>
          {versionError && <p className="hub-error" role="alert">{versionError}</p>}
          <div className="hub-version-list">
            {(base.versions || []).length === 0 && <p className="field-help">{tr("还没有保存的模板版本。构建完成会自动保存一个版本。")}</p>}
            {(base.versions || []).map(version => (
              <div className={`hub-version-row ${version.active ? "active" : ""}`} key={version.id}>
                <div>
                  <strong>{version.label || version.id}</strong>
                  <span className="hub-meta">{new Date(version.created).toLocaleString()}{version.built ? ` · ${tr("构建于 {0}", new Date(version.built).toLocaleString())}` : ""} · {formatBytes(version.size_bytes)}</span>
                </div>
                <div className="hub-actions">
                  {version.active ? <span className="hub-badge passed">{tr("当前版本")}</span>
                    : <button className="quiet-button" type="button" disabled={Boolean(versionBusy) || !version.ready} onClick={() => versionAction("activate", version.id)}>{versionBusy === version.id ? <LoaderCircle size={14} className="spin" /> : null}{tr("设为当前版本")}</button>}
                  {!version.active && <button className="icon-button hub-delete" type="button" title={tr("删除版本")} aria-label={tr("删除版本")} disabled={Boolean(versionBusy)} onClick={() => setConfirmDeleteVersion(version.id)}><Trash2 size={15} /></button>}
                </div>
              </div>
            ))}
          </div>
          {confirmDeleteVersion && (
            <Modal
              title={tr("删除基础模板版本？")}
              onClose={versionBusy ? undefined : () => setConfirmDeleteVersion("")}
              footer={<>
                <button disabled={Boolean(versionBusy)} onClick={() => setConfirmDeleteVersion("")}>{tr("取消")}</button>
                <button className="primary danger" disabled={Boolean(versionBusy)} onClick={() => { const id = confirmDeleteVersion; setConfirmDeleteVersion(""); versionAction("delete-version", id); }}>{tr("确认删除")}</button>
              </>}
            >
              <div className="modal-body"><p>{tr("这个版本的文件会被删除。正在使用它的实例会阻止删除；当前版本不能删除。")}</p></div>
            </Modal>
          )}
        </section>
      )}
      {(base.building || base.log) && <section className="hub-build-log" aria-label={tr("日志")}>
        <div className="hub-build-log-head">
          <button className="text-button" type="button" onClick={() => setShowLog(value => !value)}><Terminal size={14} />{showLog ? tr("收起") : tr("日志")}</button>
          <div className="hub-build-log-actions">
            {base.started_at && <span><Clock3 size={13} /> {formatDuration(base.elapsed_seconds)}</span>}
            {base.log && <button className="text-button" type="button" onClick={copyLog}><Copy size={14} />{copied ? "✓" : tr("复制")}</button>}
          </div>
        </div>
        {showLog && <pre ref={logRef} className="hub-build-log-output" role="log" aria-live="polite">{base.log || tr("暂无日志")}</pre>}
      </section>}
      {(!compact || !base.ready || base.building) && (
        <div className="hub-form-actions">
          {base.building
            ? <button className="quiet-button" disabled={busy} onClick={() => act({ action: "stop" })}><Square size={14} />{tr("停止构建")}</button>
            : <button className={base.ready ? "quiet-button" : "primary"} disabled={busy || !proxy} title={proxy ? undefined : tr("请先选择代理")} onClick={() => base.ready ? setConfirmRebuild(true) : act({ action: "build", proxy })}>
                <Play size={14} />{base.ready ? tr("重新构建基础环境") : base.error ? tr("继续构建") : tr("开始构建")}
              </button>}
          {base.ready && !base.building && onReady && <button className="primary" onClick={onReady}>{tr("进入管理中心")}</button>}
        </div>
      )}
      {confirmRebuild && (
        <Modal
          title="重新构建基础环境？"
          onClose={busy ? undefined : () => setConfirmRebuild(false)}
          footer={<>
            <button disabled={busy} onClick={() => setConfirmRebuild(false)}>{tr("取消")}</button>
            <button className="primary danger" disabled={busy} onClick={() => { setConfirmRebuild(false); act({ action: "build", proxy }); }}>{tr("重新构建")}</button>
          </>}
        >
          <div className="modal-body">
            <p>{tr("已有实例不会改变，但之后新建或重建磁盘的实例会使用新的基础环境。构建可能需要十几分钟。")}</p>
          </div>
        </Modal>
      )}
    </div>
  );
}

// BaseSetup is the first-run setup of global management: system and storage,
// the proxy, then the base environment.
export function BaseSetup({ onDone, onLater, storageRoot = "" }) {
  const tr = useTranslation();
  const { base, error, load } = useBase();
  const [step, setStep] = useState("system");
  const [proxies, setProxies] = useState([]);
  const [proxy, setProxy] = useState("");
  const [display, setDisplay] = useState(""), [webgl, setWebgl] = useState("native"), [canvas, setCanvas] = useState("native");
  const [saving, setSaving] = useState(false), [stepError, setStepError] = useState("");
  const [editingStorage, setEditingStorage] = useState(false), [storageNotice, setStorageNotice] = useState("");
  const restored = useRef(false);

  useEffect(() => {
    if (!base || restored.current) return;
    restored.current = true;
    const o = base.options || {};
    if (o.display_width) setDisplay(`${o.display_width}x${o.display_height}`);
    if (o.webgl) setWebgl(o.webgl);
    if (o.canvas) setCanvas(o.canvas);
    if (base.proxy) setProxy(base.proxy);
    if (base.building || base.error) setStep("install");
  }, [base]);
  useEffect(() => {
    if (step === "system") return undefined;
    let alive = true;
    const read = async () => {
      try {
        const st = await hubApi("/proxies");
        if (!alive) return;
        const usable = (st.proxies || []).filter(p => !p.problem);
        setProxies(usable);
        setProxy(current => current && usable.some(p => p.id === current) ? current : usable[0]?.id || "");
      } catch { /* the proxy page shows it */ }
    };
    read();
    const timer = setInterval(read, 5000);
    return () => { alive = false; clearInterval(timer); };
  }, [step]);

  const saveSystem = async () => {
    setSaving(true); setStepError("");
    try {
      const [w, h] = display ? display.split("x").map(Number) : [0, 0];
      await hubApi("/base", { action: "options", options: { display_width: w, display_height: h, browser_width: w, browser_height: h, webgl, canvas } });
      setStep("proxy");
    } catch (e) {
      setStepError(e.message);
    } finally {
      setSaving(false);
    }
  };
  const index = steps.findIndex(([key]) => key === step);
  const selectedProxy = proxies.find(p => p.id === proxy);
  return (
    <main className="initialization">
      <header className="initialization-brand"><img src={logo} alt="" /><strong>Cage</strong><span>{tr("首次设置")}</span></header>
      <section className="initialization-content hub-setup">
        <ol className="initialization-steps" aria-label={tr("初始化步骤")}>{steps.map(([key, label], position) => <li key={key} aria-current={step === key ? "step" : undefined}><span>{position < index ? <Check size={14} /> : position + 1}</span>{tr(label)}</li>)}</ol>
        {step === "system" && <>
          <div className="initialization-title"><h1>{tr("为所有实例准备基础环境")}</h1><p>{tr("所有实例都从这个基础环境复制，系统和开发工具只安装一次。每个实例有自己的虚拟磁盘、机器标识和登录状态。")}</p></div>
          <dl className="hub-facts">
            <dt>{tr("客机系统")}</dt><dd>Debian 13</dd>
            <dt>{tr("存储位置")}</dt>
            <dd>
              <code>{base?.storage || "…"}</code>
              {" "}
              <button className="quiet-button" type="button" onClick={() => setEditingStorage(v => !v)}>
                {editingStorage ? tr("收起") : tr("更改")}
              </button>
            </dd>
          </dl>
          {editingStorage && (
            <StorageRootEditor
              currentRoot={base?.storage || storageRoot}
              allowMove={false}
              tr={tr}
              onStatus={setStorageNotice}
              onError={setStepError}
              onCancel={() => setEditingStorage(false)}
            />
          )}
          {storageNotice && <p className="hub-notice" role="status">{storageNotice}</p>}
          <label className="hub-field">{tr("虚拟显示分辨率")}
            <select value={display} onChange={e => setDisplay(e.target.value)}>{displays.map(([v, label]) => <option key={v} value={v}>{tr(label)}</option>)}</select>
          </label>
          <label className="hub-field">{tr("WebGL")}
            <select value={webgl} onChange={e => setWebgl(e.target.value)}><option value="native">{tr("正常提供")}</option><option value="disabled">{tr("禁用")}</option></select>
          </label>
          <label className="hub-field">{tr("Canvas 读取")}
            <select value={canvas} onChange={e => setCanvas(e.target.value)}><option value="native">{tr("正常提供")}</option><option value="blocked">{tr("阻止")}</option></select>
          </label>
          <p className="field-help">{tr("主机名、Linux 用户名、音频设备名等机器标识，每个实例随机生成。")}</p>
          {stepError && <p className="hub-error" role="alert">{stepError}</p>}
          <footer className="initialization-actions">
            {onLater ? <button className="text-button" onClick={onLater}>{tr("稍后完成")}</button> : <span />}
            <button className="primary" disabled={saving} onClick={saveSystem}>{saving && <LoaderCircle size={16} className="spin" />}{tr("下一步：配置代理")}</button>
          </footer>
        </>}
        {step === "proxy" && <>
          <div className="initialization-title"><h1>{tr("连接你的网络代理")}</h1><p>{tr("导入节点并新建至少一个代理。构建基础环境时下载软件经这个代理；之后每个实例再各自选择代理。")}</p></div>
          <section className="hub-setup-proxy-choice">
            <label className="hub-field">{tr("构建基础环境使用的代理")}
              <select value={proxy} onChange={e => setProxy(e.target.value)}>
                {proxies.length === 0 && <option value="">{tr("还没有可用的代理")}</option>}
                {proxies.map(p => <option key={p.id} value={p.id}>{tr("{0} · 端口 {1}", p.name, p.port)}</option>)}
              </select>
            </label>
            <p className="field-help">{tr("选择完成后可直接继续；下方用于导入节点和新建代理。")}</p>
          </section>
          <footer className="initialization-actions">
            <button className="text-button" onClick={() => setStep("system")}><ChevronLeft size={16} />{tr("上一步")}</button>
            <button className="primary" disabled={!proxy} onClick={() => setStep("install")}>{tr("下一步：确认安装")}</button>
          </footer>
          <ProxiesPage storageRoot={storageRoot} />
        </>}
        {step === "install" && <>
          <div className="initialization-title"><h1>{tr("安装并检查基础环境")}</h1><p>{tr("Cage 会经所选代理下载系统、安装工具，再检查代理出口和环境隔离。中断后可以继续。")}</p></div>
          {error && <p className="hub-error" role="alert">{error}</p>}
          {selectedProxy && <div className="hub-callout"><span>{tr("基础环境将通过“{0}”下载和检查网络。", selectedProxy.name)}</span></div>}
          <BaseProgress base={base} load={load} proxy={proxy} onReady={onDone} />
          <footer className="initialization-actions">
            <button className="text-button" disabled={base?.building} onClick={() => setStep("proxy")}><ChevronLeft size={16} />{tr("上一步")}</button>
            {onLater && !base?.ready && <button className="text-button" onClick={onLater}>{tr("稍后完成")}</button>}
          </footer>
        </>}
      </section>
    </main>
  );
}
