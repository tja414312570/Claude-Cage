import React, { useCallback, useEffect, useRef, useState } from "react";
import { Copy, Eye, EyeOff, Lock, Pencil, Plus, Search, Trash2, X } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import { usePageShown } from "./page-cache.mjs";

export function VaultPage({ active = true }) {
  const tr = useTranslation();
  const [data, setData] = useState(null), [error, setError] = useState(""), [readError, setReadError] = useState(""), [notice, setNotice] = useState("");
  const [busy, setBusy] = useState("");
  const [shown, setShown] = useState({}); // entry id -> password
  const [form, setForm] = useState(null); // { vault, id, origin, username, password }
  const [query, setQuery] = useState("");
  const [passphrase, setPassphrase] = useState(""), [newPassphrase, setNewPassphrase] = useState("");
  const [lockForm, setLockForm] = useState(""); // "", "set" or "remove"
  const mounted = useRef(true);

  const load = useCallback(async () => {
    try {
      const reply = await hubApi("/vault");
      if (!mounted.current) return;
      setData(reply);
      setReadError("");
    } catch (e) {
      if (mounted.current) setReadError(e.message);
    }
  }, []);
  useEffect(() => { load(); return () => { mounted.current = false; }; }, [load]);
  usePageShown(active, load);

  const act = async (key, body, done) => {
    setBusy(key); setError(""); setNotice("");
    try {
      const reply = await hubApi("/vault", body);
      if (done) done(reply);
      await load();
      return reply;
    } catch (e) {
      if (mounted.current) setError(e.message);
      await load();
      return null;
    } finally {
      if (mounted.current) setBusy("");
    }
  };
  const reveal = async (vault, id) => {
    if (shown[id] !== undefined) { setShown(s => { const next = { ...s }; delete next[id]; return next; }); return; }
    const reply = await act(id, { action: "reveal", vault, id });
    if (reply) setShown(s => ({ ...s, [id]: reply.password }));
  };
  const copy = async (vault, id) => {
    const reply = shown[id] !== undefined ? { password: shown[id] } : await hubApi("/vault", { action: "reveal", vault, id }).catch(e => { setError(e.message); return null; });
    if (!reply) return;
    try {
      await navigator.clipboard.writeText(reply.password);
      setNotice(tr("密码已复制到剪贴板。"));
    } catch {
      setError(tr("无法写入剪贴板，请点击显示后手动复制。"));
    }
  };
  const save = event => {
    event.preventDefault();
    const entry = { id: form.id || "", origin: form.origin.trim(), username: form.username, password: form.password };
    act("save", { action: "save", vault: form.vault, entry }, () => { setForm(null); setNotice(tr("已保存密码记录。")); });
  };
  const toggleLockForm = mode => {
    setPassphrase("");
    setNewPassphrase("");
    setLockForm(current => (current === mode ? "" : mode));
  };

  if (!data) return (
    <div className="hub-panel">
      {readError ? (
        <div className="hub-callout">
          <p className="hub-error" role="alert">{localizeBackendMessage(readError, tr)}</p>
          <button className="primary" type="button" onClick={load}>{tr("重试")}</button>
        </div>
      ) : <p className="field-help">{tr("正在读取密码保险箱…")}</p>}
    </div>
  );
  const vaults = data.vaults || [];
  const needle = query.trim().toLowerCase();
  const match = e => !needle || e.origin.toLowerCase().includes(needle) || e.username.toLowerCase().includes(needle);
  const dotClass = !data.has_passphrase ? "service" : data.unlocked ? "running" : "unknown";

  return (
    <div className="hub-panel">
      <section className="hub-section proxy-core-bar">
        <div className="hub-item-main">
          <span className={`hub-dot ${dotClass}`} aria-hidden="true" />
          <div className="hub-item-info">
            <div className="proxy-core-headline">
              <strong>{data.has_passphrase ? tr("口令保护") : tr("无口令")}</strong>
              {!data.has_passphrase ? (
                <span className="hub-badge unknown">{tr("明文存储")}</span>
              ) : data.unlocked ? (
                <span className="hub-badge passed">{tr("已解锁")}</span>
              ) : (
                <span className="hub-badge">{tr("已锁定")}</span>
              )}
            </div>
          </div>
          {!data.unlocked ? (
            <form
              className="hub-actions"
              onSubmit={event => {
                event.preventDefault();
                act("unlock", { action: "unlock", passphrase }, () => {
                  setPassphrase("");
                  setNotice(tr("已解锁，{0} 分钟后自动锁定。", data.unlock_minutes));
                });
              }}
            >
              <input
                type="password"
                aria-label={tr("当前口令")}
                placeholder={tr("当前口令")}
                autoComplete="off"
                value={passphrase}
                onChange={e => setPassphrase(e.target.value)}
              />
              <button className="primary" type="submit" disabled={!!busy || !passphrase}>{tr("解锁")}</button>
            </form>
          ) : !data.has_passphrase ? (
            <div className="hub-actions">
              <button
                className="quiet-button"
                type="button"
                title={tr("设置后查看、复制和修改密码需先输入口令解锁")}
                onClick={() => toggleLockForm("set")}
              >
                <Lock size={14} />{tr("设置口令")}
              </button>
            </div>
          ) : (
            <div className="hub-actions">
              <button
                className="quiet-button"
                type="button"
                disabled={!!busy}
                onClick={() => act("lock", { action: "lock" }, () => { setLockForm(""); setShown({}); setNotice(""); })}
              >
                {tr("锁定")}
              </button>
              <button className="quiet-button" type="button" onClick={() => toggleLockForm("set")}>{tr("修改口令")}</button>
              <button className="quiet-button" type="button" onClick={() => toggleLockForm("remove")}>{tr("关闭口令")}</button>
            </div>
          )}
        </div>
        {data.unlocked && lockForm === "set" && (
          <form
            className="hub-item-form"
            onSubmit={event => {
              event.preventDefault();
              act("set-passphrase", { action: "set-passphrase", passphrase, new_passphrase: newPassphrase }, () => {
                setPassphrase(""); setNewPassphrase(""); setLockForm("");
                setNotice(tr("已设置口令。"));
              });
            }}
          >
            {data.has_passphrase && (
              <input type="password" aria-label={tr("当前口令")} placeholder={tr("当前口令")} autoComplete="off" value={passphrase} onChange={e => setPassphrase(e.target.value)} />
            )}
            <input type="password" aria-label={tr("新口令（至少 6 位）")} placeholder={tr("新口令（至少 6 位）")} autoComplete="new-password" value={newPassphrase} onChange={e => setNewPassphrase(e.target.value)} />
            <div className="hub-form-actions">
              <button className="quiet-button" type="button" onClick={() => setLockForm("")}>{tr("取消")}</button>
              <button className="primary" type="submit" disabled={!!busy || newPassphrase.length < 6 || (data.has_passphrase && !passphrase)}>{tr("保存")}</button>
            </div>
          </form>
        )}
        {data.unlocked && lockForm === "remove" && (
          <form
            className="hub-item-form"
            onSubmit={event => {
              event.preventDefault();
              act("remove-passphrase", { action: "remove-passphrase", passphrase }, () => {
                setPassphrase(""); setLockForm("");
                setNotice(tr("已移除口令。"));
              });
            }}
          >
            <input type="password" aria-label={tr("当前口令")} placeholder={tr("当前口令")} autoComplete="off" value={passphrase} onChange={e => setPassphrase(e.target.value)} />
            <span className="field-help">{tr("关闭后将切换为无口令模式（明文存储）。")}</span>
            <div className="hub-form-actions">
              <button className="quiet-button" type="button" onClick={() => setLockForm("")}>{tr("取消")}</button>
              <button className="primary danger" type="submit" disabled={!!busy || !passphrase}>{tr("确认关闭")}</button>
            </div>
          </form>
        )}
      </section>

      {data.unlocked && (
        <div className="proxy-toolbar">
          <label className="proxy-search-box">
            <Search size={14} aria-hidden="true" />
            <input
              aria-label={tr("搜索网站或账号")}
              placeholder={tr("搜索网站或账号")}
              value={query}
              onChange={e => setQuery(e.target.value)}
            />
            {query && (
              <button type="button" className="icon-button proxy-search-clear" aria-label={tr("清空筛选")} onClick={() => setQuery("")}>
                <X size={13} />
              </button>
            )}
          </label>
        </div>
      )}

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {readError && <p className="hub-error" role="alert">{localizeBackendMessage(readError, tr)}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      {data.unlocked && vaults.map(v => {
        const filteredEntries = v.entries.filter(match);
        const instanceLabel = v.instances.length > 3 ? tr("{0} 个实例", v.instances.length) : v.instances.join("、");
        return (
          <section className="hub-section" key={v.id} data-vault={v.id}>
            <div className="hub-section-heading">
              <div className="proxy-core-headline">
                <h2>{v.shared ? tr("共享保险箱") : tr("独立保险箱")}</h2>
                <span className="proxy-core-counts">{tr("{0} 条", v.entries.length)}</span>
                {v.instances.length > 0 && (
                  <span className="proxy-core-counts" title={v.instances.join("、")}>{instanceLabel}</span>
                )}
              </div>
              {!v.error && (
                <button
                  className="quiet-button"
                  type="button"
                  disabled={!!busy}
                  onClick={() => setForm({ vault: v.id, id: "", origin: "https://", username: "", password: "" })}
                >
                  <Plus size={14} />{tr("添加密码")}
                </button>
              )}
            </div>
            {v.error && <p className="hub-warning">{localizeBackendMessage(v.error, tr)}</p>}
            {form?.vault === v.id && !form.id && <EntryForm form={form} setForm={setForm} onSubmit={save} busy={busy} />}
            {!v.error && (v.entries.length === 0 ? (
              <p className="field-help">{tr("还没有保存的密码。")}</p>
            ) : filteredEntries.length === 0 ? (
              <div className="hub-callout proxy-slim-callout">
                <span>{tr("没有匹配的密码记录。")}</span>
                <button className="quiet-button" type="button" onClick={() => setQuery("")}>{tr("重置筛选")}</button>
              </div>
            ) : (
              <ul className="hub-list">
                {filteredEntries.map(e => (
                  <li className="hub-item proxy-item-compact" key={e.id}>
                    <div className="hub-item-main">
                      <div className="hub-item-info">
                        <strong>{e.origin.replace(/^https:\/\//, "")}</strong>
                        <span className="hub-meta">{e.username || tr("（无用户名）")} · {tr("更新于 {0}", new Date(e.updated).toLocaleString(activeInterfaceLanguage()))}</span>
                        {shown[e.id] !== undefined && <code className="hub-secret">{shown[e.id]}</code>}
                      </div>
                      <div className="hub-actions">
                        <button className="icon-button" type="button" aria-label={shown[e.id] !== undefined ? tr("隐藏密码") : tr("显示密码")} title={shown[e.id] !== undefined ? tr("隐藏密码") : tr("显示密码")} disabled={busy === e.id} onClick={() => reveal(v.id, e.id)}>
                          {shown[e.id] !== undefined ? <EyeOff size={15} /> : <Eye size={15} />}
                        </button>
                        <button className="icon-button" type="button" aria-label={tr("复制密码")} title={tr("复制密码")} onClick={() => copy(v.id, e.id)}><Copy size={15} /></button>
                        <button className="icon-button" type="button" aria-label={tr("编辑")} title={tr("编辑")} disabled={!!busy} onClick={() => setForm({ vault: v.id, id: e.id, origin: e.origin, username: e.username, password: "" })}><Pencil size={15} /></button>
                        <button className="icon-button hub-delete" type="button" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy} onClick={() => setForm({ vault: v.id, id: e.id, deleting: true })}><Trash2 size={15} /></button>
                      </div>
                    </div>
                    {form?.id === e.id && form.deleting && (
                      <div className="hub-item-form">
                        <p className="field-help">{tr("删除 {0} 的这条密码记录？", e.origin.replace(/^https:\/\//, ""))}</p>
                        <div className="hub-form-actions">
                          <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
                          <button className="primary danger" type="button" disabled={!!busy} onClick={() => act("delete", { action: "delete", vault: v.id, id: e.id }, () => setForm(null))}>{tr("确认删除")}</button>
                        </div>
                      </div>
                    )}
                    {form?.id === e.id && !form.deleting && <EntryForm form={form} setForm={setForm} onSubmit={save} busy={busy} />}
                  </li>
                ))}
              </ul>
            ))}
          </section>
        );
      })}
    </div>
  );
}

function EntryForm({ form, setForm, onSubmit, busy }) {
  const tr = useTranslation();
  return (
    <form className="hub-item-form hub-item-form-wide" onSubmit={onSubmit}>
      <input aria-label={tr("网站地址")} placeholder="https://example.com" value={form.origin} onChange={e => setForm({ ...form, origin: e.target.value })} />
      <input aria-label={tr("账号")} placeholder={tr("账号")} autoComplete="off" value={form.username} onChange={e => setForm({ ...form, username: e.target.value })} />
      <input type="password" aria-label={tr("密码")} autoComplete="new-password" placeholder={form.id ? tr("新密码（留空则不变）") : tr("密码")} value={form.password} onChange={e => setForm({ ...form, password: e.target.value })} />
      <div className="hub-form-actions">
        <button className="quiet-button" type="button" onClick={() => setForm(null)}>{tr("取消")}</button>
        <button className="primary" type="submit" disabled={!!busy || !form.origin.trim() || (!form.id && !form.password)}>{tr("保存")}</button>
      </div>
    </form>
  );
}
