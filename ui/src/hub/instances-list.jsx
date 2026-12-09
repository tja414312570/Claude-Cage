import React, { useEffect, useRef, useState } from "react";
import { Check, Copy, Cpu, ExternalLink, Folder, HardDrive, LayoutGrid, List, LoaderCircle, MemoryStick, Network, Play, RotateCw, Search, Settings, ShieldAlert, Square, Tag, Trash2, X } from "lucide-react";
import RFB from "../../.generated/novnc/core/rfb.js";
import { runtimeSocketURL } from "../client-context.mjs";
import { useTranslation } from "../interface-language.mjs";
import { UNGROUPED_FILTER, canBatchSelect, canPreview, exitOf, formatBytes, instanceActions, instanceState, parseTagsInput } from "../instances-model.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { copyToClipboard } from "./clipboard.mjs";
import { AppsPanel, DesktopPanel, InstanceInlineForm, InstanceNetworkPanel, ProxySelect, SelectBox } from "./instances-forms.jsx";

// The same RFB stream as the instance window, with noVNC in view-only mode.
export function Preview({ item, visible, onOpen, unavailableLabel = "" }) {
  const tr = useTranslation();
  const available = canPreview(item);
  const container = useRef(null);
  const [inView, setInView] = useState(false);
  const [connection, setConnection] = useState("idle");
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const node = container.current;
    if (!node || !available) return undefined;
    const observer = new IntersectionObserver(entries => {
      setInView(Boolean(entries[0]?.isIntersecting));
    }, { rootMargin: "180px" });
    observer.observe(node);
    return () => observer.disconnect();
  }, [available, item.id]);
  useEffect(() => {
    if (!available || !visible || !inView) {
      setConnection("idle");
      return undefined;
    }
    let disposed = false, client, retryTimer;
    const retry = () => {
      if (disposed) return;
      setConnection("reconnecting");
      clearTimeout(retryTimer);
      retryTimer = setTimeout(() => setAttempt(value => value + 1), Math.min(1000 * 2 ** (attempt % 3), 5000));
    };
    setConnection("connecting");
    (() => {
      try {
        if (disposed || !container.current) return;
        client = new RFB(container.current, runtimeSocketURL(`/instances/${item.id}/preview-vnc`));
        client.viewOnly = true;
        client.focusOnClick = false;
        client.scaleViewport = true;
        client.resizeSession = false;
        client.clipViewport = false;
        client.background = "var(--paper)";
        client.qualityLevel = 8;
        client.compressionLevel = 2;
        client.addEventListener("connect", () => { if (!disposed) setConnection("connected"); });
        client.addEventListener("disconnect", retry);
        client.addEventListener("securityfailure", retry);
      } catch {
        retry();
      }
    })();
    return () => {
      disposed = true;
      clearTimeout(retryTimer);
      client?.disconnect();
    };
  }, [attempt, available, inView, item.id, visible]);
  if (!available) {
    return <div className="hub-preview-shell"><span className="hub-preview hub-preview-empty">{unavailableLabel || tr("未运行")}</span></div>;
  }
  return (
    <div className="hub-live-preview" title={tr("打开工作台")} onClick={event => {
      event.preventDefault();
      if (event.detail <= 1) onOpen(item, true);
    }}>
      <div ref={container} className="hub-live-frame" aria-hidden="true" />
      {connection !== "connected" && (
        <span className="hub-live-status" role="status"><LoaderCircle size={15} className="spin" />{tr("正在连接…")}</span>
      )}
    </div>
  );
}

function dedupeExitPlace(ev) {
  const parts = [];
  for (const raw of [ev.country, ev.region, ev.city]) {
    const text = String(raw || "").trim();
    if (!text) continue;
    if (parts.some(prev => prev.toLowerCase() === text.toLowerCase())) continue;
    parts.push(text);
  }
  return parts.join(" · ");
}

function CopyIPButton({ ip }) {
  const tr = useTranslation();
  const [copied, setCopied] = useState(false);
  const timer = useRef(null);
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);
  if (!ip) return null;
  const copy = async event => {
    event.stopPropagation();
    if (await copyToClipboard(ip)) {
      setCopied(true);
      if (timer.current) clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 1400);
    }
  };
  return (
    <button type="button" className="icon-button instance-ip-copy" onClick={copy}
      aria-label={tr("复制出口 IP")} title={copied ? tr("已复制") : tr("复制出口 IP")}>
      {copied ? <Check size={12} /> : <Copy size={12} />}
    </button>
  );
}

