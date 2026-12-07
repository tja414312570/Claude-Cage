import React, { useEffect, useMemo, useRef, useState } from "react";
import { Activity, ChevronDown, ChevronUp, Globe2, LoaderCircle, Pencil, Plus, Search, ShieldCheck, Trash2, X } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { ExitPolicyFields } from "../exit-policy";
import { canonicalExitPolicy } from "../safety-state.mjs";
import { nodeHop, serializeHopsForAPI } from "../proxy-route.mjs";
import { hubApi } from "./api.mjs";
import { RouteEditor, hopsFromProxy, routeValid } from "./route-editor";
import {
  exitDelayMs,
  filterAndSortProxies,
  proxyFilterCounts,
  proxyVerification,
  selectEnsureExitQueue,
} from "./proxy-exits-model.mjs";

export function routeSummary(tr, p) {
  const hops = p.route || [];
  if (hops.length <= 1) return tr("节点 {0}", p.node_name || p.node);
  return hops.map(hop => hop.relay
    ? (hop.active_node_name ? `${hop.source_name || tr("中转组")} (${hop.active_node_name})` : hop.source_name || tr("中转组") + ` ×${hop.candidate_count || hop.relay.node_ids?.length || 0}`)
    : hop.node_name || hop.node_id).join(" → ");
}

export function policySummary(tr, p) {
  if (!p.exit_policy_saved) return tr("出口规则：首次检查时绑定");
  const rule = p.exit_policy;
  if (rule.mode === "static") return rule.ip ? tr("出口规则：静态 IP {0}", rule.ip) : tr("出口规则：静态 IP（首次检查时绑定）");
  if (rule.scope === "any") return tr("出口规则：动态 IP，不限地区（中国大陆除外）");
  const place = [rule.country_code, rule.region, rule.city].filter(Boolean).join(" · ");
  return tr("出口规则：动态 IP，限 {0}", place || tr("首次检查时绑定"));
}

function stateLabel(tr, state) {
  return state === "passed" ? tr("通过") : state === "failed" ? tr("不通过") : state === "unbound" ? tr("尚未绑定") : tr("无法确认");
}

function Verification({ result }) {
  const tr = useTranslation();
  const place = [result.country, result.region, result.city].filter(Boolean).join(" · ");
  const org = result.network?.organization || result.network?.isp || "";
  const asn = result.network?.asn ? `AS${result.network.asn}` : "";
  const network = [asn && !org.startsWith(asn) ? asn : "", org].filter(Boolean).join(" ");
  return (
    <div className="hub-verify" role="status">
      <strong><code>{result.ip}</code> {place}</strong>
      {network && <span className="hub-meta">{network}</span>}
      <span className={`hub-badge ${result.country_state}`}>{tr("国家检查：{0}", stateLabel(tr, result.country_state))}</span>
      <span className={`hub-badge ${result.policy_state}`}>{tr("出口规则：{0}", stateLabel(tr, result.policy_state))}</span>
      {result.country_message && <span className="hub-meta">{localizeBackendMessage(result.country_message, tr)}</span>}
      {result.policy_message && <span className="hub-meta">{localizeBackendMessage(result.policy_message, tr)}</span>}
      {result.location_error && <span className="hub-warning">{localizeBackendMessage(result.location_error, tr)}</span>}
    </div>
  );
}

