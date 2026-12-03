import React, { useCallback, useEffect, useRef, useState } from "react";
import { Play, Power, RefreshCw, RotateCw } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { useWindowVisibility } from "../window-visibility";
import { hubApi } from "./api.mjs";
import { ExitsTab } from "./proxy-exits";
import { NodesTab, SourcesTab } from "./proxy-library";
import { ConnectionsTab, DiagnosticsTab } from "./proxy-inspect";

const tabs = [["exits", "代理"], ["nodes", "节点"], ["sources", "订阅"], ["connections", "连接"], ["diagnostics", "诊断"]];

export function ProxiesPage() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [status, setStatus] = useState(null);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [busy, setBusy] = useState("");
  const [tab, setTab] = useState("exits");
  const mounted = useRef(true);

  const load = useCallback(async () => {
    try {
      const st = await hubApi("/proxies");
      if (!mounted.current) return;
      setStatus(st);
    } catch (e) {
      if (mounted.current) setError(tr("无法读取代理管理：{0}", e.message));
    }
  }, [tr]);
  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => {
    if (!visible) return undefined;
    load();
    const timer = setInterval(load, 8000);
    return () => clearInterval(timer);
  }, [visible, load]);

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

  if (!status) return <div className="hub-panel">{error ? <p className="hub-error" role="alert">{error}</p> : <p className="field-help">{tr("正在读取代理管理…")}</p>}</div>;
  const proxies = status.proxies || [];
  const coreState = !status.core_available ? tr("代理核心缺失") : proxies.length === 0 ? tr("未运行：还没有代理") : status.running ? tr("运行中") : tr("未运行（{0}）", status.stage);

  return (
    <div className="hub-panel hub-panel-wide">
      <section className="hub-section">
        <div className="hub-item-main">
          <span className={`hub-dot ${status.running ? "running" : proxies.length ? "unknown" : "stopped"}`} aria-hidden="true" />
          <div className="hub-item-info">
            <strong>{tr("代理核心")} · {coreState}{status.version ? ` · ${status.version}` : ""}</strong>
            <span className="hub-meta">{tr("{0} 个代理，{1} 个节点。所有实例共用这一个代理核心；实例停止时不会关闭代理端口。", proxies.length, status.node_count)}</span>
            {!status.core_available && <span className="hub-warning">{localizeBackendMessage(status.core_error, tr)}</span>}
          </div>
          <div className="hub-actions">
            <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
            {!status.running && proxies.length > 0 && <button className="primary" disabled={!!busy} onClick={() => send("core", { action: "start" })}><Play size={14} />{tr("启动")}</button>}
            {proxies.length > 0 && <button className="quiet-button" disabled={!!busy} onClick={() => send("core", { action: "restart" })}><RotateCw size={14} />{tr("重启")}</button>}
            {status.running && <button className="quiet-button" disabled={!!busy} title={tr("停止代理核心会让所有实例断网。")} onClick={() => send("core", { action: "stop" })}><Power size={14} />{tr("停止")}</button>}
          </div>
        </div>
      </section>

      <div role="tablist" aria-label={tr("代理管理")} className="proxy-tabs hub-tabs">
        {tabs.map(([id, label]) => (
          <button key={id} role="tab" aria-selected={tab === id} onClick={() => { setTab(id); setError(""); setNotice(""); }}>{tr(label)}</button>
        ))}
      </div>

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}

      {tab === "exits" && <ExitsTab status={status} send={send} busy={busy} setError={setError} />}
      {tab === "nodes" && <NodesTab status={status} send={send} busy={busy} setError={setError} />}
      {tab === "sources" && <SourcesTab status={status} send={send} busy={busy} />}
      {tab === "connections" && <ConnectionsTab status={status} />}
      {tab === "diagnostics" && <DiagnosticsTab />}
    </div>
  );
}
