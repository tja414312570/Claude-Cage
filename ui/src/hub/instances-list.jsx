import React, { useEffect, useRef, useState } from "react";
import { Cpu, ExternalLink, HardDrive, LayoutGrid, List, LoaderCircle, MemoryStick, Network, Play, RotateCw, Search, Settings, Square, Trash2, X } from "lucide-react";
import RFB from "../../.generated/novnc/core/rfb.js";
import { runtimeSocketURL } from "../client-context.mjs";
import { useTranslation } from "../interface-language.mjs";
import { canBatchSelect, canPreview, exitOf, formatBytes, instanceActions, instanceState } from "../instances-model.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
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

export function InstancesFilterBar({
  allSelected, someSelected, selectableInstances, toggleAll,
  filterName, setFilterName, filterProxy, setFilterProxy, filterStatus, setFilterStatus,
  sortOrder, setSortOrder, filterGroup, setFilterGroup, filterTag, setFilterTag,
  filtering, clearFilters, viewMode, setViewMode, proxies, labels, stateLabels,
}) {
  const tr = useTranslation();
  return (
    <div className="instances-filterbar" role="search">
      <SelectBox checked={allSelected} indeterminate={someSelected && !allSelected}
        disabled={!selectableInstances.length} onChange={toggleAll} label={tr("全选")} />
      <label className="instances-search">
        <Search size={15} aria-hidden="true" />
        <input aria-label={tr("筛选实例名称")} placeholder={tr("搜索实例")} value={filterName} onChange={e => setFilterName(e.target.value)} />
      </label>
      <ProxySelect proxies={proxies} value={filterProxy} onChange={setFilterProxy} label={tr("按代理筛选")} allLabel="全部代理" />
      <select aria-label={tr("状态")} value={filterStatus} onChange={e => setFilterStatus(e.target.value)}>
        <option value="">{tr("全部")}</option>
        <option value="running">{stateLabels.running}</option>
        <option value="stopped">{stateLabels.stopped}</option>
        <option value="service">{stateLabels.service}</option>
        <option value="busy">{tr("处理中")}</option>
        <option value="unknown">{stateLabels.unknown}</option>
      </select>
      <select aria-label={tr("排序")} value={sortOrder} onChange={e => setSortOrder(e.target.value)}>
        <option value="">{tr("默认")}</option>
        <option value="name">{tr("按名称")}</option>
        <option value="state">{tr("按状态")}</option>
        <option value="proxy">{tr("按代理")}</option>
        <option value="created">{tr("按创建时间")}</option>
      </select>
      <select aria-label={tr("按分组筛选")} value={filterGroup} onChange={e => setFilterGroup(e.target.value)}>
        <option value="">{tr("全部分组")}</option>
        {labels.groups.map(group => <option key={group} value={group}>{group}</option>)}
      </select>
      <select aria-label={tr("按标签筛选")} value={filterTag} onChange={e => setFilterTag(e.target.value)}>
        <option value="">{tr("全部标签")}</option>
        {labels.tags.map(tag => <option key={tag} value={tag}>{tag}</option>)}
      </select>
      {filtering && <button className="icon-button" type="button" aria-label={tr("清除筛选")} title={tr("清除筛选")} onClick={clearFilters}><X size={15} /></button>}
      <div className="hub-view-toggle" role="group" aria-label="View">
        <button className="icon-button" type="button" title="List" aria-label="List" aria-pressed={viewMode === "list"} onClick={() => setViewMode("list")}><List size={16} /></button>
        <button className="icon-button" type="button" title="Grid" aria-label="Grid" aria-pressed={viewMode === "grid"} onClick={() => setViewMode("grid")}><LayoutGrid size={16} /></button>
      </div>
    </div>
  );
}

