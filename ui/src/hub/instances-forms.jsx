import React, { useEffect, useRef, useState } from "react";
import { AppWindow, Keyboard, LoaderCircle, MemoryStick, Minus, Monitor, MousePointer2, Network, Plus, RefreshCw, Rocket, Search, Send, Settings, Tag, Trash2, X, Zap } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { PRESET_GROUPS, canDeleteInstance, exitOf, formatBytes, parseTagsInput } from "../instances-model.mjs";
import { estimateFeatures, presetFeatures } from "../instance-config.mjs";
import { desktopQuery, sendInstanceDesktopInput, triggerInstanceAppAction } from "./instances-api.mjs";

export function ProxySelect({ proxies, value, onChange, label, allLabel }) {
  const tr = useTranslation();
  return (
    <select aria-label={label} value={value} onChange={e => onChange(e.target.value)}>
      <option value="" disabled={!allLabel}>{allLabel ? tr(allLabel) : tr("选择代理")}</option>
      {proxies.map(p => (
        <option key={p.id} value={p.id} disabled={!allLabel && Boolean(p.problem)}>{p.problem ? tr("{0}（不可用）", p.name) : tr("{0} · 端口 {1}", p.name, p.port)}</option>
      ))}
    </select>
  );
}

export function SelectBox({ checked, indeterminate = false, disabled, onChange, label }) {
  const input = useRef(null);
  useEffect(() => {
    if (input.current) input.current.indeterminate = indeterminate;
  }, [indeterminate]);
  return (
    <input
      ref={input}
      type="checkbox"
      className="hub-node-check select-box"
      aria-label={label}
      title={label}
      checked={checked}
      disabled={disabled}
      onChange={onChange}
    />
  );
}

function ConfigStepper({ value, min, max, onChange, suffix, disabled, label }) {
  const clamp = next => Math.min(max, Math.max(min, Number(next) || min));
  return (
    <div className={`settings-stepper ${disabled ? "disabled" : ""}`}>
      <button type="button" aria-label="−" disabled={disabled} onClick={() => onChange(clamp(Number(value) - 1))}><Minus size={14} /></button>
      <input type="number" aria-label={label} min={min} max={max} value={value} disabled={disabled} onChange={event => onChange(clamp(event.target.value))} />
      <span>{suffix}</span>
      <button type="button" aria-label="+" disabled={disabled} onClick={() => onChange(clamp(Number(value) + 1))}><Plus size={14} /></button>
    </div>
  );
}

export function DesktopPanel({ item, target, setTarget, apps, onClose }) {
  const tr = useTranslation();
  const [tick, setTick] = useState(0), [failed, setFailed] = useState(false), [error, setError] = useState("");
  const [text, setText] = useState("");
  const dimensions = useRef({ width: 0, height: 0 });
  const lastPointer = useRef(0);
  const nextFrame = useRef(null);
  const scheduleFrame = delay => {
    if (nextFrame.current) clearTimeout(nextFrame.current);
    nextFrame.current = setTimeout(() => setTick(value => value + 1), delay);
  };
  useEffect(() => {
    setFailed(false);
    return () => { if (nextFrame.current) clearTimeout(nextFrame.current); };
  }, [target.target, target.id, target.plugin, target.app]);
  const point = event => {
    const bounds = event.currentTarget.getBoundingClientRect();
    const width = dimensions.current.width || event.currentTarget.naturalWidth || bounds.width;
    const height = dimensions.current.height || event.currentTarget.naturalHeight || bounds.height;
    return {
      x: Math.max(0, Math.min(width - 1, Math.round((event.clientX - bounds.left) / bounds.width * width))),
      y: Math.max(0, Math.min(height - 1, Math.round((event.clientY - bounds.top) / bounds.height * height))),
    };
  };
  const send = async body => {
    setError("");
    try {
      await sendInstanceDesktopInput(item.id, { ...target, ...body });
    } catch (e) {
      setError(e.message);
    }
  };
  const move = event => {
    const now = performance.now();
    if (now - lastPointer.current < 90) return;
    lastPointer.current = now;
    send({ action: "pointer", ...point(event), button_mask: 0 });
  };
  const click = event => {
    event.preventDefault();
    send({ action: "click", ...point(event), button_mask: event.button === 2 ? 4 : 1 });
  };
  const wheel = event => {
    event.preventDefault();
    send({ action: "scroll", ...point(event), delta_y: event.deltaY > 0 ? 1 : -1 });
  };
  const chooseTarget = value => {
    if (value === "browser") return setTarget({ target: "browser" });
    if (value === "claude") return setTarget({ target: "claude" });
    const [plugin, app] = value.split("/", 2);
    setTarget({ target: "app", plugin, app });
  };
  const current = target.target === "app" ? `${target.plugin}/${target.app}` : target.target || "browser";
  return (
    <div className="hub-desktop-panel">
      <div className="hub-section-heading">
        <div>
          <h2><Monitor size={17} />{tr("实例桌面")} · {item.name}</h2>
          <p className="field-help">{tr("直接操作实例的图形桌面；点击、移动指针、滚轮和键盘输入都会发送到实例。")}</p>
        </div>
        <button className="icon-button" type="button" title={tr("关闭")} aria-label={tr("关闭")} onClick={onClose}><X size={16} /></button>
      </div>
      <div className="hub-row-form">
        <select aria-label={tr("桌面目标")} value={current} onChange={e => chooseTarget(e.target.value)}>
          <option value="browser">{tr("浏览器桌面")}</option>
          <option value="claude">{tr("Claude Desktop")}</option>
          {apps.map(app => <option key={`${app.plugin}/${app.id}`} value={`${app.plugin}/${app.id}`}>{app.title}</option>)}
        </select>
        <button className="quiet-button" type="button" onClick={() => setTick(value => value + 1)}><RefreshCw size={14} />{tr("刷新画面")}</button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      <div className="hub-desktop-frame">
        <img
          className={failed ? "is-unavailable" : ""}
          alt={tr("{0} 的桌面", item.name)}
          src={`/api/instances/${item.id}/desktop${desktopQuery(target)}${desktopQuery(target) ? "&" : "?"}t=${tick}`}
          onLoad={event => {
            dimensions.current = { width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight };
            setFailed(false);
            scheduleFrame(1500);
          }}
          onError={() => {
            setFailed(true);
            scheduleFrame(2000);
          }}
          onMouseMove={move}
          onClick={click}
          onContextMenu={event => { event.preventDefault(); click(event); }}
          onWheel={wheel}
        />
        {failed && <div className="hub-desktop-empty"><Monitor size={28} /><span>{tr("这个桌面当前不可用，正在自动重试。确认目标应用已启动后再试。")}</span><button className="quiet-button" type="button" onClick={() => { setFailed(false); setTick(value => value + 1); }}><RefreshCw size={14} />{tr("立即重试")}</button></div>}
      </div>
      <div className="hub-desktop-controls">
        <Keyboard size={15} />
        <input aria-label={tr("发送文字到桌面")} placeholder={tr("输入文字并发送到当前焦点窗口")} value={text}
          onChange={e => setText(e.target.value)}
          onKeyDown={e => { if (e.key === "Enter" && text) { e.preventDefault(); send({ action: "text", text }); setText(""); } }} />
        <button className="primary" type="button" disabled={!text} onClick={() => { send({ action: "text", text }); setText(""); }}><Send size={14} />{tr("发送")}</button>
        {["Enter", "Tab", "Escape", "Backspace", "Delete"].map(key => (
          <button className="quiet-button" type="button" key={key} onClick={() => send({ action: "key", key })}>{key}</button>
        ))}
        <button className="quiet-button" type="button" title="Ctrl+C" onClick={() => send({ action: "key", key: "c", modifiers: ["ctrl"] })}>Ctrl+C</button>
        <button className="quiet-button" type="button" title="Ctrl+V" onClick={() => send({ action: "key", key: "v", modifiers: ["ctrl"] })}>Ctrl+V</button>
      </div>
      <p className="field-help"><MousePointer2 size={12} />{tr("画面会自动刷新；操作延迟时先点一次“刷新画面”，状态会在下一帧显示。")}</p>
    </div>
  );
}

