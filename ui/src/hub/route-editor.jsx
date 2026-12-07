import React, { useState } from "react";
import { Activity, Check, ChevronDown, LoaderCircle, Plus, Search, X } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { RelayHopField } from "../relay-hop-field";
import { hubApi } from "./api.mjs";
import {
  RELAY_STRATEGY_FALLBACK,
  RELAY_STRATEGY_URL_TEST,
  isMultiNodeHop,
  moveNodeInRelayHop,
  nodeHop,
  nodesClaimedByOtherHops,
  relayHop,
  reorderNodeInRelayHop,
  toggleNodeInRelayHop,
  validateRouteHops,
} from "../proxy-route.mjs";
import "../proxy.css";

// relayUsableNodeIDs are all non-blocked nodes; transit hops may be shared across proxies.
export function relayUsableNodeIDs(sources) {
  return new Set(sources.flatMap(src => src.nodes.filter(n => !n.blocked_reason).map(n => n.id)));
}

// usableNodeIDs are the nodes a proxy may use as its final exit: not blocked and
// not already claimed as another proxy's final exit.
export function usableNodeIDs(sources, editingProxy = null) {
  const own = editingProxy?.name || "";
  return new Set(sources.flatMap(src => src.nodes.filter(n => {
    if (n.blocked_reason) return false;
    const exitUsers = n.exit_used_by ?? n.used_by ?? [];
    return exitUsers.length === 0 || (own && exitUsers.every(name => name === own));
  }).map(n => n.id)));
}

function validateRoute(hops, sources, editingProxy = null) {
  const relayIDs = relayUsableNodeIDs(sources);
  const exitIDs = usableNodeIDs(sources, editingProxy);
  const base = validateRouteHops(hops, sources, relayIDs);
  const issuesByHop = [...base.issuesByHop];
  const lastIdx = hops.length - 1;
  const exitID = lastIdx >= 0 ? hops[lastIdx]?.node_id : "";
  if (lastIdx >= 0 && !issuesByHop[lastIdx] && exitID && !exitIDs.has(exitID)) {
    issuesByHop[lastIdx] = "exit-claimed";
  }
  const firstInvalidHop = issuesByHop.findIndex(Boolean);
  return {
    ...base,
    relayIDs,
    exitIDs,
    issuesByHop,
    firstInvalidHop,
    valid: firstInvalidHop === -1,
  };
}

export function routeIssue(tr, code, label) {
  switch (code) {
    case "relay-required": return tr("请在代理链中为此节点配置中转");
    case "missing-exit":
    case "missing-relay-node": return tr("请先选择{0}", label);
    case "duplicate-node": return tr("代理链不能重复使用同一个节点");
    case "invalid-strategy": return tr("自动切换中转策略无效，请选择故障转移或最低延迟");
    case "duplicate-relay-source": return tr("多跳代理链不能重复使用同一个中转来源");
    case "removed-relay-source": return tr("自动切换中转组引用的来源已被移除，请重新选择");
    case "overlapping-relay": return tr("多跳代理链的中转节点池存在重叠，请调整各跳范围");
    case "too-many-source-nodes": return tr("该来源可用节点超过 300 个，请改用自选节点缩小范围");
    case "too-few-source-nodes": return tr("自动切换中转组至少需要 2 个可用中转节点");
    case "custom-contains-fixed": return tr("自动切换中转组不能包含最终出口或其他固定跳节点");
    case "custom-contains-removed": return tr("中转组包含不可用或已移除的节点，请调整候选池");
    case "too-many-custom-nodes": return tr("自选节点池最多包含 300 个候选节点");
    case "exit-claimed": return tr("该节点已用作其他代理的最终出口");
    default: return "";
  }
}

