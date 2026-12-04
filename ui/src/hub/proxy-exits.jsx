import React, { useState } from "react";
import { Activity, Globe2, LoaderCircle, Pencil, Plus, ShieldCheck, Trash2 } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { ExitPolicyFields } from "../exit-policy";
import { canonicalExitPolicy } from "../safety-state.mjs";
import { nodeHop, serializeHopsForAPI } from "../proxy-route.mjs";
import { hubApi } from "./api.mjs";
import { RouteEditor, hopsFromProxy, routeValid } from "./route-editor";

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

export function ExitsTab({ status, send, busy, setError }) {
  const tr = useTranslation();
  const sources = status.sources || [];
  const proxies = status.proxies || [];
  const nodeCount = status.node_count || 0;
  const [name, setName] = useState(""), [hops, setHops] = useState([nodeHop("")]);
  const [form, setForm] = useState(null); // { id, kind: edit | policy | delete, ... }
  const [delays, setDelays] = useState({}), [verifying, setVerifying] = useState(""), [verified, setVerified] = useState({});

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
      return tr("已新建代理“{0}”，端口 {1}。", reply.name, reply.port);
    });
  };
  const measure = async p => {
    setDelays(d => ({ ...d, [p.id]: "…" }));
    try {
      const reply = await hubApi("/proxies", { action: "delay-proxy", proxy: p.id });
      setDelays(d => ({ ...d, [p.id]: `${reply.delay} ms` }));
    } catch (e) {
      setDelays(d => ({ ...d, [p.id]: tr("不可用") }));
      setError(e.message);
    }
  };
  const verify = async p => {
    setVerifying(p.id);
    try {
      const reply = await hubApi("/proxies", { action: "verify", proxy: p.id });
      setVerified(v => ({ ...v, [p.id]: reply }));
      return reply;
    } catch (e) {
      setError(e.message);
      return null;
    } finally {
      setVerifying("");
    }
  };
  const submit = event => {
    event.preventDefault();
    const p = proxies.find(x => x.id === form.id);
    if (form.kind === "edit") {
      const newName = form.name.trim();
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
      send(form.id, { action: "delete", proxy: form.id, confirm_name: form.value }, () => { setForm(null); });
    }
  };
  const editedRouteChanged = p => JSON.stringify(serializeHopsForAPI(form.hops)) !== JSON.stringify(serializeHopsForAPI(hopsFromProxy(p)));

  return (
    <>
      <section className="hub-section">
        <h2>{tr("新建代理")}</h2>
        <p className="field-help">{tr("每个代理是一个本机端口，经一个节点或一条代理链出网，有自己的密码。代理与实例无关；新建实例时选择一个代理，使用同一代理的实例共用这个端口。")}</p>
        {nodeCount === 0 ? (
          <p className="hub-callout">{tr("先在「订阅」中导入节点，再新建代理。")}</p>
        ) : (
          <form className="hub-source-form" onSubmit={create}>
            <input aria-label={tr("代理名称")} placeholder={tr("代理名称")} maxLength={60} value={name} onChange={e => setName(e.target.value)} />
            {!name.trim() && hops.at(-1)?.node_id && <p className="field-help">{tr("名称留空时使用：{0}", defaultName())}</p>}
            <RouteEditor hops={hops} onChange={setHops} sources={sources} disabled={!!busy} idPrefix="new" />
            <div className="hub-form-actions">
              <button className="primary" type="submit" disabled={!!busy || !routeValid(hops, sources)}>
                {busy === "create" ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建代理")}
              </button>
            </div>
          </form>
        )}
      </section>

      <section className="hub-section">
        <h2>{tr("代理")}</h2>
        {proxies.length === 0 ? <p className="field-help">{tr("还没有代理。")}</p> : (
          <ul className="hub-list">
            {proxies.map(p => {
              const editing = form?.id === p.id ? form : null;
              const result = verified[p.id];
              return (
                <li className="hub-item" key={p.id} data-proxy={p.name}>
                  <div className="hub-item-main">
                    <span className={`hub-dot ${p.problem ? "unknown" : status.running ? "running" : "stopped"}`} aria-hidden="true" />
                    <div className="hub-item-info">
                      <strong>{p.name}</strong>
                      <span className="hub-meta">{tr("端口 {0}", p.port)} · {routeSummary(tr, p)}</span>
                      <span className="hub-meta">{policySummary(tr, p)} · {p.used_by?.length ? tr("{0} 个实例在用：{1}", p.used_by.length, p.used_by.join("、")) : tr("没有实例在用")}</span>
                      {p.problem && <span className="hub-warning">{localizeBackendMessage(p.problem, tr)}</span>}
                    </div>
                    <div className="hub-actions">
                      <button className="quiet-button" disabled={!status.running || !!p.problem} onClick={() => measure(p)} title={tr("经整条代理链测速")}><Activity size={14} />{delays[p.id] || tr("测速")}</button>
                      <button className="quiet-button" disabled={!status.running || !!p.problem || verifying === p.id} onClick={() => verify(p)}>
                        {verifying === p.id ? <LoaderCircle size={14} className="spin" /> : <Globe2 size={14} />}{tr("验证出口")}
                      </button>
                      <button className="quiet-button" disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "policy", policy: canonicalExitPolicy(p.exit_policy) })}><ShieldCheck size={14} />{tr("IP 变化规则")}</button>
                      <button className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={!!busy} onClick={() => setForm({ id: p.id, kind: "edit", name: p.name, hops: hopsFromProxy(p) })}><Pencil size={15} /></button>
                      <button className="icon-button hub-delete" aria-label={tr("删除")} title={p.used_by?.length ? tr("有实例在使用，不能删除") : tr("删除")} disabled={!!busy || p.used_by?.length > 0}
                        onClick={() => setForm({ id: p.id, kind: "delete", value: "" })}><Trash2 size={15} /></button>
                    </div>
                  </div>
                  {result && !editing && <Verification result={result} />}
                  {editing && (
                    <form className="hub-item-form hub-item-form-wide" onSubmit={submit}>
                      {editing.kind === "edit" && (
                        <>
                          <input aria-label={tr("代理名称")} maxLength={60} value={editing.name} onChange={e => setForm({ ...editing, name: e.target.value })} />
                          <RouteEditor hops={editing.hops} onChange={next => setForm({ ...editing, hops: next })} sources={sources} disabled={!!busy} idPrefix={`edit-${p.id}`} />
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
                        <>
                          <p className="field-help">{tr("将关闭代理“{0}”的端口。输入代理名称以确认。", p.name)}</p>
                          <input aria-label={tr("代理名称")} placeholder={p.name} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
                        </>
                      )}
                      <div className="hub-form-actions">
                        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                        {editing.kind === "delete"
                          ? <button className="primary danger" type="submit" disabled={!!busy || editing.value !== p.name}>{tr("确认删除")}</button>
                          : <button className="primary" type="submit" disabled={!!busy || (editing.kind === "edit" && (!editing.name.trim() || !routeValid(editing.hops, sources) || (!editedRouteChanged(p) && editing.name.trim() === p.name)))}>{tr("保存")}</button>}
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
