import React, { useCallback, useEffect, useRef, useState } from "react";
import { Play, Power, RefreshCw, RotateCw } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { useWindowVisibility } from "../window-visibility";
import { hubApi } from "./api.mjs";
import { Modal } from "../modal";
import { ExitsTab } from "./proxy-exits";
import { NodesTab, SourcesTab } from "./proxy-library";
import { ConnectionsTab, DiagnosticsTab } from "./proxy-inspect";

const tabs = [["exits", "代理"], ["nodes", "节点"], ["sources", "订阅"], ["connections", "连接"], ["diagnostics", "诊断"]];
const delayStorageKey = root => `cage-hub-node-delays-v1:${root || "default"}`;

function storedNodeDelays(root) {
  try {
    const value = JSON.parse(localStorage.getItem(delayStorageKey(root)) || "{}");
    return value && typeof value === "object" && !Array.isArray(value) ? value : {};
  } catch {
    return {};
  }
}

export function ProxiesPage({ initialTab = "", storageRoot = "", active = true }) {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [status, setStatus] = useState(null);
  const [error, setError] = useState(""), [readError, setReadError] = useState("");
  const [notice, setNotice] = useState(""), [busy, setBusy] = useState("");
  const [confirm, setConfirm] = useState("");
  const [nodeDelays, setNodeDelays] = useState(() => storedNodeDelays(storageRoot));
  const [exitDelays, setExitDelays] = useState({});
  const [verified, setVerified] = useState({});
  const [tab, setTab] = useState(() => (tabs.some(([id]) => id === initialTab) ? initialTab : "exits"));
  const mounted = useRef(true);
  const pickedTab = useRef(false);

  const load = useCallback(async () => {
    try {
      const st = await hubApi("/proxies");
      if (!mounted.current) return;
      setStatus(st);
      setReadError("");
    } catch (e) {
      if (mounted.current) setReadError(tr("无法读取代理管理：{0}", e.message));
    }
  }, [tr]);
  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => {
    // A hidden page does not poll; coming back to it reads the status at once.
    if (!visible || !active) return undefined;
    load();
    const timer = setInterval(load, 8000);
    return () => clearInterval(timer);
  }, [visible, active, load]);
  useEffect(() => {
    if (tabs.some(([id]) => id === initialTab)) setTab(initialTab);
  }, [initialTab]);
  useEffect(() => {
    try { localStorage.setItem(delayStorageKey(storageRoot), JSON.stringify(nodeDelays)); } catch { /* best effort */ }
  }, [nodeDelays, storageRoot]);
  // Before an exit exists the useful first screen is the node list: it is
  // where the user measures nodes and chooses the final exit.
  useEffect(() => {
    if (!status || pickedTab.current) return;
    pickedTab.current = true;
    if (!initialTab && (status.proxies || []).length === 0 && (status.node_count || 0) > 0) setTab("nodes");
  }, [status, initialTab]);

  // send runs one proxy management action. done may return a notice.
  const send = async (key, body, done) => {
    setBusy(key);
    setError("");
    setNotice("");
    try {
      const reply = await hubApi("/proxies", body);
      const message = done ? await done(reply) : "";
      if (mounted.current && typeof message === "string") setNotice(message);
      await load();
      return reply;
    } catch (e) {
      if (mounted.current) setError(e.message);
      await load();
      return null;
    } finally {
      if (mounted.current) setBusy("");
    }
  };
  const rememberNodeDelay = (id, value) => setNodeDelays(delays => ({ ...delays, [id]: value }));

  if (!status) return (
    <div className="hub-panel">
      {readError ? (
        <div className="hub-callout">
          <p className="hub-error" role="alert">{readError}</p>
          <button className="primary" onClick={load}>{tr("重试")}</button>
        </div>
      ) : <p className="field-help">{tr("正在读取代理管理…")}</p>}
    </div>
  );
  const proxies = status.proxies || [];
  const problemCount = proxies.filter(p => p.problem).length;
  const coreState = !status.core_available ? tr("代理核心缺失") : proxies.length === 0 ? tr("未运行：还没有代理") : status.running ? tr("运行中") : status.stage ? tr("未运行（{0}）", status.stage) : tr("未运行");
  const confirmCore = () => {
    const action = confirm;
    setConfirm("");
    send("core", { action });
  };
  const switchTab = id => {
    setTab(id);
    history.pushState(null, "", `#proxies/${id}`);
    setError("");
    setNotice("");
  };

  return (
    <div className="hub-panel">
      <section className="hub-section proxy-core-bar">
        <div className="hub-item-main">
          <span className={`hub-dot ${status.running ? "running" : proxies.length ? "unknown" : "stopped"}`} aria-hidden="true" />
          <div className="hub-item-info proxy-core-info" title={tr("所有实例共用这一个代理核心；实例停止时不会关闭代理端口。")}>
            <div className="proxy-core-headline">
              <strong>{tr("代理核心")} · {coreState}{status.version ? ` · ${status.version}` : ""}</strong>
              <span className="proxy-core-counts">{tr("{0} 个代理 · {1} 个节点", proxies.length, status.node_count)}</span>
              {problemCount > 0 && <span className="hub-badge failed">{tr("{0} 个异常", problemCount)}</span>}
            </div>
            {!status.core_available && <span className="hub-warning">{localizeBackendMessage(status.core_error, tr)}</span>}
          </div>
          <div className="hub-actions">
            <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
            {!status.running && proxies.length > 0 && <button className="primary" disabled={!!busy} onClick={() => send("core", { action: "start" })}><Play size={14} />{tr("启动")}</button>}
            {proxies.length > 0 && <button className="quiet-button" disabled={!!busy} onClick={() => setConfirm("restart")}><RotateCw size={14} />{tr("重启")}</button>}
            {status.running && <button className="quiet-button" disabled={!!busy} onClick={() => setConfirm("stop")}><Power size={14} />{tr("停止")}</button>}
          </div>
        </div>
      </section>

      <div role="tablist" aria-label={tr("代理管理")} className="proxy-tabs hub-tabs">
        {tabs.map(([id, label]) => (
          <button key={id} role="tab" aria-selected={tab === id} onClick={() => switchTab(id)}>{tr(label)}</button>
        ))}
      </div>

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {readError && <p className="hub-error" role="alert">{readError}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}

      {tab === "exits" && (
        <ExitsTab
          status={status}
          send={send}
          busy={busy}
          setError={setError}
          active={active && visible}
          nodeDelays={nodeDelays}
          onNodeDelay={rememberNodeDelay}
          exitDelays={exitDelays}
          onExitDelay={(id, val) => setExitDelays(d => ({ ...d, [id]: val }))}
          verified={verified}
          onVerified={(id, val) => setVerified(v => {
            if (val === undefined) {
              if (!(id in v)) return v;
              const next = { ...v };
              delete next[id];
              return next;
            }
            return { ...v, [id]: val };
          })}
          onBatch={() => switchTab("nodes")}
          onSources={() => switchTab("sources")}
        />
      )}
      {tab === "nodes" && <NodesTab status={status} send={send} busy={busy} setError={setError} delays={nodeDelays} onDelay={rememberNodeDelay} onViewExits={() => switchTab("exits")} onSources={() => switchTab("sources")} />}
      {tab === "sources" && <SourcesTab status={status} send={send} busy={busy} />}
      {tab === "connections" && <ConnectionsTab status={status} active={active && visible && tab === "connections"} />}
      {tab === "diagnostics" && <DiagnosticsTab />}
      {confirm && (
        <Modal
          title={confirm === "stop" ? tr("停止代理核心？") : tr("重启代理核心？")}
          onClose={busy ? undefined : () => setConfirm("")}
          footer={<>
            <button disabled={!!busy} onClick={() => setConfirm("")}>{tr("取消")}</button>
            <button className="primary danger" disabled={!!busy} onClick={confirmCore}>{confirm === "stop" ? tr("停止") : tr("重启")}</button>
          </>}
        >
          <div className="modal-body">
            <p>{confirm === "stop"
              ? tr("停止后所有代理端口会关闭，所有实例和基础环境都会断网。")
              : tr("重启会暂时关闭所有代理端口，所有实例和基础环境会暂时断网。")}</p>
          </div>
        </Modal>
      )}
    </div>
  );
}
