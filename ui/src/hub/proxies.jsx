import React, { useCallback, useEffect, useRef, useState } from "react";
import { Activity, LoaderCircle, Pencil, Play, Plus, Power, RefreshCw, RotateCw, Trash2 } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { useWindowVisibility } from "../window-visibility";
import { hubApi } from "./api.mjs";

function NodeSelect({ nodes, value, onChange, label }) {
  const tr = useTranslation();
  const usable = nodes.filter(n => !n.problem);
  return (
    <select aria-label={label} value={value} onChange={e => onChange(e.target.value)}>
      <option value="" disabled>{tr("选择节点")}</option>
      {usable.map(n => <option key={n.id} value={n.id}>{`${n.name} · ${n.source}`}</option>)}
    </select>
  );
}

export function ProxiesPage() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [status, setStatus] = useState(null), [nodes, setNodes] = useState([]);
  const [error, setError] = useState(""), [notice, setNotice] = useState(""), [busy, setBusy] = useState("");
  const [delays, setDelays] = useState({});
  const [proxyName, setProxyName] = useState(""), [proxyNode, setProxyNode] = useState("");
  const [sourceName, setSourceName] = useState(""), [sourceURL, setSourceURL] = useState(""), [sourceContent, setSourceContent] = useState("");
  const [sourceKind, setSourceKind] = useState("url"), [interval, setInterval_] = useState("24");
  const [form, setForm] = useState(null); // { id, kind: rename | set-node | delete, value }
  const mounted = useRef(true);
  const tr_ = msg => localizeBackendMessage(msg, tr);

  const load = useCallback(async () => {
    try {
      const [st, list] = await Promise.all([hubApi("/proxies"), hubApi("/proxies/nodes")]);
      if (!mounted.current) return;
      setStatus(st);
      setNodes(list.nodes || []);
      setError("");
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

  const send = async (key, body, done) => {
    setBusy(key);
    setError("");
    setNotice("");
    try {
      const reply = await hubApi("/proxies", body);
      if (done && mounted.current) done(reply);
      await load();
      return reply;
    } catch (e) {
      if (mounted.current) setError(e.message);
      return null;
    } finally {
      if (mounted.current) setBusy("");
    }
  };

  const createProxy = event => {
    event.preventDefault();
    send("create", { action: "create", name: proxyName.trim(), node: proxyNode }, reply => {
      setProxyName("");
      setNotice(tr("已新建代理“{0}”，端口 {1}。", reply.name, reply.port));
    });
  };
  const addSource = event => {
    event.preventDefault();
    const body = { action: "source-add", name: sourceName.trim(), interval_hours: sourceKind === "url" ? Number(interval) || 0 : 0 };
    if (sourceKind === "url") body.url = sourceURL.trim();
    else body.content = sourceContent;
    send("source", body, reply => {
      setSourceName(""); setSourceURL(""); setSourceContent("");
      setNotice(tr("已导入来源“{0}”，{1} 个节点。", reply.name, reply.nodes));
    });
  };
  const measure = async node => {
    setDelays(d => ({ ...d, [node]: "…" }));
    try {
      const reply = await hubApi("/proxies", { action: "delay", node });
      if (mounted.current) setDelays(d => ({ ...d, [node]: `${reply.delay} ms` }));
    } catch (e) {
      if (mounted.current) setDelays(d => ({ ...d, [node]: tr("不可用") }));
      if (mounted.current) setError(e.message);
    }
  };
  const submitForm = event => {
    event.preventDefault();
    const body = { action: form.kind, proxy: form.id };
    if (form.kind === "rename") body.name = form.value.trim();
    if (form.kind === "set-node") body.node = form.value;
    if (form.kind === "delete") body.confirm_name = form.value;
    send(form.id, body, () => setForm(null));
  };

  if (!status) return <div className="hub-panel">{error ? <p className="hub-error" role="alert">{error}</p> : <p className="field-help">{tr("正在读取代理管理…")}</p>}</div>;
  const proxies = status.proxies || [], sources = status.sources || [];
  const coreState = !status.core_available ? tr("代理核心缺失") : proxies.length === 0 ? tr("未运行：还没有代理") : status.running ? tr("运行中") : tr("未运行（{0}）", status.stage);

  return (
    <div className="hub-panel">
      <section className="hub-section">
        <div className="hub-section-heading">
          <h2>{tr("代理核心")}</h2>
          <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
        </div>
        <div className="hub-item-main">
          <span className={`hub-dot ${status.running ? "running" : proxies.length ? "unknown" : "stopped"}`} aria-hidden="true" />
          <div className="hub-item-info">
            <strong>{coreState}</strong>
            <span className="hub-meta">{tr("{0} 个代理，{1} 个节点。所有实例共用这一个代理核心；实例停止时不会关闭代理端口。", proxies.length, status.node_count)}</span>
            {!status.core_available && <span className="hub-warning">{tr_(status.core_error)}</span>}
          </div>
          <div className="hub-actions">
            {!status.running && proxies.length > 0 && <button className="primary" disabled={!!busy} onClick={() => send("core", { action: "start" })}><Play size={14} />{tr("启动")}</button>}
            {proxies.length > 0 && <button className="quiet-button" disabled={!!busy} onClick={() => send("core", { action: "restart" })}><RotateCw size={14} />{tr("重启")}</button>}
            {status.running && <button className="quiet-button" disabled={!!busy} onClick={() => send("core", { action: "stop" })}><Power size={14} />{tr("停止")}</button>}
          </div>
        </div>
        {status.running && <p className="field-help">{tr("停止代理核心会让所有实例断网。")}</p>}
      </section>

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {error && <p className="hub-error" role="alert">{error}</p>}

      <section className="hub-section">
        <h2>{tr("代理")}</h2>
        <p className="field-help">{tr("每个代理是一个本机端口，固定经一个节点出网，有自己的密码。使用同一代理的实例共用这个端口。")}</p>
        <form className="hub-row-form" onSubmit={createProxy}>
          <input aria-label={tr("代理名称")} placeholder={tr("代理名称")} maxLength={60} value={proxyName} onChange={e => setProxyName(e.target.value)} />
          <NodeSelect nodes={nodes} value={proxyNode} onChange={setProxyNode} label={tr("节点")} />
          <button className="primary" type="submit" disabled={!!busy || !proxyName.trim() || !proxyNode}>
            {busy === "create" ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建代理")}
          </button>
        </form>
        {proxies.length === 0 && <p className="field-help">{nodes.length ? tr("还没有代理。选择一个节点新建代理。") : tr("先在下方导入节点来源，再新建代理。")}</p>}
        {proxies.length > 0 && (
          <ul className="hub-list">
            {proxies.map(p => {
              const editing = form?.id === p.id ? form : null;
              return (
                <li className="hub-item" key={p.id}>
                  <div className="hub-item-main">
                    <span className={`hub-dot ${p.problem ? "unknown" : status.running ? "running" : "stopped"}`} aria-hidden="true" />
                    <div className="hub-item-info">
                      <strong>{p.name}</strong>
                      <span className="hub-meta">{tr("端口 {0} · 节点 {1}", p.port, p.node_name || p.node)}{p.used_by?.length ? ` · ${tr("{0} 个实例在用：{1}", p.used_by.length, p.used_by.join("、"))}` : ` · ${tr("没有实例在用")}`}</span>
                      {p.problem && <span className="hub-warning">{tr_(p.problem)}</span>}
                    </div>
                    <div className="hub-actions">
                      {p.node && !p.problem && <button className="quiet-button" disabled={!status.running} onClick={() => measure(p.node)}><Activity size={14} />{delays[p.node] || tr("测速")}</button>}
                      <button className="quiet-button" disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "set-node", value: p.node })}>{tr("更换节点")}</button>
                      <button className="icon-button" aria-label={tr("重命名")} title={tr("重命名")} disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "rename", value: p.name })}><Pencil size={15} /></button>
                      <button className="icon-button hub-delete" aria-label={tr("删除")} title={p.used_by?.length ? tr("有实例在使用，不能删除") : tr("删除")} disabled={!!busy || p.used_by?.length > 0}
                        onClick={() => setForm({ id: p.id, kind: "delete", value: "" })}><Trash2 size={15} /></button>
                    </div>
                  </div>
                  {editing && (
                    <form className="hub-item-form" onSubmit={submitForm}>
                      {editing.kind === "rename" && <input aria-label={tr("新名称")} maxLength={60} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />}
                      {editing.kind === "set-node" && (
                        <>
                          <NodeSelect nodes={nodes} value={editing.value} onChange={value => setForm({ ...editing, value })} label={tr("节点")} />
                          <p className="field-help">{tr("端口和密码不变。使用这个代理的实例会先断网，重新检查网络后经新节点联网。")}</p>
                        </>
                      )}
                      {editing.kind === "delete" && (
                        <>
                          <p className="field-help">{tr("将关闭代理“{0}”的端口。输入代理名称以确认。", p.name)}</p>
                          <input aria-label={tr("代理名称")} placeholder={p.name} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
                        </>
                      )}
                      <div className="hub-form-actions">
                        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                        {editing.kind === "delete"
                          ? <button className="primary danger" type="submit" disabled={!!busy || editing.value !== p.name}>{tr("确认删除")}</button>
                          : <button className="primary" type="submit" disabled={!!busy || !editing.value || (editing.kind === "set-node" && editing.value === p.node)}>{tr("保存")}</button>}
                      </div>
                    </form>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <section className="hub-section">
        <h2>{tr("节点来源")}</h2>
        <form className="hub-source-form" onSubmit={addSource}>
          <div className="hub-row-form">
            <input aria-label={tr("来源名称")} placeholder={tr("来源名称")} maxLength={100} value={sourceName} onChange={e => setSourceName(e.target.value)} />
            <select aria-label={tr("来源类型")} value={sourceKind} onChange={e => setSourceKind(e.target.value)}>
              <option value="url">{tr("订阅链接")}</option>
              <option value="content">{tr("粘贴配置或分享链接")}</option>
            </select>
          </div>
          {sourceKind === "url" ? (
            <div className="hub-row-form">
              <input aria-label={tr("订阅链接")} placeholder="https://…" value={sourceURL} onChange={e => setSourceURL(e.target.value)} />
              <select aria-label={tr("更新间隔")} value={interval} onChange={e => setInterval_(e.target.value)}>
                <option value="0">{tr("仅手动更新")}</option>
                <option value="1">{tr("每小时")}</option>
                <option value="6">{tr("每 6 小时")}</option>
                <option value="24">{tr("每天")}</option>
                <option value="168">{tr("每周")}</option>
              </select>
            </div>
          ) : (
            <textarea aria-label={tr("配置内容")} rows={5} placeholder={tr("Clash/Mihomo 配置，或每行一个节点分享链接")} value={sourceContent} onChange={e => setSourceContent(e.target.value)} />
          )}
          <p className="field-help">{tr("订阅通过本机网络下载。导入前，代理核心会检查每个节点。")}</p>
          <div className="hub-form-actions">
            <button className="primary" type="submit" disabled={!!busy || !sourceName.trim() || (sourceKind === "url" ? !sourceURL.trim() : !sourceContent.trim())}>
              {busy === "source" ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("导入来源")}
            </button>
          </div>
        </form>
        {sources.length > 0 && (
          <ul className="hub-list">
            {sources.map(src => (
              <li className="hub-item" key={src.id}>
                <div className="hub-item-main">
                  <div className="hub-item-info">
                    <strong>{src.name}</strong>
                    <span className="hub-meta">{tr("{0} 个节点", src.nodes)}{src.subscription ? ` · ${tr("订阅")}` : ""}</span>
                    {src.error && <span className="hub-warning">{tr_(src.error)}</span>}
                  </div>
                  <div className="hub-actions">
                    {src.subscription && <button className="quiet-button" disabled={!!busy} onClick={() => send(src.id, { action: "source-refresh", source: src.id }, reply => setNotice(tr("已更新来源“{0}”，{1} 个节点。", reply.name, reply.nodes)))}><RefreshCw size={14} />{tr("更新")}</button>}
                    <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy} onClick={() => send(src.id, { action: "source-remove", source: src.id })}><Trash2 size={15} /></button>
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>

      {nodes.length > 0 && (
        <section className="hub-section">
          <h2>{tr("节点")}</h2>
          <ul className="hub-list hub-nodes">
            {nodes.map(n => (
              <li className="hub-item" key={n.id}>
                <div className="hub-item-main">
                  <div className="hub-item-info">
                    <strong>{n.name}</strong>
                    <span className="hub-meta">{`${n.type} · ${n.source}`}{n.used_by?.length ? ` · ${tr("代理 {0}", n.used_by.join("、"))}` : ""}</span>
                    {n.problem && <span className="hub-warning">{tr_(n.problem)}</span>}
                  </div>
                  {!n.problem && (
                    <div className="hub-actions">
                      <button className="quiet-button" disabled={!status.running} title={status.running ? undefined : tr("代理核心运行后可测速")} onClick={() => measure(n.id)}>
                        <Activity size={14} />{delays[n.id] || tr("测速")}
                      </button>
                    </div>
                  )}
                </div>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}