export function AppsPanel({ item, apps, loading, error, onLoad, onOpenDesktop }) {
  const tr = useTranslation();
  const [busy, setBusy] = useState(""), [actionError, setActionError] = useState("");
  const claude = apps?.claude || null;
  const act = async (kind, app, action) => {
    const key = `${kind}:${app?.plugin || ""}:${app?.id || ""}:${action}`;
    setBusy(key);
    setActionError("");
    try {
      await triggerInstanceAppAction(item.id, kind, app, action);
      await onLoad();
    } catch (e) {
      setActionError(e.message);
    } finally {
      setBusy("");
    }
  };
  return (
    <div className="hub-apps-panel">
      <div className="hub-section-heading">
        <div>
          <h2><AppWindow size={17} />{tr("应用与桌面")} · {item.name}</h2>
          <p className="field-help">{tr("启动插件应用或 Claude Desktop，并直接查看各自的桌面画面。")}</p>
        </div>
        <button className="quiet-button" type="button" onClick={onLoad} disabled={loading}><RefreshCw size={14} className={loading ? "spin" : ""} />{tr("刷新")}</button>
      </div>
      {error && <p className="hub-error" role="alert">{error}</p>}
      {actionError && <p className="hub-error" role="alert">{actionError}</p>}
      {loading && !apps && <p className="field-help"><LoaderCircle size={14} className="spin" />{tr("正在读取应用状态…")}</p>}
      {apps?.problem && <p className="hub-warning">{apps.problem}</p>}
      {apps && (
        <div className="hub-apps-list">
          <div className="hub-app-row">
            <div><strong>Claude Desktop</strong><span className="hub-meta">{claude?.installed ? `${claude.version || ""}${claude.running ? ` · ${tr("运行中")}` : ""}` : tr("未安装")}{claude?.failure_reason ? ` · ${claude.failure_reason}` : ""}</span></div>
            <div className="hub-actions">
              {!claude?.installed && <button className="primary" disabled={Boolean(busy)} onClick={() => act("claude", null, "install")}>{tr("安装")}</button>}
              {claude?.installed && !claude.running && <button className="primary" disabled={Boolean(busy)} onClick={() => act("claude", null, "start")}>{tr("启动")}</button>}
              {claude?.running && <button className="quiet-button" disabled={Boolean(busy)} onClick={() => act("claude", null, "stop")}>{tr("停止")}</button>}
              {claude?.installed && <button className="quiet-button" onClick={() => onOpenDesktop({ target: "claude" })}><Monitor size={14} />{tr("打开桌面")}</button>}
            </div>
          </div>
          {(apps.apps || []).map(app => (
            <div className="hub-app-row" key={`${app.plugin}/${app.id}`}>
              <div><strong>{app.title}</strong><span className="hub-meta">{app.plugin} · {app.installed ? app.version || tr("已安装") : tr("未安装")}{app.running ? ` · ${tr("运行中")}` : ""}{app.busy ? ` · ${app.message || tr("处理中")}` : ""}</span></div>
              <div className="hub-actions">
                {!app.installed && <button className="primary" disabled={Boolean(busy)} onClick={() => act("app", app, "install")}>{tr("安装")}</button>}
                {app.installed && !app.running && <button className="primary" disabled={Boolean(busy)} onClick={() => act("app", app, "start")}>{tr("启动")}</button>}
                {app.running && <button className="quiet-button" disabled={Boolean(busy)} onClick={() => act("app", app, "stop")}>{tr("停止")}</button>}
                {app.installed && <button className="quiet-button" onClick={() => onOpenDesktop({ target: "app", plugin: app.plugin, app: app.id })}><Monitor size={14} />{tr("打开桌面")}</button>}
              </div>
            </div>
          ))}
          {!apps.apps?.length && <p className="field-help">{tr("这个实例没有启用带桌面应用的插件。")}</p>}
        </div>
      )}
    </div>
  );
}

