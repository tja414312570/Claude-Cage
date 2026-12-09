import React, { useCallback, useEffect, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Clock, History, Minimize2, RefreshCw, Shield, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import {
  isModalMinimized,
  minimizeModal,
  pendingTrayEventName,
  restoreModal,
  syncMinimizedKeys,
} from "./pending-tray.mjs";
import "./authz.css";

let cachedCatalog = null;
let catalogPromise = null;

export function useAuthzCatalog() {
  const [catalog, setCatalog] = useState(cachedCatalog);
  const [error, setError] = useState("");
  useEffect(() => {
    if (cachedCatalog) return undefined;
    let live = true;
    if (!catalogPromise) {
      catalogPromise = hubApi("/authz/catalog").then(data => {
        cachedCatalog = data;
        return data;
      }).catch(err => {
        catalogPromise = null;
        throw err;
      });
    }
    catalogPromise
      .then(data => { if (live) setCatalog(data); })
      .catch(err => { if (live) setError(err.message); });
    return () => { live = false; };
  }, []);
  return { catalog, error };
}

export function isTrustActive(trust) {
  if (!trust || !trust.mode || trust.mode === "none") return false;
  if (trust.mode === "always") return true;
  if (trust.mode === "24h" && trust.until) {
    const t = Date.parse(trust.until);
    return !Number.isNaN(t) && t > Date.now();
  }
  return false;
}

export function TrustBadge({ trust }) {
  const tr = useTranslation();
  if (!isTrustActive(trust)) return null;
  const label = trust.mode === "always" ? tr("已永久信任") : tr("已信任 24h");
  const tip = trust.mode === "24h" && trust.until
    ? new Date(trust.until).toLocaleString(activeInterfaceLanguage())
    : "";
  return (
    <span className="authz-trust-pill" title={tip}>
      <ShieldCheck size={11} aria-hidden="true" />
      {label}
    </span>
  );
}

export function PermissionMatrixEditor({
  catalog,
  declaredIds = null,
  policies = {},
  onChangePolicies,
  trust = { mode: "none" },
  onChangeTrust,
  network = null,
  allowedHosts = null,
  onToggleHost = null,
  busy = false,
}) {
  const tr = useTranslation();
  const [collapsed, setCollapsed] = useState(() => new Set());
  const declaredSet = useMemo(
    () => (Array.isArray(declaredIds) ? new Set(declaredIds) : null),
    [declaredIds],
  );

  const visibleGroups = useMemo(() => {
    if (!catalog) return [];
    const byGroup = new Map();
    for (const g of catalog.groups || []) byGroup.set(g.id, { ...g, perms: [] });
    for (const p of catalog.permissions || []) {
      if (declaredSet && !declaredSet.has(p.id)) continue;
      const g = byGroup.get(p.group);
      if (g) g.perms.push(p);
    }
    return [...byGroup.values()].filter(g => g.perms.length > 0);
  }, [catalog, declaredSet]);

  if (!catalog) return <p className="field-help">{tr("正在加载权限目录…")}</p>;

  const trustMode = isTrustActive(trust) ? trust.mode : "none";

  const applyPreset = preset => {
    const next = { ...policies };
    for (const g of visibleGroups) {
      for (const p of g.perms) {
        if (preset.policies?.[p.id]) next[p.id] = preset.policies[p.id];
      }
    }
    onChangePolicies(next);
  };

  const setPolicy = (permId, value) => {
    onChangePolicies({ ...policies, [permId]: value });
  };

  const toggleGroup = id => {
    setCollapsed(current => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  return (
    <div className="authz-editor">
      <div className={`authz-trust-box${trustMode !== "none" ? " is-trusted" : ""}`}>
        <div className="authz-trust-info">
          <strong>{tr("信任模式")}</strong>
          <span>
            {trustMode === "always"
              ? tr("已开启永久信任：自动放行所有操作，直到手动取消。")
              : trustMode === "24h"
                ? tr("已开启 24 小时信任：到期前自动放行所有操作。")
                : tr("关闭状态：按下方细粒度规则执行拒绝、询问或允许。")}
          </span>
        </div>
        <div className="authz-segmented" role="group" aria-label={tr("信任模式")}>
          {[
            ["none", tr("不信任")],
            ["24h", tr("信任 24 小时")],
            ["always", tr("永久信任")],
          ].map(([mode, label]) => (
            <button
              key={mode}
              type="button"
              disabled={busy}
              className={`authz-seg-btn${trustMode === mode ? ` active${mode === "none" ? "" : " is-allow"}` : ""}`}
              onClick={() => onChangeTrust({ mode })}
            >
              {label}
            </button>
          ))}
        </div>
      </div>

      {visibleGroups.length > 0 && (
        <div className="authz-presets">
          <span>{tr("预设模板")}：</span>
          {(catalog.presets || []).map(preset => (
            <button key={preset.id} type="button" className="quiet-button" disabled={busy} onClick={() => applyPreset(preset)}>
              {tr(preset.title)}
            </button>
          ))}
        </div>
      )}

      {visibleGroups.length === 0 ? (
        <p className="field-help">{tr("不需要任何权限")}</p>
      ) : (
        <div className="authz-groups">
          {visibleGroups.map(group => {
            const isClosed = collapsed.has(group.id);
            let allowCount = 0;
            let askCount = 0;
            let denyCount = 0;
            for (const p of group.perms) {
              const v = policies[p.id] || "ask";
              if (v === "allow") allowCount += 1;
              else if (v === "deny") denyCount += 1;
              else askCount += 1;
            }
            return (
              <div key={group.id} className="authz-group-card">
                <button type="button" className="authz-group-head" onClick={() => toggleGroup(group.id)}>
                  <span className="authz-group-title">
                    {isClosed ? <ChevronRight size={15} /> : <ChevronDown size={15} />}
                    {tr(group.title)}
                  </span>
                  <span className="authz-group-counts">
                    {tr("允许 {0} · 询问 {1} · 拒绝 {2}", allowCount, askCount, denyCount)}
                  </span>
                </button>
                {!isClosed && (
                  <div className="authz-group-rows">
                    {group.perms.map(perm => {
                      const val = policies[perm.id] || "ask";
                      return (
                        <div key={perm.id} className="authz-perm-row">
                          <div className="authz-perm-main">
                            <div className="authz-perm-info">
                              <div className="authz-perm-head">
                                <strong>{tr(perm.title)}</strong>
                                <span className={`authz-tier tier-${perm.tier}`}>{perm.tier}</span>
                                <code>{perm.id}</code>
                              </div>
                              <span className="authz-perm-desc">{tr(perm.description)}</span>
                            </div>
                            <div className="authz-segmented" role="group" aria-label={tr(perm.title)}>
                              {[
                                ["deny", tr("拒绝")],
                                ["ask", tr("询问")],
                                ["allow", tr("允许")],
                              ].map(([pol, label]) => (
                                <button
                                  key={pol}
                                  type="button"
                                  disabled={busy}
                                  className={`authz-seg-btn${val === pol ? ` active is-${pol}` : ""}`}
                                  onClick={() => setPolicy(perm.id, pol)}
                                >
                                  {label}
                                </button>
                              ))}
                            </div>
                          </div>
                          {perm.id === "network.fetch" && Array.isArray(network) && network.length > 0 && onToggleHost && (
                            <div className="app-perm-hosts">
                              {network.map(host => (
                                <label key={host} className="app-check">
                                  <input
                                    type="checkbox"
                                    checked={val !== "deny" && Boolean(allowedHosts?.has(host))}
                                    disabled={busy || val === "deny"}
                                    onChange={() => onToggleHost(host)}
                                  />
                                  <code>{host}</code>
                                </label>
                              ))}
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

const TIER_LABELS = {
  L1: "L1 低风险",
  L2: "L2 中风险",
  L3: "L3 高风险",
  L4: "L4 危急",
};

export function ApprovalModal({ active = true, onResolved }) {
  const tr = useTranslation();
  const [pending, setPending] = useState([]);
  const [busy, setBusy] = useState(false);
  const [cooldown, setCooldown] = useState(false);
  const [error, setError] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const [, setTrayTick] = useState(0);

  useEffect(() => {
    const onTray = () => setTrayTick(n => n + 1);
    const ev = pendingTrayEventName();
    window.addEventListener(ev, onTray);
    return () => window.removeEventListener(ev, onTray);
  }, []);

  const pull = useCallback(async () => {
    try {
      const data = await hubApi("/authz/pending");
      setPending(data.pending || []);
    } catch {
      // Hub session reconnect handles auth errors elsewhere
    }
  }, []);

  useEffect(() => {
    if (!active) return undefined;
    pull();
    const pollTimer = setInterval(() => {
      if (!document.hidden) void pull();
    }, 1500);
    const tickTimer = setInterval(() => setNow(Date.now()), 1000);
    return () => {
      clearInterval(pollTimer);
      clearInterval(tickTimer);
    };
  }, [active, pull]);

  useEffect(() => {
    syncMinimizedKeys("authz", pending.map(item => item.id));
  }, [pending]);

  const current = pending.find(item => !isModalMinimized("authz", item.id));
  const currentId = current?.id || "";
  useEffect(() => {
    if (!currentId) {
      setCooldown(false);
      return undefined;
    }
    setCooldown(true);
    const timer = setTimeout(() => setCooldown(false), 700);
    return () => clearTimeout(timer);
  }, [currentId]);
  if (!current) return null;
  const actionDisabled = busy || cooldown;

  const remainingSec = current.expires_at
    ? Math.max(0, Math.ceil((Date.parse(current.expires_at) - now) / 1000))
    : 0;

  const decide = async action => {
    setBusy(true);
    setError("");
    try {
      await hubApi("/authz/decide", { id: current.id, action }, "POST", { "X-Cage-Hub-Control": "1" });
      setPending(list => list.filter(item => item.id !== current.id));
      restoreModal("authz", current.id);
      onResolved?.(current, action);
      void pull();
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="authz-approval-backdrop">
      <section className="authz-approval-dialog" role="alertdialog" aria-modal="true" aria-label={tr("权限审批请求")}>
        <header className="authz-approval-header">
          <div className="authz-approval-title">
            <ShieldAlert size={18} aria-hidden="true" />
            <h2>{tr("权限审批请求")}</h2>
            {pending.length > 1 && <span className="hub-badge">{`1 / ${pending.length}`}</span>}
          </div>
          <div className="authz-approval-meta">
            <Clock size={13} aria-hidden="true" />
            <span>{remainingSec}s</span>
            <button
              type="button"
              className="quiet-button"
              disabled={busy}
              title={tr("最小化到状态栏")}
              onClick={() => minimizeModal("authz", current.id, tr("权限审批请求"), `${current.principal_name} · ${tr(current.perm_title || current.permission)}`)}
            >
              <Minimize2 size={14} aria-hidden="true" /> {tr("最小化")}
            </button>
          </div>
        </header>
        <div className="authz-approval-body">
          <div className="authz-approval-principal">
            <span className="hub-badge">{current.principal_type === "mcp" ? "MCP" : tr("应用")}</span>
            <strong>{current.principal_name}</strong>
            <span className={`authz-tier tier-${current.tier || "L2"}`}>{tr(TIER_LABELS[current.tier] || current.tier)}</span>
          </div>
          <div className="authz-approval-card">
            <div className="authz-perm-head">
              <strong>{tr(current.perm_title || current.permission)}</strong>
              <code>{current.permission}</code>
            </div>
            <p className="authz-approval-summary">{current.summary}</p>
            {(current.tool || current.resource) && (
              <p className="authz-approval-resource">
                {current.tool ? `${current.tool}` : ""}
                {current.tool && current.resource ? " · " : ""}
                {current.resource || ""}
              </p>
            )}
          </div>
          {error && <p className="hub-error" role="alert">{error}</p>}
        </div>
        <footer className="authz-approval-actions">
          <div className="authz-approval-btn-row">
            <div className="authz-approval-btn-group">
              <button type="button" className="quiet-button" disabled={actionDisabled} onClick={() => decide("deny")}>{tr("拒绝")}</button>
              <button type="button" className="quiet-button hub-delete" disabled={actionDisabled} onClick={() => decide("deny_always")}>{tr("始终拒绝")}</button>
            </div>
            <div className="authz-approval-btn-group">
              <button type="button" className="quiet-button" disabled={actionDisabled} onClick={() => decide("once")}>{tr("仅这一次")}</button>
              <button type="button" className="quiet-button" disabled={actionDisabled} onClick={() => decide("session")}>{tr("当前会话")}</button>
              <button type="button" className="primary" disabled={actionDisabled} onClick={() => decide("always")}>{tr("永久允许")}</button>
            </div>
          </div>
          <div className="authz-approval-trust-row">
            <span>{tr("快捷信任此主体")}：</span>
            <button type="button" className="quiet-button" disabled={actionDisabled} onClick={() => decide("trust_24h")}>{tr("信任 24 小时")}</button>
            <button type="button" className="quiet-button" disabled={actionDisabled} onClick={() => decide("trust_always")}>{tr("永久信任")}</button>
          </div>
        </footer>
      </section>
    </div>
  );
}

const DECISION_LABELS = {
  trusted: { text: "信任放行", cls: "ok" },
  policy_allow: { text: "策略允许", cls: "ok" },
  once: { text: "仅这一次", cls: "warn" },
  session: { text: "会话允许", cls: "warn" },
  always: { text: "永久允许", cls: "ok" },
  deny: { text: "拒绝", cls: "bad" },
  deny_always: { text: "始终拒绝", cls: "bad" },
  policy_deny: { text: "策略拒绝", cls: "bad" },
  timeout: { text: "审批超时", cls: "bad" },
};

export function AuditLogModal({ principalType: initialType = "", principalID = "", title = "", onClose }) {
  const tr = useTranslation();
  const lang = activeInterfaceLanguage();
  const [entries, setEntries] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [principalType, setPrincipalType] = useState(initialType);
  const [tier, setTier] = useState("");
  const [decision, setDecision] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const params = new URLSearchParams({ limit: "200" });
      if (principalType) params.set("principal_type", principalType);
      if (principalID) params.set("principal_id", principalID);
      if (tier) params.set("tier", tier);
      if (decision) params.set("decision", decision);
      const data = await hubApi(`/authz/audit?${params}`);
      setEntries(data.entries || []);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setLoading(false);
    }
  }, [principalType, principalID, tier, decision, tr]);

  useEffect(() => { load(); }, [load]);
  useEffect(() => {
    const onKey = e => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return (
    <div className="app-modal-backdrop" onMouseDown={e => { if (e.target === e.currentTarget) onClose(); }}>
      <section className="app-modal wide" role="dialog" aria-modal="true" aria-label={title || tr("权限审计日志")}>
        <header className="app-modal-header">
          <div className="authz-approval-title">
            <History size={17} aria-hidden="true" />
            <h2>{title || tr("权限审计日志")}</h2>
          </div>
          <button type="button" className="icon-button" aria-label={tr("关闭")} onClick={onClose}><X size={18} /></button>
        </header>
        <div className="app-modal-body">
          <div className="authz-audit-filters">
            {!principalID && (
              <select aria-label={tr("主体类型")} value={principalType} onChange={e => setPrincipalType(e.target.value)}>
                <option value="">{tr("全部主体")}</option>
                <option value="app">{tr("应用")}</option>
                <option value="mcp">MCP</option>
              </select>
            )}
            <select aria-label={tr("风险等级")} value={tier} onChange={e => setTier(e.target.value)}>
              <option value="">{tr("全部等级")}</option>
              <option value="L1">L1</option>
              <option value="L2">L2</option>
              <option value="L3">L3</option>
              <option value="L4">L4</option>
            </select>
            <select aria-label={tr("决策结果")} value={decision} onChange={e => setDecision(e.target.value)}>
              <option value="">{tr("全部结果")}</option>
              {Object.entries(DECISION_LABELS).map(([k, v]) => (
                <option key={k} value={k}>{tr(v.text)}</option>
              ))}
            </select>
            <button type="button" className="quiet-button" onClick={load} disabled={loading}>
              <RefreshCw size={14} className={loading ? "spin" : ""} />{tr("刷新")}
            </button>
          </div>
          {error && <p className="hub-error" role="alert">{error}</p>}
          {loading ? (
            <p className="field-help">{tr("正在加载…")}</p>
          ) : entries.length === 0 ? (
            <p className="field-help">{tr("暂无权限审计记录。")}</p>
          ) : (
            <div className="authz-audit-table-wrap">
              <table className="authz-audit-table">
                <thead>
                  <tr>
                    <th>{tr("时间")}</th>
                    <th>{tr("主体")}</th>
                    <th>{tr("等级")}</th>
                    <th>{tr("权限 / 工具")}</th>
                    <th>{tr("目标")}</th>
                    <th>{tr("结果")}</th>
                  </tr>
                </thead>
                <tbody>
                  {entries.map((item, idx) => {
                    const dec = DECISION_LABELS[item.decision] || { text: item.decision, cls: "warn" };
                    return (
                      <tr key={`${item.time}-${idx}`}>
                        <td>{item.time ? new Date(item.time).toLocaleString(lang) : "—"}</td>
                        <td><span className="hub-badge">{item.principal_type === "mcp" ? "MCP" : tr("应用")}</span> {item.principal_name}</td>
                        <td><span className={`authz-tier tier-${item.tier || "L2"}`}>{item.tier || "L2"}</span></td>
                        <td>
                          <div>{tr(item.perm_title || item.permission)}</div>
                          <small><code>{item.tool || item.permission}</code></small>
                        </td>
                        <td><code>{item.resource || "—"}</code></td>
                        <td><span className={`authz-decision-badge ${dec.cls}`}>{tr(dec.text)}</span></td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </section>
    </div>
  );
}

export function TrustBannerShield() {
  return <Shield size={14} aria-hidden="true" />;
}
