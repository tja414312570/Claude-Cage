import React, { useCallback, useEffect, useRef, useState } from "react";
import { CopyPlus, ExternalLink, LoaderCircle, Pencil, Play, Plus, RefreshCw, RotateCw, Square, Trash2 } from "lucide-react";
import { api } from "./api";
import { copyName, instanceActions, instanceState, otherInstances, pollDelay } from "./instances-model.mjs";
import { useTranslation } from "./interface-language.mjs";
import { useWindowVisibility } from "./window-visibility";
import "./instances.css";

// Every instance is a separate Cage: its own virtual machine, proxy exit,
// fingerprint and logins. This page lists them and runs the same operations
// as `cage instance`. The workbench never stops or deletes the instance that
// serves this page.
export function InstancesPanel() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [items, setItems] = useState(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [sending, setSending] = useState(false);
  const [newName, setNewName] = useState("");
  // The one row with an open form: { id, kind: "rename" | "clone" | "delete", value }.
  const [form, setForm] = useState(null);
  const mounted = useRef(true);
  const inflight = useRef(false);
  const latest = useRef([]);

  const load = useCallback(async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      const value = await api("/instances");
      if (!mounted.current) return;
      latest.current = value.instances || [];
      setItems(latest.current);
      setError("");
    } catch (e) {
      if (mounted.current) setError(tr("无法读取实例列表：{0}", e.message));
    } finally {
      inflight.current = false;
    }
  }, [tr]);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  useEffect(() => {
    if (!visible) return undefined;
    let stopped = false;
    let timer;
    const run = async () => {
      await load();
      if (!stopped) timer = setTimeout(run, pollDelay(latest.current, true));
    };
    run();
    return () => { stopped = true; clearTimeout(timer); };
  }, [visible, load]);

  const send = async body => {
    setSending(true);
    setError("");
    setNotice("");
    try {
      await api("/instances", body);
      await load();
      return true;
    } catch (e) {
      if (mounted.current) setError(e.message);
      return false;
    } finally {
      if (mounted.current) setSending(false);
    }
  };

  const create = async event => {
    event.preventDefault();
    const name = newName.trim();
    if (!name) return;
    if (await send({ action: "create", name })) {
      setNewName("");
      setNotice(tr("已创建实例“{0}”。启动它来构建环境，并先为它配置代理。", name));
    }
  };

  const submitForm = async event => {
    event.preventDefault();
    if (!form) return;
    const body = { action: form.kind, instance: form.id };
    if (form.kind === "delete") body.confirm_name = form.value;
    else body.name = form.value.trim();
    if (await send(body)) setForm(null);
  };

  const stateLabels = {
    running: tr("运行中"),
    service: tr("仅后台服务运行"),
    stopped: tr("已停止"),
    cloning: tr("复制中，或上次复制没有完成"),
    deleting: tr("正在删除，或上次删除没有完成"),
    unknown: tr("状态未知"),
  };
  const busyLabels = {
    start: tr("正在启动…"),
    stop: tr("正在停止…"),
    restart: tr("正在重启…"),
    open: tr("正在打开…"),
    clone: tr("正在复制…"),
    delete: tr("正在删除…"),
  };
  const openForm = (item, kind) => {
    const value = kind === "rename" ? item.name : kind === "clone" ? copyName(item.name, items) : "";
    setForm({ id: item.id, kind, value });
  };
  const run = item => async action => {
    if (action === "rename" || action === "clone" || action === "delete") return openForm(item, action);
    await send({ action, instance: item.id });
  };

  return (
    <div className="instances-panel">
      <section className="instances-intro">
        <p className="field-help">{tr("每个实例都有自己的虚拟机、代理出口、指纹和登录状态，可以同时运行。")}</p>
        <button className="icon-button" aria-label={tr("刷新")} title={tr("刷新")} onClick={load}><RefreshCw size={16} /></button>
      </section>

      <form className="instances-create" onSubmit={create}>
        <input aria-label={tr("实例名称")} placeholder={tr("实例名称")} maxLength={40} value={newName} onChange={e => setNewName(e.target.value)} />
        <button className="primary-button" type="submit" disabled={sending || !newName.trim()}>
          {sending ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{tr("新建实例")}
        </button>
      </form>

      {notice && <p className="instances-notice" role="status">{notice}</p>}
      {error && <p className="instances-error" role="alert">{error}</p>}

      {items === null && !error && <p className="field-help">{tr("正在读取实例…")}</p>}
      {items && (
        <ul className="instances-list">
          {items.map(item => {
            const state = instanceState(item);
            const operation = item.operation;
            const actions = instanceActions(item);
            const act = run(item);
            const editing = form?.id === item.id ? form : null;
            return (
              <li className={`instance-row ${state}`} key={item.id}>
                <div className="instance-main">
                  <span className={`instance-dot ${operation?.running ? "busy" : state}`} aria-hidden="true" />
                  <div className="instance-info">
                    <strong>
                      {item.default ? tr("默认实例") : item.name}
                      {item.current && <span className="instance-badge">{tr("当前")}</span>}
                    </strong>
                    <span className="instance-meta">
                      {operation?.running ? busyLabels[operation.kind] || tr("正在处理…") : stateLabels[state]}
                      {item.proxy_port ? ` · ${tr("代理端口 {0}", item.proxy_port)}` : ""}
                      {item.cloned_from ? ` · ${tr("复制自 {0}", items.find(other => other.id === item.cloned_from)?.name || item.cloned_from)}` : ""}
                    </span>
                  </div>
                  <div className="instance-actions">
                    {operation?.running && <LoaderCircle size={16} className="spin" aria-hidden="true" />}
                    {actions.includes("open") && <button className="quiet-button" disabled={sending} onClick={() => act("open")}><ExternalLink size={14} />{tr("打开窗口")}</button>}
                    {actions.includes("start") && <button className="primary-button" disabled={sending} onClick={() => act("start")}><Play size={14} />{tr("启动")}</button>}
                    {actions.includes("stop") && <button className="quiet-button" disabled={sending} onClick={() => act("stop")}><Square size={14} />{tr("停止")}</button>}
                    {actions.includes("restart") && <button className="quiet-button" disabled={sending} onClick={() => act("restart")}><RotateCw size={14} />{tr("重启")}</button>}
                    {actions.includes("clone") && <button className="quiet-button" disabled={sending} onClick={() => act("clone")}><CopyPlus size={14} />{tr("复制")}</button>}
                    {actions.includes("rename") && <button className="icon-button" aria-label={tr("重命名")} title={tr("重命名")} disabled={sending} onClick={() => act("rename")}><Pencil size={15} /></button>}
                    {actions.includes("delete") && <button className="icon-button instance-delete" aria-label={tr("删除")} title={tr("删除")} disabled={sending} onClick={() => act("delete")}><Trash2 size={15} /></button>}
                  </div>
                </div>

                {operation && !operation.running && operation.error && (
                  <p className="instances-error" role="alert">{tr("操作失败：{0}", operation.error)}</p>
                )}

                {editing && (
                  <form className="instance-form" onSubmit={submitForm}>
                    {editing.kind === "delete" ? (
                      <>
                        <p className="field-help">{tr("将永久删除实例“{0}”的虚拟机磁盘、登录状态和配置，无法恢复。输入实例名称以确认。", item.name)}</p>
                        <input aria-label={tr("实例名称")} placeholder={item.name} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
                        <div className="instance-form-actions">
                          <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                          <button className="primary-button danger" type="submit" disabled={sending || editing.value !== item.name}>{tr("确认删除")}</button>
                        </div>
                      </>
                    ) : (
                      <>
                        {editing.kind === "clone" && <p className="field-help">{tr("复制需要原实例已停止。副本有独立的机器标识和代理端口，没有网络出口，启动前请先为它配置代理。")}</p>}
                        <input aria-label={editing.kind === "clone" ? tr("副本名称") : tr("新名称")} maxLength={40} autoFocus value={editing.value} onChange={e => setForm({ ...editing, value: e.target.value })} />
                        <div className="instance-form-actions">
                          <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                          <button className="primary-button" type="submit" disabled={sending || !editing.value.trim()}>{editing.kind === "clone" ? tr("开始复制") : tr("保存")}</button>
                        </div>
                      </>
                    )}
                  </form>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {items && otherInstances(items).length === 0 && <p className="field-help instances-empty">{tr("还没有其他实例。新建一个，或复制已有实例。")}</p>}
    </div>
  );
}