export function GroupSuggestionsDatalist({ id = "cage-group-suggestions", groups = [] }) {
  const all = [...new Set([...PRESET_GROUPS, ...(groups || []).filter(Boolean)])];
  return (
    <datalist id={id}>
      {all.map(group => <option key={group} value={group} />)}
    </datalist>
  );
}

export function CreateInstanceForm({
  newName, setNewName, newProxy, setNewProxy, newBase, setNewBase,
  newGroup, setNewGroup, newTags, setNewTags,
  proxies, baseVersions, sending, onSubmit, onCancel, hideHeader = false,
}) {
  const tr = useTranslation();
  return (
    <form className={hideHeader ? "instances-create-form-inner" : "hub-create-form"} onSubmit={onSubmit}>
      {hideHeader ? (
        <p className="field-help">{tr("名称用于区分实例；代理可在之后更换。")}</p>
      ) : (
        <div className="hub-section-heading">
          <div>
            <h2>{tr("新建实例")}</h2>
            <p className="field-help">{tr("名称用于区分实例；代理可在之后更换。")}</p>
          </div>
          <button className="quiet-button" type="button" onClick={onCancel}>{tr("取消")}</button>
        </div>
      )}
      <div className="hub-row-form">
        <input aria-label={tr("实例名称")} placeholder={tr("实例名称")} maxLength={40} autoFocus value={newName} onChange={e => setNewName(e.target.value)} />
        <ProxySelect proxies={proxies} value={newProxy} onChange={setNewProxy} label={tr("代理")} />
        {baseVersions.length > 0 && <select aria-label={tr("基础模板版本")} value={newBase} onChange={e => setNewBase(e.target.value)}>
          <option value="">{tr("当前版本（{0}）", baseVersions.find(version => version.active)?.label || tr("最新"))}</option>
          {baseVersions.map(version => <option key={version.id} value={version.id}>{version.label || version.id}</option>)}
        </select>}
        <input
          aria-label={tr("目标分组")}
          placeholder={tr("选择或输入分组（可选）")}
          list="cage-group-suggestions"
          maxLength={40}
          value={newGroup}
          onChange={e => setNewGroup(e.target.value)}
        />
        <input
          aria-label={tr("标签（可选）")}
          placeholder={tr("如：主力, 东京")}
          maxLength={80}
          value={newTags}
          onChange={e => setNewTags(e.target.value)}
        />
        <button className="primary" type="submit" disabled={sending || !newName.trim() || !newProxy}>
          {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("下一步")}
        </button>
      </div>
    </form>
  );
}