export function InstancesBatchBar({
  selectedInstances, batchActionProgress, batchDeleteProgress, selectedCanDelete,
  sending, setBatchDeleteConfirm, runBatch, batchGroup, setBatchGroup, batchTags, setBatchTags, setLabels, clearSelection,
}) {
  const tr = useTranslation();
  return (
    <div className="instances-batchbar">
      <div className="instances-batch-count">
        <strong>{selectedInstances.size}</strong>
        <span>{tr("已选择")}</span>
        {(batchActionProgress || batchDeleteProgress) && <small>{batchActionProgress || batchDeleteProgress}</small>}
      </div>
      <div className="instances-batch-actions">
        <button type="button" disabled={!selectedCanDelete || sending} title={!selectedCanDelete ? tr("批量删除只支持已停止实例，请先停止选中的运行实例。") : ""} onClick={() => setBatchDeleteConfirm(true)}><Trash2 size={14} />{tr("删除")}</button>
        <button type="button" disabled={sending} onClick={() => runBatch("start")}><Play size={14} />{tr("启动")}</button>
        <button type="button" disabled={sending} onClick={() => runBatch("stop")}><Square size={14} />{tr("停止")}</button>
        <button type="button" disabled={sending} onClick={() => runBatch("restart")}><RotateCw size={14} />{tr("重启")}</button>
      </div>
      <div className="instances-batch-labels">
        <input aria-label={tr("分组名称")} placeholder={tr("分组名称")} value={batchGroup} onChange={e => setBatchGroup(e.target.value)} />
        <button type="button" disabled={sending} onClick={() => setLabels("batch-set-group", { group: batchGroup })}>{tr("设分组")}</button>
        <input aria-label={tr("标签，用逗号分隔")} placeholder={tr("标签，用逗号分隔")} value={batchTags} onChange={e => setBatchTags(e.target.value)} />
        <button type="button" disabled={sending} onClick={() => setLabels("batch-set-tags", { tags: batchTags.split(",").map(tag => tag.trim()).filter(Boolean) })}>{tr("设标签")}</button>
      </div>
      <button className="instances-batch-clear" type="button" aria-label={tr("清空选择")} title={tr("清空选择")} onClick={clearSelection}><X size={15} /></button>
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
        const exitPlace = [ev.country, ev.region, ev.city].filter(Boolean).join(" · ");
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
              <span className={`hub-dot ${op?.running || openingId === item.id ? "busy" : state}`} aria-hidden="true" />
              <div className="hub-item-info">
                <strong>{item.name}</strong>
                {(item.group || (item.tags || []).length > 0) && (
                  <span className="hub-meta instance-labels">
                    {item.group && <span className="hub-badge">{item.group}</span>}
                    {(item.tags || []).map(tag => <span key={tag} className="hub-badge">{tag}</span>)}
                  </span>
                )}
                <span className="hub-meta">
                  {stateLabel}
                  {state === "running" && !op?.running && ["needs_update", "browser_unready"].includes(item.readiness) &&
                    ` · ${tr("浏览器连接暂时不可用")}`}
                  {item.proxy_name ? ` · ${tr("代理 {0}", item.proxy_name)}` : ""}
                  {item.cloned_from ? ` · ${tr("复制自 {0}", source?.name || item.cloned_from)}` : ""}
                </span>
                {item.proxy && (
                  <span className="hub-meta instance-exit" title={ex.state === "failed" && ex.reason ? localizeBackendMessage(ex.reason, tr) : undefined}>
                    <Network size={12} aria-hidden="true" />
                    {ev.ip
                      ? <>{tr("出口")} <code>{ev.ip}</code>{exitPlace ? ` · ${exitPlace}` : ""}{ex.state === "failed" ? ` · ${tr("验证失败")}` : ""}</>
                      : (ex.state === "missing" || ex.state === "stale") && coreRunning ? tr("出口检测中…") : tr("出口未知")}
                  </span>
                )}
                <span className="hub-meta hub-usage">
                  <HardDrive size={12} aria-hidden="true" title="Disk" />{formatBytes(item.disk_bytes)}
                  {state === "running" && item.ram_total_bytes > 0 && (
                    <>
                      <MemoryStick size={12} aria-hidden="true" title="RAM" />{formatBytes(item.ram_bytes)} / {formatBytes(item.ram_total_bytes)}
                      <Cpu size={12} aria-hidden="true" />{`CPU ${Number(item.cpu_percent || 0).toFixed(0)}%`}
                    </>
                  )}
                </span>
                {item.proxy_problem && <span className="hub-warning">{localizeBackendMessage(item.proxy_problem, tr)}</span>}
              </div>
              <div className="hub-actions">
                {op?.running && <LoaderCircle size={16} className="spin" aria-hidden="true" />}
                {actions.includes("open") && <button className="quiet-button" disabled={Boolean(openingId)} onClick={() => act("open")}>{openingId === item.id ? <LoaderCircle size={14} className="spin" /> : <ExternalLink size={14} />}{tr("打开工作台")}</button>}
                {actions.includes("start") && <button className="primary" disabled={sending} onClick={() => act("start")}><Play size={14} />{tr("启动")}</button>}
                {actions.includes("stop") && <button className="quiet-button" disabled={sending} onClick={() => act("stop")}><Square size={14} />{tr("停止")}</button>}
                {(state === "running" || state === "stopped") && <button className="quiet-button" disabled={sending} onClick={() => showNetwork(item)}><Network size={14} />网络</button>}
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
