import React, { useCallback, useEffect, useMemo, useState } from "react";
import { Check, Copy, LoaderCircle, RefreshCw, Search, X } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { useWindowVisibility } from "../window-visibility";
import { hubApi } from "./api.mjs";

const bytes = value => {
  if (!value) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(units.length - 1, Math.floor(Math.log(value) / Math.log(1024)));
  return `${(value / 1024 ** i).toFixed(i ? 1 : 0)} ${units[i]}`;
};

export function ConnectionsTab({ status, active = true }) {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [exit, setExit] = useState(""), [filter, setFilter] = useState(""), [data, setData] = useState(null), [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      setData(await hubApi("/proxies/connections" + (exit ? "?proxy=" + encodeURIComponent(exit) : "")));
      setError("");
    } catch (e) {
      setError(e.message);
    }
  }, [exit]);
  useEffect(() => {
    if (!visible || !active) return undefined;
    load();
    const timer = setInterval(load, 3000);
    return () => clearInterval(timer);
  }, [visible, active, load]);
  const proxies = status.proxies || [];
  const filtered = useMemo(() => {
    const list = data?.connections || [];
    const needle = filter.trim().toLowerCase();
    if (!needle) return list;
    return list.filter(c => [c.host, c.port, c.network, c.exit, ...(c.chain || [])].filter(Boolean).join(" ").toLowerCase().includes(needle));
  }, [data, filter]);
  return (
    <section className="hub-section">
      <div className="hub-row-form">
        <select aria-label={tr("代理")} value={exit} onChange={e => setExit(e.target.value)}>
          <option value="">{tr("全部代理")}</option>
          {proxies.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
        </select>
        <label className="proxy-search-box">
          <Search size={14} aria-hidden="true" />
          <input aria-label={tr("筛选连接")} placeholder={tr("筛选目标、链路或代理")} value={filter} onChange={e => setFilter(e.target.value)} />
          {filter && (
            <button type="button" className="icon-button proxy-search-clear" aria-label={tr("清空筛选")} onClick={() => setFilter("")}>
              <X size={13} />
            </button>
          )}
        </label>
        <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {!data ? <p className="field-help"><LoaderCircle size={14} className="spin" /> {tr("正在读取连接…")}</p>
        : !data.running ? <p className="field-help">{tr("代理核心没有运行。")}</p>
        : (
          <>
            <p className="field-help">
              {filter.trim()
                ? tr("显示 {0}/{1} 个连接 · 上传 {2} · 下载 {3}", filtered.length, data.total, bytes(data.upload_total), bytes(data.download_total))
                : tr("{0} 个连接 · 上传 {1} · 下载 {2}", data.total, bytes(data.upload_total), bytes(data.download_total))}
            </p>
            {filtered.length === 0 ? <p className="field-help">{tr("没有活动连接。")}</p> : (
              <div className="hub-table-wrap">
                <table className="hub-table">
                  <thead><tr><th>{tr("目标")}</th><th>{tr("代理")}</th><th>{tr("链路")}</th><th>{tr("上传")}</th><th>{tr("下载")}</th><th>{tr("开始时间")}</th></tr></thead>
                  <tbody>
                    {filtered.map(c => (
                      <tr key={c.id}>
                        <td><code>{c.host}{c.port ? `:${c.port}` : ""}</code> <small>{c.network}</small></td>
                        <td>{c.exit || "—"}</td>
                        <td>{c.chain.join(" ← ") || "—"}</td>
                        <td>{bytes(c.upload)}</td>
                        <td>{bytes(c.download)}</td>
                        <td>{new Date(c.start).toLocaleTimeString(activeInterfaceLanguage())}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
    </section>
  );
}

export function DiagnosticsTab() {
  const tr = useTranslation();
  const [data, setData] = useState(null), [error, setError] = useState(""), [loading, setLoading] = useState(false), [copied, setCopied] = useState(false);
  const load = useCallback(async () => {
    setLoading(true);
    try {
      setData(await hubApi("/proxies/diagnostics"));
      setError("");
    } catch (e) {
      setError(e.message);
    } finally {
      setLoading(false);
    }
  }, []);
  useEffect(() => { load(); }, [load]);
  const copyReport = async () => {
    if (!data) return;
    const text = [
      ...(data.problems?.length ? ["[Problems]", ...data.problems.map(line => localizeBackendMessage(line, tr)), ""] : []),
      ...(data.lines || []).map(line => localizeBackendMessage(line, tr)),
    ].join("\n");
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch { /* ignore clipboard denial */ }
  };
  return (
    <section className="hub-section">
      <div className="hub-section-heading">
        <h2>{tr("诊断")}</h2>
        <div className="hub-intro-actions">
          {data && (
            <button className="quiet-button" type="button" onClick={copyReport}>
              {copied ? <Check size={14} /> : <Copy size={14} />}{copied ? tr("已复制") : tr("复制诊断")}
            </button>
          )}
          <button className="quiet-button" disabled={loading} onClick={load}>{loading ? <LoaderCircle size={14} className="spin" /> : <RefreshCw size={14} />}{tr("重新检查")}</button>
        </div>
      </div>
      <p className="field-help">{tr("Cage 不设置系统代理或主机 TUN。本机其他代理的 TUN 仍可能影响核心出站，需要结合实际路由验证。")}</p>
      <p className="field-help">{tr("仅允许经节点转发的 IPv4 TCP 和 DNS；公网 UDP、IPv6、ICMP 持续阻断。切换会关闭旧网络连接并重新检查出口。")}</p>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {data && (
        <>
          {data.problems.length > 0 && (
            <ul className="hub-diag hub-diag-problems">
              {data.problems.map((line, i) => <li key={i} className="hub-warning">{localizeBackendMessage(line, tr)}</li>)}
            </ul>
          )}
          <ul className="hub-diag">
            {data.lines.map((line, i) => <li key={i}>{localizeBackendMessage(line, tr)}</li>)}
          </ul>
          {data.problems.length === 0 && <p className="hub-notice">{tr("没有发现问题。")}</p>}
        </>
      )}
    </section>
  );
}