export function BatchCreateInstanceForm({
  proxyQuery, setProxyQuery, proxyCountries, setProxyCountries, countryOptions,
  verifiedOnly, setVerifiedOnly, unusedOnly, setUnusedOnly, uniqueExitIP, setUniqueExitIP,
  verifying, verifyProgress, verifyBatchExits,
  totalUsableProxies, filteredBatchProxies, allFilteredSelected, someFilteredSelected, toggleFilteredProxies,
  batchProxies, setBatchProxies, toggleProxy, exitInfo,
  proxyUsageMap, availableGroups = [],
  batchCount, setBatchCount, batchPrefix, setBatchPrefix,
  batchCreateGroup, setBatchCreateGroup, batchCreateTags, setBatchCreateTags,
  baseVersions, batchBase, setBatchBase, sending, onSubmit, onCancel, hideHeader = false,
}) {
  const tr = useTranslation();
  const count = Math.max(1, Number(batchCount) || 1);
  const totalCreate = batchProxies.length * count;
  const prefix = batchPrefix.trim() || "cage";
  const cleanTargetGroup = String(batchCreateGroup || "").trim();
  const groupChoices = [...new Set([...PRESET_GROUPS, ...(availableGroups || []).filter(Boolean)])];
  const visibleIds = new Set(filteredBatchProxies.map(p => p.id));
  const hiddenSelectedCount = batchProxies.filter(id => !visibleIds.has(id)).length;
  const toggleCountry = code => {
    setProxyCountries(current => current.includes(code)
      ? current.filter(value => value !== code)
      : [...current, code]);
  };
  return (
    <form className={hideHeader ? "instances-create-form-inner" : "hub-create-form"} onSubmit={onSubmit}>
      {hideHeader ? (
        <p className="field-help">{tr("选择代理；每个代理创建 1–20 个自动编号的实例。")}</p>
      ) : (
        <div className="hub-section-heading">
          <div>
            <h2>{tr("新建实例")} × N</h2>
            <p className="field-help">{tr("选择代理；每个代理创建 1–20 个自动编号的实例。")}</p>
          </div>
          <button className="quiet-button" type="button" onClick={onCancel}>{tr("取消")}</button>
        </div>
      )}
      <div className="batch-target-group-bar">
        <div className="batch-target-group-head">
          <strong>{tr("目标分组")}</strong>
          <small className="field-help">
            {cleanTargetGroup
              ? tr("代理占用按「{0}」判断，其他分组已用 IP 仍可复用", cleanTargetGroup)
              : tr("未指定分组时按全局全部实例判断占用")}
          </small>
        </div>
        <div className="batch-target-group-pills">
          <button
            type="button"
            className={`batch-country-chip${cleanTargetGroup === "" ? " active" : ""}`}
            onClick={() => setBatchCreateGroup("")}
          >
            {tr("不指定分组")}
          </button>
          {groupChoices.map(group => (
            <button
              key={group}
              type="button"
              className={`batch-country-chip${cleanTargetGroup === group ? " active" : ""}`}
              onClick={() => setBatchCreateGroup(cleanTargetGroup === group ? "" : group)}
            >
              {group}
            </button>
          ))}
          <input
            className="batch-target-group-input"
            aria-label={tr("目标分组")}
            placeholder={tr("或输入自定义分组")}
            list="cage-group-suggestions"
            maxLength={40}
            value={batchCreateGroup}
            onChange={e => setBatchCreateGroup(e.target.value)}
          />
        </div>
      </div>
      <div className="batch-proxy-toolbar">
        <label className="batch-proxy-search">
          <Search size={15} aria-hidden="true" />
          <input aria-label={tr("筛选代理")} placeholder={tr("名称 / IP / 国家 / 端口")} value={proxyQuery} onChange={e => setProxyQuery(e.target.value)} />
        </label>
        <label className="batch-verified-only">
          <input type="checkbox" checked={unusedOnly} onChange={e => setUnusedOnly(e.target.checked)} />
          {cleanTargetGroup ? tr("仅看「{0}」未使用", cleanTargetGroup) : tr("仅看未使用")}
        </label>
        <label className="batch-verified-only"><input type="checkbox" checked={uniqueExitIP} onChange={e => setUniqueExitIP(e.target.checked)} />{tr("按出口 IP 去重")}</label>
        <label className="batch-verified-only"><input type="checkbox" checked={verifiedOnly} onChange={e => setVerifiedOnly(e.target.checked)} />{tr("仅看已验证")}</label>
        <button className="quiet-button" type="button" disabled={verifying || !filteredBatchProxies.length} onClick={verifyBatchExits}>
          {verifying ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}
          {verifying ? tr("验证中 {0}/{1}", verifyProgress.done, verifyProgress.total) : tr("验证出口")}
        </button>
      </div>
      {countryOptions.length > 0 && (
        <div className="batch-country-chips" role="group" aria-label={tr("国家")}>
          <button
            type="button"
            className={`batch-country-chip${proxyCountries.length === 0 ? " active" : ""}`}
            onClick={() => setProxyCountries([])}
          >
            {tr("全部国家")}
          </button>
          {countryOptions.map(([code, name, countForCode]) => {
            const active = proxyCountries.includes(code);
            return (
              <button
                key={code}
                type="button"
                className={`batch-country-chip${active ? " active" : ""}`}
                aria-pressed={active}
                onClick={() => toggleCountry(code)}
                title={name}
              >
                {code}{countForCode ? ` (${countForCode})` : ""}
              </button>
            );
          })}
        </div>
      )}
      <div className="batch-proxy-list">
        <div className="batch-proxy-head">
          <SelectBox checked={allFilteredSelected} indeterminate={someFilteredSelected && !allFilteredSelected} disabled={!filteredBatchProxies.length} onChange={toggleFilteredProxies} label={tr("全选筛选结果")} />
          <span>{tr("代理")}</span><span>{tr("端口")}</span><span>{tr("国家")}</span><span>{tr("出口")}</span>
        </div>
        {filteredBatchProxies.map(proxy => {
          const ex = exitOf(proxy, exitInfo);
          const info = ex.verification || {};
          const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
          const selected = batchProxies.includes(proxy.id);
          const usage = proxyUsageMap?.get(proxy.id) || { total: proxy.used_by?.length || 0, inGroup: 0, otherGroups: 0 };
          let usageLabel = "";
          if (cleanTargetGroup) {
            if (usage.inGroup > 0 && usage.otherGroups > 0) usageLabel = tr("本组已用 {0} 个 · 其他分组 {1} 个", usage.inGroup, usage.otherGroups);
            else if (usage.inGroup > 0) usageLabel = tr("本组已用 {0} 个", usage.inGroup);
            else if (usage.otherGroups > 0) usageLabel = tr("本组未用 · 其他分组已用 {0} 个", usage.otherGroups);
          } else if (usage.total > 0) {
            usageLabel = tr("被 {0} 个实例使用", usage.total);
          }
          return (
            <label key={proxy.id} className={`batch-proxy-row ${selected ? "selected" : ""}`}>
              <SelectBox checked={selected} onChange={() => toggleProxy(proxy.id)} label={proxy.name} />
              <span className="batch-proxy-name"><strong>{proxy.name}</strong>{usageLabel && <small>{usageLabel}</small>}</span>
              <span className="batch-proxy-port">{proxy.port}</span>
              <span className="batch-proxy-country">{code ? <><b>{code}</b><small>{info.country || ""}</small></> : <small>—</small>}</span>
              <span className="batch-proxy-exit">
                {info.ip ? <><code>{info.ip}</code><small>{[info.city, info.region].filter(Boolean).join(" · ") || tr("已验证")}</small></>
                  : ex.state === "failed" ? <small className="error">{tr("验证失败")}</small>
                  : <small>{tr("未验证")}</small>}
              </span>
            </label>
          );
        })}
        {!filteredBatchProxies.length && <div className="batch-proxy-empty">{tr("没有匹配的代理")}</div>}
      </div>
      <div className="batch-proxy-selection">
        <div className="batch-proxy-selection-meta">
          <span>{tr("显示 {0} / 共 {1} 个代理", filteredBatchProxies.length, totalUsableProxies)}</span>
          <span>·</span>
          <strong>{tr("已选择 {0} 个代理", batchProxies.length)}</strong>
          {hiddenSelectedCount > 0 && (
            <>
              <span className="batch-hidden-warn">{tr("已选中有 {0} 个不在当前筛选结果中", hiddenSelectedCount)}</span>
              <button
                className="quiet-button"
                type="button"
                onClick={() => setBatchProxies(current => current.filter(id => visibleIds.has(id)))}
              >
                {tr("仅保留当前筛选已选")}
              </button>
            </>
          )}
        </div>
        <button className="quiet-button" type="button" disabled={!batchProxies.length} onClick={() => setBatchProxies([])}>{tr("清空选择")}</button>
      </div>
      <div className="hub-row-form">
        <label className="hub-field">{tr("每代理实例数")}
          <input className="hub-port-input" inputMode="numeric" value={batchCount}
            onChange={e => setBatchCount(e.target.value.replace(/\D/g, "").slice(0, 2))} />
        </label>
        <label className="hub-field">{tr("名称前缀")}
          <input maxLength={32} value={batchPrefix} onChange={e => setBatchPrefix(e.target.value)} />
        </label>
        <label className="hub-field">{tr("标签（可选）")}
          <input
            aria-label={tr("标签（可选）")}
            placeholder={tr("如：主力, 东京")}
            maxLength={80}
            value={batchCreateTags}
            onChange={e => setBatchCreateTags(e.target.value)}
          />
        </label>
        {baseVersions.length > 0 && <label className="hub-field">{tr("基础模板")}
          <select value={batchBase} onChange={e => setBatchBase(e.target.value)}>
            <option value="">{tr("当前版本")}</option>
            {baseVersions.map(version => <option key={version.id} value={version.id}>{version.label || version.id}</option>)}
          </select>
        </label>}
      </div>
      <p className="field-help">
        {totalCreate > 0
          ? tr("将创建 {0} 个实例（{1} 个代理 × 每代理 {2} 个），命名如 {3}", totalCreate, batchProxies.length, count, `${prefix}-01, ${prefix}-02…`)
          : tr("选择代理；每个代理创建 1–20 个自动编号的实例。")}
      </p>
      <div className="hub-form-actions">
        <button className="primary" type="submit" disabled={sending || batchProxies.length === 0 || Number(batchCount) < 1 || Number(batchCount) > 20}>
          {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}
          {totalCreate > 0 ? tr("新建 {0} 个实例", totalCreate) : tr("新建实例")}
        </button>
      </div>
    </form>
  );
}

