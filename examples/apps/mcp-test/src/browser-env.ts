export const MAX_TABS = 4;
const TAB_GONE = /标签页已关闭|Tab no longer exists/i;

export const hostOf = (url: string) => {
  const m = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/@?#]*@)?(\[[^\]]+\]|[^/:?#]+)/i.exec(url || "");
  return m ? m[1].toLowerCase() : "";
};

export const hideToken = (u: string) => {
  const m = /^([^?#]*)(\?[^#]*)?(#.*)?$/.exec(u || "");
  return m ? m[1] + (m[2] ? "?…" : "") + (m[3] ? "#…" : "") : "";
};

export function createSerialLock() {
  let tail: Promise<void> = Promise.resolve();
  return function withLock<T>(fn: () => Promise<T>): Promise<T> {
    const next = tail.then(fn, fn);
    tail = next.then(() => undefined, () => undefined);
    return next;
  };
}

export async function callMcp(cage: any, tool: string, args: any, timeoutSeconds = 90) {
  const r = await cage.mcp.call(tool, args, { timeout_seconds: timeoutSeconds });
  if (r.is_error) throw new Error(`${tool}：${r.text}`);
  try {
    return JSON.parse(r.text);
  } catch {
    return r.text;
  }
}

export async function actMcp(cage: any, log: any, tool: string, args: any) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await callMcp(cage, tool, args);
    } catch (e: any) {
      if (attempt >= 4) throw e;
      log?.warn?.(`${tool} 第 ${attempt} 次没有成功，重试`);
      await cage.sleep(700 * attempt);
    }
  }
}

export async function webTabs(cage: any, inst: any) {
  const state = await callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
  return ((state?.tabs || []) as any[]).filter(
    (t: any) => (!t.kind || t.kind === "web") && !t.login && !t.incognito,
  );
}

export async function limitTabs(cage: any, log: any, inst: any, keep: string[] = []) {
  const tabs = await webTabs(cage, inst);
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  let closed = 0;
  while (tabs.length - closed > MAX_TABS && closed < spare.length) {
    await callMcp(cage, "browser_close", { instance: inst.id, tab: spare[closed].id }).catch(() => null);
    closed++;
  }
  if (closed) log?.info?.(`${inst.name}：关闭了 ${closed} 个多余标签页（上限 ${MAX_TABS} 个）`);
}

export async function takeTab(cage: any, log: any, inst: any, url: string, host: RegExp, keep: string[] = []) {
  const tabs = await webTabs(cage, inst);
  const onSite = tabs.find((t: any) => host.test(hostOf(t.url || "")) && !keep.includes(t.id));
  if (onSite) {
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: onSite.id, url });
    return onSite.id as string;
  }
  const blank = tabs.find((t: any) => /^(about:blank|chrome:\/\/newtab)/.test(t.url || "") && !keep.includes(t.id));
  if (blank) {
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: blank.id, url });
    return blank.id as string;
  }
  const room = MAX_TABS - keep.length;
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  if (spare.length < room) {
    const id = (await callMcp(cage, "browser_open", { instance: inst.id, url: "about:blank" })).id as string;
    await callMcp(cage, "browser_navigate", { instance: inst.id, tab: id, url });
    return id;
  }
  const victim = spare[0];
  if (!victim) throw new Error("没有可用的标签页");
  log?.info?.(`${inst.name}：标签页已满 ${MAX_TABS} 个，复用最旧的一个`);
  await callMcp(cage, "browser_navigate", { instance: inst.id, tab: victim.id, url });
  return victim.id as string;
}

export async function reviveTab(cage: any, log: any, inst: any, T: any, host: RegExp, url: string) {
  const tabs = await webTabs(cage, inst);
  const live = tabs.find((t: any) => host.test(hostOf(t.url || "")));
  if (live) {
    T.tab = live.id;
    log?.info?.(`${inst.name}：标签页已关闭，改用现存同站点标签页`);
    return;
  }
  T.tab = await takeTab(cage, log, inst, url, host);
  log?.info?.(`${inst.name}：标签页已关闭，重新打开 ${hideToken(url)}`);
}