// hopsFromProxy is the editable chain of an exit as proxy management saved it.
export function hopsFromProxy(p) {
  if (!p?.route_hops?.length) return [nodeHop(p?.node || "")];
  const last = p.route_hops.length - 1;
  return p.route_hops.map((hop, i) => {
    if (i === last) return nodeHop(hop.node_id || "");
    if (hop.relay) return relayHop({ strategy: hop.relay.strategy, source_id: hop.relay.source_id || "", node_ids: hop.relay.node_ids || [] });
    return relayHop({ node_ids: hop.node_id ? [hop.node_id] : [] });
  });
}

function nodeAddress(n) {
  const host = typeof n?.server === "string" ? n.server : n?.server == null ? "" : String(n.server);
  const port = n?.port == null ? "" : String(n.port);
  return host && port ? `${host}:${port}` : host;
}

// FinalExitPicker is the final-exit chooser. A native select cannot show the
// server address or a measured delay, so this list shows both and can
// measure a node without leaving the form.
function FinalExitPicker({ id, label, hop, sources, disabled, claimed, usableIDs, index, delays, onDelay, onChange }) {
  const tr = useTranslation();
  // A new exit opens straight into the node list so its names, addresses and
  // measured delays are visible without another click.
  const [open, setOpen] = useState(!hop.node_id);
  const [filter, setFilter] = useState("");
  const [measuring, setMeasuring] = useState("");
  const nodes = sources.flatMap(src => src.nodes.map(n => ({ ...n, sourceName: src.name })));
  const selected = nodes.find(n => n.id === hop.node_id);
  const needle = filter.trim().toLowerCase();
  const filtered = nodes.filter(n => !needle || `${n.name} ${n.sourceName} ${nodeAddress(n)}`.toLowerCase().includes(needle));
  const ordered = [...filtered].sort((a, b) => {
    const am = delays[a.id]?.ms, bm = delays[b.id]?.ms;
    if (am != null && bm != null) return am - bm;
    if (am != null) return -1;
    if (bm != null) return 1;
    return 0;
  });
  const measure = async n => {
    if (measuring) return;
    setMeasuring(n.id);
    onDelay(n.id, { label: "…" });
    try {
      const reply = await hubApi("/proxies", { action: "delay", node: n.id });
      onDelay(n.id, { label: `${reply.delay} ms`, ms: reply.delay });
    } catch (e) {
      onDelay(n.id, { label: tr("失败"), reason: e.message });
    } finally {
      setMeasuring("");
    }
  };
  const unavailable = n => Boolean(n.blocked_reason || (index === 0 && n.relay_required) || claimed.has(n.id) || !usableIDs.has(n.id));
  const reasonOf = n => n.blocked_reason
    ? localizeBackendMessage(n.blocked_reason, tr)
    : claimed.has(n.id) ? tr("已在代理链其他跳使用")
      : !usableIDs.has(n.id) ? tr("已用作代理 {0} 的出口", (n.exit_used_by || n.used_by || []).join("、"))
      : index === 0 && n.relay_required ? tr("需要先添加中转节点") : "";
  const delayLabel = n => delays[n.id]?.label || tr("未测速");

  return (
    <div className="proxy-exit-picker">
      <button type="button" id={id} className="proxy-exit-selected" disabled={disabled} aria-expanded={open} aria-haspopup="listbox" onClick={() => setOpen(v => !v)}>
        <span className="proxy-exit-selected-text">
          <strong>{selected ? selected.name : tr("选择最终出口节点")}</strong>
          <small>{selected ? [nodeAddress(selected) || tr("地址未提供"), selected.sourceName].filter(Boolean).join(" · ") : tr("显示名称、服务器地址和已测延迟")}</small>
        </span>
        <span className={`hub-badge ${selected && delays[selected.id]?.ms ? "passed" : "unknown"}`}>{selected ? delayLabel(selected) : ""}</span>
        <ChevronDown size={16} aria-hidden="true" />
      </button>
      {open && (
        <div className="proxy-exit-menu" role="listbox" aria-label={label}>
          <label className="proxy-exit-search">
            <Search size={14} aria-hidden="true" />
            <input autoFocus aria-label={tr("搜索节点或地址")} placeholder={tr("搜索节点、服务器或地址")} value={filter} onChange={e => setFilter(e.target.value)} />
          </label>
          {ordered.length === 0 ? <p className="field-help">{tr("没有匹配的节点。")}</p> : (
            <ul className="proxy-exit-list">
              {ordered.map(n => {
                const blocked = unavailable(n);
                const reason = reasonOf(n);
                return (
                  <li key={n.id} className={`proxy-exit-row${blocked ? " is-unavailable" : ""}`}>
                    <button type="button" role="option" aria-selected={hop.node_id === n.id} className="proxy-exit-choice" disabled={blocked}
                      onClick={() => { onChange(nodeHop(n.id)); setOpen(false); }}>
                      <span className="proxy-exit-choice-text">
                        <strong>{n.name}</strong>
                        <small>{[nodeAddress(n) || tr("地址未提供"), n.sourceName].filter(Boolean).join(" · ")}</small>
                        {reason && <span className="hub-warning">{reason}</span>}
                      </span>
                      {hop.node_id === n.id && <Check size={16} aria-hidden="true" />}
                    </button>
                    <button type="button" className="quiet-button proxy-exit-measure" disabled={disabled || Boolean(n.blocked_reason) || (index === 0 && n.relay_required) || measuring === n.id}
                      title={delays[n.id]?.reason ? localizeBackendMessage(delays[n.id].reason, tr) : tr("测速这个节点")}
                      onClick={() => measure(n)}>
                      {measuring === n.id ? <LoaderCircle size={14} className="spin" /> : <Activity size={14} />}
                      {delayLabel(n)}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

// RouteEditor edits an exit's chain, from entry to exit: a single node, or
// relays (fixed or automatic groups) before a fixed final node.
export function RouteEditor({ hops, onChange, sources, disabled, idPrefix = "route", delays = {}, onDelay = () => {}, editingProxy = null }) {
  const tr = useTranslation();
  const validation = validateRoute(hops, sources, editingProxy);
  const { relayIDs, exitIDs } = validation;
  const allNodes = sources.flatMap(src => src.nodes);
  const nameOf = id => allNodes.find(n => n.id === id)?.name || id;
  const sourceName = id => sources.find(src => src.id === id)?.name || id;
  const chain = hops.length > 1;
  const label = index => index === hops.length - 1 ? tr("最终出口") : hops.length > 2 ? tr("中转节点 {0}", index + 1) : tr("中转节点");
  const updateRelay = (index, change) => onChange(hops.map((hop, i) => (i === index ? change(hop) : hop)));
  const setMode = wantChain => {
    if (wantChain === chain) return;
    onChange(wantChain ? [relayHop(), hops.at(-1)] : [hops.at(-1)]);
  };
  return (
    <div className="hub-route">
      <div className="proxy-hop-strategy-pills" role="group" aria-label={tr("代理方式")}>
        <button type="button" aria-pressed={!chain} disabled={disabled} onClick={() => setMode(false)}>{tr("单节点")}</button>
        <button type="button" aria-pressed={chain} disabled={disabled || relayIDs.size < 2 || exitIDs.size < 1} onClick={() => setMode(true)}>{tr("链式代理")}</button>
      </div>
      <ol className="proxy-route-hops">
        {hops.map((hop, index) => {
          const final = index === hops.length - 1;
          const claimed = nodesClaimedByOtherHops(hops, index, sources, final ? exitIDs : relayIDs);
          const issue = routeIssue(tr, validation.issuesByHop[index], label(index));
          const otherSources = new Set(hops.filter((h, i) => i !== index && h.kind === "relay" && h.source_id).map(h => h.source_id));
          return (
            <li key={index} className={`proxy-route-hop ${final ? "is-exit" : "is-relay"}`}>
              <span className="proxy-hop-number" aria-hidden="true">{index + 1}</span>
              <div className="proxy-hop-control">
                <div className="proxy-hop-label-row">
                  <label className="proxy-hop-label" htmlFor={`${idPrefix}-hop-${index}`}>{label(index)}</label>
                  {!final && isMultiNodeHop(hop) && (
                    <div className="proxy-hop-strategy-pills" role="group" aria-label={tr("切换方式")}>
                      <button type="button" aria-pressed={hop.strategy === RELAY_STRATEGY_FALLBACK} disabled={disabled} title={tr("按顺序自动顺延，不影响最终出口 IP")}
                        onClick={() => updateRelay(index, cur => ({ ...cur, strategy: RELAY_STRATEGY_FALLBACK }))}>{tr("断线顺延")}</button>
                      <button type="button" aria-pressed={hop.strategy === RELAY_STRATEGY_URL_TEST} disabled={disabled} title={tr("自动选最低延迟节点，不影响最终出口 IP")}
                        onClick={() => updateRelay(index, cur => ({ ...cur, strategy: RELAY_STRATEGY_URL_TEST }))}>{tr("最低延迟")}</button>
                    </div>
                  )}
                </div>
                {final ? (
                  <>
                    <FinalExitPicker id={`${idPrefix}-hop-${index}`} label={label(index)} hop={hop} sources={sources}
                      disabled={disabled} claimed={claimed} usableIDs={exitIDs} index={index} delays={delays} onDelay={onDelay}
                      onChange={next => onChange(hops.map((h, i) => (i === index ? next : h)))} />
                    <small>{tr("目标网站和 Claude 看到此节点的出口 IP 与地区")}</small>
                  </>
                ) : (
                  <RelayHopField
                    id={`${idPrefix}-hop-${index}`}
                    label={label(index)}
                    hop={hop}
                    hopIndex={index}
                    route={hops}
                    sources={sources}
                    usableIDs={relayIDs}
                    claimedNodes={claimed}
                    usedOtherSources={otherSources}
                    liveActiveID=""
                    routeName={nameOf}
                    sourceName={sourceName}
                    disabled={disabled}
                    onSelectSource={srcID => updateRelay(index, cur => relayHop({ strategy: cur.strategy, source_id: srcID }))}
                    onToggleNode={nid => onChange(toggleNodeInRelayHop(hops, index, nid, sources, relayIDs))}
                    onMoveNode={(nid, delta) => onChange(moveNodeInRelayHop(hops, index, nid, delta))}
                    onReorderNode={(fromID, toID) => onChange(reorderNodeInRelayHop(hops, index, fromID, toID))}
                    onClear={() => updateRelay(index, cur => relayHop({ strategy: cur.strategy, source_id: "", node_ids: [] }))}
                  />
                )}
                {issue && validation.issuesByHop[index] !== "missing-relay-node" && validation.issuesByHop[index] !== "missing-exit" && (
                  <p className="proxy-relay-issue" role="status">{issue}</p>
                )}
              </div>
              {!final && (
                <button className="icon-button proxy-hop-remove" type="button" disabled={disabled} aria-label={tr("移除{0}", label(index))} title={tr("移除{0}", label(index))}
                  onClick={() => onChange(hops.filter((_, i) => i !== index))}>
                  <X size={15} />
                </button>
              )}
            </li>
          );
        })}
      </ol>
      {chain && hops.length < 8 && (
        <div className="proxy-route-chain-tools">
          <button type="button" className="proxy-route-add" disabled={disabled} onClick={() => onChange([...hops.slice(0, -1), relayHop(), hops.at(-1)])}>
            <Plus size={14} />{tr("添加中转")}
          </button>
        </div>
      )}
    </div>
  );
}

// routeValid reports whether a chain can be saved.
export function routeValid(hops, sources, editingProxy = null) {
  return validateRoute(hops, sources, editingProxy).valid;
}
