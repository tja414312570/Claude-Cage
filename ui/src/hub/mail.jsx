import React, { useCallback, useEffect, useRef, useState } from "react";
import { ExternalLink, FileJson, Inbox, LoaderCircle, LogIn, Mail, Paperclip, RefreshCw, Search, Trash2, UserRound } from "lucide-react";
import { activeInterfaceLanguage, useTranslation } from "../interface-language.mjs";
import { localizeBackendMessage } from "../backend-message.mjs";
import { formatBytes } from "../instances-model.mjs";
import { hubApi } from "./api.mjs";
import { usePageShown } from "./page-cache.mjs";

const CJK = /[\u2E80-\u9FFF\uF900-\uFAFF\uFF00-\uFFEF]/;
const LIST_LINE = /^\s*([-*•·+>]|\d{1,3}[.)、]|[a-zA-Z][.)])\s/;
const IMAGE_PLACEHOLDER = /\[image:[^\]]*\]/g;
const MAIL_LINK = /<((?:https?:\/\/|mailto:)[^\s<>]+)>|((?:https?:\/\/|mailto:)[^\s<>]+)/g;

function senderName(value) {
  const raw = (value || "").trim();
  const match = raw.match(/^(.*?)\s*<([^<>]+)>\s*$/);
  if (!match) return raw;
  const name = match[1].replace(/^["']|["']$/g, "").trim();
  return name || match[2];
}

function cleanSnippet(value) {
  return String(value || "")
    .replace(/[\u200B-\u200F\u034F\u00AD\uFEFF]/g, "")
    .replace(/&#(\d+);/g, (_, code) => String.fromCodePoint(Number(code)))
    .replace(/&#x([0-9a-f]+);/gi, (_, code) => String.fromCodePoint(parseInt(code, 16)))
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/\s+/g, " ")
    .trim();
}

function shortTime(value, tr) {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const now = new Date();
  const clock = date.toLocaleTimeString(activeInterfaceLanguage(), { hour: "2-digit", minute: "2-digit" });
  if (date.toDateString() === now.toDateString()) return `${tr("今天")} ${clock}`;
  const day = date.toLocaleDateString(activeInterfaceLanguage(), { month: "2-digit", day: "2-digit" });
  if (date.getFullYear() === now.getFullYear()) return `${day} ${clock}`;
  return date.toLocaleDateString(activeInterfaceLanguage(), { year: "numeric", month: "2-digit", day: "2-digit" });
}

function joinLines(first, second) {
  const left = first[first.length - 1] || "";
  const right = second[0] || "";
  return CJK.test(left) || CJK.test(right) ? first + second : `${first} ${second}`;
}

function unwrapLines(lines) {
  const out = [];
  for (const raw of lines) {
    const line = raw.replace(/\s+$/, "");
    const previous = out.length ? out[out.length - 1] : null;
    if (previous && previous.length >= 55 && line && !/^\s/.test(line) && !LIST_LINE.test(line) && !LIST_LINE.test(previous)) {
      out[out.length - 1] = joinLines(previous, line.trim());
    } else {
      out.push(line);
    }
  }
  return out;
}

function linkify(text) {
  const nodes = [];
  let last = 0;
  for (const match of text.matchAll(MAIL_LINK)) {
    if (match.index > last) nodes.push(text.slice(last, match.index));
    const href = match[1] || match[2];
    nodes.push(<a key={`${match.index}-${href}`} href={href} target="_blank" rel="noreferrer noopener">{href}</a>);
    last = match.index + match[0].length;
  }
  if (last < text.length) nodes.push(text.slice(last));
  return nodes;
}

function renderMailBody(text) {
  const blocks = String(text || "").replace(/\r/g, "").replace(IMAGE_PLACEHOLDER, "").split(/\n{2,}/);
  return blocks.map((block, index) => {
    const lines = unwrapLines(block.replace(/^\n+|\n+$/g, "").split("\n"));
    if (!lines.some(line => line.trim())) return null;
    return (
      <p key={index}>
        {lines.map((line, position) => (
          <React.Fragment key={position}>
            {position > 0 && <br />}
            {linkify(line)}
          </React.Fragment>
        ))}
      </p>
    );
  });
}

export function MailPage({ active = true }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [account, setAccount] = useState("");
  const [messages, setMessages] = useState([]);
  const [mailbox, setMailbox] = useState({ total: 0, unseen: 0 });
  const [selected, setSelected] = useState(null);
  const [rawView, setRawView] = useState(false);
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(""), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [oauthBusy, setOAuthBusy] = useState(false), [oauthFlow, setOAuthFlow] = useState("");
  const [oauthURL, setOAuthURL] = useState("");
  const [helpOpen, setHelpOpen] = useState(false), [configOpen, setConfigOpen] = useState(false), [configFile, setConfigFile] = useState(null), [configBusy, setConfigBusy] = useState(false);
  const [consoleOpening, setConsoleOpening] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const mounted = useRef(true);
  const helpShown = useRef(false);

  const loadAccounts = useCallback(async () => {
    try {
      const reply = await hubApi("/mail");
      if (!mounted.current) return reply;
      setData(reply);
      setAccount(current => reply.accounts.some(item => item.id === current) ? current : reply.accounts[0]?.id || "");
      setError("");
      return reply;
    } catch (e) {
      if (mounted.current) setError(e.message);
      return null;
    }
  }, []);

  const fetchMessages = useCallback(async (accountID, search) => {
    const params = new URLSearchParams({ account: accountID, limit: "30" });
    if (search.trim()) params.set("q", search.trim());
    return hubApi(`/mail/messages?${params}`);
  }, []);

  const loadMessages = useCallback(async (accountID = account, search = query) => {
    if (!accountID) {
      setMessages([]);
      setMailbox({ total: 0, unseen: 0 });
      return;
    }
    setLoading("messages");
    setError("");
    setSelected(null);
    try {
      const reply = await fetchMessages(accountID, search);
      if (!mounted.current) return;
      setMessages(reply.messages || []);
      setMailbox({ total: reply.total || 0, unseen: reply.unseen || 0 });
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setLoading("");
    }
  }, [account, query, fetchMessages]);

  // Coming back to the page reloads the accounts and the open list without the
  // loading state, so the messages and the open message stay where they were.
  usePageShown(active, async () => {
    const reply = await loadAccounts();
    const id = reply?.accounts.some(item => item.id === account) ? account : reply?.accounts[0]?.id || "";
    if (!id) return;
    try {
      const list = await fetchMessages(id, query);
      if (!mounted.current) return;
      setMessages(list.messages || []);
      setMailbox({ total: list.total || 0, unseen: list.unseen || 0 });
    } catch (e) {
      if (mounted.current) setError(e.message);
    }
  });

  useEffect(() => {
    mounted.current = true;
    loadAccounts();
    return () => { mounted.current = false; };
  }, [loadAccounts]);

  useEffect(() => {
    if (account) loadMessages(account, "");
  }, [account]);

  useEffect(() => {
    if (!data || helpShown.current) return;
    if (!data.oauth?.configured || !(data.accounts || []).length) {
      helpShown.current = true;
      setHelpOpen(true);
    }
  }, [data]);

  useEffect(() => {
    if (!oauthFlow) return undefined;
    let stopped = false, timer;
    const poll = async () => {
      try {
        const reply = await hubApi(`/mail/oauth/status?flow=${encodeURIComponent(oauthFlow)}`);
        if (stopped) return;
        if (reply.status === "success") {
          setOAuthFlow("");
          setOAuthURL("");
          setOAuthBusy(false);
          await loadAccounts();
          if (reply.account?.id) setAccount(reply.account.id);
          setNotice(tr("Gmail 已连接。"));
          return;
        }
        if (reply.status === "error") {
          setOAuthFlow("");
          setOAuthURL("");
          setOAuthBusy(false);
          setError(tr("Google 授权失败：{0}", reply.error || tr("未知错误")));
          return;
        }
        timer = setTimeout(poll, 1000);
      } catch (e) {
        if (!stopped) {
          setError(e.message);
          setOAuthBusy(false);
        }
      }
    };
    poll();
    return () => { stopped = true; clearTimeout(timer); };
  }, [oauthFlow, loadAccounts, tr]);

  const openMessage = async item => {
    setLoading(`message-${item.id}`);
    setError("");
    setRawView(false);
    try {
      const reply = await hubApi(`/mail/messages/${encodeURIComponent(item.id)}?account=${encodeURIComponent(account)}`);
      if (mounted.current) setSelected(reply);
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setLoading("");
    }
  };

  const startOAuth = async () => {
    if (!data?.oauth?.configured) {
      setHelpOpen(true);
      setConfigOpen(true);
      return;
    }
    setOAuthBusy(true);
    setOAuthURL("");
    setError("");
    setNotice("");
    try {
      const reply = await hubApi("/mail/oauth/start", {});
      setOAuthURL(reply.opened ? "" : reply.url);
      setOAuthFlow(reply.id);
    } catch (e) {
      setOAuthBusy(false);
      setError(e.message);
    }
  };

  const saveOAuthConfig = async event => {
    event.preventDefault();
    if (!configFile) return;
    setConfigBusy(true);
    setError("");
    try {
      const credentials = await configFile.text();
      await hubApi("/mail/oauth/config", { action: "save", credentials });
      setConfigFile(null);
      setConfigOpen(false);
      await loadAccounts();
      setNotice(tr("Google OAuth 客户端已保存。现在可以登录 Gmail。"));
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setConfigBusy(false);
    }
  };

  const openConsole = async page => {
    setConsoleOpening(page);
    setError("");
    try {
      await hubApi("/mail/oauth/open-console", { page });
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setConsoleOpening("");
    }
  };

  const cancelOAuth = async () => {
    try {
      if (oauthFlow) await hubApi("/mail/oauth/cancel", { flow: oauthFlow });
    } catch (e) {
      setError(e.message);
    } finally {
      setOAuthFlow("");
      setOAuthURL("");
      setOAuthBusy(false);
    }
  };

  const removeAccount = async () => {
    setDeleting(true);
    setError("");
    try {
      await hubApi("/mail", { action: "delete", id: account });
      setConfirmRemove(false);
      setMessages([]);
      setSelected(null);
      await loadAccounts();
    } catch (e) {
      if (mounted.current) setError(e.message);
    } finally {
      if (mounted.current) setDeleting(false);
    }
  };

  const search = event => {
    event.preventDefault();
    loadMessages(account, query);
  };

  const accounts = data?.accounts || [];
  const current = accounts.find(item => item.id === account);
  const oauthConfigured = Boolean(data?.oauth?.configured);
  return (
    <div className="hub-panel hub-mail-page">
      <section className="hub-mail-toolbar">
        <div className="hub-mail-accounts">
          {accounts.map(item => (
            <button className={`hub-mail-account ${item.id === account ? "selected" : ""}`} key={item.id} title={item.email} onClick={() => setAccount(item.id)}>
              <UserRound size={15} />
              <span>
                <strong>{item.email}</strong>
                <small>{item.last_error ? localizeBackendMessage(item.last_error, tr) : item.authorized ? item.last_login ? tr("上次登录 {0}", new Date(item.last_login).toLocaleString(activeInterfaceLanguage())) : tr("已授权") : tr("需要重新授权")}</small>
              </span>
            </button>
          ))}
          {current && <button className="icon-button hub-delete" title={tr("删除邮箱")} aria-label={tr("删除邮箱")} disabled={deleting} onClick={() => setConfirmRemove(true)}><Trash2 size={15} /></button>}
          {account && <span className="hub-mail-badge">{tr("{0} 封邮件 · {1} 封未读", mailbox.total, mailbox.unseen)}</span>}
        </div>
        {account && current?.authorized && (
          <form className="hub-mail-search" onSubmit={search}>
            <Search size={15} />
            <input aria-label={tr("搜索邮件")} placeholder={tr("搜索邮件")} value={query} onChange={e => setQuery(e.target.value)} />
            <button className="quiet-button" type="submit">{tr("搜索")}</button>
            <button className="quiet-button" type="button" disabled={loading === "messages"} onClick={() => loadMessages(account, query)}>{loading === "messages" ? <LoaderCircle size={14} className="spin" /> : <RefreshCw size={14} />}{tr("刷新收件箱")}</button>
          </form>
        )}
        <div className="hub-mail-toolbar-actions">
          <button className="quiet-button" type="button" aria-expanded={helpOpen} onClick={() => setHelpOpen(value => !value)}><FileJson size={15} />{tr("设置与帮助")}</button>
          <button className="primary" type="button" onClick={startOAuth} disabled={oauthBusy}><LogIn size={15} />{oauthBusy ? tr("等待 Google 授权…") : tr("登录 Gmail")}</button>
        </div>
      </section>

      <p className="field-help hub-mail-readonly">{tr("邮箱为只读：Cage 只读取邮件，不会发送、回复或修改任何邮件。")}</p>

      {helpOpen && (
        <section className="hub-mail-help">
          <p className="field-help">{tr("邮箱账户属于整台电脑，实例共用。当前支持 Gmail 收件箱查看。")}</p>
          <p className="hub-callout">{tr("Gmail 使用浏览器 OAuth 授权，只申请只读权限。Cage 不接收 Google 密码，也不使用应用专用密码。授权令牌只保存在本机 mail.json。")}</p>
          {!oauthConfigured && (
            <div className="hub-callout">
              <span>{tr("首次使用需要一个 Google Cloud OAuth 桌面应用客户端。启用 Gmail API，创建桌面应用，然后导入下载的 JSON。")}</span>
              <button className="quiet-button" type="button" onClick={() => setConfigOpen(true)}><FileJson size={14} />{tr("导入 OAuth JSON")}</button>
            </div>
          )}
          <div className="hub-mail-help-actions">
            <button className="quiet-button" type="button" onClick={() => setConfigOpen(value => !value)}><FileJson size={15} />{tr("OAuth 客户端")}</button>
          </div>
          {configOpen && (
            <form className="hub-mail-login" onSubmit={saveOAuthConfig}>
              <input type="file" accept=".json,application/json" aria-label={tr("Google OAuth 客户端 JSON")} onChange={e => setConfigFile(e.target.files?.[0] || null)} />
              <span className="field-help">{tr("文件来自 Google Cloud Console → APIs & Services → Credentials → OAuth client ID → Desktop app。")}</span>
              <button className="primary" type="submit" disabled={configBusy || !configFile}>{configBusy ? <LoaderCircle size={14} className="spin" /> : <FileJson size={14} />}{tr("保存客户端配置")}</button>
              <button className="quiet-button" type="button" disabled={configBusy} onClick={() => setConfigOpen(false)}>{tr("取消")}</button>
            </form>
          )}
          {configOpen && (
            <div className="hub-oauth-steps">
              <strong>{tr("如何获取 OAuth JSON？")}</strong>
              <ol>
                <li>{tr("在 Google Cloud 选择或创建项目。")}</li>
                <li><span>{tr("启用 Gmail API。")}</span><button className="quiet-button" type="button" disabled={Boolean(consoleOpening)} onClick={() => openConsole("gmail")}>{consoleOpening === "gmail" ? <LoaderCircle size={13} className="spin" /> : <ExternalLink size={13} />}{tr("打开 Gmail API")}</button></li>
                <li><span>{tr("配置 OAuth 同意屏幕；测试状态时把目标 Gmail 加为测试用户。")}</span><button className="quiet-button" type="button" disabled={Boolean(consoleOpening)} onClick={() => openConsole("consent")}>{consoleOpening === "consent" ? <LoaderCircle size={13} className="spin" /> : <ExternalLink size={13} />}{tr("打开同意屏幕")}</button></li>
                <li><span>{tr("创建凭据 → OAuth 客户端 ID → 桌面应用，然后下载 JSON。")}</span><button className="quiet-button" type="button" disabled={Boolean(consoleOpening)} onClick={() => openConsole("credentials")}>{consoleOpening === "credentials" ? <LoaderCircle size={13} className="spin" /> : <ExternalLink size={13} />}{tr("创建 OAuth 客户端")}</button></li>
              </ol>
            </div>
          )}
        </section>
      )}

      {oauthBusy && <p className="hub-notice" role="status">{tr("请在浏览器完成 Google 授权。")}<button className="text-button" type="button" onClick={cancelOAuth}>{tr("取消等待")}</button></p>}
      {oauthURL && <p className="hub-warning">{tr("浏览器阻止了授权窗口。")}<a href={oauthURL} target="_blank" rel="noopener noreferrer">{tr("手动打开 Google 授权")} <ExternalLink size={12} /></a></p>}
      {data?.oauth?.error && <p className="hub-warning">{localizeBackendMessage(data.oauth.error, tr)}</p>}
      {error && <p className="hub-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
      {notice && <p className="hub-notice" role="status">{notice}</p>}

      {confirmRemove && current && (
        <div className="hub-callout">
          <span>{tr("删除邮箱账户“{0}”？本机保存的 OAuth 授权也会一起删除。", current.email)}</span>
          <div className="hub-form-actions">
            <button className="quiet-button" type="button" disabled={deleting} onClick={() => setConfirmRemove(false)}>{tr("取消")}</button>
            <button className="primary danger" type="button" disabled={deleting} onClick={removeAccount}>{tr("确认删除")}</button>
          </div>
        </div>
      )}

      {!account ? (
        <section className="hub-mail-empty"><Inbox size={30} /><strong>{tr("还没有连接邮箱")}</strong><span>{tr("登录 Gmail 后可以在这里查看收件箱。")}</span></section>
      ) : !current?.authorized ? (
        <section className="hub-mail-empty"><LogIn size={30} /><strong>{tr("需要重新授权")}</strong><button className="primary" type="button" onClick={startOAuth} disabled={oauthBusy}><LogIn size={14} />{tr("重新登录 Gmail")}</button></section>
      ) : (
        <div className="hub-mail-layout">
          <section className="hub-mail-list" aria-label={tr("邮件列表")}>
            {loading === "messages" && <p className="hub-mail-list-status"><LoaderCircle size={14} className="spin" />{tr("正在读取 Gmail 收件箱…")}</p>}
            {loading !== "messages" && messages.length === 0 && <p className="hub-mail-list-status">{tr("没有找到邮件。")}</p>}
            {messages.map(item => (
              <button className={`hub-mail-row ${item.unread ? "unread" : ""} ${selected?.id === item.id ? "selected" : ""}`} key={item.id} onClick={() => openMessage(item)}>
                <span className="hub-mail-row-head">
                  <strong title={item.from}>{senderName(item.from) || tr("未知发件人")}</strong>
                  <time dateTime={item.date || ""}>{shortTime(item.date, tr)}</time>
                </span>
                <span className="hub-mail-subject">{item.subject}</span>
                {item.snippet && <span className="hub-mail-snippet">{cleanSnippet(item.snippet)}</span>}
              </button>
            ))}
          </section>
          <section className="hub-mail-detail" aria-label={tr("邮件内容")}>
            {!selected && !loading.startsWith("message-") && <div className="hub-mail-empty"><Mail size={30} /><span>{tr("选择一封邮件查看内容。")}</span></div>}
            {loading.startsWith("message-") && <p className="hub-mail-list-status"><LoaderCircle size={15} className="spin" />{tr("正在读取邮件…")}</p>}
            {selected && (
              <>
                <header className="hub-mail-detail-head">
                  <h2>{selected.subject}</h2>
                  <dl className="hub-mail-headers">
                    <dt>{tr("发件人")}</dt><dd>{selected.from || "—"}</dd>
                    <dt>{tr("收件人")}</dt><dd>{selected.to || "—"}</dd>
                    <dt>{tr("时间")}</dt><dd>{selected.date ? new Date(selected.date).toLocaleString(activeInterfaceLanguage()) : "—"}</dd>
                    <dt>{tr("大小")}</dt><dd>{selected.size ? formatBytes(selected.size) : "—"}</dd>
                  </dl>
                  {selected.attachments?.length > 0 && (
                    <div className="hub-mail-attachments">
                      <Paperclip size={14} />
                      {selected.attachments.map(name => <span className="hub-mail-chip" key={name} title={name}>{name}</span>)}
                    </div>
                  )}
                </header>
                {selected.truncated && <p className="hub-warning">{tr("正文较长，这里只显示前 2 MB。")}</p>}
                <div className="hub-mail-body">
                  {selected.html && (
                    <div className="hub-mail-view-toggle" role="group">
                      <button className="quiet-button" type="button" aria-pressed={!rawView} onClick={() => setRawView(false)}>{tr("显示邮件排版")}</button>
                      <button className="quiet-button" type="button" aria-pressed={rawView} onClick={() => setRawView(true)}>{tr("显示原始文本")}</button>
                    </div>
                  )}
                  {!selected.html && <div className="hub-mail-text">{renderMailBody(selected.body)}</div>}
                  {selected.html && (rawView
                    ? <pre className="hub-mail-raw">{selected.body}</pre>
                    : <div className="hub-mail-html" dangerouslySetInnerHTML={{ __html: selected.html }} />)}
                </div>
              </>
            )}
          </section>
        </div>
      )}
    </div>
  );
}