export function InstancesFilterBar({
  allSelected, someSelected, selectableInstances, toggleAll,
  filterName, setFilterName, filterProxy, setFilterProxy, filterCountry, setFilterCountry, instanceCountryOptions = [],
  filterStatus, setFilterStatus,
  totalCount, runningCount, stoppedCount, filteredCount,
  sortOrder, setSortOrder, filterGroup, setFilterGroup, filterTag, setFilterTag,
  filtering, clearFilters, viewMode, setViewMode, proxies, labels,
}) {
  const tr = useTranslation();
  return (
    <div className="instances-control-bar" role="search">
      <div className="instances-control-left">
        <SelectBox checked={allSelected} indeterminate={someSelected && !allSelected}
          disabled={!selectableInstances.length} onChange={toggleAll} label={tr("全选")} />
        <label className="instances-search">
          <Search size={14} aria-hidden="true" />
          <input aria-label={tr("筛选实例名称")} placeholder={tr("搜索实例")} value={filterName} onChange={e => setFilterName(e.target.value)} />
          {filterName && (
            <button type="button" className="icon-button instances-search-clear" aria-label={tr("清除筛选")} title={tr("清除筛选")} onClick={() => setFilterName("")}>
              <X size={13} />
            </button>
          )}
        </label>
        <div className="instances-status-tabs" role="group" aria-label={tr("状态")}>
          <button type="button" className={`instances-status-tab${filterStatus === "" ? " active" : ""}`} onClick={() => setFilterStatus("")}>
            {tr("全部 ({0})", totalCount)}
          </button>
          <button type="button" className={`instances-status-tab${filterStatus === "running" ? " active" : ""}`} onClick={() => setFilterStatus("running")}>
            {tr("运行中 ({0})", runningCount)}
          </button>
          <button type="button" className={`instances-status-tab${filterStatus === "stopped" ? " active" : ""}`} onClick={() => setFilterStatus("stopped")}>
            {tr("已停止 ({0})", stoppedCount)}
          </button>
        </div>
        <ProxySelect proxies={proxies} value={filterProxy} onChange={setFilterProxy} label={tr("按代理筛选")} allLabel="全部代理" />
        {instanceCountryOptions.length > 0 && (
          <select aria-label={tr("按国家筛选")} value={filterCountry} onChange={e => setFilterCountry(e.target.value)}>
            <option value="">{tr("全部国家")}</option>
            {instanceCountryOptions.map(([code, name, count]) => (
              <option key={code} value={code}>
                {name === code ? `${code} (${count})` : `${code} · ${name} (${count})`}
              </option>
            ))}
          </select>
        )}
        {labels.groups.length > 0 && (
          <select aria-label={tr("按分组筛选")} value={filterGroup} onChange={e => setFilterGroup(e.target.value)}>
            <option value="">{tr("全部分组")}</option>
            {labels.groups.map(group => <option key={group} value={group}>{group}</option>)}
            <option value={UNGROUPED_FILTER}>{tr("未分组 ({0})", (totalCount || 0) - labels.groupedCount)}</option>
          </select>
        )}
        {labels.tags.length > 0 && (
          <select aria-label={tr("按标签筛选")} value={filterTag} onChange={e => setFilterTag(e.target.value)}>
            <option value="">{tr("全部标签")}</option>
            {labels.tags.map(tag => <option key={tag} value={tag}>{tag}</option>)}
          </select>
        )}
        <label className="instances-sort-field">
          <span>{tr("排序")}</span>
          <select aria-label={tr("排序")} value={sortOrder} onChange={e => setSortOrder(e.target.value)}>
            <option value="">{tr("默认")}</option>
            <option value="name">{tr("按名称")}</option>
            <option value="state">{tr("按状态")}</option>
            <option value="proxy">{tr("按代理")}</option>
            <option value="group">{tr("按分组")}</option>
            <option value="created">{tr("按创建时间")}</option>
          </select>
        </label>
        {filtering && (
          <>
            <span className="instances-filter-count">{tr("显示 {0} / 共 {1}", filteredCount, totalCount)}</span>
            <button className="quiet-button instances-clear-btn" type="button" onClick={clearFilters}>
              {tr("清除筛选")}
            </button>
          </>
        )}
      </div>
      <div className="instances-control-right">
        <div className="hub-view-toggle" role="group" aria-label="View">
          <button className="icon-button" type="button" title="List" aria-label="List" aria-pressed={viewMode === "list"} onClick={() => setViewMode("list")}><List size={16} /></button>
          <button className="icon-button" type="button" title="Grid" aria-label="Grid" aria-pressed={viewMode === "grid"} onClick={() => setViewMode("grid")}><LayoutGrid size={16} /></button>
        </div>
      </div>
    </div>
  );
}