export async function actTab(cage: any, log: any, inst: any, T: any, host: RegExp, url: string, tool: string, args: any) {
  try {
    return await actMcp(cage, log, tool, { ...T, ...args });
  } catch (e: any) {
    if (!TAB_GONE.test(String(e?.message || e))) throw e;
    await reviveTab(cage, log, inst, T, host, url);
    return await actMcp(cage, log, tool, { ...T, ...args });
  }
}

/**
 * Cleanly resets an instance's browser state: closes extra tabs down to 1
 * neutral tab, wipes all browser contexts/cookies/storage/history/cache, and
 * verifies both tab count and Proton/Claude residual cookies are cleared.
 */
export async function cleanInstanceEnvironment(cage: any, log: any, inst: any): Promise<string> {
  let primaryId = "";
  for (let pass = 1; pass <= 3; pass++) {
    const state = await callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
    const tabs = ((state?.tabs || []) as any[]).filter((t: any) => !t.kind || t.kind === "web");
    primaryId = tabs[0]?.id || "";
    if (!primaryId) {
      const opened = await callMcp(cage, "browser_open", { instance: inst.id, url: "about:blank" });
      primaryId = opened.id;
    } else {
      for (const extra of tabs.slice(1)) {
        await callMcp(cage, "browser_close", { instance: inst.id, tab: extra.id }).catch(() => null);
      }
      await callMcp(cage, "browser_navigate", { instance: inst.id, tab: primaryId, url: "about:blank" }).catch(() => null);
      for (let w = 0; w < 5; w++) {
        await cage.sleep(250);
        const cur = await callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
        const primary = ((cur?.tabs || []) as any[]).find((t: any) => t.id === primaryId);
        if (primary?.url === "about:blank") break;
      }
      await cage.sleep(250);
    }

    const r = await callMcp(cage, "cage_call", {
      instance: inst.id,
      operation: "browser.clear-data",
      input: { id: primaryId },
    });

    // Verify residual cookies for Proton and Claude are actually gone.
    const [pCookies, cCookies, afterTabs] = await Promise.all([
      callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: primaryId, mode: "list", scope: "all", query: "proton" } }).catch(() => ({ cookies: [] })),
      callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: primaryId, mode: "list", scope: "all", query: "claude" } }).catch(() => ({ cookies: [] })),
      callMcp(cage, "browser_tabs", { instance: inst.id }).catch(() => null),
    ]);
    const leftTabs = ((afterTabs?.tabs || []) as any[]).filter((t: any) => !t.kind || t.kind === "web");
    const protonLeft = (pCookies?.cookies || []).filter((c: any) => /proton\.me|protonmail\.com/i.test(c.domain || "")).length;
    const claudeLeft = (cCookies?.cookies || []).filter((c: any) => /claude\.ai/i.test(c.domain || "")).length;
    if (leftTabs.length <= MAX_TABS && protonLeft === 0 && claudeLeft === 0) {
      log?.info?.(
        `${inst.name}：环境已清理并校验通过（会话 ${r?.contexts ?? 0}，站点 ${r?.origins ?? 0}，剩余标签 ${leftTabs.length}）`,
      );
      return primaryId;
    }
    log?.warn?.(
      `${inst.name}：第 ${pass} 次清理后仍有残留（标签=${leftTabs.length}, protonCookies=${protonLeft}, claudeCookies=${claudeLeft}），重试清理`,
    );
    await cage.sleep(800);
  }
  return primaryId;
}

/**
 * Ensures the native instance window is visibly opened, centered, and topmost.
 * Throws explicitly if the native window fails to materialize instead of failing silently.
 */
