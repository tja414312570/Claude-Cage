import React, { useCallback, useEffect, useRef, useState } from "react";
import { CopyPlus, ExternalLink, LoaderCircle, Network, Pencil, Play, Plus, RefreshCw, RotateCw, Square, Trash2 } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { useWindowVisibility } from "../window-visibility";
import { canPreview, copyName, instanceActions, instanceState, pollDelay, suggestedProxy } from "../instances-model.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";

function ProxySelect({ proxies, value, onChange, label }) {
  const tr = useTranslation();
  return (
    <select aria-label={label} value={value} onChange={e => onChange(e.target.value)}>
      <option value="" disabled>{tr("选择代理")}</option>
      {proxies.map(p => (
        <option key={p.id} value={p.id}>{p.problem ? tr("{0}（不可用）", p.name) : tr("{0} · 端口 {1}", p.name, p.port)}</option>
      ))}
    </select>
  );
}

// A picture of a running instance's browser, refreshed while visible.
function Preview({ item, visible }) {
  const tr = useTranslation();
  const [tick, setTick] = useState(0), [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!visible) return undefined;
    const timer = setInterval(() => setTick(n => n + 1), 10000);
    return () => clearInterval(timer);
  }, [visible]);
  useEffect(() => setFailed(false), [tick]);
  if (failed) return <div className="hub-preview hub-preview-empty">{tr("暂时无法取得预览")}</div>;
  return (
    <img className="hub-preview" alt={tr("{0} 的浏览器画面", item.name)} src={`/api/instances/${item.id}/preview?t=${tick}`}
      onError={() => setFailed(true)} />
  );
}