export function ImportInstanceForm({ importFile, setImportFile, importName, setImportName, importProxy, setImportProxy, proxies, importing, onSubmit, onCancel }) {
  const tr = useTranslation();
  return (
    <form className="hub-create-form" onSubmit={onSubmit}>
      <div className="hub-section-heading">
        <div>
          <h2>{tr("导入实例")}</h2>
          <p className="field-help">{tr("选择以前导出的 .cageenv 文件。导入会创建独立实例，并重新生成机器标识和代理绑定。")}</p>
        </div>
        <button className="quiet-button" type="button" disabled={importing} onClick={onCancel}>{tr("取消")}</button>
      </div>
      <div className="hub-row-form">
        <input type="file" accept=".cageenv,application/x-cageenv" aria-label={tr("实例文件")} onChange={e => setImportFile(e.target.files?.[0] || null)} />
        <input aria-label={tr("导入后的实例名称")} value={importName} maxLength={40} onChange={e => setImportName(e.target.value)} />
        <ProxySelect proxies={proxies} value={importProxy} onChange={setImportProxy} label={tr("代理")} />
        <button className="primary" type="submit" disabled={importing || !importFile || !importProxy || !importName.trim()}>
          {importing ? <LoaderCircle size={14} className="spin" /> : null}{tr("开始导入")}
        </button>
      </div>
      {importing && <p className="field-help" role="status">{tr("正在读取实例磁盘并创建新实例；大磁盘可能需要几分钟。")}</p>}
    </form>
  );
}