export async function presentInstanceWindow(cage: any, log: any, inst: any, waitSeconds = 30) {
  if (cage?.app?.host_mode === "browser") {
    log.info(`${inst.name}：当前为浏览器托管模式，跳过本机实例窗口置顶`);
    return null;
  }
  const W = { instance: inst.id };
  let w = await callMcp(cage, "instance_window_state", W).catch(() => null);
  if (!w?.open || !w?.bounds) {
    await callMcp(cage, "instance_open", W);
    for (let i = 0; i < waitSeconds && !(w?.open && w?.bounds); i++) {
      await cage.sleep(1000);
      w = await callMcp(cage, "instance_window_state", W).catch(() => null);
    }
    if (!w?.open || !w?.bounds) {
      throw new Error(`实例“${inst.name}”窗口未打开（instance_window_state=${JSON.stringify(w)}）`);
    }
  }
  if (w.minimized || !w.visible || !w.topmost || !w.centered) {
    w = await callMcp(cage, "instance_arrange", { ...W, center: true, topmost: true });
  }
  await cage.mcp.call("instance_focus", { ...W, wait_seconds: 5 }).catch(() => null);
  if (!w?.open || w?.minimized) {
    throw new Error(`实例“${inst.name}”窗口未能置顶显示`);
  }
  log?.info?.(`${inst.name}：实例窗口已置顶居中`);
  return w;
}

const PANEL_DOT = /^\s*(转到面板|Go to (panel|slide))\s*\d+\s*$/i;
const WELCOME_NEXT = /^\s*(立即开始|下一步|继续|开始使用|开始|完成|确定使用|确定|知道了|好的|关闭|跳过|以后再说|Get started|Next|Continue|Start|Done|Use this|OK|Got it|Close|Skip|Maybe later)\s*$/i;

/**
 * Dismisses Proton Mail's onboarding/welcome modal when present so the inbox
 * search bar and message checkboxes are clickable.
 */
export async function dismissProtonWelcome(cage: any, log: any, inst: any, tabTarget: { instance: string; tab: string }) {
  const buttons = (s: any) => ((s && s.elements) || []).filter((e: any) => e.tag === "button" && e.label);
  const dotsOf = (s: any) => buttons(s).filter((e: any) => PANEL_DOT.test(e.label));
  const nextOf = (s: any, near: any) => {
    const dots = dotsOf(s);
    const anchor = dots.length
      ? { x: dots.reduce((n: number, d: any) => n + d.x, 0) / dots.length, y: dots[0].y }
      : near;
    if (!anchor) return null;
    const inDialog = dots.length
      ? (e: any) => Math.abs(e.x - anchor.x) < 60 && e.y < anchor.y && e.y > anchor.y - 340
      : (e: any) => Math.abs(e.x - anchor.x) < 60 && Math.abs(e.y - anchor.y) < 140;
    return (
      buttons(s)
        .filter((e: any) => WELCOME_NEXT.test(e.label) && inDialog(e))
        .sort((a: any, b: any) => Math.abs(a.y - anchor.y) - Math.abs(b.y - anchor.y))[0] || null
    );
  };

  let s: any = null;
  let button: any = null;
  for (let i = 0; i < 6 && !button; i++) {
    if (i) await cage.sleep(800);
    s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
    if (s && (dotsOf(s).length || /欢迎使用 Proton Mail|Welcome to Proton Mail/i.test(s.text || ""))) {
      button = nextOf(s, null) || buttons(s).find((e: any) => /^\s*(立即开始|Get started|跳过|Skip)\s*$/i.test(e.label));
    }
  }
  if (!button) return false;
  let last: any = button;
  const clicked: string[] = [];
  for (let n = 1; button && n <= 12; n++) {
    clicked.push(button.label.trim());
    await actMcp(cage, log, "browser_click", { ...tabTarget, x: button.x, y: button.y });
    last = button;
    await cage.sleep(1000);
    s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
    button = nextOf(s, last);
    if (!button && s && dotsOf(s).length) {
      await cage.sleep(1200);
      s = await callMcp(cage, "browser_snapshot", tabTarget).catch(() => null);
      button = nextOf(s, last);
    }
  }
  if (clicked.length) {
    log?.info?.(`${inst.name}：已关闭 Proton 欢迎弹窗（${clicked.join(" → ")}）`);
  }
  return clicked.length > 0;
}

const NETWORK_ERROR_PAGE_TEXT = /DNS_PROBE_|ERR_INTERNET_DISCONNECTED|ERR_NAME_NOT_RESOLVED|ERR_PROXY_CONNECTION_FAILED|ERR_CONNECTION_TIMED_OUT|ERR_CONNECTION_REFUSED|ERR_TUNNEL_CONNECTION_FAILED|ERR_EMPTY_RESPONSE/i;