export function InstancesPage({ onProxies }) {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [items, setItems] = useState(null), [proxies, setProxies] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [sending, setSending] = useState(false);
  const [newName, setNewName] = useState(""), [newProxy, setNewProxy] = useState("");
  // The one row with an open form: { id, kind: rename | clone | set-proxy | delete, value, proxy }.
  const [form, setForm] = useState(null);
  const latest = useRef([]), inflight = useRef(false), mounted = useRef(true);

  const load = useCallback(async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      const [list, status] = await Promise.all([hubApi("/instances"), hubApi("/proxies")]);
      if (!mounted.current) return;
      latest.current = list.instances || [];
      setItems(latest.current);
      setProxies(status.proxies || []);
      setError("");
    } catch (e) {
      if (mounted.current) setError(tr("无法读取实例列表：{0}", e.message));
    } finally {
      inflight.current = false;
    }
  }, [tr]);

  useEffect(() => () => { mounted.current = false; }, []);
  useEffect(() => {
    if (!visible) return undefined;
    let stopped = false, timer;
    const run = async () => {
      await load();
      if (!stopped) timer = setTimeout(run, pollDelay(latest.current, true));
    };
    run();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, load]);
  useEffect(() => {
    if (!newProxy && proxies.length) setNewProxy(suggestedProxy(proxies));
  }, [proxies, newProxy]);

  const send = async body => {
    setSending(true);
    setError("");
    setNotice("");
    try {
      const reply = await hubApi("/instances", body);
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
    if (await send({ action: "create", name, proxy: newProxy })) {
      setNewName("");
      setNotice(tr("已创建实例“{0}”。启动它来构建环境。", name));
    }
  };

  const open = async item => {
    // Opened before the request, so the browser does not block it as a popup.
    const view = window.open("", "_blank");
    const reply = await send({ action: "open", instance: item.id });
    if (reply?.url && view) view.location.href = reply.url;
    else if (reply?.url) window.open(reply.url, "_blank");
    else view?.close();
  };

  const submitForm = async event => {
    event.preventDefault();
    const body = { action: form.kind, instance: form.id };
    if (form.kind === "delete") body.confirm_name = form.value;
    if (form.kind === "rename" || form.kind === "clone") body.name = form.value.trim();
    if (form.kind === "clone" || form.kind === "set-proxy") body.proxy = form.proxy;
    if (await send(body)) setForm(null);
  };

  const run = item => action => {
    if (action === "open") return open(item);
    if (action === "rename") return setForm({ id: item.id, kind: action, value: item.name });
    if (action === "clone") return setForm({ id: item.id, kind: action, value: copyName(item.name, items), proxy: item.proxy || suggestedProxy(proxies) });
    if (action === "set-proxy") return setForm({ id: item.id, kind: action, proxy: item.proxy || "" });
    if (action === "delete") return setForm({ id: item.id, kind: action, value: "" });
    return send({ action, instance: item.id });
  };

  const stateLabels = {
    running: tr("运行中"), service: tr("仅后台服务运行"), stopped: tr("已停止"),
    cloning: tr("复制中，或上次复制没有完成"), deleting: tr("正在删除，或上次删除没有完成"), unknown: tr("状态未知"),
  };
  const busyLabels = {
    start: tr("正在启动…"), stop: tr("正在停止…"), restart: tr("正在重启…"), clone: tr("正在复制…"), delete: tr("正在删除…"),
  };
  const noProxy = proxies.length === 0;

  return (
    <div className="hub-panel">
      <section className="hub-intro">
        <p className="field-help">{tr("每个实例有自己的虚拟机、指纹和登录状态，并绑定一个代理；多个实例可以共用一个代理。")}</p>
        <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
      </section>

      {noProxy && items !== null && (
        <div className="hub-callout">
          <span>{tr("新建实例前，请先在代理管理中导入节点并新建一个代理。")}</span>
          <button className="primary" onClick={onProxies}><Network size={14} />{tr("前往代理管理")}</button>
        </div>
      )}

      <form className="hub-row-form" onSubmit={create}>
        <input aria-label={tr("实例名称")} placeholder={tr("实例名称")} maxLength={40} value={newName} onChange={e => setNewName(e.target.value)} />
        <ProxySelect proxies={proxies} value={newProxy} onChange={setNewProxy} label={tr("代理")} />
        <button className="primary" type="submit" disabled={sending || !newName.trim() || !newProxy}>
          {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建实例")}
        </button>
      </form>

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}
      {items === null && !error && <p className="field-help">{tr("正在读取实例…")}</p>}

      {items && items.length === 0 && <p className="field-help">{tr("还没有实例。")}</p>}
      {items && items.length > 0 && (
        <ul className="hub-list">
          {items.map(item => {
            const state = instanceState(item), op = item.operation, actions = instanceActions(item), act = run(item);
            const editing = form?.id === item.id ? form : null;
            const source = items.find(other => other.id === item.cloned_from);
            return (
              <li className="hub-item" key={item.id}>
                <div className="hub-item-main">
                  <span className={`hub-dot ${op?.running ? "busy" : state}`} aria-hidden="true" />
                  <div className="hub-item-info">
                    <strong>{item.name}</strong>
                    <span className="hub-meta">
                      {op?.running ? busyLabels[op.kind] || tr("正在处理…") : stateLabels[state]}
                      {item.proxy_name ? ` · ${tr("代理 {0}", item.proxy_name)}` : ""}
                      {item.cloned_from ? ` · ${tr("复制自 {0}", source?.name || item.cloned_from)}` : ""}
                    </span>
                    {item.proxy_problem && <span className="hub-warning">{localizeBackendMessage(item.proxy_problem, tr)}</span>}
                    {item.needs_setup && <span className="hub-warning">{tr("首次使用：请点“打开工作台”，在工作台中创建 Cage 账户并完成环境安装；之后可以在这里启动和停止。")}</span>}
                  </div>
                  <div className="hub-actions">
                    {op?.running && <LoaderCircle size={16} className="spin" aria-hidden="true" />}
                    {actions.includes("open") && <button className={item.needs_setup ? "primary" : "quiet-button"} disabled={sending} onClick={() => act("open")}><ExternalLink size={14} />{tr("打开工作台")}</button>}
                    {actions.includes("start") && <button className="primary" disabled={sending} onClick={() => act("start")}><Play size={14} />{tr("启动")}</button>}
                    {actions.includes("stop") && <button className="quiet-button" disabled={sending} onClick={() => act("stop")}><Square size={14} />{tr("停止")}</button>}
                    {actions.includes("restart") && <button className="quiet-button" disabled={sending} onClick={() => act("restart")}><RotateCw size={14} />{tr("重启")}</button>}
                    {actions.includes("clone") && <button className="quiet-button" disabled={sending || noProxy} onClick={() => act("clone")}><CopyPlus size={14} />{tr("复制")}</button>}
                    {actions.includes("set-proxy") && <button className="quiet-button" disabled={sending || noProxy} onClick={() => act("set-proxy")}><Network size={14} />{tr("更换代理")}</button>}
                    {actions.includes("rename") && <button className="icon-button" aria-label={tr("重命名")} title={tr("重命名")} disabled={sending} onClick={() => act("rename")}><Pencil size={15} /></button>}
                    {actions.includes("delete") && <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={sending} onClick={() => act("delete")}><Trash2 size={15} /></button>}
                  </div>
                </div>
                {canPreview(item) && <Preview item={item} visible={visible} />}
                {op && !op.running && op.error && <p className="hub-error" role="alert">{tr("操作失败：{0}", localizeBackendMessage(op.error, tr))}</p>}
                {editing && (
                  <form className="hub-item-form" onSubmit={submitForm}>
                    {editing.kind === "delete" && (
                      <>
                        <p className="field-help">{tr("将永久删除实例“{0}”的虚拟机磁盘、登录状态和配置，无法恢复。输入实例名称以确认。", item.name)}</p>
                        <input aria-label={tr("实例名称")} placeholder={item.name} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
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
                      {editing.kind === "delete"
                        ? <button className="primary danger" type="submit" disabled={sending || editing.value !== item.name}>{tr("确认删除")}</button>
                        : <button className="primary" type="submit" disabled={sending || (editing.kind !== "set-proxy" && !editing.value.trim()) || ((editing.kind === "clone" || editing.kind === "set-proxy") && !editing.proxy)}>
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
