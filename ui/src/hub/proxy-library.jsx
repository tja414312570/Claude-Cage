import React, { useEffect, useRef, useState } from "react";
import { Activity, Check, Laptop, LoaderCircle, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { groupNodesByRegion } from "../proxy-region.mjs";
import { ProxyYAMLInput } from "../proxy-yaml-input";
import { hubApi } from "./api.mjs";
import "../local-config-import.css";

const intervals = [[0, "仅手动更新"], [1, "每小时"], [6, "每 6 小时"], [24, "每天"], [168, "每周"]];

// ---- nodes ----

export function NodesTab({ status, send, busy, setError, delays = {}, onDelay = () => {} }) {
  const tr = useTranslation();
  const [summary, setSummary] = useState(""), [testing, setTesting] = useState(false);
  const [progress, setProgress] = useState(null);
  const [edit, setEdit] = useState(null); // { source, node, server, port }
  const [filter, setFilter] = useState("");
  const [selectedNodes, setSelectedNodes] = useState(new Set());
  const [batchResult, setBatchResult] = useState(null);
  const sources = status.sources || [];
  const nodes = sources.flatMap(src => src.nodes.map(n => ({ ...n, remote: src.remote })));
  const shown = filter ? nodes.filter(n => n.name.toLowerCase().includes(filter.toLowerCase()) || n.source.toLowerCase().includes(filter.toLowerCase())) : nodes;
  const groups = groupNodesByRegion(shown, activeInterfaceLanguage());
  const canTest = Boolean(status.core_available);
  const selectable = list => list.filter(n => !n.problem && !n.blocked_reason && !n.relay_required && !n.used_by?.length).map(n => n.id);

  const measure = async (id, quiet = false) => {
    onDelay(id, { label: "…" });
    try {
      const reply = await hubApi("/proxies", { action: "delay", node: id });
      onDelay(id, { label: `${reply.delay} ms`, ms: reply.delay });
      return true;
    } catch (e) {
      onDelay(id, { label: tr("失败"), reason: e.message });
      if (!quiet) setError(e.message);
      return false;
    }
  };
  const measureAll = async () => {
    setTesting(true);
    setError("");
    setSummary("");
    setProgress(null);
    const queue = shown.filter(n => !n.problem && !n.blocked_reason).map(n => n.id);
    const total = queue.length;
    let ok = 0, failed = 0, completed = 0;
    if (!total) {
      setTesting(false);
      setSummary(tr("当前筛选没有可测速的节点。"));
      return;
    }
    const worker = async () => {
      while (queue.length) {
        if (await measure(queue.shift(), true)) ok++;
        else failed++;
        completed++;
        setProgress({ completed, total });
      }
    };
    await Promise.all(Array.from({ length: 6 }, worker));
    setSummary(failed
      ? tr("测速完成：{0} 个可用，{1} 个失败。", ok, failed)
      : tr("测速完成：全部 {0} 个节点可用。", ok));
    setTesting(false);
  };
  const saveNode = event => {
    event.preventDefault();
    send(edit.node, { action: "node-edit", source: edit.source, node: edit.node, server: edit.server.trim(), server_port: Number(edit.port) }, () => { setEdit(null); });
  };
  const toggleNode = id => setSelectedNodes(current => {
    const next = new Set(current);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    return next;
  });
  const createSelected = async () => {
    if (!selectedNodes.size) return;
    setBatchResult(null);
    const reply = await send("batch-create", { action: "batch-create", nodes: [...selectedNodes] });
    if (reply) {
      setBatchResult(reply);
      setSelectedNodes(new Set());
    }
  };

  if (nodes.length === 0) return <p className="hub-callout">{tr("还没有节点。请在「订阅」中导入订阅、配置或已有代理软件的节点。")}</p>;
  return (
    <section className="hub-section">
      <div className="hub-row-form">
        <input aria-label={tr("搜索节点")} placeholder={tr("搜索节点或来源")} value={filter} onChange={e => setFilter(e.target.value)} />
        <button className="quiet-button" disabled={!canTest || testing} title={canTest ? (status.running ? undefined : tr("测速时会临时启动独立核心")) : tr("代理核心不可用")} onClick={measureAll}>
          {testing ? <LoaderCircle size={14} className="spin" /> : <Activity size={14} />}{tr("全部测速")}
        </button>
      </div>
      {!status.running && canTest && <p className="field-help">{tr("测速时会临时启动独立核心，不接收实例流量，也不会改变已保存的代理。")}</p>}
      {!canTest && <p className="hub-warning">{tr("代理核心不可用，无法测速；请检查随附的 mihomo 是否安装完整。")}</p>}
      {testing && progress && <p className="hub-notice" role="status">{tr("正在测速：{0}/{1}", progress.completed, progress.total)}</p>}
      {summary && <p className="hub-notice" role="status">{summary}</p>}
      <div className="hub-batch-bar">
        <div>
          <strong>批量创建代理</strong>
          <p className="field-help">勾选节点后一次创建多个单节点代理；全选可覆盖所有订阅来源。</p>
          {selectable(nodes).length === 0 && <p className="hub-warning">所有节点都已被代理使用；删除代理后才能再次选择。</p>}
        </div>
        <div className="hub-row-form hub-select-actions">
        <button className="quiet-button" type="button" disabled={!selectable(shown).length} onClick={() => setSelectedNodes(new Set(selectable(shown)))}>{tr("全选当前筛选结果")} ({selectable(shown).length})</button>
        <button className="quiet-button" type="button" disabled={!selectable(nodes).length} onClick={() => setSelectedNodes(new Set(selectable(nodes)))}>{tr("全选")} ALL</button>
        <button className="quiet-button" type="button" disabled={!selectedNodes.size} onClick={() => setSelectedNodes(new Set())}>{tr("清空选择")}</button>
        <button className="primary" type="button" disabled={!selectedNodes.size || !!busy} onClick={createSelected}>
          {busy === "batch-create" ? <LoaderCircle size={14} className="spin" /> : <Plus size={14} />}批量创建代理 ({selectedNodes.size})
        </button>
        </div>
      </div>
      {batchResult && (
        <p className="hub-notice" role="status">
          <Check size={14} aria-hidden="true" /> {batchResult.created?.length || 0}
          {batchResult.failed?.length ? ` / ${batchResult.failed.length}` : ""}
        </p>
      )}
      {batchResult?.failed?.length > 0 && (
        <div className="hub-callout">
          <strong>{tr("操作失败：{0}", "")}</strong>
          <ul>
            {batchResult.failed.map(item => <li key={item.node_id}>{item.node_name || item.node_id}：{localizeBackendMessage(item.error, tr)}</li>)}
          </ul>
        </div>
      )}
      {shown.length === 0 && <p className="field-help">{tr("没有匹配的节点。")}</p>}
      {groups.map(group => (
        <div key={group.code} className="hub-node-group">
          <h3>{group.flag} {group.label} <span className="hub-meta-inline">{group.nodes.length}</span></h3>
          <ul className="hub-list hub-nodes">
            {group.nodes.map(n => (
              <li className="hub-item" key={n.id}>
                <div className="hub-item-main">
                  <input className="hub-node-check" type="checkbox" aria-label={`Select ${n.name}`}
                    checked={selectedNodes.has(n.id)} disabled={Boolean(n.problem || n.blocked_reason || n.relay_required || n.used_by?.length)}
                    onChange={() => toggleNode(n.id)} />
                  <div className="hub-item-info">
                    <strong>{n.name}</strong>
                    <span className="hub-meta">{`${n.type} · ${n.source}`}{n.server ? ` · ${n.server}:${n.port}` : ""}{n.used_by?.length ? ` · ${tr("代理 {0}", n.used_by.join("、"))}` : ""}</span>
                    {n.blocked_reason ? <span className="hub-warning">{localizeBackendMessage(n.blocked_reason, tr)}</span>
                      : n.relay_required ? <span className="hub-meta">{tr("需要中转：只能用作代理链中中转之后的一跳")}</span> : null}
                    {delays[n.id]?.reason && <span className="hub-warning">{localizeBackendMessage(delays[n.id].reason, tr)}</span>}
                  </div>
                  <div className="hub-actions">
                    {!n.problem && !n.blocked_reason && <button className="quiet-button" disabled={!canTest || testing} title={delays[n.id]?.reason ? localizeBackendMessage(delays[n.id].reason, tr) : undefined} onClick={() => measure(n.id)}><Activity size={14} />{delays[n.id]?.label || tr("测速")}</button>}
                    {!n.remote && <button className="icon-button" aria-label={tr("编辑节点地址")} title={tr("编辑节点地址")} disabled={!!busy}
                      onClick={() => setEdit({ source: n.source_id, node: n.id, server: String(n.server || ""), port: String(n.port || "") })}><Pencil size={15} /></button>}
                  </div>
                </div>
                {edit?.node === n.id && (
                  <form className="hub-item-form" onSubmit={saveNode}>
                    <input aria-label={tr("服务器地址")} value={edit.server} onChange={e => setEdit({ ...edit, server: e.target.value })} />
                    <input aria-label={tr("端口")} inputMode="numeric" className="hub-port-input" value={edit.port} onChange={e => setEdit({ ...edit, port: e.target.value.replace(/\D/g, "") })} />
                    <p className="field-help">{tr("只修改地址和端口，认证信息和协议参数保持导入时的设置。保存前代理核心会检查节点。")}</p>
                    <div className="hub-form-actions">
                      <button className="quiet-button" type="button" onClick={() => setEdit(null)}>{tr("取消")}</button>
                      <button className="primary" type="submit" disabled={!!busy || !edit.server.trim() || !edit.port}>{tr("保存")}</button>
                    </div>
                  </form>
                )}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </section>
  );
}

// ---- configurations of other proxy programs ----

function LocalImport({ send, busy, sources }) {
  const tr = useTranslation();
  const [configs, setConfigs] = useState([]), [loading, setLoading] = useState(true), [error, setError] = useState("");
  const [imported, setImported] = useState({});
  const alive = useRef(true);
  const detect = async () => {
    setLoading(true); setError("");
    try {
      const reply = await hubApi("/proxies/local-configs");
      if (alive.current) setConfigs(reply.configs || []);
    } catch (e) {
      if (alive.current) setError(e.message);
    } finally {
      if (alive.current) setLoading(false);
    }
  };
  useEffect(() => { detect(); return () => { alive.current = false; }; }, []);
  return (
    <section className="local-config-import" aria-label={tr("导入本机代理配置")}>
      <div className="local-config-heading"><h4>{tr("从已有代理软件导入节点")}</h4><button type="button" disabled={!!busy || loading} onClick={detect}><RefreshCw size={14} />{tr("重新检测")}</button></div>
      <p>{tr("自动查找这台电脑里已保存的代理配置。导入后由 Cage 独立连接，原软件的配置会保留。")}</p>
      {loading ? <p role="status"><LoaderCircle size={16} className="spin" />{tr("正在查找本机配置…")}</p>
        : error ? <p role="alert" className="local-config-error">{localizeBackendMessage(error, tr)}</p>
        : configs.length ? (
          <ul className="local-config-list">
            {configs.map(config => (
              (() => {
                const alreadyImported = Boolean(config.source_id && sources.some(source => source.id === config.source_id));
                const done = imported[config.id] || alreadyImported;
                return <li key={config.id}>
                  <div>
                    <strong>{config.client} · {tr(config.name)}</strong>
                    <p>{[config.current && tr("当前配置"), ...(config.error ? [localizeBackendMessage(config.error, tr)] : [tr("{0} 个可导入节点", config.nodes), config.skipped && tr("{0} 个节点不兼容", config.skipped), config.refreshable ? tr("保留订阅链接，可手动更新") : tr("本地副本")])].filter(Boolean).join(" · ")}</p>
                    {config.warning && <p className="local-config-warning">{localizeBackendMessage(config.warning, tr)}</p>}
                  </div>
                  <button type="button" disabled={!!busy || Boolean(config.error) || done}
                    onClick={() => send("local-" + config.id, { action: "import-local", id: config.id }, reply => {
                      setImported(v => ({ ...v, [config.id]: true }));
                      return tr("已导入来源“{0}”，{1} 个节点。", reply.name, reply.node_count);
                    })}>
                    {done ? <><Check size={14} />{tr("已导入")}</> : busy === "local-" + config.id ? <LoaderCircle size={14} className="spin" /> : tr("导入此配置")}
                  </button>
                </li>;
              })()
            ))}
          </ul>
        ) : <p role="status">{tr("还没有找到可导入的配置。你可以使用下方“添加来源”，粘贴订阅链接或选择配置文件。")}</p>}
    </section>
  );
}

// ---- sources ----

function ViaSelect({ proxies, value, onChange }) {
  const tr = useTranslation();
  return (
    <select aria-label={tr("下载方式")} value={value} onChange={e => onChange(e.target.value)}>
      <option value="">{tr("经本机网络下载")}</option>
      {proxies.map(p => <option key={p.id} value={p.id}>{tr("经代理“{0}”下载", p.name)}</option>)}
    </select>
  );
}

export function SourcesTab({ status, send, busy }) {
  const tr = useTranslation();
  const sources = status.sources || [];
  const proxies = (status.proxies || []).filter(p => !p.problem);
  const [kind, setKind] = useState("url");
  const [name, setName] = useState(""), [url, setURL] = useState(""), [content, setContent] = useState("");
  const [interval, setInterval_] = useState("24"), [via, setVia] = useState(""), [reading, setReading] = useState(false);
  const [form, setForm] = useState(null); // { id, kind: edit | refresh | delete, ... }

  const add = event => {
    event.preventDefault();
    const body = { action: "source-add", name: name.trim(), interval_hours: kind === "url" ? Number(interval) || 0 : 0 };
    if (kind === "url") Object.assign(body, { url: url.trim(), via });
    else body.content = content;
    send("source", body, reply => {
      setName(""); setURL(""); setContent("");
      return tr("已导入来源“{0}”，{1} 个节点。", reply.name, reply.node_count);
    });
  };
  const submit = event => {
    event.preventDefault();
    if (form.kind === "edit") {
      send(form.id, { action: "source-edit", source: form.id, name: form.name.trim(), url: form.url.trim(), interval_hours: Number(form.interval) || 0 }, () => { setForm(null); });
    } else if (form.kind === "refresh") {
      send(form.id, { action: "source-refresh", source: form.id, content: form.content }, reply => { setForm(null); return refreshed(reply); });
    } else if (form.kind === "delete") {
      send(form.id, { action: "source-remove", source: form.id }, () => { setForm(null); });
    }
  };
  const refreshed = reply => reply.pruned
    ? tr("已更新来源“{0}”，{1} 个节点；已从中转组移除 {2} 个下线节点。", reply.name, reply.node_count, reply.pruned)
    : tr("已更新来源“{0}”，{1} 个节点。", reply.name, reply.node_count);
  const when = time => time && !time.startsWith("0001") ? new Date(time).toLocaleString(activeInterfaceLanguage()) : tr("从未");

  return (
    <>
      <LocalImport send={send} busy={busy} sources={sources} />
      <section className="hub-section">
        <h2>{tr("添加来源")}</h2>
        <form className="hub-source-form" onSubmit={add}>
          <div className="hub-row-form">
            <input aria-label={tr("来源名称")} placeholder={tr("来源名称")} maxLength={100} value={name} onChange={e => setName(e.target.value)} />
            <select aria-label={tr("来源类型")} value={kind} onChange={e => setKind(e.target.value)}>
              <option value="url">{tr("订阅链接")}</option>
              <option value="content">{tr("配置文件或分享链接")}</option>
            </select>
          </div>
          {kind === "url" ? (
            <>
              <input aria-label={tr("订阅链接")} placeholder="https://…" value={url} onChange={e => setURL(e.target.value)} />
              <div className="hub-row-form">
                <select aria-label={tr("更新间隔")} value={interval} onChange={e => setInterval_(e.target.value)}>
                  {intervals.map(([v, label]) => <option value={v} key={v}>{tr(label)}</option>)}
                </select>
                <ViaSelect proxies={proxies} value={via} onChange={setVia} />
              </div>
            </>
          ) : (
            <ProxyYAMLInput content={content} disabled={!!busy} onReadingChange={setReading} onContentChange={setContent} onFileRead={(_, text) => setContent(text)} />
          )}
          <p className="field-help">{tr("导入前，代理核心会检查每个节点。订阅按更新间隔自动更新；节点按名称保持编号，使用它们的代理不受影响。")}</p>
          <div className="hub-form-actions">
            <button className="primary" type="submit" disabled={!!busy || reading || !name.trim() || (kind === "url" ? !url.trim() : !content.trim())}>
              {busy === "source" ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("导入并验证")}
            </button>
          </div>
        </form>
      </section>

      <section className="hub-section">
        <h2>{tr("来源")}</h2>
        {sources.length === 0 ? <p className="field-help">{tr("还没有来源。")}</p> : (
          <ul className="hub-list">
            {sources.map(src => {
              const editing = form?.id === src.id ? form : null;
              return (
                <li className="hub-item" key={src.id} data-source={src.name}>
                  <div className="hub-item-main">
                    <Laptop size={16} aria-hidden="true" className="hub-source-icon" />
                    <div className="hub-item-info">
                      <strong>{src.name}</strong>
                      <span className="hub-meta">
                        {tr("{0} 个节点", src.node_count)} · {src.remote ? `${tr("订阅")} ${src.host || ""}` : tr("本地副本")}
                        {src.remote && ` · ${tr(intervals.find(([v]) => v === src.interval_hours)?.[1] || "仅手动更新")}`}
                        {` · ${tr("更新于 {0}", when(src.updated_at))}`}
                      </span>
                      {src.usage && <span className="hub-meta">{src.usage}</span>}
                      {src.skipped?.length > 0 && <span className="hub-meta">{tr("{0} 个节点不兼容", src.skipped.length)}</span>}
                      {src.error && <span className="hub-warning">{localizeBackendMessage(src.error, tr)}</span>}
                    </div>
                    <div className="hub-actions">
                      <button className="quiet-button" disabled={!!busy} onClick={() => src.remote
                        ? setForm({ id: src.id, kind: "refresh-remote", via: "" })
                        : setForm({ id: src.id, kind: "refresh", content: "" })}>
                        {busy === src.id ? <LoaderCircle size={14} className="spin" /> : <RefreshCw size={14} />}{tr("更新")}
                      </button>
                      <button className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={!!busy}
                        onClick={() => setForm({ id: src.id, kind: "edit", name: src.name, url: "", interval: String(src.interval_hours), remote: src.remote })}><Pencil size={15} /></button>
                      <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy} onClick={() => setForm({ id: src.id, kind: "delete" })}><Trash2 size={15} /></button>
                    </div>
                  </div>
                  {editing && editing.kind === "refresh-remote" && (
                    <div className="hub-item-form">
                      <ViaSelect proxies={proxies} value={editing.via} onChange={value => setForm({ ...editing, via: value })} />
                      <div className="hub-form-actions">
                        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                        <button className="primary" type="button" disabled={!!busy}
                          onClick={() => send(src.id, { action: "source-refresh", source: src.id, via: editing.via }, reply => { setForm(null); return refreshed(reply); })}>{tr("更新")}</button>
                      </div>
                    </div>
                  )}
                  {editing && editing.kind !== "refresh-remote" && (
                    <form className="hub-item-form hub-item-form-wide" onSubmit={submit}>
                      {editing.kind === "edit" && (
                        <>
                          <input aria-label={tr("来源名称")} maxLength={100} value={editing.name} onChange={e => setForm({ ...editing, name: e.target.value })} />
                          {editing.remote && (
                            <>
                              <input aria-label={tr("新的订阅链接")} placeholder={tr("新的订阅链接（留空则不变）")} value={editing.url} onChange={e => setForm({ ...editing, url: e.target.value })} />
                              <select aria-label={tr("更新间隔")} value={editing.interval} onChange={e => setForm({ ...editing, interval: e.target.value })}>
                                {intervals.map(([v, label]) => <option value={v} key={v}>{tr(label)}</option>)}
                              </select>
                            </>
                          )}
                        </>
                      )}
                      {editing.kind === "refresh" && (
                        <>
                          <p className="field-help">{tr("用新的配置更新这个本地来源。同名节点保持编号，使用它们的代理不受影响。")}</p>
                          <ProxyYAMLInput content={editing.content} disabled={!!busy} onReadingChange={setReading} onContentChange={value => setForm(f => ({ ...f, content: value }))} onFileRead={(_, text) => setForm(f => ({ ...f, content: text }))} />
                        </>
                      )}
                      {editing.kind === "delete" && <p className="field-help">{tr("删除来源“{0}”及其全部节点？正在被代理使用的来源不能删除。", src.name)}</p>}
                      <div className="hub-form-actions">
                        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                        {editing.kind === "delete"
                          ? <button className="primary danger" type="submit" disabled={!!busy}>{tr("确认删除")}</button>
                          : <button className="primary" type="submit" disabled={!!busy || reading || (editing.kind === "edit" ? !editing.name.trim() : !editing.content.trim())}>{tr("保存")}</button>}
                      </div>
                    </form>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </>
  );
}