export function isNetworkErrorPage(page: any): boolean {
  const url = String(page?.url || "");
  if (url.startsWith("chrome-error://")) return true;
  return NETWORK_ERROR_PAGE_TEXT.test(String(page?.text || ""));
}

/**
 * Verifies an instance reports `network_open === true` ("外网已放行") before
 * running web automation; if closed, runs `network.check` and waits until open.
 */
export async function ensureInstanceInternetOpen(cage: any, log: any, inst: any, reason = "") {
  const readStatus = () => callMcp(cage, "cage_call", { instance: inst.id, operation: "status" }, 30);
  let status = await readStatus();
  if (status?.network_open === true) {
    return { open: true, checked: false, status };
  }
  const reasonPrefix = reason ? `${reason}：` : "";
  const extra = [
    status?.network_paused ? "已暂停" : "",
    status?.network_error || "",
  ].filter(Boolean).join("，");
  log?.warn?.(`${inst.name}：${reasonPrefix}当前外网未放行（network_open=false${extra ? `，${extra}` : ""}），正在执行联网检查以放行外网…`);
  await callMcp(cage, "cage_call", { instance: inst.id, operation: "network.check" }, 60);
  const deadline = Date.now() + 60_000;
  let seenRunning = false;
  let idleNotOpen = 0;
  while (Date.now() < deadline) {
    await cage.sleep(2000);
    status = await readStatus().catch(() => null);
    if (status?.network_open === true) {
      log?.info?.(`${inst.name}：外网已放行`);
      return { open: true, checked: true, status };
    }
    const jobRunning = Boolean(status?.job?.running);
    if (jobRunning) {
      seenRunning = true;
      idleNotOpen = 0;
    } else if (status) {
      idleNotOpen++;
      if (seenRunning || idleNotOpen >= 3) {
        break;
      }
    }
  }
  const errDetail = status?.network_error || status?.safety?.error || "联网检查未通过";
  throw new Error(`${inst.name}：外网未放行（${errDetail}），无法继续访问网页`);
}

export function isBrowserHost(cage: any): boolean {
  return cage?.app?.host_mode === "browser";
}

function extractMailEmail(entry: any): string {
  if (!entry) return "";
  if (typeof entry === "string") return entry.trim();
  return String(entry.email || entry.address || entry.account || entry.username || "").trim();
}

export const DEFAULT_RECOVERY_DOMAIN = "iyanan.uk";
export const DEFAULT_RECOVERY_TEMPLATE = "{username}@iyanan.uk";

/**
 * Formats the Proton recovery email for a given username. Supports literal
 * addresses (`foo@bar.com`), `{username}@domain`, or `@domain` templates.
 */
export function formatRecoveryEmail(username: string, templateOrDomain = DEFAULT_RECOVERY_TEMPLATE): string {
  const local = String(username || "").trim().split("@")[0].trim();
  const raw = String(templateOrDomain || "").trim() || DEFAULT_RECOVERY_TEMPLATE;
  if (raw.startsWith("@")) {
    if (!local) throw new Error("无法生成恢复邮箱：缺少 Proton 用户名");
    return `${local}${raw}`;
  }
  if (raw.includes("{username}")) {
    if (!local) throw new Error("无法生成恢复邮箱：缺少 Proton 用户名");
    return raw.replace(/\{username\}/g, local);
  }
  return raw;
}

export interface RecoveryEmailConfig {
  mailAccount: string;
  template: string;
  forUsername: (username: string) => string;
}

/**
 * Resolves the Proton recovery email template (defaulting to `{username}@iyanan.uk`)
 * and the connected Hub Gmail mailbox (`mail_accounts`) that receives forwarded mail.
 */
