import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle, Check, Copy, Cpu, Download, HardDrive, Info, LoaderCircle,
  MemoryStick, Minus, Plus, Rocket, RotateCw, Save, Settings2, ShieldCheck,
  Trash2, Wrench, X, Zap,
} from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { formatBytes } from "../instances-model.mjs";
import { cloneInstanceConfig as clone, estimateFeatures as estimate, presetFeatures } from "../instance-config.mjs";
import { hubApi } from "./api.mjs";

const sessionID = () => crypto.randomUUID?.() || `${Date.now()}-${Math.random().toString(16).slice(2)}`;
const clamp = (value, min, max) => Math.min(max, Math.max(min, Number(value) || min));

function Toggle({ checked, onChange, label, help }) {
  return (
    <label className="settings-toggle">
      <span><strong>{label}</strong>{help && <small>{help}</small>}</span>
      <input type="checkbox" checked={checked} onChange={event => onChange(event.target.checked)} />
    </label>
  );
}

function Switch({ checked, onChange, label, help }) {
  return (
    <div className="settings-switch-row">
      <span><strong>{label}</strong>{help && <small>{help}</small>}</span>
      <button type="button" role="switch" aria-checked={checked} className={`settings-switch ${checked ? "on" : ""}`} onClick={() => onChange(!checked)}>
        <span />
      </button>
    </div>
  );
}

function Stepper({ value, min, max, onChange, suffix }) {
  return (
    <div className="settings-stepper">
      <button type="button" aria-label="−" onClick={() => onChange(clamp(Number(value) - 1, min, max))}><Minus size={14} /></button>
      <input type="number" min={min} max={max} value={value} onChange={event => onChange(clamp(event.target.value, min, max))} />
      <span>{suffix}</span>
      <button type="button" aria-label="+" onClick={() => onChange(clamp(Number(value) + 1, min, max))}><Plus size={14} /></button>
    </div>
  );
}

