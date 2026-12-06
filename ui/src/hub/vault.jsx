import React, { useCallback, useEffect, useRef, useState } from "react";
import { Copy, Eye, EyeOff, Pencil, Plus, Trash2 } from "lucide-react";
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

  if (!data) return (
    <div className="hub-panel">
      {readError ? (
        <div className="hub-callout">
          <p className="hub-error" role="alert">{readError}</p>
          <button className="primary" onClick={load}>{tr("重试")}</button>
        </div>
      ) : <p className="field-help">{tr("正在读取密码保险箱…")}</p>}
    </div>
  );
  const vaults = data.vaults || [];
  const match = e => !query || e.origin.toLowerCase().includes(query.toLowerCase()) || e.username.toLowerCase().includes(query.toLowerCase());

  return (
    <div className="hub-panel">
      <section className="hub-section">
        <p className="hub-callout">{tr("密码保险箱以明文保存在本机 password-vault.json，不需要账户或解锁。任何能读取这台电脑数据目录的人都可能看到密码，请自行保护操作系统账户和磁盘。")}</p>
        <div className="hub-row-form">
          {!data.unlocked && (
            <form className="hub-row-form" onSubmit={event => {
              event.preventDefault();
              act("unlock", { action: "unlock", passphrase }, () => {
                setPassphrase("");
                setNotice(tr("已解锁，{0} 分钟后自动锁定。", data.unlock_minutes));
              });
            }}>
              <input type="password" aria-label={tr("当前口令")} placeholder={tr("当前口令")} autoComplete="off" value={passphrase} onChange={e => setPassphrase(e.target.value)} />
              <button className="primary" type="submit" disabled={!!busy || !passphrase}>{tr("解锁")}</button>
            </form>
          )}
          {data.unlocked && !data.has_passphrase && (
            <button className="quiet-button" onClick={() => setLockForm(lockForm === "set" ? "" : "set")}>{tr("设置口令")}</button>
          )}
          {data.unlocked && data.has_passphrase && (
            <>
              <button className="quiet-button" disabled={!!busy} onClick={() => act("lock", { action: "lock" }, () => setNotice(""))}>{tr("锁定")}</button>
              <button className="quiet-button" onClick={() => setLockForm(lockForm === "set" ? "" : "set")}>{tr("设置口令")}</button>
              <button className="quiet-button" onClick={() => setLockForm(lockForm === "remove" ? "" : "remove")}>{tr("移除口令")}</button>
            </>
          )}
        </div>
        {data.unlocked && lockForm === "set" && (
          <form className="hub-item-form" onSubmit={event => {
            event.preventDefault();
            act("set-passphrase", { action: "set-passphrase", passphrase, new_passphrase: newPassphrase }, () => {
              setPassphrase(""); setNewPassphrase(""); setLockForm("");
              setNotice(tr("已设置口令。"));
            });
          }}>
            {data.has_passphrase && <input type="password" aria-label={tr("当前口令")} placeholder={tr("当前口令")} autoComplete="off" value={passphrase} onChange={e => setPassphrase(e.target.value)} />}
            <input type="password" aria-label={tr("新口令")} placeholder={tr("新口令")} autoComplete="new-password" value={newPassphrase} onChange={e => setNewPassphrase(e.target.value)} />
            <div className="hub-form-actions">
              <button className="quiet-button" type="button" onClick={() => setLockForm("")}>{tr("取消")}</button>
              <button className="primary" type="submit" disabled={!!busy || newPassphrase.length < 6 || (data.has_passphrase && !passphrase)}>{tr("保存")}</button>
            </div>
          </form>
        )}
        {data.unlocked && lockForm === "remove" && (
          <form className="hub-item-form" onSubmit={event => {
            event.preventDefault();
            act("remove-passphrase", { action: "remove-passphrase", passphrase }, () => {
              setPassphrase(""); setLockForm("");
              setNotice(tr("已移除口令。"));
            });
          }}>
            <input type="password" aria-label={tr("当前口令")} placeholder={tr("当前口令")} autoComplete="off" value={passphrase} onChange={e => setPassphrase(e.target.value)} />
            <div className="hub-form-actions">
              <button className="quiet-button" type="button" onClick={() => setLockForm("")}>{tr("取消")}</button>
              <button className="primary danger" type="submit" disabled={!!busy || !passphrase}>{tr("移除口令")}</button>
            </div>
          </form>
        )}
        <p className="field-help">{tr("口令保护：设置后，查看、复制、修改和删除密码都要先解锁。")}</p>
        {data.unlocked && (
          <div className="hub-row-form">
            <input aria-label={tr("搜索网站或账号")} placeholder={tr("搜索网站或账号")} value={query} onChange={e => setQuery(e.target.value)} />
          </div>
        )}
      </section>

      {notice && <p className="hub-notice" role="status">{notice}</p>}
      {readError && <p className="hub-error" role="alert">{localizeBackendMessage(readError, tr)}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}

      {data.unlocked && vaults.map(v => (
        <section className="hub-section" key={v.id} data-vault={v.id}>
          <div className="hub-section-heading">
            <div>
              <h2>{v.shared ? tr("共享保险箱") : tr("独立保险箱")}<span className="hub-badge unknown">{tr("明文存储")}</span></h2>
              <p className="field-help">{v.instances.length ? tr("使用它的实例：{0}", v.instances.join("、")) : tr("新实例会使用这个保险箱。")}</p>
            </div>
            {!v.error && <button className="quiet-button" disabled={!!busy} onClick={() => setForm({ vault: v.id, id: "", origin: "https://", username: "", password: "" })}><Plus size={14} />{tr("添加密码")}</button>}
          </div>
          {v.error && <p className="hub-warning">{localizeBackendMessage(v.error, tr)}</p>}
          {form?.vault === v.id && !form.id && <EntryForm form={form} setForm={setForm} onSubmit={save} busy={busy} />}
          {!v.error && (v.entries.length === 0 ? <p className="field-help">{tr("还没有保存的密码。")}</p> : (
            <ul className="hub-list">
              {v.entries.filter(match).map(e => (
                <li className="hub-item" key={e.id}>
                  <div className="hub-item-main">
                    <div className="hub-item-info">
                      <strong>{e.origin.replace(/^https:\/\//, "")}</strong>
                      <span className="hub-meta">{e.username || tr("（无用户名）")} · {tr("更新于 {0}", new Date(e.updated).toLocaleString(activeInterfaceLanguage()))}</span>
                      {shown[e.id] !== undefined && <code className="hub-secret">{shown[e.id]}</code>}
                    </div>
                    <div className="hub-actions">
                      <button className="icon-button" aria-label={shown[e.id] !== undefined ? tr("隐藏密码") : tr("显示密码")} title={shown[e.id] !== undefined ? tr("隐藏密码") : tr("显示密码")} disabled={busy === e.id} onClick={() => reveal(v.id, e.id)}>
                        {shown[e.id] !== undefined ? <EyeOff size={15} /> : <Eye size={15} />}
                      </button>
                      <button className="icon-button" aria-label={tr("复制密码")} title={tr("复制密码")} onClick={() => copy(v.id, e.id)}><Copy size={15} /></button>
                      <button className="icon-button" aria-label={tr("编辑")} title={tr("编辑")} disabled={!!busy} onClick={() => setForm({ vault: v.id, id: e.id, origin: e.origin, username: e.username, password: "" })}><Pencil size={15} /></button>
                      <button className="icon-button hub-delete" aria-label={tr("删除")} title={tr("删除")} disabled={!!busy} onClick={() => setForm({ vault: v.id, id: e.id, deleting: true })}><Trash2 size={15} /></button>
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
      ))}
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