export async function resolveRecoveryConfig(cage: any, log: any, inputEmail = ""): Promise<RecoveryEmailConfig> {
  const rawMail = await callMcp(cage, "mail_accounts", {}, 20).catch(() => null);
  const list = Array.isArray(rawMail) ? rawMail : (Array.isArray(rawMail?.accounts) ? rawMail.accounts : []);
  const connected = list
    .filter((m: any) => m?.connected !== false && m?.status !== "disconnected")
    .map((m: any) => extractMailEmail(m))
    .filter(Boolean);
  const fallbackMail = connected[0] || extractMailEmail(list[0]);

  const fromInput = String(inputEmail || "").trim();
  const fromSetting = String((await cage?.settings?.get?.("recovery_email").catch(() => "")) || "").trim();
  const rawTemplate = fromInput || fromSetting || DEFAULT_RECOVERY_TEMPLATE;
  const template = rawTemplate.startsWith("@") ? `{username}${rawTemplate}` : rawTemplate;

  const isLiteral = !template.includes("{username}");
  const matchedMail = isLiteral
    ? connected.find((addr: string) => addr.toLowerCase() === template.toLowerCase()) || ""
    : "";
  const mailAccount = matchedMail || fallbackMail;

  if (!mailAccount) {
    throw new Error("未接入收件邮箱：请先在「邮箱管理」接入用于接收转发验证邮件的 Gmail");
  }

  log?.info?.(`辅助邮箱配置：${template}（通过「邮箱管理」${mailAccount} 接收转发验证邮件）`);
  return {
    mailAccount,
    template,
    forUsername: (username: string) => formatRecoveryEmail(username, template),
  };
}

/**
 * Resolves the recovery email from explicit input, app settings (`recovery_email`),
 * or connected Hub mail accounts (`mail_accounts`), failing clearly when missing.
 */
export async function resolveRecoveryEmail(cage: any, log: any, inputEmail = "", username = ""): Promise<string> {
  const cfg = await resolveRecoveryConfig(cage, log, inputEmail);
  return username ? cfg.forUsername(username) : cfg.mailAccount;
}

/**
 * Searches the connected Gmail mailbox for Proton's verification email
 * (including forwarded `<username>@iyanan.uk` mail) and extracts its verify link.
 */