export function InstanceSettingsPage({ id }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [draft, setDraft] = useState(null);
  const [proxies, setProxies] = useState([]);
  const [cloneName, setCloneName] = useState("");
  const [cloneProxy, setCloneProxy] = useState("");
  const [tab, setTab] = useState("general");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);
  const [locked, setLocked] = useState(null);
  const [restartPending, setRestartPending] = useState(false);
  const session = useRef(sessionID());
  const dirty = Boolean(data && draft && JSON.stringify(draft) !== JSON.stringify(data.draft));

  const load = async () => {
    try {
      const [reply, proxyStatus] = await Promise.all([hubApi(`/instances/${id}/settings`), hubApi("/proxies")]);
      const next = {
        name: reply.instance.name,
        proxy: reply.instance.proxy || "",
        features: reply.features,
        resources: reply.resources,
      };
      setData({ ...reply, draft: next });
      setRestartPending(Boolean(reply.restart_pending));
      setDraft(clone(next));
      setProxies(proxyStatus.proxies || []);
      if (!cloneName) setCloneName(`${reply.instance.name} 2`);
      if (!cloneProxy) setCloneProxy(reply.instance.proxy || (proxyStatus.proxies || [])[0]?.id || "");
      setError("");
    } catch (e) {
      setError(e.message);
    }
  };

  useEffect(() => {
    (async () => {
      try {
        await hubApi("/instance-settings/lease", { instance: id, session: session.current, dirty: false });
      } catch (e) {
        setLocked(e.payload?.holder || { instance: e.payload?.holder?.instance || "" });
        setError(e.message);
        return;
      }
      await load();
    })();
    return () => {
      hubApi("/instance-settings/lease", { instance: "", session: session.current }).catch(() => {});
    };
  }, [id]);

  useEffect(() => {
    if (!data || locked) return undefined;
    const timer = setInterval(() => {
      hubApi("/instance-settings/lease", { instance: id, session: session.current, dirty }).catch(e => {
        if (e.status === 409) {
          setLocked(e.payload?.holder || {});
          setError(e.message);
        }
      });
    }, 8000);
    return () => clearInterval(timer);
  }, [data, dirty, id, locked]);

  useEffect(() => {
    const warn = event => {
      if (!dirty) return;
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const update = (path, value) => {
    setDraft(current => {
      const next = clone(current);
      let target = next;
      for (const key of path.slice(0, -1)) target = target[key];
      target[path[path.length - 1]] = value;
      if (path[0] === "features") next.features.preset = "custom";
      return next;
    });
    setNotice("");
  };

  const setResource = (key, value) => {
    setDraft(current => ({
      ...current,
      resources: { ...current.resources, automatic: false, [key]: value },
    }));
    setNotice("");
  };

  const save = async (restart = false) => {
    setSaving(true);
    setError("");
    setNotice("");
    try {
      const reply = await hubApi(`/instances/${id}/settings`, {
        ...draft, session: session.current, revision: data.instance.settings_revision,
      }, "PUT");
      setRestartPending(Boolean(reply.restart_pending));
      if (restart && reply.restart_pending) {
        const action = await hubApi("/instances", { action: "restart", instance: id });
        if (action?.operation_id) setNotice(tr("设置已保存，正在重启实例以应用。"));
      } else {
        setNotice(reply.restart_pending ? tr("设置已保存；重启实例后生效。") : tr("设置已保存。"));
      }
      await load();
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };

  const advanced = async action => {
    if (action === "delete" && (data.instance.vm || data.instance.service)) {
      setError(tr("运行中不能删除；请先停止实例。"));
      return;
    }
    const labels = {
      reinitialize: tr("重新初始化会清空系统与软件，只保留实例名称、代理和位置。继续？"),
      delete: tr("删除实例及其磁盘，无法恢复。继续？"),
    };
    if (!window.confirm(labels[action])) return;
    setSaving(true);
    setError("");
    try {
      const reply = await hubApi("/instances", { action, instance: id });
      if (reply?.operation_id) setNotice(tr("操作已开始，可在管理中心“操作”页查看。"));
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };

  const cloneInstance = async () => {
    if (!cloneName.trim() || !cloneProxy) return;
    setSaving(true);
    setError("");
    try {
      const reply = await hubApi("/instances", { action: "clone", instance: id, name: cloneName.trim(), proxy: cloneProxy });
      if (reply?.operation_id) setNotice(tr("操作已开始，可在管理中心“操作”页查看。"));
    } catch (e) {
      setError(e.message);
    } finally {
      setSaving(false);
    }
  };

  const memory = data?.memory?.guest;
  const estimateGiB = useMemo(() => draft ? estimate(draft.features) : 0, [draft]);
  if (!data || !draft) {
    return <main className="hub-start" role={error ? "alert" : "status"}>{error || <LoaderCircle className="spin" />}</main>;
  }

  const status = data.instance.vm ? "running" : data.instance.service ? "service" : "stopped";
  const statusLabel = { running: tr("运行中"), service: tr("仅后台服务"), stopped: tr("已停止") }[status];
  const tabs = [
    { id: "general", label: tr("常规"), hint: tr("名称、代理与实例身份"), icon: Settings2 },
    { id: "resources", label: tr("计算资源"), hint: tr("内存、CPU 与实时占用"), icon: Cpu },
    { id: "startup", label: tr("启动项"), hint: tr("决定创建哪些进程"), icon: Rocket },
    { id: "advanced", label: tr("高级"), hint: tr("克隆、重建与删除"), icon: Wrench },
  ];
  const activeTab = tabs.find(item => item.id === tab) || tabs[0];
  const usedPercent = memory?.total_bytes > 0 ? Math.min(100, ((memory.total_bytes - memory.available_bytes) / memory.total_bytes) * 100) : 0;
  const swapUsed = memory ? memory.swap_total_bytes - memory.swap_free_bytes : 0;

  return (
    <main className="settings-shell">
      <aside className="settings-sidebar">
        <div className="settings-identity">
          <div className="settings-avatar"><HardDrive size={20} /></div>
          <div><strong>{draft.name}</strong><span className={`settings-status ${status}`}>{statusLabel}</span></div>
        </div>
        <nav className="settings-nav" aria-label={tr("实例设置")}>
          {tabs.map(item => (
            <button key={item.id} className={tab === item.id ? "selected" : ""} onClick={() => setTab(item.id)}>
              <item.icon size={17} />
              <span><strong>{item.label}</strong><small>{item.hint}</small></span>
            </button>
          ))}
        </nav>
        <div className="settings-side-summary">
          <span>{tr("资源配置")}</span>
          <strong>{draft.resources.memory_gib} GiB</strong>
          <small>{draft.resources.cpus} vCPU · {draft.resources.automatic ? tr("自动分配") : tr("手动")}</small>
        </div>
      </aside>

      <section className="settings-main">
        <header className="settings-topbar">
          <div><h1>{activeTab.label}</h1><p>{activeTab.hint}</p></div>
          <button className="icon-button" aria-label={tr("关闭")} title={tr("关闭")} onClick={() => window.close()}><X size={18} /></button>
        </header>

        {error && <p className="hub-error" role="alert">{error}</p>}
        {notice && <p className="hub-notice" role="status">{notice}</p>}

        <div className="settings-scroll">
          {tab === "general" && (
            <div className="settings-stack">
              <section className="settings-card">
                <div className="settings-card-head"><div><h2>{tr("基本信息")}</h2><p>{tr("名称修改保存后立即生效；代理在停止状态下保存后生效。")}</p></div><Settings2 size={18} /></div>
                <div className="settings-form-grid">
                  <label className="settings-field"><span>{tr("实例名称")}</span><input value={draft.name} maxLength={40} onChange={event => { setDraft({ ...draft, name: event.target.value }); setNotice(""); }} /></label>
                  <label className="settings-field"><span>{tr("绑定代理")}</span>
                    <select value={draft.proxy} disabled={data.instance.vm} onChange={event => { setDraft({ ...draft, proxy: event.target.value }); setNotice(""); }}>
                      {proxies.map(proxy => <option key={proxy.id} value={proxy.id} disabled={proxy.problem && proxy.id !== draft.proxy}>{proxy.problem ? tr("{0}（不可用）", proxy.name) : `${proxy.name} · ${tr("端口 {0}", proxy.port)}`}</option>)}
                    </select>
                    <small>{data.instance.vm ? tr("运行中不能更换代理；停止后可改。") : tr("所有实例流量都从该代理出口。")}</small>
                  </label>
                </div>
              </section>
              <section className="settings-card">
                <div className="settings-card-head"><div><h2>{tr("实例身份")}</h2><p>{tr("用于诊断和日志定位，不会随名称变化。")}</p></div><ShieldCheck size={18} /></div>
                <div className="settings-kv">
                  <div><span>{tr("实例 ID")}</span><code>{data.instance.id}</code></div>
                  <div><span>{tr("状态")}</span><strong className={`settings-status-text ${status}`}>{statusLabel}</strong></div>
                  <div><span>{tr("磁盘")}</span><strong>{formatBytes(data.instance.disk_bytes || 0)}</strong></div>
                </div>
              </section>
            </div>
          )}

          {tab === "resources" && (
            <div className="settings-stack">
              <section className="settings-card">
                <Switch checked={draft.resources.automatic} onChange={value => { setDraft({ ...draft, resources: { ...draft.resources, automatic: value } }); setNotice(""); }}
                  label={tr("自动分配")} help={tr("启动时按主机可用内存决定；下面的数值是当前建议或实际值。")} />
                <div className="resource-grid">
                  <div className="resource-tile">
                    <div className="resource-head"><MemoryStick size={18} /><span>{tr("内存")}</span></div>
                    <Stepper value={draft.resources.memory_gib} min={data.limits.min_memory_gib} max={data.limits.max_memory_gib} onChange={value => setResource("memory_gib", value)} suffix="GiB" />
                    <small>{tr("可调 {0}–{1} GiB", data.limits.min_memory_gib, data.limits.max_memory_gib)}</small>
                  </div>
                  <div className="resource-tile">
                    <div className="resource-head"><Cpu size={18} /><span>{tr("CPU 核心")}</span></div>
                    <Stepper value={draft.resources.cpus} min={1} max={data.limits.max_cpus} onChange={value => setResource("cpus", value)} suffix="vCPU" />
                    <small>{tr("建议与内存按比例分配")}</small>
                  </div>
                </div>
              </section>

              {memory && (
                <section className="settings-card">
                  <div className="settings-card-head"><div><h2>{tr("实时占用")}</h2><p>{tr("来自当前客机的 cgroup 与 /proc 采样。")}</p></div><MemoryStick size={18} /></div>
                  <div className="memory-bar"><span style={{ width: `${usedPercent}%` }} /></div>
                  <div className="memory-caption"><strong>{formatBytes(memory.total_bytes - memory.available_bytes)}</strong><span>/ {formatBytes(memory.total_bytes)} · {usedPercent.toFixed(0)}%</span></div>
                  <div className="settings-chips">
                    <span>Swap {formatBytes(swapUsed)} / {formatBytes(memory.swap_total_bytes)}</span>
                    <span>OOM {memory.oom_kills}</span>
                    <span>{tr("内存停顿")} {Number(memory.memory_stall_percent || 0).toFixed(1)}%</span>
                  </div>
                </section>
              )}

              <div className={`settings-callout ${estimateGiB + 0.3 > draft.resources.memory_gib ? "warn" : ""}`}>
                <Info size={18} />
                <div><strong>{tr("预计最低约 {0} GiB", estimateGiB.toFixed(2))}</strong><small>{tr("每个打开标签页还会增加约 0.1–0.25 GiB。建议完整工作台至少 2 GiB。")}</small></div>
              </div>
            </div>
          )}

          {tab === "startup" && (
            <div className="settings-stack">
              <div className="preset-grid">
                <button className={`preset-card ${draft.features.preset === "workbench" ? "selected" : ""}`} onClick={() => setDraft({ ...draft, features: presetFeatures("workbench", draft.features) })}>
                  <div className="preset-icon"><Rocket size={20} /></div>
                  <strong>{tr("完整工作台")}</strong>
                  <small>{tr("保留全部现有能力")}</small>
                  {draft.features.preset === "workbench" && <Check size={16} className="preset-check" />}
                </button>
                <button className={`preset-card ${draft.features.preset === "browser" ? "selected" : ""}`} onClick={() => setDraft({ ...draft, features: presetFeatures("browser", draft.features) })}>
                  <div className="preset-icon"><Zap size={20} /></div>
                  <strong>{tr("轻量浏览器")}</strong>
                  <small>{tr("关闭音频、升级与多余终端")}</small>
                  {draft.features.preset === "browser" && <Check size={16} className="preset-check" />}
                </button>
              </div>

              <section className="settings-card">
                <div className="settings-card-head"><div><h2>{tr("浏览器进程")}</h2><p>{tr("影响标签页恢复和内存峰值。")}</p></div><Zap size={18} /></div>
                <Toggle label={tr("恢复上次标签页")} help={tr("关闭可避免启动时一次性唤醒全部标签页")} checked={draft.features.browser.restore_tabs} onChange={value => update(["features", "browser", "restore_tabs"], value)} />
                <div className="settings-inline-row"><div><strong>{tr("浏览器渲染进程上限")}</strong><small>{tr("0 表示 Chromium 自动决定；4 可明显降低内存。")}</small></div>
                  <Stepper value={draft.features.browser.renderer_limit} min={0} max={data.limits.max_renderer_limit} onChange={value => update(["features", "browser", "renderer_limit"], value)} suffix={tr("个")} />
                </div>
              </section>

              <section className="settings-card">
                <div className="settings-card-head"><div><h2>{tr("系统服务")}</h2><p>{tr("关闭不用的后台服务，减少常驻内存。")}</p></div><Settings2 size={18} /></div>
                <Toggle label={tr("虚拟音频")} help={tr("不使用音视频时关闭")} checked={draft.features.services.audio} onChange={value => update(["features", "services", "audio"], value)} />
                <Toggle label={tr("无人值守系统升级")} help={tr("关闭可避免后台 apt 占用 CPU 和磁盘")} checked={draft.features.services.unattended_upgrades} onChange={value => update(["features", "services", "unattended_upgrades"], value)} />
                <Toggle label={tr("额外 TTY 与串口登录")} help={tr("关闭 tty1/ttyS0，仅保留必要的 hvc0")} checked={draft.features.services.extra_ttys} onChange={value => update(["features", "services", "extra_ttys"], value)} />
                <Toggle label={tr("显示节流")} help={tr("空闲时降低刷新率；关闭会略增 CPU")} checked={draft.features.services.display_governor} onChange={value => update(["features", "services", "display_governor"], value)} />
              </section>
              <div className="settings-callout"><Info size={18} /><div><strong>{tr("启动项在下一次实例启动时应用")}</strong><small>{tr("当前实例运行中时，保存后请重启。")}</small></div></div>
            </div>
          )}

          {tab === "advanced" && (
            <div className="settings-stack">
              {data.instance.vm && restartPending && <div className="settings-callout warn"><AlertTriangle size={18} /><div><strong>{tr("有设置等待重启生效")}</strong><small>{tr("保存并重启，或手动停止后启动。")}</small></div></div>}
              <section className="settings-card">
                <div className="settings-card-head"><div><h2>{tr("实例操作")}</h2><p>{tr("复制一个独立实例，或导出完整数据。")}</p></div><Copy size={18} /></div>
                <div className="settings-action-row">
                  <div><strong>{tr("导出实例")}</strong><small>{tr("生成可导入的 .cageenv 文件。")}</small></div>
                  {data.instance.disk_bytes > 0 && <a className="quiet-button button-link" href={`/api/instances/${id}/export`} download={`${draft.name}.cageenv`}><Download size={15} />{tr("导出")}</a>}
                </div>
                <div className="settings-action-row clone-row">
                  <div><strong>{tr("克隆实例")}</strong><small>{tr("副本拥有独立机器标识，并绑定所选代理。")}</small></div>
                  <div className="settings-clone-controls">
                    <input aria-label={tr("副本名称")} value={cloneName} maxLength={40} onChange={event => setCloneName(event.target.value)} />
                    <select aria-label={tr("副本代理")} value={cloneProxy} onChange={event => setCloneProxy(event.target.value)}>
                      {proxies.map(proxy => <option key={proxy.id} value={proxy.id} disabled={proxy.problem}>{proxy.problem ? tr("{0}（不可用）", proxy.name) : proxy.name}</option>)}
                    </select>
                    <button className="quiet-button" disabled={saving || !cloneName.trim() || !cloneProxy} onClick={cloneInstance}>{tr("开始克隆")}</button>
                  </div>
                </div>
              </section>

              <section className="settings-card danger-card">
                <div className="settings-card-head"><div><h2>{tr("危险操作")}</h2><p>{tr("这些操作会删除系统、软件或磁盘，无法撤销。")}</p></div><AlertTriangle size={18} /></div>
                <div className="settings-action-row">
                  <div><strong>{tr("重新初始化")}</strong><small>{tr("清空系统与软件，保留名称、代理和创建位置。")}</small></div>
                  <button className="quiet-button" disabled={saving} onClick={() => advanced("reinitialize")}><RotateCw size={15} />{tr("重新初始化")}</button>
                </div>
                <div className="settings-action-row">
                  <div><strong>{tr("删除实例")}</strong><small>{data.instance.vm || data.instance.service ? tr("请先停止实例；运行中不能删除。") : tr("删除磁盘、登录状态与配置，无法恢复。")}</small></div>
                  <button className="quiet-button danger" disabled={saving || data.instance.vm || data.instance.service} onClick={() => advanced("delete")}><Trash2 size={15} />{tr("删除实例")}</button>
                </div>
              </section>
            </div>
          )}
        </div>

        <footer className="settings-actionbar">
          <div className={`settings-dirty ${dirty ? "dirty" : ""}`}><span />{dirty ? tr("有未保存修改") : tr("所有设置已保存")}</div>
          <div className="settings-actionbar-buttons">
            <button className="quiet-button" disabled={!dirty || saving} onClick={() => { setDraft(clone(data.draft)); setNotice(""); }}>{tr("放弃修改")}</button>
            <button className="primary" disabled={saving || locked || !dirty} onClick={() => save(false)}>{saving ? <LoaderCircle size={15} className="spin" /> : <Save size={15} />}{tr("保存")}</button>
            {data.instance.vm && <button className="quiet-button" disabled={saving || locked || !dirty} onClick={() => save(true)}>{tr("保存并重启")}</button>}
          </div>
        </footer>
      </section>
    </main>
  );
}