export function CreateConfigModal({ createConfig, configDraft, setConfigDraft, configDefaults, configApplying, error, setConfigResource, updateConfigFeature, onCancel, onConfirm }) {
  const tr = useTranslation();
  const configEstimate = estimateFeatures(configDraft.features);
  const configPresetLabel = configDraft.features.preset === "browser" ? tr("轻量浏览器")
    : configDraft.features.preset === "workbench" ? tr("完整工作台") : tr("自定义");
  return (
    <div className="instance-config-backdrop">
      <section className="instance-config-dialog" role="dialog" aria-modal="true" aria-labelledby="create-config-title"
        onKeyDown={event => {
          if (event.key === "Escape") { event.preventDefault(); onCancel(); }
          if (event.key !== "Tab") return;
          const controls = [...event.currentTarget.querySelectorAll("button:not(:disabled), input:not(:disabled)")].filter(node => !node.closest("[inert]"));
          const edge = event.shiftKey ? controls.at(0) : controls.at(-1);
          if (edge && edge === document.activeElement) {
            event.preventDefault();
            (event.shiftKey ? controls.at(-1) : controls.at(0))?.focus();
          }
        }}>
        <header className="instance-config-header">
          <div>
            <h2 id="create-config-title">{createConfig.mode === "single" ? tr("配置新实例") : tr("配置 {0} 个新实例", createConfig.total)}</h2>
            <p>{tr("所有实例将统一使用下面的计算资源和启动项。")}</p>
          </div>
          <button className="icon-button" type="button" autoFocus aria-label={tr("取消")} title={tr("取消")} disabled={configApplying} onClick={onCancel}><X size={18} /></button>
        </header>

        <div className="instance-config-body" inert={configApplying || undefined}>
          {error && <p className="hub-error" role="alert">{error}</p>}
          <section className="instance-config-section">
            <div className="instance-config-section-head">
              <MemoryStick size={18} />
              <div><h3>{tr("计算资源")}</h3><p>{tr("创建时写入资源上限，首次启动立即生效。")}</p></div>
            </div>
            <label className="instance-config-auto">
              <span><strong>{tr("自动分配")}</strong><small>{tr("启动时按主机可用内存决定。")}</small></span>
              <input type="checkbox" checked={configDraft.resources.automatic} onChange={event => setConfigDraft({
                ...configDraft,
                resources: { ...configDraft.resources, automatic: event.target.checked },
              })} />
            </label>
            <div className="instance-config-resources">
              <div><span>{tr("内存")}</span><ConfigStepper label={tr("内存")} value={configDraft.resources.memory_gib} min={configDefaults.min_memory_gib} max={configDefaults.max_memory_gib} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("memory_gib", value)} suffix="GiB" /></div>
              <div><span>{tr("CPU 核心")}</span><ConfigStepper label={tr("CPU 核心")} value={configDraft.resources.cpus} min={1} max={configDefaults.max_cpus} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("cpus", value)} suffix="vCPU" /></div>
              <div><span>{tr("硬盘")}</span><ConfigStepper label={tr("硬盘")} value={configDraft.resources.disk_gib} min={configDefaults.min_disk_gib} max={configDefaults.max_disk_gib} disabled={configDraft.resources.automatic} onChange={value => setConfigResource("disk_gib", value)} suffix="GiB" /></div>
            </div>
          </section>

          <section className="instance-config-section">
            <div className="instance-config-section-head">
              <Settings size={18} />
              <div><h3>{tr("启动项")}</h3><p>{tr("选择完整工作台、轻量浏览器，或自行调整。")}</p></div>
            </div>
            <div className="instance-config-presets">
              <button type="button" className={configDraft.features.preset === "workbench" ? "selected" : ""} onClick={() => setConfigDraft({ ...configDraft, features: presetFeatures("workbench", configDraft.features) })}>
                <Rocket size={18} /><span><strong>{tr("完整工作台")}</strong><small>{tr("保留全部现有能力")}</small></span>
              </button>
              <button type="button" className={configDraft.features.preset === "browser" ? "selected" : ""} onClick={() => setConfigDraft({ ...configDraft, features: presetFeatures("browser", configDraft.features) })}>
                <Zap size={18} /><span><strong>{tr("轻量浏览器")}</strong><small>{tr("关闭音频、升级与多余终端")}</small></span>
              </button>
            </div>
            <div className="instance-config-toggles">
              <label><span>{tr("恢复上次标签页")}</span><input type="checkbox" checked={configDraft.features.browser.restore_tabs} onChange={event => updateConfigFeature(["browser", "restore_tabs"], event.target.checked)} /></label>
              <div className="instance-config-inline"><span>{tr("浏览器渲染进程上限")}</span><ConfigStepper label={tr("浏览器渲染进程上限")} value={configDraft.features.browser.renderer_limit} min={0} max={8} onChange={value => updateConfigFeature(["browser", "renderer_limit"], value)} suffix={tr("个")} /></div>
              <label><span>{tr("虚拟音频")}</span><input type="checkbox" checked={configDraft.features.services.audio} onChange={event => updateConfigFeature(["services", "audio"], event.target.checked)} /></label>
              <label><span>{tr("无人值守系统升级")}</span><input type="checkbox" checked={configDraft.features.services.unattended_upgrades} onChange={event => updateConfigFeature(["services", "unattended_upgrades"], event.target.checked)} /></label>
              <label><span>{tr("额外 TTY 与串口登录")}</span><input type="checkbox" checked={configDraft.features.services.extra_ttys} onChange={event => updateConfigFeature(["services", "extra_ttys"], event.target.checked)} /></label>
              <label><span>{tr("显示节流")}</span><input type="checkbox" checked={configDraft.features.services.display_governor} onChange={event => updateConfigFeature(["services", "display_governor"], event.target.checked)} /></label>
            </div>
          </section>
        </div>

        <footer className="instance-config-footer">
          <div className="instance-config-estimate">
            <MemoryStick size={17} />
            <div>
              <strong>{configPresetLabel} · {configDraft.resources.memory_gib} GiB · {configDraft.resources.cpus} vCPU</strong>
              <small>{tr("预计最低约 {0} GiB；将应用于 {1} 个实例。", configEstimate.toFixed(2), createConfig.total)}</small>
            </div>
          </div>
          <div className="instance-config-actions">
            <button className="quiet-button" type="button" disabled={configApplying} onClick={onCancel}>{tr("取消")}</button>
            <button className="primary" type="button" disabled={configApplying} onClick={onConfirm}>
              {configApplying ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}
              {configApplying ? tr("正在创建并应用配置…") : createConfig.mode === "single" ? tr("创建实例") : tr("创建 {0} 个实例", createConfig.total)}
            </button>
          </div>
        </footer>
      </section>
    </div>
  );
}

