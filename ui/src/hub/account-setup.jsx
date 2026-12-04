import React, { useState } from "react";
import { LockKeyhole } from "lucide-react";
import { useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { hubApi } from "./api.mjs";
import logo from "../logo.png";
import "../account.css";

// AccountSetup registers the Cage account every instance shares. It is the
// first page of an uninitialized global management.
export function AccountSetup({ onDone }) {
  const tr = useTranslation();
  const [username, setUsername] = useState(""), [password, setPassword] = useState(""), [confirmation, setConfirmation] = useState("");
  const [remember, setRemember] = useState(true), [busy, setBusy] = useState(false), [error, setError] = useState("");
  const [recovery, setRecovery] = useState(null);

  const submit = async event => {
    event.preventDefault();
    if (password !== confirmation) { setError(tr("两次密码不一致")); return; }
    setBusy(true); setError("");
    try {
      setRecovery(await hubApi("/hub/account", { username: username.trim(), password, confirm_password: confirmation, remember }));
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };
  if (recovery) return <RecoveryKey recovery={recovery} onDone={onDone} />;
  return (
    <main className="account-gate">
      <header className="account-gate-header"><div className="account-brand"><img src={logo} alt="" />Cage</div></header>
      <section className="account-entry" aria-label={tr("创建本地账户")}>
        <img className="account-welcome-logo" src={logo} alt="" />
        <h1>{tr("注册 Cage 账户")}</h1>
        <p className="account-entry-intro">{tr("先注册用户名和密码。所有实例共用这个账户和密码保险箱，进入实例时使用同一个密码。")}</p>
        <form onSubmit={submit}>
          <fieldset disabled={busy}>
            <label className="account-field">{tr("用户名")}
              <input autoFocus autoComplete="username" maxLength={40} required value={username} onChange={e => setUsername(e.target.value)} placeholder={tr("你希望怎样被称呼")} />
            </label>
            <label className="account-field">{tr("设置密码")}
              <input type="password" autoComplete="new-password" required value={password} onChange={e => setPassword(e.target.value)} />
            </label>
            <label className="account-field">{tr("确认密码")}
              <input type="password" autoComplete="new-password" required value={confirmation} onChange={e => setConfirmation(e.target.value)} />
            </label>
            {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
            <label className="account-device-option check-line">
              <input type="checkbox" checked={remember} onChange={e => setRemember(e.target.checked)} />
              <span><strong>{tr("记住我")}</strong><small>{tr("信任此电脑，下次用当前系统用户打开时直接进入。手动锁定仍需验证。")}</small></span>
            </label>
            <button className="primary account-submit" disabled={busy || !password || !username.trim()}>{busy ? tr("正在创建…") : tr("创建本地账户")}</button>
          </fieldset>
        </form>
        <p className="account-local-note"><LockKeyhole size={14} />{tr("账户资料仅保存在这台设备上")}</p>
        <p className="account-recovery-note">{tr("注册后会生成恢复密钥。请保存到密码管理器，忘记密码时可用它恢复。")}</p>
      </section>
    </main>
  );
}

function RecoveryKey({ recovery, onDone }) {
  const tr = useTranslation();
  const [saved, setSaved] = useState(false), [notice, setNotice] = useState("");
  return (
    <main className="account-gate">
      <section className="account-entry account-recovery" aria-label={tr("保存恢复密钥")}>
        <h1>{tr("保存你的恢复密钥")}</h1>
        <p className="account-entry-intro">{tr("账户：")}{recovery.username}{tr("。这份密钥可以重置密码并访问原有资料，请存入密码管理器或安全的离线位置，不要分享给他人。")}</p>
        {recovery.warning && <p className="account-error" role="alert">{localizeBackendMessage(recovery.warning, tr)}</p>}
        <label className="account-field">{tr("恢复密钥")}<textarea aria-label={tr("恢复密钥")} readOnly value={recovery.recovery_key} rows={4} spellCheck={false} autoComplete="off" onFocus={e => e.target.select()} /></label>
        <div className="account-recovery-actions">
          <button className="quiet-button" onClick={async () => {
            try { await navigator.clipboard.writeText(recovery.recovery_key); setNotice("恢复密钥已复制，请粘贴到密码管理器。"); }
            catch { setNotice("未能复制，请选中上方完整密钥，手动复制并保存。"); }
          }}>{tr("复制恢复密钥")}</button>
          <button className="quiet-button" onClick={() => {
            const url = URL.createObjectURL(new Blob([recovery.recovery_key + "\n"], { type: "text/plain;charset=utf-8" }));
            const link = document.createElement("a"); link.href = url; link.download = "账户恢复密钥.txt"; link.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
            setNotice("请确认恢复密钥文件已保存到安全位置。");
          }}>{tr("下载密钥文件")}</button>
        </div>
        {notice && <p className="field-help" role="status">{tr(notice)}</p>}
        <label className="account-device-option check-line"><input type="checkbox" checked={saved} onChange={e => setSaved(e.target.checked)} /><span>{tr("我已安全保存完整恢复密钥")}</span></label>
        <button className="primary account-submit" disabled={!saved} onClick={onDone}>{tr("继续使用 Cage")}</button>
      </section>
    </main>
  );
}