export function ExitsTab({
  status,
  send,
  busy,
  setError,
  active = true,
  nodeDelays = {},
  onNodeDelay = () => {},
  exitDelays = {},
  onExitDelay = () => {},
  verified = {},
  onVerified = () => {},
  onBatch = () => {},
  onSources = () => {},
}) {
  const tr = useTranslation();
  const sources = status.sources || [];
  const proxies = status.proxies || [];
  const nodeCount = status.node_count || 0;
  const freeNodeCount = useMemo(
    () => sources.flatMap(src => src.nodes).filter(n => !n.blocked_reason && !(n.exit_used_by ?? n.used_by)?.length).length,
    [sources],
  );
  const [name, setName] = useState(""), [hops, setHops] = useState([nodeHop("")]);
  const [showCreate, setShowCreate] = useState(false);
  const [form, setForm] = useState(null); // { id, kind: edit | policy | delete, ... }
  const [query, setQuery] = useState("");
  const [filterMode, setFilterMode] = useState("all");
  const [sortBy, setSortBy] = useState("default");
  const [selectedProxies, setSelectedProxies] = useState(new Set());
  const [batchConfirm, setBatchConfirm] = useState(false);
  const [deleteResult, setDeleteResult] = useState(null);
  const [verifying, setVerifying] = useState("");
  const [expandedDetails, setExpandedDetails] = useState({});
  const [batchTesting, setBatchTesting] = useState(false);
  const [batchVerifying, setBatchVerifying] = useState(false);
  const [batchProgress, setBatchProgress] = useState(null);

  const mountedRef = useRef(true);
  const batchCancelRef = useRef(false);
  const masterCheckRef = useRef(null);
  const ensuringRef = useRef(new Set());
  const attemptedEnsureRef = useRef(new Set());

  useEffect(() => () => {
    mountedRef.current = false;
    batchCancelRef.current = true;
  }, []);

  // Drop selected IDs that no longer exist after status updates.
  useEffect(() => {
    const existing = new Set(proxies.map(p => p.id));
    setSelectedProxies(current => {
      if (current.size === 0) return current;
      let changed = false;
      const next = new Set();
      for (const id of current) {
        if (existing.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : current;
    });
  }, [proxies]);

  // Background exit verification: prioritize bound proxies, cap concurrency at 3,
  // cap batch at 12 per load cycle, and do not repeat failed/attempted keys on poll.
  useEffect(() => {
    if (!active || !status.running) return;
    const queue = selectEnsureExitQueue(proxies, attemptedEnsureRef.current, 12)
      .filter(item => !ensuringRef.current.has(item.proxy.id));
    if (queue.length === 0) return;

    let cursor = 0;
    const worker = async () => {
      while (mountedRef.current && cursor < queue.length) {
        const item = queue[cursor++];
        if (!item) return;
        const { proxy: p, key } = item;
        attemptedEnsureRef.current.add(key);
        ensuringRef.current.add(p.id);
        try {
          const info = await hubApi("/proxies", { action: "ensure-exit", proxy: p.id });
          if (mountedRef.current && info.verification) {
            onVerified(p.id, info.verification);
          }
        } catch {
          // Recorded in attemptedEnsureRef so polls do not flood the core.
        } finally {
          ensuringRef.current.delete(p.id);
        }
      }
    };
    Promise.all(Array.from({ length: Math.min(3, queue.length) }, worker));
  }, [active, status.running, proxies, onVerified]);

  const counts = useMemo(() => proxyFilterCounts(proxies, verified), [proxies, verified]);
  const visibleProxies = useMemo(
    () => filterAndSortProxies(proxies, { query, filterMode, sortBy, verified, exitDelays }),
    [proxies, query, filterMode, sortBy, verified, exitDelays],
  );
  const selectableProxies = useMemo(() => proxies.filter(p => !p.used_by?.length), [proxies]);
  const visibleSelectable = useMemo(() => visibleProxies.filter(p => !p.used_by?.length), [visibleProxies]);
  const allVisibleSelected = visibleProxies.length > 0 && visibleProxies.every(p => selectedProxies.has(p.id));
  const someVisibleSelected = visibleProxies.some(p => selectedProxies.has(p.id));
  const selectedList = useMemo(() => proxies.filter(p => selectedProxies.has(p.id)), [proxies, selectedProxies]);
  const selectedMeasurable = useMemo(() => selectedList.filter(p => !p.problem), [selectedList]);
  const selectedVerifiable = useMemo(() => selectedList.filter(p => !p.problem), [selectedList]);
  const selectedDeletable = useMemo(() => selectedList.filter(p => !p.used_by?.length), [selectedList]);

  useEffect(() => {
    if (masterCheckRef.current) {
      masterCheckRef.current.indeterminate = someVisibleSelected && !allVisibleSelected;
    }
  }, [someVisibleSelected, allVisibleSelected]);

  const toggleSelectAllVisible = () => {
    setBatchConfirm(false);
    setSelectedProxies(current => {
      const next = new Set(current);
      if (allVisibleSelected) {
        for (const p of visibleProxies) next.delete(p.id);
      } else {
        for (const p of visibleProxies) next.add(p.id);
      }
      return next;
    });
  };

  // An exit left unnamed takes its final node's name, made unique.
  const defaultName = () => {
    const exitID = hops.at(-1)?.node_id;
    const base = [...(sources.flatMap(s => s.nodes).find(x => x.id === exitID)?.name || "").trim()].slice(0, 56).join("") || tr("代理");
    const taken = new Set(proxies.map(p => p.name.toLowerCase()));
    let candidate = base;
    for (let i = 2; taken.has(candidate.toLowerCase()); i++) candidate = `${base} ${i}`;
    return candidate;
  };
  const create = event => {
    event.preventDefault();
    send("create", { action: "create", name: name.trim() || defaultName(), ...serializeHopsForAPI(hops) }, reply => {
      setName("");
      setHops([nodeHop("")]);
      setShowCreate(false);
      return tr("已新建代理“{0}”，端口 {1}。", reply.name, reply.port);
    });
  };
  const measure = async (p, quiet = false) => {
    onExitDelay(p.id, { label: "…", ms: null });
    try {
      const reply = await hubApi("/proxies", { action: "delay-proxy", proxy: p.id });
      if (mountedRef.current) onExitDelay(p.id, { label: `${reply.delay} ms`, ms: reply.delay });
      return true;
    } catch (e) {
      if (mountedRef.current) {
        onExitDelay(p.id, { label: tr("不可用"), ms: null });
        if (!quiet) setError(e.message);
      }
      return false;
    }
  };
  const measureSelected = async () => {
    if (batchTesting) {
      batchCancelRef.current = true;
      return;
    }
    const queue = selectedMeasurable;
    if (queue.length === 0) return;
    batchCancelRef.current = false;
    setBatchTesting(true);
    setError("");
    let completed = 0;
    const total = queue.length;
    setBatchProgress({ completed, total });
    let cursor = 0;
    const worker = async () => {
      while (mountedRef.current && !batchCancelRef.current && cursor < queue.length) {
        const p = queue[cursor++];
        await measure(p, true);
        completed++;
        if (mountedRef.current) setBatchProgress({ completed, total });
      }
    };
    await Promise.all(Array.from({ length: Math.min(4, queue.length) }, worker));
    if (mountedRef.current) {
      setBatchTesting(false);
      setBatchProgress(null);
    }
  };
  const verifySelected = async () => {
    if (batchVerifying) {
      batchCancelRef.current = true;
      return;
    }
    const queue = selectedVerifiable;
    if (queue.length === 0) return;
    batchCancelRef.current = false;
    setBatchVerifying(true);
    setError("");
    let completed = 0;
    const total = queue.length;
    setBatchProgress({ completed, total });
    let cursor = 0;
    const worker = async () => {
      while (mountedRef.current && !batchCancelRef.current && cursor < queue.length) {
        const p = queue[cursor++];
        try {
          const reply = await hubApi("/proxies", { action: "verify", proxy: p.id });
          if (mountedRef.current) onVerified(p.id, reply);
        } catch {
          // Keep batch verification moving; individual errors remain visible on verify button.
        }
        completed++;
        if (mountedRef.current) setBatchProgress({ completed, total });
      }
    };
    await Promise.all(Array.from({ length: Math.min(3, queue.length) }, worker));
    if (mountedRef.current) {
      setBatchVerifying(false);
      setBatchProgress(null);
    }
  };
  const verify = async p => {
    setVerifying(p.id);
    setError("");
    onVerified(p.id, undefined);
    try {
      const reply = await hubApi("/proxies", { action: "verify", proxy: p.id });
      if (mountedRef.current) {
        onVerified(p.id, reply);
        setExpandedDetails(prev => ({ ...prev, [p.id]: true }));
      }
      return reply;
    } catch (e) {
      if (mountedRef.current) setError(e.message);
      return null;
    } finally {
      if (mountedRef.current) setVerifying("");
    }
  };
  const editedRouteChanged = p => JSON.stringify(serializeHopsForAPI(form.hops)) !== JSON.stringify(serializeHopsForAPI(hopsFromProxy(p)));
  const submit = event => {
    event.preventDefault();
    const p = proxies.find(x => x.id === form.id);
    if (!p) return;
    if (form.kind === "edit") {
      const newName = form.name.trim();
      if (newName.toLowerCase() !== p.name.toLowerCase() && proxies.some(x => x.id !== p.id && x.name.toLowerCase() === newName.toLowerCase())) {
        setError(tr("已有名为“{0}”的代理", newName));
        return;
      }
      const saved = () => { setForm(null); return tr("已保存代理“{0}”。", newName); };
      const rename = () => hubApi("/proxies", { action: "rename", proxy: form.id, name: newName });
      if (!editedRouteChanged(p)) {
        send(form.id, { action: "rename", proxy: form.id, name: newName }, saved);
      } else {
        send(form.id, { action: "set-route", proxy: form.id, ...serializeHopsForAPI(form.hops) }, async () => {
          if (newName !== p.name) await rename();
          return saved();
        });
      }
    } else if (form.kind === "policy") {
      send(form.id, { action: "exit-policy", proxy: form.id, policy: form.policy }, () => {
        setForm(null);
        return tr("已保存出口规则。运行中的实例在下次启动时使用新规则。");
      });
    } else if (form.kind === "delete") {
      send(form.id, { action: "delete", proxy: form.id }, () => { setForm(null); });
    }
  };
  const deleteSelected = async () => {
    const ids = selectedDeletable.map(p => p.id);
    if (ids.length === 0) return;
    const reply = await send("batch-delete", { action: "batch-delete", proxies: ids },
      r => r.failed?.length
        ? tr("已删除 {0} 个代理，{1} 个失败", r.deleted?.length || 0, r.failed.length)
        : tr("已删除 {0} 个代理", r.deleted?.length || 0));
    if (!reply) return;
    setDeleteResult(reply);
    const deletedSet = new Set((reply.deleted || []).map(item => item.id));
    setSelectedProxies(current => {
      const next = new Set(current);
      for (const id of deletedSet) next.delete(id);
      return next;
    });
    setBatchConfirm(false);
  };

  const delayLabelOf = id => {
    const entry = exitDelays[id];
    if (!entry) return "";
    return typeof entry === "string" ? entry : entry.label || "";
  };

  return (
    <section className="hub-section proxy-exits-section">
      <div className="proxy-toolbar">
        <label className="proxy-search-box">
          <Search size={14} aria-hidden="true" />
          <input
            aria-label={tr("搜索代理")}
            placeholder={tr("搜索名称、端口、出口 IP、地区或实例")}
            value={query}
            onChange={e => setQuery(e.target.value)}
          />
          {query && (
            <button type="button" className="icon-button proxy-search-clear" aria-label={tr("清空筛选")} onClick={() => setQuery("")}>
              <X size={13} />
            </button>
          )}
        </label>
        <select aria-label={tr("筛选状态")} value={filterMode} onChange={e => setFilterMode(e.target.value)}>
          <option value="all">{tr("全部 ({0})", counts.all)}</option>
          <option value="in-use">{tr("使用中 ({0})", counts.inUse)}</option>
          <option value="idle">{tr("空闲可删 ({0})", counts.idle)}</option>
          <option value="problem">{tr("异常 ({0})", counts.problem)}</option>
          <option value="unverified">{tr("未验证 ({0})", counts.unverified)}</option>
        </select>
        <select aria-label={tr("排序方式")} value={sortBy} onChange={e => setSortBy(e.target.value)}>
          <option value="default">{tr("默认排序")}</option>
          <option value="name">{tr("按名称")}</option>
          <option value="port">{tr("按端口")}</option>
          <option value="delay">{tr("按延迟")}</option>
          <option value="used">{tr("按占用实例")}</option>
        </select>
        <div className="proxy-toolbar-actions">
          {freeNodeCount > 0 ? (
            <>
              <button className="quiet-button" type="button" disabled={!!busy} onClick={onBatch}>{tr("批量选择节点")}</button>
              <button className="primary" type="button" disabled={!!busy} onClick={() => setShowCreate(v => !v)}>
                <Plus size={14} />{tr("新建代理")}
              </button>
            </>
          ) : nodeCount > 0 && (
            <button
              className="quiet-button"
              type="button"
              title={tr("所有节点都已用作代理出口（中转节点可在链式代理中共享）。")}
              onClick={onSources}
            >
              {tr("导入更多订阅")}
            </button>
          )}
        </div>
      </div>

      {nodeCount === 0 && (
        <div className="hub-callout proxy-slim-callout">
          <span>{tr("先在「订阅」中导入节点，再新建代理。")}</span>
          <button className="quiet-button" type="button" onClick={onSources}>{tr("前往订阅")}</button>
        </div>
      )}

      {showCreate && freeNodeCount > 0 && (
        <form className="hub-create-form" onSubmit={create}>
          <div className="hub-section-heading">
            <div>
              <h2>{tr("新建代理")}</h2>
              <p className="field-help">{tr("每个代理是一个本机端口，经一个节点或一条代理链出网，有自己的密码。代理与实例无关；新建实例时选择一个代理，使用同一代理的实例共用这个端口。")}</p>
            </div>
          </div>
          <input aria-label={tr("代理名称")} placeholder={tr("代理名称")} maxLength={60} value={name} onChange={e => setName(e.target.value)} />
          {!name.trim() && hops.at(-1)?.node_id && <p className="field-help">{tr("名称留空时使用：{0}", defaultName())}</p>}
          <RouteEditor hops={hops} onChange={setHops} sources={sources} disabled={!!busy} idPrefix="new" delays={nodeDelays} onDelay={onNodeDelay} />
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" onClick={() => setShowCreate(false)}>{tr("取消")}</button>
            <button className="primary" type="submit" disabled={!!busy || !routeValid(hops, sources)}>
              {busy === "create" ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建代理")}
            </button>
          </div>
        </form>
      )}

      {proxies.length > 0 && (
        <div className="proxy-batch-strip">
          <div className="proxy-batch-left">
            <label className="proxy-batch-select">
              <input
                ref={masterCheckRef}
                className="hub-node-check"
                type="checkbox"
                checked={allVisibleSelected}
                disabled={!!busy || visibleProxies.length === 0}
                onChange={toggleSelectAllVisible}
              />
              <span>
                {selectedProxies.size > 0
                  ? tr("已选 {0} 个代理", selectedProxies.size)
                  : tr("全选 ({0})", visibleProxies.length)}
              </span>
            </label>
            <span className="proxy-batch-summary">
              {selectedProxies.size > 0
                ? tr("其中 {0} 个空闲可删", selectedDeletable.length)
                : tr("共 {0} 个，{1} 个空闲", proxies.length, selectableProxies.length)}
            </span>
            {visibleSelectable.length > 0 && visibleSelectable.length < visibleProxies.length && (
              <button
                className="quiet-button proxy-batch-idle-btn"
                type="button"
                disabled={!!busy}
                onClick={() => { setBatchConfirm(false); setSelectedProxies(new Set(visibleSelectable.map(p => p.id))); }}
              >
                {tr("仅选空闲 ({0})", visibleSelectable.length)}
              </button>
            )}
          </div>
          <div className="proxy-batch-actions">
            <button
              className="quiet-button"
              type="button"
              disabled={!status.core_available || (!batchTesting && selectedMeasurable.length === 0) || (!!busy && !batchTesting) || batchVerifying}
              onClick={measureSelected}
            >
              {batchTesting ? <LoaderCircle size={14} className="spin" /> : <Activity size={14} />}
              {batchTesting && batchProgress ? tr("测速中 {0}/{1}", batchProgress.completed, batchProgress.total) : tr("测速")}
            </button>
            <button
              className="quiet-button"
              type="button"
              disabled={!status.running || (!batchVerifying && selectedVerifiable.length === 0) || (!!busy && !batchVerifying) || batchTesting}
              onClick={verifySelected}
            >
              {batchVerifying ? <LoaderCircle size={14} className="spin" /> : <Globe2 size={14} />}
              {batchVerifying && batchProgress ? tr("验证中 {0}/{1}", batchProgress.completed, batchProgress.total) : tr("验证出口")}
            </button>
            <button
              className="quiet-button danger"
              type="button"
              disabled={selectedDeletable.length === 0 || !!busy || batchTesting || batchVerifying}
              title={selectedProxies.size > 0 && selectedDeletable.length === 0 ? tr("所选代理均被实例占用，不能删除") : undefined}
              onClick={() => setBatchConfirm(true)}
            >
              <Trash2 size={14} />{selectedDeletable.length > 0 ? tr("删除 ({0})", selectedDeletable.length) : tr("删除")}
            </button>
          </div>
        </div>
      )}

      {batchConfirm && (
        <div className="hub-callout">
          <span>{tr("将删除 {0} 个空闲代理，无法恢复。", selectedDeletable.length)}</span>
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" onClick={() => setBatchConfirm(false)}>{tr("取消")}</button>
            <button className="primary danger" type="button" disabled={!!busy} onClick={deleteSelected}>{tr("确认删除")}</button>
          </div>
        </div>
      )}

      {deleteResult?.failed?.length > 0 && (
        <div className="hub-callout">
          <div>
            <strong>{tr("以下代理没有删除：")}</strong>
            <ul>{deleteResult.failed.map(item => <li key={item.selector}>{item.selector}：{localizeBackendMessage(item.error, tr)}</li>)}</ul>
          </div>
          <button type="button" className="icon-button" aria-label={tr("关闭")} onClick={() => setDeleteResult(null)}><X size={15} /></button>
        </div>
      )}

      {proxies.length === 0 ? <p className="field-help">{tr("还没有代理。")}</p>
        : visibleProxies.length === 0 ? (
          <div className="hub-callout proxy-slim-callout">
            <span>{tr("没有符合筛选条件的代理。")}</span>
            <button className="quiet-button" type="button" onClick={() => { setQuery(""); setFilterMode("all"); }}>{tr("重置筛选")}</button>
          </div>
        ) : (
          <ul className="hub-list">
            {visibleProxies.map(p => {
              const editing = form?.id === p.id ? form : null;
              const result = proxyVerification(p, verified);
              const delayLabel = delayLabelOf(p.id);
              const delayMs = exitDelayMs(exitDelays[p.id]);
              const detailsOpen = Boolean(expandedDetails[p.id]);
              const place = result ? [result.country_code || result.country, result.city].filter(Boolean).join(" · ") : "";
              return (
                <li className="hub-item proxy-item-compact" key={p.id} data-proxy={p.name}>
                  <div className="hub-item-main">
                    <input className="hub-node-check" type="checkbox" aria-label={tr("选择代理 {0}", p.name)}
                      checked={selectedProxies.has(p.id)} disabled={!!busy}
                      onChange={() => setSelectedProxies(current => {
                        const next = new Set(current);
                        if (next.has(p.id)) next.delete(p.id); else next.add(p.id);
                        return next;
                      })} />
                    <span className={`hub-dot ${p.problem ? "unknown" : status.running ? "running" : "stopped"}`} aria-hidden="true" />
                    <div className="hub-item-info">
                      <div className="proxy-row-head">
                        <strong>{p.name}</strong>
                        <code className="proxy-port-tag">:{p.port}</code>
                        {result?.ip && (
                          <button type="button" className={`proxy-exit-pill hub-badge ${result.country_state || "unknown"}`}
                            title={tr("展开或收起出口详情")}
                            onClick={() => setExpandedDetails(prev => ({ ...prev, [p.id]: !prev[p.id] }))}>
                            <code>{result.ip}</code>
                            {place && <span>{place}</span>}
                            {detailsOpen ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                          </button>
                        )}
                        {delayLabel && (
                          <span className={`hub-badge ${delayMs != null ? "passed" : "unknown"}`}>{delayLabel}</span>
                        )}
                        {p.used_by?.length > 0 && (
                          <span className="hub-badge" title={p.used_by.join("、")}>{tr("{0} 个实例：{1}", p.used_by.length, p.used_by.join("、"))}</span>
                        )}
                      </div>
                      <span className="hub-meta">
                        {routeSummary(tr, p)} · {policySummary(tr, p)}
                        {!result && !p.problem && (
                          <> · {p.exit?.state === "failed" ? localizeBackendMessage(p.exit.reason || "", tr)
                            : p.exit?.state === "stale" ? tr("出口已变化，待重新检测")
                            : status.running ? tr("出口待检测") : tr("出口未检测")}</>
                        )}
                      </span>
                      {p.problem && <span className="hub-warning">{localizeBackendMessage(p.problem, tr)}</span>}
                      {result && p.exit?.state === "failed" && (
                        <span className="hub-warning">{tr("最近一次检测失败，以上为上次结果：{0}", localizeBackendMessage(p.exit.reason || "", tr))}</span>
                      )}
                    </div>
                    <div className="hub-actions">
                      <button className="quiet-button" disabled={!status.core_available || !!p.problem} onClick={() => measure(p)} title={tr("经整条代理链测速；核心未运行时使用临时测速核心")}>
                        <Activity size={14} />{delayLabel || tr("测速")}
                      </button>
                      <button className="quiet-button" disabled={!status.running || !!p.problem || verifying === p.id} onClick={() => verify(p)}>
                        {verifying === p.id ? <LoaderCircle size={14} className="spin" /> : <Globe2 size={14} />}{tr("验证出口")}
                      </button>
                      <button className="quiet-button" disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "policy", policy: canonicalExitPolicy(p.exit_policy) })}>
                        <ShieldCheck size={14} />{tr("IP 变化规则")}
                      </button>
                      <button className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "edit", name: p.name, hops: hopsFromProxy(p) })}>
                        <Pencil size={15} />
                      </button>
                      <button className="icon-button hub-delete" aria-label={tr("删除")} title={p.used_by?.length ? tr("有实例在使用，不能删除") : tr("删除")} disabled={!!busy || p.used_by?.length > 0}
                        onClick={() => setForm({ id: p.id, kind: "delete", value: "" })}>
                        <Trash2 size={15} />
                      </button>
                    </div>
                  </div>
                  {result && detailsOpen && !editing && <Verification result={result} />}
                  {editing && (
                    <form className="hub-item-form hub-item-form-wide" onSubmit={submit}>
                      {editing.kind === "edit" && (
                        <>
                          <input aria-label={tr("代理名称")} maxLength={60} value={editing.name} onChange={e => setForm({ ...editing, name: e.target.value })} />
                          <RouteEditor hops={editing.hops} onChange={next => setForm({ ...editing, hops: next })} sources={sources} disabled={!!busy} idPrefix={`edit-${p.id}`} delays={nodeDelays} onDelay={onNodeDelay} editingProxy={p} />
                          <p className="field-help">{tr("端口和密码不变。使用这个代理的实例会先断网，重新检查网络后经新节点联网。")}</p>
                        </>
                      )}
                      {editing.kind === "policy" && (
                        <div className="hub-policy">
                          <ExitPolicyFields
                            value={editing.policy}
                            onChange={policy => setForm({ ...editing, policy })}
                            observation={result}
                            onProbe={async () => { await verify(p); }}
                            busy={!!busy || verifying === p.id || !status.running}
                            probing={verifying === p.id}
                          />
                          <p className="field-help">{tr("规则属于这个代理，使用它的实例共用；按最终出口节点保存。运行中的实例在下次启动时使用新规则。")}</p>
                        </div>
                      )}
                      {editing.kind === "delete" && (
                        <p className="field-help">{tr("将关闭代理“{0}”的端口，无法恢复。", p.name)}</p>
                      )}
                      <div className="hub-form-actions">
                        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                        {editing.kind === "delete"
                          ? <button className="primary danger" type="submit" disabled={!!busy} autoFocus>{tr("确认删除")}</button>
                          : <button className="primary" type="submit" disabled={!!busy || (editing.kind === "edit" && (!editing.name.trim() || !routeValid(editing.hops, sources, p) || (!editedRouteChanged(p) && editing.name.trim() === p.name)))}>{tr("保存")}</button>}
                      </div>
                    </form>
                  )}
                </li>
              );
            })}
          </ul>
        )}
    </section>
  );
}
