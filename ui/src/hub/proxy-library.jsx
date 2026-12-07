import React, { useEffect, useMemo, useRef, useState } from "react";
import { Activity, Check, Laptop, LoaderCircle, Pencil, Plus, RefreshCw, Search, Trash2, X } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { groupNodesByRegion } from "../proxy-region.mjs";
import { ProxyYAMLInput } from "../proxy-yaml-input";
import { hubApi } from "./api.mjs";
import {
  filterAndSortNodes,
  isNodeCreatable,
  isNodeTestable,
  nodeFilterCounts,
} from "./proxy-nodes-model.mjs";
import "../local-config-import.css";

const intervals = [[0, "仅手动更新"], [1, "每小时"], [6, "每 6 小时"], [24, "每天"], [168, "每周"]];

// ---- nodes ----

export function NodesTab({
  status,
  send,
  busy,
  setError,
  delays = {},
  onDelay = () => {},
  onViewExits = () => {},
  onSources = () => {},
}) {
  const tr = useTranslation();
  const lang = activeInterfaceLanguage();
  const [summary, setSummary] = useState(""), [testing, setTesting] = useState(false);
  const [progress, setProgress] = useState(null);
  const [edit, setEdit] = useState(null); // { source, node, server, port }
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState("all");
  const [sourceFilter, setSourceFilter] = useState("");
  const [sortBy, setSortBy] = useState("region");
  const [selectedNodes, setSelectedNodes] = useState(new Set());
  const [batchResult, setBatchResult] = useState(null);
  const mountedRef = useRef(true);
  const cancelTestRef = useRef(false);
  const masterCheckRef = useRef(null);
  useEffect(() => () => { mountedRef.current = false; }, []);

  const sources = useMemo(() => status.sources || [], [status.sources]);
  const nodes = useMemo(
    () => sources.flatMap(src => src.nodes.map(n => ({ ...n, remote: src.remote }))),
    [sources],
  );
  const counts = useMemo(() => nodeFilterCounts(nodes), [nodes]);
  const shown = useMemo(
    () => filterAndSortNodes(nodes, { query: filter, statusFilter, sourceFilter, sortBy, delays }),
    [nodes, filter, statusFilter, sourceFilter, sortBy, delays],
  );
  const groups = useMemo(
    () => (sortBy === "region" ? groupNodesByRegion(shown, lang) : []),
    [shown, sortBy, lang],
  );
  const canTest = Boolean(status.core_available);
  const visibleCreatable = useMemo(() => shown.filter(isNodeCreatable), [shown]);
  const allVisibleSelected = shown.length > 0 && shown.every(n => selectedNodes.has(n.id));
  const someVisibleSelected = shown.some(n => selectedNodes.has(n.id));
  const selectedList = useMemo(() => nodes.filter(n => selectedNodes.has(n.id)), [nodes, selectedNodes]);
  const selectedTestable = useMemo(() => selectedList.filter(isNodeTestable), [selectedList]);
  const selectedCreatable = useMemo(() => selectedList.filter(isNodeCreatable), [selectedList]);

  useEffect(() => {
    const validIDs = new Set(nodes.map(n => n.id));
    setSelectedNodes(current => {
      let changed = false;
      const next = new Set();
      for (const id of current) {
        if (validIDs.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : current;
    });
  }, [nodes]);

  useEffect(() => {
    if (masterCheckRef.current) {
      masterCheckRef.current.indeterminate = someVisibleSelected && !allVisibleSelected;
    }
  }, [someVisibleSelected, allVisibleSelected]);

  const measure = async (id, quiet = false) => {
    if (mountedRef.current) onDelay(id, { label: "…" });
    try {
      const reply = await hubApi("/proxies", { action: "delay", node: id });
      if (mountedRef.current) onDelay(id, { label: `${reply.delay} ms`, ms: reply.delay });
      return true;
    } catch (e) {
      if (mountedRef.current) {
        onDelay(id, { label: tr("失败"), reason: e.message });
        if (!quiet) setError(e.message);
      }
      return false;
    }
  };
  const measureSelected = async () => {
    if (testing) {
      cancelTestRef.current = true;
      return;
    }
    const queue = selectedTestable.map(n => n.id);
    const total = queue.length;
    if (!total) return;
    cancelTestRef.current = false;
    setTesting(true);
    setError("");
    setSummary("");
    setProgress({ completed: 0, total });
    let ok = 0, failed = 0, completed = 0;
    const worker = async () => {
      while (mountedRef.current && !cancelTestRef.current && queue.length) {
        if (await measure(queue.shift(), true)) ok++;
        else failed++;
        completed++;
        if (mountedRef.current) setProgress({ completed, total });
      }
    };
    await Promise.all(Array.from({ length: Math.min(6, total) }, worker));
    if (!mountedRef.current) return;
    const stopped = cancelTestRef.current;
    setTesting(false);
    setProgress(null);
    if (stopped) {
      setSummary(tr("已停止测速：已完成 {0}/{1}（{2} 个可用，{3} 个失败）。", completed, total, ok, failed));
    } else {
      setSummary(failed
        ? tr("测速完成：{0} 个可用，{1} 个失败。", ok, failed)
        : tr("测速完成：全部 {0} 个节点可用。", ok));
    }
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
  const toggleSelectAllVisible = () => setSelectedNodes(current => {
    const next = new Set(current);
    if (allVisibleSelected) {
      for (const n of shown) next.delete(n.id);
    } else {
      for (const n of shown) next.add(n.id);
    }
    return next;
  });
  const createSelected = async () => {
    const ids = selectedCreatable.map(n => n.id);
    if (!ids.length) return;
    setBatchResult(null);
    const reply = await send("batch-create", { action: "batch-create", nodes: ids });
    if (reply) {
      setBatchResult(reply);
      const idSet = new Set(ids);
      setSelectedNodes(current => {
        const next = new Set(current);
        for (const id of idSet) next.delete(id);
        return next;
      });
    }
  };

  const renderNodeRow = n => (
    <li className="hub-item proxy-item-compact" key={n.id}>
      <div className="hub-item-main">
        <input
          className="hub-node-check"
          type="checkbox"
          aria-label={tr("选择节点 {0}", n.name)}
          checked={selectedNodes.has(n.id)}
          onChange={() => toggleNode(n.id)}
        />
        <div className="hub-item-info">
          <strong>{n.name}</strong>
          <span className="hub-meta">{`${n.type} · ${n.source}`}{n.server ? ` · ${n.server}:${n.port}` : ""}{n.used_by?.length ? ` · ${tr("代理 {0}", n.used_by.join("、"))}` : ""}</span>
          {n.blocked_reason ? <span className="hub-warning">{localizeBackendMessage(n.blocked_reason, tr)}</span>
            : n.relay_required ? <span className="hub-meta">{tr("需要中转：只能用作代理链中中转之后的一跳")}</span> : null}
          {delays[n.id]?.reason && <span className="hub-warning">{localizeBackendMessage(delays[n.id].reason, tr)}</span>}
        </div>
        <div className="hub-actions">
          {!n.problem && !n.blocked_reason && (
            <button
              className="quiet-button"
              type="button"
              disabled={!canTest || testing}
              title={delays[n.id]?.reason ? localizeBackendMessage(delays[n.id].reason, tr) : undefined}
              onClick={() => measure(n.id)}
            >
              <Activity size={14} />{delays[n.id]?.label || tr("测速")}
            </button>
          )}
          {!n.remote && (
            <button
              className="icon-button"
              type="button"
              aria-label={tr("编辑节点地址")}
              title={tr("编辑节点地址")}
              disabled={!!busy}
              onClick={() => setEdit({ source: n.source_id, node: n.id, server: String(n.server || ""), port: String(n.port || "") })}
            >
              <Pencil size={15} />
            </button>
          )}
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
  );

  if (nodes.length === 0) {
    return (
      <div className="hub-callout proxy-slim-callout">
        <span>{tr("还没有节点。请在「订阅」中导入订阅、配置或已有代理软件的节点。")}</span>
        <button className="quiet-button" type="button" onClick={onSources}>{tr("前往订阅")}</button>
      </div>
    );
  }
  return (
    <section className="hub-section proxy-exits-section">
      <div className="proxy-toolbar">
        <label className="proxy-search-box">
          <Search size={14} aria-hidden="true" />
          <input
            aria-label={tr("搜索节点")}
            placeholder={tr("搜索节点、协议、地址或来源")}
            value={filter}
            onChange={e => setFilter(e.target.value)}
          />
          {filter && (
            <button type="button" className="icon-button proxy-search-clear" aria-label={tr("清空筛选")} onClick={() => setFilter("")}>
              <X size={13} />
            </button>
          )}
        </label>
        <select aria-label={tr("筛选状态")} value={statusFilter} onChange={e => setStatusFilter(e.target.value)}>
          <option value="all">{tr("全部 ({0})", counts.all)}</option>
          <option value="free">{tr("可建代理 ({0})", counts.free)}</option>
          <option value="used">{tr("已用出口 ({0})", counts.used)}</option>
          <option value="problem">{tr("异常或受限 ({0})", counts.problem)}</option>
        </select>
        {sources.length > 1 && (
          <select aria-label={tr("筛选来源")} value={sourceFilter} onChange={e => setSourceFilter(e.target.value)}>
            <option value="">{tr("全部来源 ({0})", counts.all)}</option>
            {sources.map(src => (
              <option key={src.id} value={src.id}>{`${src.name} (${src.nodes.length})`}</option>
            ))}
          </select>
        )}
        <select aria-label={tr("排序方式")} value={sortBy} onChange={e => setSortBy(e.target.value)}>
          <option value="region">{tr("按地区分组")}</option>
          <option value="delay">{tr("按延迟")}</option>
          <option value="name">{tr("按名称")}</option>
          <option value="protocol">{tr("按协议")}</option>
        </select>
        <div className="proxy-toolbar-actions">
          {counts.free === 0 && (
            <button
              className="quiet-button"
              type="button"
              title={tr("所有节点都已用作代理出口；删除代理后才能再次选择。")}
              onClick={onSources}
            >
              {tr("导入更多订阅")}
            </button>
          )}
        </div>
      </div>

      <div className="proxy-batch-strip">
        <div className="proxy-batch-left">
          <label className="proxy-batch-select">
            <input
              ref={masterCheckRef}
              className="hub-node-check"
              type="checkbox"
              checked={allVisibleSelected}
              disabled={!!busy || testing || shown.length === 0}
              onChange={toggleSelectAllVisible}
            />
            <span>
              {selectedNodes.size > 0
                ? tr("已选 {0} 个节点", selectedNodes.size)
                : tr("全选 ({0})", shown.length)}
            </span>
          </label>
          <span className="proxy-batch-summary">
            {selectedNodes.size > 0
              ? tr("其中 {0} 个可建代理", selectedCreatable.length)
              : tr("共 {0} 个，{1} 个可建代理", nodes.length, counts.free)}
          </span>
          {visibleCreatable.length > 0 && visibleCreatable.length < shown.length && (
            <button
              className="quiet-button proxy-batch-idle-btn"
              type="button"
              disabled={!!busy || testing}
              onClick={() => setSelectedNodes(new Set(visibleCreatable.map(n => n.id)))}
            >
              {tr("仅选可建代理 ({0})", visibleCreatable.length)}
            </button>
          )}
        </div>
        <div className="proxy-batch-actions">
          <button
            className="quiet-button"
            type="button"
            disabled={!canTest || (!testing && selectedTestable.length === 0) || (!!busy && !testing)}
            title={!canTest ? tr("代理核心不可用") : !status.running ? tr("测速时会临时启动独立核心") : undefined}
            onClick={measureSelected}
          >
            {testing ? <LoaderCircle size={14} className="spin" /> : <Activity size={14} />}
            {testing && progress
              ? tr("停止测速 ({0}/{1})", progress.completed, progress.total)
              : selectedTestable.length > 0
                ? tr("测速 ({0})", selectedTestable.length)
                : tr("测速")}
          </button>
          <button
            className={selectedCreatable.length > 0 ? "primary" : "quiet-button"}
            type="button"
            disabled={selectedCreatable.length === 0 || !!busy || testing}
            title={selectedNodes.size > 0 && selectedCreatable.length === 0 ? tr("所选节点均已用作代理出口或不可直连，无法创建单节点代理") : undefined}
            onClick={createSelected}
          >
            {busy === "batch-create" ? <LoaderCircle size={14} className="spin" /> : <Plus size={14} />}
            {selectedCreatable.length > 0 ? tr("创建代理 ({0})", selectedCreatable.length) : tr("创建代理")}
          </button>
        </div>
      </div>

      {!canTest && <p className="hub-warning">{tr("代理核心不可用，无法测速；请检查随附的 mihomo 是否安装完整。")}</p>}
      {summary && <p className="hub-notice" role="status">{summary}</p>}
      {batchResult && (
        <div className="hub-callout proxy-slim-callout" role="status">
          <span>
            <Check size={14} aria-hidden="true" />{" "}
            {batchResult.failed?.length
              ? tr("已创建 {0} 个代理，{1} 个失败", batchResult.created?.length || 0, batchResult.failed.length)
              : tr("已创建 {0} 个代理", batchResult.created?.length || 0)}
          </span>
          {(batchResult.created?.length || 0) > 0 && (
            <button type="button" className="quiet-button" onClick={onViewExits}>{tr("查看代理")}</button>
          )}
        </div>
      )}
      {batchResult?.failed?.length > 0 && (
        <div className="hub-callout">
          <strong>{tr("操作失败：{0}", "")}</strong>
          <ul>
            {batchResult.failed.map(item => <li key={item.node_id}>{item.node_name || item.node_id}：{localizeBackendMessage(item.error, tr)}</li>)}
          </ul>
        </div>
      )}
      {shown.length === 0 ? (
        <div className="hub-callout proxy-slim-callout">
          <span>{tr("没有匹配的节点。")}</span>
          <button
            className="quiet-button"
            type="button"
            onClick={() => { setFilter(""); setStatusFilter("all"); setSourceFilter(""); }}
          >
            {tr("重置筛选")}
          </button>
        </div>
      ) : sortBy === "region" ? (
        groups.map(group => (
          <div key={group.code} className="hub-node-group">
            <h3>{group.flag} {group.label} <span className="hub-meta-inline">{group.nodes.length}</span></h3>
            <ul className="hub-list hub-nodes">
              {group.nodes.map(renderNodeRow)}
            </ul>
          </div>
        ))
      ) : (
        <ul className="hub-list hub-nodes">
          {shown.map(renderNodeRow)}
        </ul>
      )}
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