export function InstanceNetworkPanel({ item, state, network, networkError, networkRates, dnsDraft, setDnsDraft, dnsSaving, saveDNS, portDraft, setPortDraft, portSaving, savePortForwards, networkChecking, checkNetwork, onClose }) {
  const tr = useTranslation();
  return (
    <div className="hub-network-panel">
      {networkError && <p className="hub-error" role="alert">{networkError}</p>}
      {!network && !networkError && <p className="field-help">正在读取网络状态…</p>}
      {network && (
        <>
          <div className="hub-network-grid">
            <span>Public IP</span><strong>{network.public_ip || "—"}</strong>
            <span>Guest IP</span><span>{network.guest_ip || "—"}</span>
            <span>Exit</span><span>{[network.country, network.region, network.city].filter(Boolean).join(" · ") || "—"}</span>
            <span>Status</span><span>{network.network_paused ? "已暂停" : network.network_open ? "已放行" : "未放行"}{network.network_error ? ` · ${network.network_error}` : ""}</span>
            <span>Proxy</span><span>{network.proxy_name ? `${network.proxy_name} · ${network.proxy_port}` : "—"} {network.proxy_running ? "· 运行中" : ""}</span>
            <span>{tr("实例流量")}</span><span>{network.guest_stats_available ? `↑ ${formatBytes(network.guest_upload_total)} · ↓ ${formatBytes(network.guest_download_total)}` : tr("当前环境控制器不支持实例流量统计")}</span>
            <span>{tr("实例速率")}</span><span>↑ {formatBytes(networkRates.up)}/s · ↓ {formatBytes(networkRates.down)}/s</span>
            <span>{tr("代理累计（共用）")}</span><span>↑ {formatBytes(network.upload_total)} · ↓ {formatBytes(network.download_total)}</span>
            <span>DNS</span><span>{network.dns_url || "—"}{network.dns_fallback?.length ? ` · ${network.dns_fallback.join(", ")}` : ""}</span>
            <span>Port forwards</span><span>{network.port_forwards?.length ? network.port_forwards.map(p => `${p.host_ip || "127.0.0.1"}:${p.host_port} → ${p.guest_ip || "guest"}:${p.guest_port}${p.proto ? `/${p.proto}` : ""}`).join("；") : "—"}</span>
          </div>
          {network.controller_error && <p className="hub-warning">{network.controller_error}</p>}
          <div className="hub-dns-edit">
            <label className="hub-field">DNS over HTTPS
              <input value={dnsDraft} onChange={e => setDnsDraft(e.target.value)} placeholder="https://1.1.1.1/dns-query" />
            </label>
            <button className="quiet-button" type="button" disabled={dnsSaving || !dnsDraft.trim() || dnsDraft === network.dns_url} onClick={() => saveDNS(item)}>{dnsSaving ? <LoaderCircle size={14} className="spin" /> : null}{tr("保存 DNS（下次启动生效）")}</button>
          </div>
          {state === "stopped" && (
            <div className="hub-port-editor">
              <div className="hub-port-head"><strong>{tr("端口转发")}</strong><button className="quiet-button" type="button" onClick={() => setPortDraft(current => [...current, { host_ip: "127.0.0.1", host_port: "", guest_ip: "127.0.0.1", guest_port: "", proto: "tcp" }])}>{tr("添加端口")}</button></div>
              {portDraft.length === 0 && <p className="field-help">{tr("没有端口转发。")}</p>}
              {portDraft.map((forward, index) => (
                <div className="hub-port-row" key={index}>
                  <input aria-label={tr("监听 IP")} value={forward.host_ip} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, host_ip: e.target.value } : row))} />
                  <span>:</span>
                  <input aria-label={tr("主机端口")} inputMode="numeric" value={forward.host_port} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, host_port: e.target.value.replace(/\D/g, "").slice(0, 5) } : row))} />
                  <span>→</span>
                  <input aria-label={tr("客机 IP")} value={forward.guest_ip} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, guest_ip: e.target.value } : row))} />
                  <span>:</span>
                  <input aria-label={tr("客机端口")} inputMode="numeric" value={forward.guest_port} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, guest_port: e.target.value.replace(/\D/g, "").slice(0, 5) } : row))} />
                  <select aria-label={tr("协议")} value={forward.proto} onChange={e => setPortDraft(current => current.map((row, i) => i === index ? { ...row, proto: e.target.value } : row))}><option value="tcp">TCP</option><option value="udp">UDP</option></select>
                  <button className="icon-button hub-delete" type="button" title={tr("删除此端口")} onClick={() => setPortDraft(current => current.filter((_, i) => i !== index))}><Trash2 size={14} /></button>
                </div>
              ))}
              <div className="hub-form-actions">
                <button className="quiet-button" type="button" disabled={portSaving || portDraft.some(row => !row.host_port || !row.guest_port)} onClick={() => savePortForwards(item)}>{portSaving ? <LoaderCircle size={14} className="spin" /> : null}{tr("保存端口转发（下次启动生效）")}</button>
              </div>
            </div>
          )}
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" onClick={onClose}>{tr("关闭")}</button>
            <button className="primary" type="button" disabled={networkChecking || state !== "running"} onClick={() => checkNetwork(item)}>{networkChecking ? <LoaderCircle size={14} className="spin" /> : <Network size={14} />}{tr("连通性测试")}</button>
          </div>
        </>
      )}
    </div>
  );
}