export async function findProtonRecoveryVerifyLink(
  cage: any,
  mailAccount: string,
  targetRecoveryEmail: string,
  username: string,
  startedAt: number,
  onWarn?: (msg: string) => void,
): Promise<{ link: string; mail: any } | null> {
  let found: any = null;
  try {
    found = await callMcp(cage, "mail_search", {
      account: mailAccount,
      query: "in:anywhere (from:(proton.me OR protonmail.com) OR proton) newer_than:1h",
      limit: 10,
    }, 30);
  } catch (e: any) {
    onWarn?.(`mail_search：${e?.message || e}`);
    return null;
  }
  const wantEmail = String(targetRecoveryEmail || "").trim().toLowerCase();
  const wantUser = String(username || "").trim().toLowerCase();
  let genericHit: { link: string; mail: any } | null = null;
  for (const m of found?.messages || []) {
    if (Date.parse(m.date) < startedAt - 60_000 || /new message\(s\)/i.test(m.subject || "")) continue;
    const detail = await callMcp(cage, "mail_read", { account: mailAccount, id: m.id }, 30).catch(() => null);
    const body = `${detail?.body || ""}\n${m.snippet || ""}`;
    const meta = `${detail?.to || ""}\n${m?.to || ""}\n${detail?.from || ""}\n${m?.from || ""}\n${m?.subject || ""}`;
    const haystack = `${meta}\n${body}`.toLowerCase();
    const matchesTarget = (wantEmail && haystack.includes(wantEmail)) || (wantUser && haystack.includes(wantUser));
    if (!matchesTarget && !/verif|验证/i.test(haystack)) continue;
    const links = (body.match(/https:\/\/[^\s"'<>\)\]]+/g) || []).map((u: string) => u.replace(/[.,;]+$/, ""));
    const link = links.find((u: string) => /proton\.me|protonmail\.com/.test(hostOf(u)) && /verif|token|confirm/i.test(u)) || "";
    if (!link) continue;
    if (matchesTarget) return { link, mail: m };
    if (!genericHit) genericHit = { link, mail: m };
  }
  return genericHit;
}

/**
 * Extracts a 6-digit Proton verification code from mail subject/body text.
 * Prefers digits that follow a "code" keyword; falls back to the first 6-digit run.
 */
export function extractVerificationCode(text: string): string {
  const t = String(text || "");
  const near = /(?:code|コード|验证码|驗證碼|認証|验证|verification)[^\d]{0,60}(\d{6})(?!\d)/i.exec(t);
  if (near) return near[1];
  const any = /(?<!\d)(\d{6})(?!\d)/.exec(t);
  return any ? any[1] : "";
}

/**
 * Searches the connected Gmail mailbox for Proton's human-verification code that
 * was sent to `targetEmail` (e.g. forwarded `<username>@iyanan.uk`).
 */
export async function findProtonVerificationCode(
  cage: any,
  mailAccount: string,
  targetEmail: string,
  username: string,
  sentAt: number,
  skip: Set<string> = new Set(),
): Promise<{ code: string; mail: any } | null> {
  const found = await callMcp(cage, "mail_search", {
    account: mailAccount,
    query: "in:anywhere (from:(proton.me OR protonmail.com) OR proton) newer_than:1h",
    limit: 10,
  }, 30).catch(() => null);
  const wantEmail = String(targetEmail || "").trim().toLowerCase();
  const wantUser = String(username || "").trim().toLowerCase();
  for (const m of found?.messages || []) {
    if (skip.has(m.id)) continue;
    if (Date.parse(m.date) < sentAt - 60_000) continue;
    if (/recovery email|恢复邮箱|復旧用メール|new message\(s\)/i.test(m.subject || "")) continue;
    const detail = await callMcp(cage, "mail_read", { account: mailAccount, id: m.id }, 30).catch(() => null);
    const body = `${detail?.body || ""}\n${m.snippet || ""}`;
    const all = `${detail?.to || ""}\n${m?.to || ""}\n${m?.subject || ""}\n${body}`;
    const lower = all.toLowerCase();
    const forUs = (wantEmail && lower.includes(wantEmail)) || (wantUser && lower.includes(wantUser));
    const looksLikeCode = /verification code|認証コード|验证码|驗證碼|確認コード|code/i.test(all);
    if (!forUs && !looksLikeCode) continue;
    const code = extractVerificationCode(`${m?.subject || ""}\n${body}`);
    if (code) return { code, mail: m };
  }
  return null;
}

const HV_SEND_CODE = /コード.{0,6}(取得|送信)|認証コードを(取得|送信)|Get verification code|Send (verification )?code|Get code|获取验证码|发送验证码|發送驗證碼|取得驗證碼/i;
const HV_VERIFY = /^\s*(検証|認証|確認|検証する|認証する|Verify|Submit|验证|驗證|确认|確定|次へ|Next)\s*$/i;
const HV_CODE_PROMPT = /認証コード|確認コード|verification code|enter (the )?code|验证码|驗證碼|コードを入力/i;

/**
 * Creates a stateful helper that completes Proton's email-based human verification
 * ("Email" method of the Human Verification modal) using the account's own
 * recovery address (e.g. `<username>@iyanan.uk`), reading the code from the
 * connected Gmail mailbox. It only acts when the email form is visible; it never
 * touches the CAPTCHA puzzle itself.
 */
export function createProtonEmailVerifier(opts: {
  cage: any;
  log: any;
  inst: any;
  tab: string;
  email: string;
  mailAccount: string;
  username: string;
  label?: string;
}) {
  const { cage, log, inst, tab, email, mailAccount, username } = opts;
  const label = opts.label || inst?.name || "";
  const T = { instance: inst.id, tab };
  let sentAt = 0;
  let sendAttempts = 0;
  let lastSendClick = 0;
  const triedMail = new Set<string>();
  const typeInto = async (el: any, text: string) => {
    if (el) {
      await callMcp(cage, "browser_click", { ...T, x: el.x, y: el.y }).catch(() => null);
      await cage.sleep(200);
    }
    await callMcp(cage, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] }).catch(() => null);
    await callMcp(cage, "browser_type", { ...T, text }).catch(() => null);
  };
  return async function step(p: any): Promise<boolean> {
    if (!p || !email || !mailAccount) return false;
    const els: any[] = p.elements || [];
    const text = String(p.text || "");
    const emailInput = els.find((e: any) =>
      e.tag === "input"
      && !e.secret
      && (e.type === "email" || (/电子邮件|电子邮箱|邮箱地址|email address|メールアドレス/i.test(e.label || "") && e.type !== "password")),
    );
    const codeInput = els.find((e: any) => e.tag === "input" && !e.secret && e.type !== "email" && e.type !== "password"
      && (HV_CODE_PROMPT.test(e.label || "") || /code|コード|验证码|驗證碼/i.test(e.label || "")));
    const btnBy = (re: RegExp) => els.find((e: any) => (e.tag === "button" || e.type === "submit") && re.test(e.label || "") && e.x > 0 && e.y > 0);

    // The person may have requested the code themselves; look back a little.
    if (!sentAt && codeInput) sentAt = Date.now() - 120_000;
    // Step 2: the code field is shown (or a code was requested) -> read Gmail and submit.
    if (sentAt && (codeInput || HV_CODE_PROMPT.test(text))) {
      const hit = await findProtonVerificationCode(cage, mailAccount, email, username, sentAt, triedMail);
      if (!hit) {
        if (Date.now() - sentAt > 3 * 60_000 && sendAttempts < 3) {
          const resend = els.find((e: any) => /再送|resend|重新发送|重新發送|受け取っていない|Didn.t receive/i.test(e.label || "") && e.x > 0 && e.y > 0);
          if (resend) {
            await callMcp(cage, "browser_click", { ...T, x: resend.x, y: resend.y }).catch(() => null);
            sentAt = Date.now();
            sendAttempts++;
            log?.info?.(`${label} 未收到 Proton 人机验证邮件，已点击重新发送（第 ${sendAttempts} 次）`);
            return true;
          }
        }
        return false;
      }
      triedMail.add(hit.mail?.id);
      await typeInto(codeInput, hit.code);
      await cage.sleep(400);
      const verify = btnBy(HV_VERIFY);
      if (verify) await callMcp(cage, "browser_click", { ...T, x: verify.x, y: verify.y }).catch(() => null);
      else await callMcp(cage, "browser_key", { ...T, key: "Enter" }).catch(() => null);
      log?.info?.(`${label} 已从 ${mailAccount} 读取 Proton 人机验证码并提交（发往 ${email}）`);
      return true;
    }

    // Step 1: the email form is shown -> fill the recovery address and request a code.
    if (emailInput && Date.now() - lastSendClick > 20_000 && sendAttempts < 3) {
      if (String(emailInput.value || "").trim().toLowerCase() !== email.toLowerCase()) {
        await typeInto(emailInput, email);
        await cage.sleep(400);
      }
      const fresh = (await callMcp(cage, "browser_snapshot", T).catch(() => null)) || p;
      const send = (fresh.elements || []).find((e: any) => (e.tag === "button" || e.type === "submit") && HV_SEND_CODE.test(e.label || "") && e.x > 0 && e.y > 0)
        || (fresh.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > emailInput.y && e.label && !/閉じる|Close|关闭|戻る|Back/i.test(e.label) && e.x > 0)
          .sort((a: any, b: any) => a.y - b.y)[0];
      if (send) await callMcp(cage, "browser_click", { ...T, x: send.x, y: send.y }).catch(() => null);
      else await callMcp(cage, "browser_key", { ...T, key: "Enter" }).catch(() => null);
      sentAt = Date.now();
      lastSendClick = sentAt;
      sendAttempts++;
      log?.info?.(`${label} Proton 人机验证选择了邮箱方式：已填写 ${email} 并请求验证码（由 ${mailAccount} 查收）`);
      return true;
    }
    return false;
  };
}

export interface BrowserHumanWaitOptions {
  cage: any;
  log: any;
  inst: any;
  tab: string;
  site: string;
  message: string;
  shown: (p: any) => boolean;
  checkFailed?: RegExp;
  checkRetry?: RegExp;
  humanWaitMs?: number;
  /** Optional per-poll helper, e.g. Proton email verification with the recovery address. */
  assist?: (p: any) => Promise<boolean>;
}

/**
 * Prompts the user in browser mode while concurrently polling `browser_snapshot`,
 * automatically dismissing the pending question if verification finishes in an existing tab.
 */
export async function waitForBrowserHumanVerification(opts: BrowserHumanWaitOptions): Promise<void> {
  const {
    cage,
    log,
    inst,
    tab,
    site,
    message,
    shown,
    checkFailed,
    checkRetry,
    humanWaitMs = 25 * 60 * 1000,
    assist,
  } = opts;

  cage.status(`检测到 ${site} 人机验证，请在新标签页打开“${inst.name}”实例工作台`);
  await actMcp(cage, log, "browser_activate", { instance: inst.id, tab, show: true }).catch(() => null);

  let askSettled = false;
  let canceled = false;
  let userConfirmedDone = false;
  let needFollowUpAsk = false;
  let dismissing = false;
  let askError: Error | null = null;
  let askPromise: Promise<void> = Promise.resolve();

  const openAsk = (isFollowUp: boolean) => {
    askSettled = false;
    const openLabel = isFollowUp ? "重新在新标签页打开" : "在新标签页打开";
    const cancelLabel = isFollowUp ? "取消/跳过此台" : "取消";
    askPromise = cage
      .ask({
        title: isFollowUp ? "等待完成人机验证" : "需要人工操作",
        message: isFollowUp
          ? `${inst.name} 的 ${site} 人机验证正在等待中。完成后弹窗会自动关闭；若页面已通过可点「我已完成」，或点「取消/跳过此台」释放其他等待中的实例。`
          : message,
        options: [
          { value: "opened", label: openLabel },
          { value: "done", label: "我已完成" },
          { value: "canceled", label: cancelLabel },
        ],
        action: {
          kind: "open_instance_workbench",
          instance_id: inst.id,
          browser_view: true,
          open_label: openLabel,
          cancel_label: cancelLabel,
        },
      })
      .then((ans: any) => {
        askSettled = true;
        if (dismissing) return;
        if (ans === "canceled" || ans === "cancel") {
          canceled = true;
        } else if (ans === "done") {
          userConfirmedDone = true;
        } else if (ans === "opened") {
          needFollowUpAsk = true;
          cage.status(`等待人机验证：请在新标签页打开的“${inst.name}”实例中完成 ${site} 的人机验证`);
        }
      })
      .catch((err: any) => {
        askSettled = true;
        if (dismissing) return;
        const msg = String(err?.message || err || "");
        if (!/等待回答超时/.test(msg)) {
          askError = err instanceof Error ? err : new Error(msg);
        }
      });
  };

  openAsk(false);

  const dismissIfPending = async () => {
    if (!askSettled) {
      dismissing = true;
      await cage.dismissAsk?.().catch(() => null);
    }
    await askPromise.catch(() => null);
  };

  const deadline = Date.now() + humanWaitMs;
  for (;;) {
    // Wait full poll interval once the previous prompt settled so we don't busy-spin on a resolved Promise.
    await (askSettled ? cage.sleep(3000) : Promise.race([cage.sleep(3000), askPromise]));
    if (canceled) {
      cage.status("");
      throw new Error(`已取消“${inst.name}”的 ${site} 人机验证`);
    }
    if (userConfirmedDone) {
      cage.status("");
      await actMcp(cage, log, "browser_activate", { instance: inst.id, tab }).catch(() => null);
      return;
    }
    if (askError) {
      cage.status("");
      throw askError;
    }
    const p = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    if (p && checkFailed && checkFailed.test(p.text || "")) {
      const retry = checkRetry
        ? (p.elements || []).find((e: any) => checkRetry.test(e.label || "") && e.x > 0 && e.y > 0)
        : null;
      if (retry) {
        log?.info?.(`${site} 的人机验证会话过期，点击"${retry.label}"重试，继续等待`);
        await callMcp(cage, "browser_click", { instance: inst.id, tab, x: retry.x, y: retry.y }).catch(() => null);
      }
    } else if (p && (p.text || "").trim() && !shown(p)) {
      await dismissIfPending();
      cage.status("");
      await actMcp(cage, log, "browser_activate", { instance: inst.id, tab }).catch(() => null);
      return;
    } else if (p && assist) {
      await assist(p).catch((e: any) => log?.warn?.(`${site} 邮箱验证辅助出错：${e?.message || e}`));
    }
    if (Date.now() > deadline) {
      await dismissIfPending();
      cage.status("");
      throw new Error(`${site} 人机验证超时`);
    }
    if (needFollowUpAsk && askSettled) {
      needFollowUpAsk = false;
      openAsk(true);
    }
  }
}