export function InstancesBatchBar({
  allSelected, someSelected, selectableInstances, toggleAll,
  selectedInstances, batchActionProgress, batchDeleteProgress, selectedCanDelete,
  sending, setBatchDeleteConfirm, runBatch, batchGroup, setBatchGroup, batchTags, setBatchTags, setLabels, clearSelection,
}) {
  const tr = useTranslation();
  return (
    <div className="instances-control-bar is-batch">
      <div className="instances-batch-left">
        <SelectBox checked={allSelected} indeterminate={someSelected && !allSelected}
          disabled={!selectableInstances.length} onChange={toggleAll} label={tr("全选")} />
        <strong className="instances-batch-count-label">{tr("已选择 {0} 项", selectedInstances.size)}</strong>
        <button className="quiet-button" type="button" disabled={sending} onClick={clearSelection}>{tr("取消选择")}</button>
        {(batchActionProgress || batchDeleteProgress) && <small className="instances-batch-progress">{batchActionProgress || batchDeleteProgress}</small>}
      </div>
      <div className="instances-batch-right">
        <div className="instances-batch-labels">
          <input aria-label={tr("分组名称")} placeholder={tr("选择或输入分组")} list="cage-group-suggestions" value={batchGroup} onChange={e => setBatchGroup(e.target.value)} />
          <button type="button" disabled={sending} onClick={() => setLabels("batch-set-group", { group: batchGroup })}>{tr("设分组")}</button>
          <input aria-label={tr("标签，用逗号分隔")} placeholder={tr("标签，用逗号分隔")} value={batchTags} onChange={e => setBatchTags(e.target.value)} />
          <button type="button" disabled={sending} onClick={() => setLabels("batch-set-tags", { tags: parseTagsInput(batchTags) })}>{tr("设标签")}</button>
        </div>
        <div className="instances-batch-actions">
          <button type="button" disabled={sending} onClick={() => runBatch("start")}><Play size={14} />{tr("启动")}</button>
          <button type="button" disabled={sending} onClick={() => runBatch("stop")}><Square size={14} />{tr("停止")}</button>
          <button type="button" disabled={sending} onClick={() => runBatch("restart")}><RotateCw size={14} />{tr("重启")}</button>
          <button type="button" disabled={!selectedCanDelete || sending} title={!selectedCanDelete ? tr("批量删除只支持已停止实例，请先停止选中的运行实例。") : ""} onClick={() => setBatchDeleteConfirm(true)}><Trash2 size={14} />{tr("删除")}</button>
        </div>
      </div>
    </div>
  );
}