export function InstanceInlineForm({ editing, setForm, item, proxies, usableProxyIDs, sending, onSubmit }) {
  const tr = useTranslation();
  return (
    <form className="hub-item-form" onSubmit={onSubmit}>
      {editing.kind === "delete" && (
        <>
          <p className="field-help">{tr("将永久删除实例“{0}”的虚拟机磁盘、登录状态和配置，无法恢复。", item.name)}</p>
          {!canDeleteInstance(item) && <p className="field-help">{tr("删除只支持已停止实例。请先回到实例列表停止它。")}</p>}
        </>
      )}
      {editing.kind === "reinitialize" && (
        <>
          <p className="field-help">{tr("将保留实例编号、名称、创建位置和代理“{0}”，删除当前虚拟机、登录状态、配置和应用数据，然后按当前基础环境重新生成。实例会保持停止。", item.proxy_name || item.proxy || "—")}</p>
          <p className="field-help">{tr("旧数据只在初始化期间作为恢复点；成功后会删除。外部存储目录不会被删除，但会从这个实例解除。")}</p>
        </>
      )}
      {(editing.kind === "rename" || editing.kind === "clone") && (
        <input aria-label={editing.kind === "clone" ? tr("副本名称") : tr("新名称")} maxLength={40} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
      )}
      {editing.kind === "set-labels" && (
        <div className="instance-labels-editor">
          <div className="instance-labels-row">
            <label className="instance-labels-field">
              <span>{tr("分组")}</span>
              <input
                aria-label={tr("分组名称")}
                placeholder={tr("留空则不分组")}
                list="cage-group-suggestions"
                maxLength={40}
                autoFocus
                value={editing.group || ""}
                onChange={e => setForm({ ...editing, group: e.target.value })}
              />
              {editing.group && (
                <button className="quiet-button" type="button" onClick={() => setForm({ ...editing, group: "" })}>{tr("清空")}</button>
              )}
            </label>
          </div>
          <div className="instance-labels-row">
            <span className="instance-labels-label">{tr("标签")}</span>
            <div className="instance-tag-editor">
              {(editing.tags || []).map(tag => (
                <span key={tag} className="instance-tag-chip">
                  <span>{tag}</span>
                  <button
                    type="button"
                    aria-label={tr("移除 {0}", tag)}
                    onClick={() => setForm({ ...editing, tags: (editing.tags || []).filter(t => t !== tag) })}
                  >
                    <X size={11} />
                  </button>
                </span>
              ))}
              {!(editing.tags || []).length && <small className="field-help">{tr("暂无标签")}</small>}
              <div className="instance-tag-add">
                <input
                  aria-label={tr("标签")}
                  placeholder={tr("输入新标签，回车添加")}
                  value={editing.tagInput || ""}
                  onChange={e => setForm({ ...editing, tagInput: e.target.value })}
                  onKeyDown={e => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      const added = parseTagsInput(editing.tagInput);
                      if (added.length) {
                        setForm({ ...editing, tags: [...new Set([...(editing.tags || []), ...added])], tagInput: "" });
                      }
                    }
                  }}
                />
                <button
                  className="quiet-button"
                  type="button"
                  disabled={!parseTagsInput(editing.tagInput).length}
                  onClick={() => {
                    const added = parseTagsInput(editing.tagInput);
                    if (added.length) {
                      setForm({ ...editing, tags: [...new Set([...(editing.tags || []), ...added])], tagInput: "" });
                    }
                  }}
                >
                  <Tag size={12} />{tr("添加")}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
      {editing.kind === "clone" && <p className="field-help">{tr("复制需要原实例已停止。副本有新的机器标识，经所选代理联网。")}</p>}
      {editing.kind === "set-proxy" && <p className="field-help">{tr("实例下次启动时经新代理联网，并重新检查网络。")}</p>}
      {(editing.kind === "clone" || editing.kind === "set-proxy") && (
        <ProxySelect proxies={proxies} value={editing.proxy} onChange={proxy => setForm({ ...editing, proxy })} label={tr("代理")} />
      )}
      <div className="hub-form-actions">
        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
        {editing.kind === "delete" || editing.kind === "reinitialize"
          ? <button className="primary danger" type="submit" disabled={sending || (editing.kind === "delete" && !canDeleteInstance(item))} autoFocus>{tr(editing.kind === "delete" ? "确认删除" : "确认重新初始化")}</button>
          : <button className="primary" type="submit" disabled={sending || ((editing.kind === "rename" || editing.kind === "clone") && !editing.value.trim()) || ((editing.kind === "clone" || editing.kind === "set-proxy") && !usableProxyIDs.has(editing.proxy))}>
            {editing.kind === "clone" ? tr("开始复制") : tr("保存")}
          </button>}
      </div>
    </form>
  );
}