export function InstanceList({
  items, filtered, viewMode, visible, openingId, sending, coreRunning,
  proxies, usableProxyIDs, exitInfo, selectedInstances, setSelectedInstances,
  form, setForm, submitForm, run, open, openSettings,
  networkId, network, networkError, networkRates, dnsDraft, setDnsDraft, dnsSaving, saveDNS,
  portDraft, setPortDraft, portSaving, savePortForwards, networkChecking, checkNetwork, showNetwork,
  appsPanelId, appsData, appsLoading, appsError, loadApps, showDesktop, desktopView, setDesktopView,
  stateLabels, busyLabels,
}) {
  const tr = useTranslation();
  return (
    <ul className={`hub-list ${viewMode === "grid" ? "hub-grid" : ""}`}>
      {filtered.map(item => {
        const state = instanceState(item), op = item.operation, actions = instanceActions(item), act = run(item);
        const editing = form?.id === item.id ? form : null;
        const source = items.find(other => other.id === item.cloned_from);
        const stateLabel = op?.phase === "queued" ? tr("排队中")
          : op?.running ? busyLabels[op.kind] || tr("正在处理…") : stateLabels[state];
        const expandedCard = networkId === item.id || appsPanelId === item.id || desktopView?.id === item.id || Boolean(editing);
        const ex = exitOf(proxies.find(p => p.id === item.proxy), exitInfo);
        const ev = ex.verification || {};
        const exitPlace = dedupeExitPlace(ev);
        const pillState = op?.running || openingId === item.id ? "busy" : state;
        return (
          <li className={`hub-item ${viewMode === "grid" ? "hub-card" : ""} ${expandedCard ? "hub-card-expanded" : ""}`} key={item.id}>
            {viewMode === "grid" && <Preview item={item} visible={visible} onOpen={open} unavailableLabel={stateLabel} />}
            <div className={`hub-item-main ${viewMode === "grid" ? "hub-card-body" : ""}`}>
              <SelectBox
                checked={selectedInstances.has(item.id)}
                label={tr("选择 {0}", item.name)}
                disabled={sending || !canBatchSelect(item)}
                onChange={() => setSelectedInstances(current => {
                  const next = new Set(current);
                  if (next.has(item.id)) next.delete(item.id); else next.add(item.id);
                  return next;
                })} />
              <span className={`hub-dot ${pillState}`} aria-hidden="true" />
              <div className="hub-item-info">
                <div className="instance-row-head">
                  <strong>{item.name}</strong>
                  <span className={`instance-state-pill is-${pillState}`}>{stateLabel}</span>
                  {state === "running" && item.network_gate_mode === "closed" && (
                    <span
                      className="instance-network-closed-badge"
                      title={item.network_closed_summary || tr("外网已关闭")}
                    >
                      <ShieldAlert size={11} aria-hidden="true" />
                      {tr("外网已关闭")}
                    </span>
                  )}
                  {item.group && (
                    <button
                      type="button"
                      className="instance-group-badge is-clickable"
                      title={tr("编辑分组与标签")}
                      onClick={() => setForm({ id: item.id, kind: "set-labels", group: item.group || "", tags: [...(item.tags || [])], tagInput: "" })}
                    >
                      <Folder size={11} aria-hidden="true" />
                      {item.group}
                    </button>
                  )}
                  {(item.tags || []).map(tag => <span key={tag} className="instance-tag-badge">{tag}</span>)}
                  <button
                    type="button"
                    className="instance-labels-btn"
                    title={tr("编辑分组与标签")}
                    aria-label={tr("编辑分组与标签")}
                    onClick={() => setForm(editing?.kind === "set-labels" ? null : { id: item.id, kind: "set-labels", group: item.group || "", tags: [...(item.tags || [])], tagInput: "" })}
                  >
                    <Tag size={11} aria-hidden="true" />
                    {!item.group && !(item.tags || []).length ? tr("设分组或标签") : tr("分组与标签")}
                  </button>
                </div>
                <div className="instance-row-meta">
                  {item.proxy_name && (
                    <span className="instance-meta-item">{tr("代理 {0}", item.proxy_name)}</span>
                  )}
                  {item.proxy && (
                    <span className="instance-meta-item instance-exit" title={ex.state === "failed" && ex.reason ? localizeBackendMessage(ex.reason, tr) : undefined}>
                      <Network size={12} aria-hidden="true" />
                      {ev.ip ? (
                        <>
                          <code>{ev.ip}</code>
                          <CopyIPButton ip={ev.ip} />
                          {exitPlace && <span>{exitPlace}</span>}
                          {ex.state === "failed" && <span>· {tr("验证失败")}</span>}
                        </>
                      ) : (ex.state === "missing" || ex.state === "stale") && coreRunning ? tr("出口检测中…") : tr("出口未知")}
                    </span>
                  )}
                  <span className="instance-meta-item hub-usage">
                    <HardDrive size={12} aria-hidden="true" title="Disk" />
                    {formatBytes(item.disk_bytes)}
                    {state === "running" && item.ram_total_bytes > 0 && (
                      <>
                        <MemoryStick size={12} aria-hidden="true" title="RAM" />{formatBytes(item.ram_bytes)} / {formatBytes(item.ram_total_bytes)}
                        <Cpu size={12} aria-hidden="true" />{`CPU ${Number(item.cpu_percent || 0).toFixed(0)}%`}
                      </>
                    )}
                  </span>
                  {item.cloned_from && (
                    <span className="instance-meta-item">{tr("复制自 {0}", source?.name || item.cloned_from)}</span>
                  )}
                  {state === "running" && !op?.running && ["needs_update", "browser_unready"].includes(item.readiness) && (
                    <span className="instance-meta-item">{tr("浏览器连接暂时不可用")}</span>
                  )}
                  {state === "running" && item.network_gate_mode === "closed" && item.network_closed_summary && (
                    <span className="instance-meta-item instance-network-closed-detail">
                      {item.network_closed_summary}
                    </span>
                  )}
                </div>
                {item.proxy_problem && <span className="hub-warning">{localizeBackendMessage(item.proxy_problem, tr)}</span>}
              </div>
              <div className="hub-actions">
                {op?.running && <LoaderCircle size={16} className="spin" aria-hidden="true" />}
                {actions.includes("open") && <button className="quiet-button" disabled={Boolean(openingId)} onClick={() => act("open")}>{openingId === item.id ? <LoaderCircle size={14} className="spin" /> : <ExternalLink size={14} />}{tr("打开工作台")}</button>}
                {actions.includes("start") && <button className="quiet-button instance-start-btn" disabled={sending} onClick={() => act("start")}><Play size={14} />{tr("启动")}</button>}
                {actions.includes("stop") && <button className="quiet-button" disabled={sending} onClick={() => act("stop")}><Square size={14} />{tr("停止")}</button>}
                {state === "running" && item.network_gate_mode === "closed" && (
                  <button className="quiet-button instance-recheck-btn" disabled={sending || networkChecking} onClick={() => checkNetwork(item)}>
                    {networkChecking ? <LoaderCircle size={14} className="spin" /> : <RotateCw size={14} />}
                    {tr("重新检测")}
                  </button>
                )}
                {(state === "running" || state === "stopped") && <button className="quiet-button" disabled={sending} onClick={() => showNetwork(item)}><Network size={14} />{tr("网络")}</button>}
                <button className="quiet-button" aria-label={tr("实例设置")} title={tr("实例设置")} disabled={sending || !["running", "stopped", "service"].includes(state)} onClick={() => openSettings(item)}><Settings size={14} />{tr("设置")}</button>
                {actions.includes("delete") && <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={sending} onClick={() => act("delete")}><Trash2 size={15} /></button>}
                {op && !op.running && op.error && ["start", "stop", "restart"].includes(op.kind) && <button className="quiet-button" disabled={sending} onClick={() => act(op.kind)}>{tr("重试")}</button>}
              </div>
            </div>
            {viewMode === "list" && canPreview(item) && <Preview item={item} visible={visible} onOpen={open} />}
            {networkId === item.id && (
              <InstanceNetworkPanel
                item={item}
                state={state}
                network={network}
                networkError={networkError}
                networkRates={networkRates}
                dnsDraft={dnsDraft}
                setDnsDraft={setDnsDraft}
                dnsSaving={dnsSaving}
                saveDNS={saveDNS}
                portDraft={portDraft}
                setPortDraft={setPortDraft}
                portSaving={portSaving}
                savePortForwards={savePortForwards}
                networkChecking={networkChecking}
                checkNetwork={checkNetwork}
                onClose={() => showNetwork(item)}
              />
            )}
            {appsPanelId === item.id && (
              <AppsPanel item={item} apps={appsData} loading={appsLoading} error={appsError}
                onLoad={() => loadApps(item)}
                onOpenDesktop={target => showDesktop(item, target)} />
            )}
            {desktopView?.id === item.id && (
              <DesktopPanel item={item} target={desktopView.target}
                setTarget={target => setDesktopView(view => ({ ...view, target }))}
                apps={appsData?.apps || []}
                onClose={() => setDesktopView(null)} />
            )}
            {op && !op.running && op.error && <p className="hub-error" role="alert">{tr("操作失败：{0}", localizeBackendMessage(op.error, tr))}</p>}
            {editing && (
              <InstanceInlineForm
                editing={editing}
                setForm={setForm}
                item={item}
                proxies={proxies}
                usableProxyIDs={usableProxyIDs}
                sending={sending}
                onSubmit={submitForm}
              />
            )}
          </li>
        );
      })}
    </ul>
  );
}
