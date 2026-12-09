import { app } from "cage:app";
import { type AiAssistConfig, AiPermissionManager, aiRecoverStep } from "./ai-assist.ts";
import { buildTaskContext, createAccountAppTools, createEscalateToUserHandler, createToolAuthorizer } from "./ai-app-tools.ts";
import { createStoreQueue } from "./batch.ts";
import {
  cleanInstanceEnvironment,
  createSerialLock,
  ensureInstanceInternetOpen,
  waitForBrowserHumanVerification,
} from "./browser-env.ts";
import { RecordAndSkipSignal, UserChoiceSignal } from "./claude-login.ts";
import { exportSiteSession, saveAccountSession } from "./session-store.ts";
import { derive, testKeys } from "./tester.ts";

// 导入账号 adds an account that already exists: a Proton mailbox, and either
// a Claude Session Key the person already has, or a login this script
// performs in an instance's browser.
//
//   1. the record is created or updated in the app's store;
//   2. with a Session Key it only asks the tester what the account looks
//      like, and writes that back;
//   3. without one it needs an instance: the IP the person gave is looked up
//      among the proxies' last measured exit addresses, and the instance
//      bound to that proxy is used; when there is no such proxy, or no
//      instance on it, the person picks an instance in a dialog;
//   4. the instance is started, Proton is signed in with the mailbox and
//      password, claude.ai is signed in with the mailbox (its mail is read in
//      Proton), and the Session Key is read from the browser's cookies;
//   5. the tester is asked again, now with the key, and everything is saved.
// The instance keeps running afterwards.

const PROTON_LOGIN_URL = "https://account.proton.me/login";
// With accounts saved in this instance's browser, Proton answers the login
// address with its account switcher instead of a login form.
const PROTON_SWITCH_URL = "https://account.proton.me/switch";
// The bare inbox address lands on the signed-in account's own user index.
const MAIL_INBOX_URL = "https://mail.proton.me/inbox";
const LOGGED_IN = /^https:\/\/(mail|account)\.proton\.me\/u\/\d+(\/|$)/;
// Proton's anti-abuse check.
const VERIFICATION = /Human Verification|人机验证|CAPTCHA/i;
const HUMAN_WAIT_MS = 25 * 60 * 1000;
const CLAUDE_URL = "https://claude.ai/login";
const CLAUDE_HOST = /(^|\.)claude\.ai$/;
// Any human check on the Claude side: Cloudflare, or a CAPTCHA on its pages.
// Arkose's session expires after a couple of minutes. Its failure page is
// still a human check in progress, not a cleared one: retry it and keep
// waiting instead of reading it as "the check is gone".
const CHECK_FAILED = /ブラウザを確認できませんでした|could not verify|couldn't verify|cannot verify|can't verify|verification failed|no se pudo verificar|no s'ha pogut verificar/i;
const CHECK_RETRY = /もう一度試す|try again|再试一次|重试|reintentar|torna-ho a provar|réessayer/i;
const CLAUDE_CHECK = (p: any) =>
  CHECK_FAILED.test(p.text || "") ||
  /Just a moment|しばらくお待ちください|请稍候|請稍候/i.test(p.title || "") ||
  /セキュリティ検証|Performing security verification|Verify you are human|人間であることを確認|正在进行安全验证|确认您是真人|Cloudflare|CAPTCHA|hCaptcha|reCAPTCHA|人机验证/i.test(p.text || "") ||
  // The magic-link page can hold its human check in a cross-origin iframe
  // (Arkose tiles, hCaptcha, …); the main frame then only shows a spinner.
  (p.frames || []).some((s: string) => /arkoselabs|funcaptcha|hcaptcha|recaptcha|challenges\.cloudflare\.com|turnstile/i.test(s));
const CLAUDE_MAIL_WAIT_MS = 60 * 1000;

// The app runtime has no URL class; take the host from the address itself.
const hostOf = (url: string) => {
  const m = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/@?#]*@)?(\[[^\]]+\]|[^/:?#]+)/i.exec(url || "");
  return m ? m[1].toLowerCase() : "";
};
// A sign-in link carries its token in the query and the fragment; logs show
// only where it points.
const hideToken = (u: string) => {
  const m = /^([^?#]*)(\?[^#]*)?(#.*)?$/.exec(u || "");
  return m ? m[1] + (m[2] ? "?…" : "") + (m[3] ? "#…" : "") : "";
};
// Logs show only the first and last character of a secret.
const mask = (s: string) => (s.length > 2 ? s[0] + "*".repeat(s.length - 2) + s[s.length - 1] : "**");

// call runs one MCP tool and returns its JSON, or throws its message.
const call = async (cage: any, tool: string, args: any, timeoutSeconds = 90) => {
  const r = await cage.mcp.call(tool, args, { timeout_seconds: timeoutSeconds });
  if (r.is_error) throw new Error(`${tool}：${r.text}`);
  try { return JSON.parse(r.text); } catch { return r.text; }
};

// act runs a browser input (click, key, type). The browser sometimes refuses
// or times out on input when the tab is throttled or switching; reactivating
// the tab before retrying wakes the compositor cleanly.
const act = async (cage: any, log: any, tool: string, args: any) => {
  for (let attempt = 1; ; attempt++) {
    try {
      return await call(cage, tool, args);
    } catch (e: any) {
      if (attempt >= 4) throw e;
      log.warn(`${tool} 第 ${attempt} 次没有成功，重试`);
      if (args?.instance && args?.tab && tool !== "browser_activate") {
        await call(cage, "browser_activate", { instance: args.instance, tab: args.tab, show: true }).catch(() => null);
      }
      await cage.sleep(700 * attempt);
    }
  }
};

const isBrowserHost = (cage: any) => cage?.app?.host_mode === "browser";

// awaitHuman hands a human check to the person: the instance window is
// opened, put on top in the middle of the screen and shown on the tab that
// holds the check, and the script waits until the check is gone. It never
// touches the check itself.
const awaitHuman = async (cage: any, log: any, inst: any, tab: string, site: string, shown: (p: any) => boolean) => {
  if (isBrowserHost(cage)) {
    await waitForBrowserHumanVerification({
      cage,
      log,
      inst,
      tab,
      site,
      message: `${inst.name} 需要完成 ${site} 的人机验证。当前在浏览器环境运行，请在新标签页打开实例工作台完成操作。`,
      shown,
      checkFailed: CHECK_FAILED,
      checkRetry: CHECK_RETRY,
      humanWaitMs: HUMAN_WAIT_MS,
    });
    return;
  }
  cage.status(`等待人机验证：请在已置顶居中的“${inst.name}”窗口里完成 ${site} 的人机验证`);
  const W = { instance: inst.id };
  const state = await call(cage, "instance_window_state", W).catch(() => null);
  if (!state?.open) await call(cage, "instance_open", W).catch(() => null);
  await cage.sleep(3000);
  await call(cage, "instance_arrange", { ...W, center: true, topmost: true }).catch(() => null);
  await act(cage, log, "browser_activate", { instance: inst.id, tab, show: true });
  const deadline = Date.now() + HUMAN_WAIT_MS;
  for (;;) {
    await cage.sleep(4000);
    const p = await call(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    if (p && CHECK_FAILED.test(p.text || "")) {
      // Expired session: press the page's own retry so a fresh challenge
      // takes over while the person is on their way; never treat it as done.
      const retry = (p.elements || []).find((e: any) => CHECK_RETRY.test(e.label || ""));
      if (retry) {
        log.info(`${site} 的人机验证会话过期，点击"${retry.label}"重试，继续等待`);
        await act(cage, log, "browser_click", { instance: inst.id, tab, x: retry.x, y: retry.y }).catch(() => null);
      }
    } else if (p && (p.text || "").trim() && !shown(p)) break;
    if (Date.now() > deadline) {
      cage.status("");
      throw new Error(`${site} 的人机验证在 ${HUMAN_WAIT_MS / 60000} 分钟内没有完成`);
    }
  }
  cage.status("");
  await act(cage, log, "browser_activate", { instance: inst.id, tab });
};

// exitText says where an instance's traffic leaves: the address its proxy
// was last measured at, or why there is none. A proxy's name says nothing
// about where it leaves, so the address and the place are what matters.
const exitText = (exit: any) => {
  if (!exit) return "没有绑定代理";
  const v = exit.verification;
  const place = v ? [v.country, v.region, v.city].filter(Boolean).join(" ") : "";
  switch (exit.state) {
    case "fresh":
      return `出口 ${v.ip}${place ? ` · ${place}` : ""}`;
    case "stale":
      return "出口配置已变，尚未重新检测";
    case "failed":
      return `出口检测失败${v ? `（上次 ${v.ip}${place ? ` ${place}` : ""}）` : ""}`;
    case "unusable":
      return "代理当前不可用";
    default:
      return "出口尚未检测";
  }
};

// askInstance lets the person choose one of the instances. Every row shows
// the instance, where its traffic leaves and whether it runs now, so the
// choice needs no hovering and can be filtered.
const askInstance = async (cage: any, list: any[], message: string, exits: Map<string, any>) => {
  const answer = await cage.ask({
    title: "选择实例",
    message,
    options: list.map((i: any) => ({
      value: i.id,
      label: i.name,
      description: [exitText(i.proxy ? exits.get(i.proxy) : null), i.state === "running" ? "运行中" : "未运行"].filter(Boolean).join(" · "),
    })),
  });
  const found = list.find((i: any) => i.id === answer);
  if (!found) cage.abort("选择的实例不存在");
  return found;
};

// measuredExits returns every exit with a trustworthy measurement, measuring
// the ones whose cache entry cannot be trusted. The cache keeps a
// measurement until the exit changes, so this costs nothing on later runs.
const measuredExits = async (cage: any, log: any) => {
  const exits: any[] = (await call(cage, "proxy_exits", {})) || [];
  const stale = exits.filter((e: any) => e.state !== "unusable" && e.state !== "fresh");
  if (!stale.length) return exits;
  cage.status(`正在检测 ${stale.length} 个代理的出口…`);
  log.info(`检测 ${stale.length} 个代理的出口…`);
  const measured = await cage.parallel(stale, 4, async (e: any) => {
    const v = await call(cage, "proxy_verify", { proxy: e.id });
    return { id: e.id, ip: v.ip, country: v.country, region: v.region, city: v.city };
  });
  cage.status("");
  const byId = new Map<string, any>(measured.filter((r: any) => r.ok).map((r: any) => [r.value.id, r.value]));
  return exits.map((e: any) => {
    const v = byId.get(e.id);
    return v ? { ...e, state: "fresh", verification: { ip: v.ip, country: v.country, region: v.region, city: v.city } } : e;
  });
};

// pickInstance finds the instance to log in from: explicit instance_id if
// provided, the one bound to wantedIP, or the one the user chooses.
const pickInstance = async (cage: any, log: any, wantedIP: string, wantedInstanceId = "") => {
  const all = await call(cage, "instance_list", {});
  const list = (all || []).map((i: any) => ({
    id: i.id, name: i.name, proxy: i.proxy, proxy_name: i.proxy_name,
    state: i.state?.service && i.state?.vm ? "running" : "stopped",
  }));
  if (!list.length) cage.abort("还没有实例，请先创建一台");
  if (wantedInstanceId) {
    const picked = list.find((i: any) => i.id === wantedInstanceId || i.name === wantedInstanceId);
    if (picked) {
      log.info(`按指定实例选择“${picked.name}”`);
      return picked;
    }
    log.warn(`未找到指定的实例“${wantedInstanceId}”，改为自动/手动选择`);
  }
  const exits = await measuredExits(cage, log);
  const byProxy = new Map<string, any>(exits.map((e: any) => [e.id, e]));
  if (!wantedIP) return askInstance(cage, list, "请选择要登录的实例", byProxy);

  const match = exits.filter((e: any) => e.state === "fresh" && e.verification?.ip === wantedIP);
  const bound = list.filter((i: any) => match.some((m: any) => m.id === i.proxy));
  if (bound.length === 1) {
    log.info(`出口 IP ${wantedIP} 属于代理 ${bound[0].proxy_name || bound[0].proxy}，使用实例“${bound[0].name}”`);
    return bound[0];
  }
  if (bound.length > 1) return askInstance(cage, bound, `有 ${bound.length} 台实例使用出口 IP ${wantedIP} 的代理，请选择一台`, byProxy);
  log.warn(`没有找到出口 IP 为 ${wantedIP} 的代理，或它没有绑定实例`);
  return askInstance(cage, list, `没有找到出口 IP 为 ${wantedIP} 的代理，请选择要登录的实例`, byProxy);
};

// exitOf is the instance's exit address and place: the cached measurement of
// its proxy when there is a fresh one, a measurement otherwise.
const exitOf = async (cage: any, log: any, inst: any) => {
  if (!inst.proxy) return null;
  const exits: any[] = (await call(cage, "proxy_exits", {})) || [];
  const cached = exits.find((e: any) => e.id === inst.proxy && e.state === "fresh");
  if (cached) return cached.verification;
  log.info(`代理 ${inst.proxy_name || inst.proxy} 没有可用的缓存，检测出口…`);
  return call(cage, "proxy_verify", { proxy: inst.proxy });
};

// The instance's browser never keeps more tabs than this.
const MAX_TABS = 4;

const webTabs = async (cage: any, inst: any) => {
  const state = await call(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
  // Authorization and incognito tabs carry their own session and refuse cookie
  // management, so they are never tabs this script can sign in or read from.
  return ((state?.tabs || []) as any[]).filter((t: any) => (!t.kind || t.kind === "web") && !t.login && !t.incognito);
};

// limitTabs closes tabs beyond the cap, oldest first, and keeps the ones in use.
const limitTabs = async (cage: any, log: any, inst: any, keep: string[] = []) => {
  const tabs = await webTabs(cage, inst);
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  let closed = 0;
  while (tabs.length - closed > MAX_TABS && closed < spare.length) {
    await call(cage, "browser_close", { instance: inst.id, tab: spare[closed].id }).catch(() => null);
    closed++;
  }
  if (closed) log.info(`关闭了 ${closed} 个多余标签页（最多保留 ${MAX_TABS} 个）`);
};

// takeTab gives a tab for this site: one that already shows it, else a blank
// one, else a new one while there is room, else the oldest tab nobody uses.
const takeTab = async (cage: any, log: any, inst: any, url: string, host: RegExp, keep: string[] = []) => {
  const tabs = await webTabs(cage, inst);
  const onSite = tabs.find((t: any) => host.test(hostOf(t.url || "")));
  if (onSite) {
    await call(cage, "browser_navigate", { instance: inst.id, tab: onSite.id, url });
    return onSite.id as string;
  }
  const blank = tabs.find((t: any) => /^(about:blank|chrome:\/\/newtab)/.test(t.url || "") && !keep.includes(t.id));
  if (blank) {
    await call(cage, "browser_navigate", { instance: inst.id, tab: blank.id, url });
    return blank.id as string;
  }
  const room = MAX_TABS - keep.length;
  const spare = tabs.filter((t: any) => !keep.includes(t.id));
  if (spare.length < room) {
    // Opening straight onto a sign-in address makes the controller create an
    // authorization tab in a private context, which refuses cookie management.
    // Open a blank ordinary tab first, then navigate it like any other page.
    const id = (await call(cage, "browser_open", { instance: inst.id, url: "about:blank" })).id as string;
    await call(cage, "browser_navigate", { instance: inst.id, tab: id, url });
    return id;
  }
  const victim = spare[0];
  if (!victim) throw new Error("没有可用的标签页");
  log.info(`标签页已满 ${MAX_TABS} 个，复用最旧的一个`);
  await call(cage, "browser_navigate", { instance: inst.id, tab: victim.id, url });
  return victim.id as string;
};

// A browser crash closes its background tabs, so the ids a long run holds can
// point at nothing ("Tab no longer exists"). TAB_GONE recognises that answer.
const TAB_GONE = /标签页已关闭|Tab no longer exists/i;
// reviveTab points T at a live tab on the same site, opening one if none
// survived, so the run continues instead of dying on a dead tab id.
const reviveTab = async (cage: any, log: any, inst: any, T: any, host: RegExp, url: string) => {
  const tabs = await webTabs(cage, inst);
  const live = tabs.find((t: any) => host.test(hostOf(t.url || "")));
  if (live) {
    T.tab = live.id;
    log.info(`浏览器丢失了标签页，改用现存的标签页`);
    return;
  }
  T.tab = await takeTab(cage, log, inst, url, host);
  log.info(`浏览器丢失了标签页，重新打开 ${hideToken(url)}`);
};
// actTab runs a browser input on T; if the browser lost that tab it revives T
// and retries once, rather than failing the whole run.
const actTab = async (cage: any, log: any, inst: any, T: any, host: RegExp, url: string, tool: string, args: any) => {
  try {
    return await act(cage, log, tool, { ...T, ...args });
  } catch (e: any) {
    if (!TAB_GONE.test(String(e?.message || e))) throw e;
    await reviveTab(cage, log, inst, T, host, url);
    return await act(cage, log, tool, { ...T, ...args });
  }
};

// resetBrowser wipes and verifies browser state via shared cleaner.
const resetBrowser = async (cage: any, log: any, inst: any, _tab: string) =>
  cleanInstanceEnvironment(cage, log, inst);

// describePage says what a page shows, for the log when a wait gives up.
const describePage = (p: any) => {
  if (!p) return "没有读到页面";
  const text = (p.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
  const controls = (p.elements || []).slice(0, 25)
    .map((e: any) => `${e.tag}${e.type ? `[${e.type}]` : ""}${e.secret ? "(secret)" : ""}@${Math.round(e.x)},${Math.round(e.y)}:${e.label || "（无标签）"}`).join("、");
  return `${p.title || "（无标题）"}（${p.url || "（无地址）"}）：${text}；控件：${controls}`;
};

// Claude's sign-in mail subject carries its send time ("… | 2026-12-07 00:02:10"),
// so mails can be ordered by that stamp without reading the locale-dependent
// row clock. The first stamp in a newest-first result list is the top row's.
const mailStamp = (text: string) => {
  const all = (text || "").match(/\|\s*\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/g) || [];
  // Newest stamp in view is the top result row; taking the max ignores whether
  // the reading pane or the list comes first in the page text.
  return all.map((s: string) => s.replace(/^\|\s*/, "")).sort().pop() || "";
};

let activeAiCfg: AiAssistConfig = { enabled: true };
let activeAiUserPrompt: string | undefined;
let activeImportAiCtx: {
  username?: string;
  account?: any;
  pipelineSteps?: string[];
  appTools?: any[];
  permissionManager?: AiPermissionManager;
  onEscalateToUser?: (info: any) => Promise<string>;
} = {};

const IMPORT_PIPELINE_STEPS = ["proton_login", "claude_login", "extract_session_key", "test_keys"];

// settle waits for a page to be ready, handing any human check to the person.
const settle = async (cage: any, log: any, inst: any, T: any, what: string, ready: (p: any) => boolean,
  tries = 40, check: (p: any) => boolean = CLAUDE_CHECK, site = "claude.ai", aiCfg: AiAssistConfig = activeAiCfg) => {
  for (let round = 0; round < 3; round++) {
    let last: any = null;
    for (let i = 0; i < tries; i++) {
      if (i) await cage.sleep(1000);
      const p = await call(cage, "browser_snapshot", T).catch(() => null);
      if (!p || !(p.text || "").trim()) continue;
      last = p;
      if (check(p)) {
        // A check often clears itself in a few seconds; hand it over only if it stays.
        await cage.sleep(6000);
        const again = await call(cage, "browser_snapshot", T).catch(() => null);
        if (again && check(again)) {
          log.info(`${inst.name}：${site} 要求人机验证（${again.title}）`);
          await awaitHuman(cage, log, inst, T.tab, site, check);
        }
        continue;
      }
      if (ready(p)) return p;
    }
    if (aiCfg.enabled) {
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: T.tab,
        goal: what,
        expected: `达到“${what}”页面条件`,
        errorText: `等不到${what}；当前页面：${describePage(last)}`,
        checkReady: ready,
        cfg: aiCfg,
        userPrompt: activeAiUserPrompt,
        permissionManager: activeImportAiCtx.permissionManager,
        appTools: activeImportAiCtx.appTools,
        taskContext: buildTaskContext({
          action: "import-account",
          stepName: what,
          pipelineSteps: IMPORT_PIPELINE_STEPS,
          currentStep: what,
          account: activeImportAiCtx.account || {},
          username: activeImportAiCtx.username || "",
          tabs: { active: T.tab },
        }),
        onEscalateToUser: activeImportAiCtx.onEscalateToUser,
      });
      if (rec.outcome === "retry_step") continue;
      if (rec.outcome === "need_human") {
        await awaitHuman(cage, log, inst, T.tab, site, p => !ready(p));
        return (await call(cage, "browser_snapshot", T).catch(() => rec.snapshot)) || rec.snapshot;
      }
      if (rec.outcome === "user_choice") {
        throw new UserChoiceSignal(rec.choice, rec.reason);
      }
      if (rec.outcome === "record_and_skip") {
        throw new RecordAndSkipSignal(rec);
      }
      return rec.snapshot;
    }
    break;
  }
  throw new Error(`等不到${what}`);
};
const protonCheck = (p: any) => VERIFICATION.test(p.text || "");

export default app(async ({ inputs, cage, log }: any) => {
  activeAiCfg = {
    enabled: inputs?.ai_assist !== undefined ? Boolean(inputs.ai_assist) : true,
    provider: String(inputs?.ai_provider || "").trim() || undefined,
    maxSteps: 5,
  };
  activeAiUserPrompt = String(inputs?.ai_user_prompt || "").trim() || undefined;
  const importHumanLock = createSerialLock();
  const importStoreLock = createStoreQueue();
  const importPermMgr = new AiPermissionManager({
    cage,
    log,
    onPrompt: createToolAuthorizer({ cage, humanLock: importHumanLock, label: "导入账号" }),
  });
  activeImportAiCtx = {
    pipelineSteps: IMPORT_PIPELINE_STEPS,
    permissionManager: importPermMgr,
    onEscalateToUser: createEscalateToUserHandler({ cage, humanLock: importHumanLock, label: "导入账号" }),
  };
  if (activeAiCfg.enabled) {
    const providers: any[] = await cage.ai.providers().catch(() => []);
    const ready = providers.find((p: any) => p?.has_key && (!activeAiCfg.provider || p.id === activeAiCfg.provider));
    if (ready) {
      log.info(`AI 协助已就绪（${ready.name || ready.id}${ready.model ? ` · ${ready.model}` : ""}）`);
    } else {
      log.warn("AI 协助已开启，但当前未配置可用的 AI 服务（异常时无法自动诊断恢复）");
    }
  }
  const parseBatchLines = (raw: string) => {
    const out: { email: string; password: string; ip: string; sessionKey: string }[] = [];
    for (const line of String(raw || "").split(/\r?\n/)) {
      const s = line.trim();
      if (!s || s.startsWith("#")) continue;
      const parts = s.includes("----")
        ? s.split("----")
        : s.includes("\t")
          ? s.split("\t")
          : s.split(/[,;|]/);
      const email = String(parts[0] || "").trim().toLowerCase();
      if (!email || !email.includes("@")) continue;
      out.push({
        email,
        password: String(parts[1] || "").trim(),
        ip: String(parts[2] || "").trim(),
        sessionKey: String(parts[3] || "").trim(),
      });
    }
    return out;
  };

  const batchText = String(inputs.batch_text || "").trim();
  const accounts: any[] = (await cage.store.get("accounts")) || [];

  if (batchText) {
    const items = parseBatchLines(batchText);
    if (!items.length) cage.abort("批量导入内容中没有解析到有效邮箱行（格式：email----password----ip）");
    const touched: any[] = [];
    let pendingLogin = 0;
    for (const item of items) {
      const uname = item.email.split("@")[0];
      let rec = accounts.find((r: any) => `${r.username}@proton.me`.toLowerCase() === item.email || String(r.username || "").toLowerCase() === uname);
      if (!rec) {
        rec = { created: new Date().toISOString(), run: cage.app.run_id, username: uname };
        accounts.push(rec);
      }
      if (item.password) rec.password = item.password;
      if (item.ip && !rec.exit_ip) rec.exit_ip = item.ip;
      if (item.sessionKey) {
        rec.claude_session_key = item.sessionKey;
        rec.claude_session_key_saved_at = new Date().toISOString();
      } else {
        pendingLogin += 1;
      }
      derive(rec);
      touched.push(rec);
    }
    await cage.store.set("accounts", accounts);
    log.info(`批量解析并入库 ${touched.length} 条账号（其中 ${pendingLogin} 条待启动实例登录取 Key）`);
    const withKeys = touched.filter((r: any) => r.claude_session_key);
    let tested = 0;
    let alive = 0;
    if (withKeys.length > 0) {
      const res = await testKeys(cage, log, withKeys);
      tested = res.tested;
      alive = res.alive;
      for (const r of withKeys) derive(r);
      await cage.store.set("accounts", accounts);
    }
    if (pendingLogin > 0) {
      log.info(`提示：${pendingLogin} 条仅含邮箱/密码的账号已保存，可在「继续未完成账号」中按每实例 1–2 个自动分配登录。`);
    }
    return { imported: touched.length, tested, alive, pending_login: pendingLogin };
  }

  const email = String(inputs.email || "").trim().toLowerCase();
  const password = String(inputs.password || "");
  const wantedIP = String(inputs.ip || "").trim();
  const wantedInstanceId = String(inputs.instance_id || "").trim();
  const givenKey = String(inputs.session_key || "").trim();
  if (!email || !email.includes("@")) cage.abort("请填写邮箱");
  const username = email.split("@")[0];

  // 1. The record this import fills in.
  let record = accounts.find((r: any) => `${r.username}@proton.me`.toLowerCase() === email || String(r.username || "").toLowerCase() === username);
  if (!record) {
    record = { created: new Date().toISOString(), run: cage.app.run_id, username };
    accounts.push(record);
  }
  if (password) record.password = password;
  if (givenKey) {
    record.claude_session_key = givenKey;
    record.claude_session_key_saved_at = new Date().toISOString();
  }
  await cage.store.set("accounts", accounts);

  // 2. A key the person already has: only the tester.
  if (givenKey) {
    log.info(`${email}：已有 Session Key，只调用检测服务`);
    const { tested, alive } = await testKeys(cage, log, [record]);
    derive(record);
    await cage.store.set("accounts", accounts);
    log.info(`${email}：检测完成（${alive}/${tested} 正常）`);
    return { email, instance: null, tested, alive };
  }
  if (!password) cage.abort("没有 Session Key 时需要 Proton 密码");

  // 3. The instance to log in from, and its exit.
  const stopWhenDone = Boolean(inputs.stop_when_done);
  const inst = await pickInstance(cage, log, wantedIP, wantedInstanceId);
  let startedByUs = false;
  await cage.step(`启动实例“${inst.name}”`, async () => {
    // Starting an instance that already runs fails: its controller is there.
    if (inst.state === "running") {
      log.info(`实例“${inst.name}”已经在运行`);
      return;
    }
    log.info(`启动实例“${inst.name}”…`);
    await call(cage, "instance_start", { instance: inst.id }, 300);
    startedByUs = true;
  });
  try {
  const exit = await exitOf(cage, log, inst);
  record.instance = inst.name;
  record.instance_id = inst.id;
  if (exit) {
    record.exit_ip = exit.ip;
    record.exit_location = [exit.country, exit.region, exit.city].filter(Boolean).join(" ");
  }
  await cage.store.set("accounts", accounts);
  log.info(`${email}：使用实例“${inst.name}”，出口 ${record.exit_ip || "未知"}${record.exit_location ? `（${record.exit_location}）` : ""}`);

  // The person can watch: the setting asks for the instance window to stay
  // open, on top and in the middle, for the whole run.
  const show = String((await cage.settings.get("show_instance_window").catch(() => "")) || "").trim().toLowerCase();
  if (!isBrowserHost(cage) && ["on", "1", "true", "yes", "开"].includes(show)) {
    await call(cage, "instance_open", { instance: inst.id }).catch(() => null);
    await cage.sleep(2000);
    await call(cage, "instance_arrange", { instance: inst.id, center: true, topmost: true }).catch(() => null);
    log.info("已打开并置顶实例窗口");
  }

  await ensureInstanceInternetOpen(cage, log, inst, "使用实例前检查外网状态");

  // The browser keeps at most four tabs: an old tab is reused, and what the
  // browser remembers is cleared first, so every run starts from the same
  // clean state and leaves nothing behind for the next one.
  await resetBrowser(cage, log, inst, "");
  await limitTabs(cage, log, inst);
  const ptab = await takeTab(cage, log, inst, PROTON_LOGIN_URL, /(^|\.)proton\.me$/);
  const ctab = await takeTab(cage, log, inst, CLAUDE_URL, CLAUDE_HOST, [ptab]);
  const P = { instance: inst.id, tab: ptab };
  const C = { instance: inst.id, tab: ctab };
  const psnap = () => call(cage, "browser_snapshot", P).catch(() => null);
  const csnap = () => call(cage, "browser_snapshot", C).catch(() => null);
  activeImportAiCtx = {
    ...activeImportAiCtx,
    username,
    account: record,
    appTools: createAccountAppTools({
      cage,
      log,
      inst,
      defaultTab: ptab,
      username,
      getAccount: async () => record,
      mutateAccount: async fn => {
        fn(record);
        derive(record);
        await cage.store.set("accounts", accounts);
        return record;
      },
    }),
  };
  const shot = async (name: string, T: any) => {
    const image = await cage.mcp.call("browser_screenshot", T);
    if (image.images?.[0]) await cage.artifact(`${name}.jpg`, image.images[0]);
  };
  const clickAndType = async (T: any, box: any, text: string) => {
    await act(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
    await cage.sleep(200);
    await act(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
    await act(cage, log, "browser_type", { ...T, text });
    await cage.sleep(400);
  };
  const buttonBelow = (p: any, box: any, avoid = /Google|Apple|SSO|SAML|Microsoft|動画|Pause|Play|一時停止|再生|Mute|ミュート/i) => {
    const cands = (p.elements || [])
      .filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label && !avoid.test(e.label));
    const aligned = cands.filter((e: any) => Math.abs((e.x || 0) - (box.x || 0)) < 260);
    const pool = aligned.length ? aligned : cands;
    return pool.find((e: any) => e.type === "submit" || /Continue|続行|继续|メールで続行|下一步/i.test(e.label || ""))
      || pool.sort((a: any, b: any) => a.y - b.y)[0];
  };
  // Proton's form has a Back button above the submit one, so the button that
  // moves on is the submit itself, never the first button under the box.
  const submitBelow = (p: any, box: any) => {
    const below = (p.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label
      && !/戻る|Back|返回|Google|Apple|SSO|SAML|Microsoft|登録|Sign up|Create|アカウントを作成|問題|ヘルプ|help|忘れ|Forgot/i.test(e.label || ""));
    return below.find((e: any) => e.type === "submit" || /続行|続ける|Continue|继续|下一步|Sign in|サインイン|Log in|ログイン/i.test(e.label || ""))
      || below.sort((a: any, b: any) => a.y - b.y)[0];
  };

  // 4. Proton: sign in with the mailbox and the password.
  await cage.step(`${email}：登录 Proton`, async () => {
    await act(cage, log, "browser_activate", { ...P, show: true });
    // The box the address goes into: the one that says it takes an address,
    // or failing that the first plain text box on the page.
    const userBox = (p: any) => {
      const inputs = (p.elements || []).filter((e: any) => e.tag === "input" && !e.secret && e.type !== "checkbox" && e.type !== "submit");
      return inputs.find((e: any) => e.type === "email" || /mail|邮箱|ユーザー|user|username|メール/i.test(e.label || "")) || inputs[0];
    };
    const addAccount = (q: any) => (q.elements || []).find((e: any) => /アカウントを追加|Add (a )?(Proton )?account|添加.*(账号|帳戶|账户)/i.test(e.label || ""));
    const signOutAll = (q: any) => (q.elements || []).find((e: any) => /すべてのアカウントからサインアウト|Sign out of all|退出所有/i.test(e.label || ""));
    // The login form exists in the loading skeleton before the app hydrates;
    // typing into it then is lost when hydration replaces the document. With
    // an empty cache that skeleton lives long enough to meet, so wait it out.
    const protonLoaded = (q: any) => !/Loading Proton Account/i.test(q.text || "");
    const onLogin = (q: any) => protonLoaded(q) && !!userBox(q);
    const onSwitch = (q: any) => protonLoaded(q) && (!!addAccount(q) || !!signOutAll(q) || /\/switch/.test(q.url || ""));
    let p = await settle(cage, log, inst, P, "Proton 登录页或账号切换页", (q) => onLogin(q) || onSwitch(q), 60, protonCheck, "Proton");
    if (!onLogin(p)) {
      // Accounts saved in this instance's browser: the switcher leads to a
      // login form of its own, and adding an account leaves the others alone.
      if (!addAccount(p) && !signOutAll(p)) {
        await call(cage, "browser_navigate", { ...P, url: PROTON_SWITCH_URL });
        p = await settle(cage, log, inst, P, "Proton 账号切换页", onSwitch, 60, protonCheck, "Proton");
      }
      const add = addAccount(p);
      const out = signOutAll(p);
      if (!add && !out) throw new Error(`Proton 没有给出登录表单，也没有账号入口：${describePage(p)}`);
      if (add) {
        log.info(`${email}：这台实例已有 Proton 账号，添加一个账号`);
        await act(cage, log, "browser_click", { ...P, x: add.x, y: add.y });
      } else {
        log.info(`${email}：这台实例已有 Proton 账号，先全部退出`);
        await act(cage, log, "browser_click", { ...P, x: out.x, y: out.y });
      }
      p = await settle(cage, log, inst, P, "Proton 登录页", onLogin, 60, protonCheck, "Proton");
    }
    const passBox = (q: any) => (q.elements || []).find((e: any) => e.tag === "input" && e.secret);
    const isProtonSignedIn = (q: any) =>
      LOGGED_IN.test(q.url || "") ||
      (/(^|\.)proton\.me$/.test(hostOf(q.url || "")) && !/\/login|\/switch/.test(q.url || "") && !passBox(q));
    try {
      log.info(`${email}：Proton 登录页：${describePage(p)}`);
      const box = userBox(p);
      log.info(`${email}：邮箱框 ${box.tag}[${box.type || ""}]@${Math.round(box.x)},${Math.round(box.y)} ${box.label || "（无标签）"}`);
      await clickAndType(P, box, email);
      p = (await psnap()) || p;
      const go = submitBelow(p, box);
      if (!go) throw new Error("邮箱输入框下面找不到继续按钮");
      log.info(`${email}：点击“${go.label.trim()}”`);
      await act(cage, log, "browser_click", { ...P, x: go.x, y: go.y });

      p = await settle(cage, log, inst, P, "Proton 密码框", (q) => protonLoaded(q) && (!!passBox(q) || LOGGED_IN.test(q.url || "")), 40, protonCheck, "Proton");
      const pw = passBox(p);
      if (!pw) {
        log.info(`${email}：Proton 没有要求密码（${p.url}）`);
        return;
      }
      await clickAndType(P, pw, password);
      p = (await psnap()) || p;
      if (VERIFICATION.test(p.text || "")) {
        log.info(`${email}：Proton 要求人机验证`);
        await awaitHuman(cage, log, inst, P.tab, "Proton", (q: any) => VERIFICATION.test(q.text || ""));
      }
      const submit = submitBelow(p, pw);
      if (!submit) throw new Error("密码框下面找不到登录按钮");
      log.info(`${email}：点击“${submit.label.trim()}”`);
      await act(cage, log, "browser_click", { ...P, x: submit.x, y: submit.y });
    } catch (loginErr: any) {
      if (!activeAiCfg.enabled) throw loginErr;
      log.warn(`${email}：Proton 登录交互异常（${loginErr?.message || loginErr}），交由 AI 协助恢复…`);
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: P.tab,
        goal: `在 Proton 页面输入邮箱 ${email} 与密码并提交登录（切勿代填密码外的新凭据或绕过验证码）`,
        expected: "离开 Proton 登录页并进入已登录页面，或进入人机验证阶段",
        errorText: String(loginErr?.message || loginErr),
        checkReady: isProtonSignedIn,
        cfg: activeAiCfg,
        userPrompt: activeAiUserPrompt,
        permissionManager: activeImportAiCtx.permissionManager,
        appTools: activeImportAiCtx.appTools,
        taskContext: buildTaskContext({
          action: "import-account",
          stepName: "proton_login",
          pipelineSteps: IMPORT_PIPELINE_STEPS,
          currentStep: "proton_login",
          account: record,
          username,
          tabs: { proton: P.tab, claude: C.tab, active: P.tab },
        }),
        onEscalateToUser: activeImportAiCtx.onEscalateToUser,
      });
      if (rec.outcome === "user_choice") throw new UserChoiceSignal(rec.choice, rec.reason);
      if (rec.outcome === "record_and_skip") throw new RecordAndSkipSignal(rec);
      if (rec.outcome === "need_human") {
        await awaitHuman(cage, log, inst, P.tab, "Proton", (s: any) => !isProtonSignedIn(s));
      }
      if (rec.outcome === "recovered" && isProtonSignedIn(rec.snapshot)) {
        log.info(`${email}：Proton 已登录（AI 协助恢复）`);
        await shot("proton-signed-in", P);
        const pb = await exportSiteSession(cage, log, inst, P.tab, "proton");
        if (pb) await saveAccountSession(cage, importStoreLock, username, "proton", pb).catch(() => null);
        return;
      }
    }
    let last: any = null;
    for (let i = 0; i < 60; i++) {
      await cage.sleep(1500);
      const q = await psnap();
      if (!q) continue;
      last = q;
      if (VERIFICATION.test(q.text || "")) {
        log.info(`${email}：Proton 要求人机验证`);
        await awaitHuman(cage, log, inst, P.tab, "Proton", (s: any) => VERIFICATION.test(s.text || ""));
        continue;
      }
      // Signed in: the mailbox, or the page Proton lands on after signing
      // in, which lists its apps and shows the account.
      if (isProtonSignedIn(q)) {
        log.info(`${email}：Proton 已登录（${q.url}）`);
        await shot("proton-signed-in", P);
        const pb = await exportSiteSession(cage, log, inst, P.tab, "proton");
        if (pb) await saveAccountSession(cage, importStoreLock, username, "proton", pb).catch(() => null);
        return;
      }
      // A wrong address or password is answered on the page; waiting for the
      // mailbox would only waste the time.
      if (/正しくありません|incorrect|invalid|間違|不正确|无效/i.test(q.text || "")) break;
    }
    if (activeAiCfg.enabled) {
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: P.tab,
        goal: "完成 Proton 邮箱登录并进入已登录主页或收件箱",
        expected: "离开 Proton 登录/切换账号页面并进入已登录状态",
        errorText: `提交密码后没有进入 Proton；当前页面：${describePage(last)}`,
        checkReady: isProtonSignedIn,
        cfg: activeAiCfg,
        userPrompt: activeAiUserPrompt,
        permissionManager: activeImportAiCtx.permissionManager,
        appTools: activeImportAiCtx.appTools,
        taskContext: buildTaskContext({
          action: "import-account",
          stepName: "proton_login",
          pipelineSteps: IMPORT_PIPELINE_STEPS,
          currentStep: "proton_login",
          account: record,
          username,
          tabs: { proton: P.tab, claude: C.tab, active: P.tab },
        }),
        onEscalateToUser: activeImportAiCtx.onEscalateToUser,
      });
      if (rec.outcome === "user_choice") throw new UserChoiceSignal(rec.choice, rec.reason);
      if (rec.outcome === "record_and_skip") throw new RecordAndSkipSignal(rec);
      if (rec.outcome === "need_human") {
        await awaitHuman(cage, log, inst, P.tab, "Proton", (s: any) => !isProtonSignedIn(s));
      }
      log.info(`${email}：Proton 已登录（AI 协助恢复）`);
      await shot("proton-signed-in", P);
      const pb = await exportSiteSession(cage, log, inst, P.tab, "proton");
      if (pb) await saveAccountSession(cage, importStoreLock, username, "proton", pb).catch(() => null);
      return;
    }
    throw new Error(`提交密码后没有进入 Proton；当前页面：${describePage(last)}`);
  });

  // 5. claude.ai: sign in with the mailbox, reading its mail in Proton.
  await cage.step(`${email}：登录 claude.ai`, async () => {
    await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
    const emailBox = (p: any) => (p.elements || []).find((e: any) => e.tag === "input" && (e.type === "email" || /mail|メール|邮箱|郵件/i.test(e.label || "")));
    const signedIn = (p: any) => CLAUDE_HOST.test(hostOf(p.url)) && !/\/(login|magic-link|verify)/.test(p.url || "") && !emailBox(p);
    let p = await settle(cage, log, inst, C, "claude.ai 登录页", (q) => !!emailBox(q) || signedIn(q));
    if (signedIn(p)) {
      log.info(`${email}：claude.ai 已经登录`);
      return;
    }
    const box = emailBox(p);
    await clickAndType(C, box, email);
    p = (await csnap()) || p;
    const go = buttonBelow(p, box);
    if (!go) throw new Error("邮箱输入框下面找不到继续按钮");
    log.info(`${email}：点击“${go.label.trim()}”`);
    // The cutoff is the instance's own system clock (its timezone), read just
    // before sending, so mails an earlier run left behind are filtered out no
    // matter how late this run's mail arrives. A few seconds of grace absorb
    // skew between the guest clock and the mail's send stamp.
    const clock = await call(cage, "cage_call", {
      instance: inst.id, operation: "guest.exec",
      input: { command: "date -d '-5 seconds' '+%Y-%m-%d %H:%M:%S'", timeout_seconds: 15 },
    }).catch(() => null);
    const cutoff = String(clock?.stdout || "").trim();
    if (cutoff) log.info(`${email}：实例时间基准 ${cutoff}，只读这之后发送的 Claude 邮件`);
    const sentAt = Date.now();
    await act(cage, log, "browser_click", { ...C, x: go.x, y: go.y });
    p = await settle(
      cage,
      log,
      inst,
      C,
      "发送登录邮件后的页面",
      (q) => !emailBox(q) || q.url !== p.url || /check your inbox|check your email|we sent a|メールを確認|查收邮件|6-digit|認証コード|验证码/i.test(q.text || ""),
      30,
    );
    if (signedIn(p)) return;

    // The sign-in mail is read in Proton, as HTML source so the link shows.
    // The mailbox speaks the instance's language, so nothing here matches a
    // fixed label: searching for the sender leaves only Claude's mails,
    // newest first, and the first result row is the one just sent.
    cage.status(`正在 ${email} 的 Proton 收件箱里等待 Claude 的登录邮件…`);
    let link = "", code = "";
    let aiMailChecked = false;
    let aiBoxRecoverCount = 0;
    for (let tries = 0; !link && !code; tries++) {
      if (Date.now() - sentAt > CLAUDE_MAIL_WAIT_MS) {
        if (!aiMailChecked && activeAiCfg.enabled) {
          aiMailChecked = true;
          await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
          const rec = await aiRecoverStep({
            cage,
            log,
            inst,
            tab: C.tab,
            goal: "确认 claude.ai 已发送登录验证邮件（如有错误、未提交或弹窗则恢复提交）",
            expected: "claude.ai 已进入等待邮件验证码/魔法链接页面或直接登录成功",
            errorText: `${CLAUDE_MAIL_WAIT_MS / 60000} 分钟内 Proton 收件箱没有收到 Claude 的登录邮件`,
            checkReady: signedIn,
            cfg: activeAiCfg,
            userPrompt: activeAiUserPrompt,
            permissionManager: activeImportAiCtx.permissionManager,
            appTools: activeImportAiCtx.appTools,
            taskContext: buildTaskContext({
              action: "import-account",
              stepName: "claude_login",
              pipelineSteps: IMPORT_PIPELINE_STEPS,
              currentStep: "claude_login",
              account: record,
              username,
              tabs: { proton: P.tab, claude: C.tab, active: C.tab },
            }),
            onEscalateToUser: activeImportAiCtx.onEscalateToUser,
          }).catch(() => null);
          if (rec?.outcome === "need_human") {
            await awaitHuman(cage, log, inst, C.tab, "claude.ai", (q: any) => !signedIn(q));
          }
          if (rec?.snapshot && signedIn(rec.snapshot)) {
            cage.status("");
            return;
          }
          if (rec?.outcome === "recovered") {
            continue;
          }
        }
        cage.status("");
        throw new Error(`${CLAUDE_MAIL_WAIT_MS / 60000} 分钟内 Proton 收件箱没有收到 Claude 的登录邮件`);
      }
      try {
        // Input only reaches the tab the browser is showing.
        await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, MAIL_INBOX_URL, "browser_activate", { show: true });
        // A slow proxy can make the navigate call time out while the page still
        // loads; that is not a reason to abandon the mail wait.
        await call(cage, "browser_navigate", { ...P, url: MAIL_INBOX_URL })
          .catch(() => log.warn(`${email}：打开收件箱没有及时响应，继续等页面加载`));
        // The inbox may pass through Proton's authorize page first; give it
        // time to land instead of spinning on a half-loaded page.
        let inbox: any = null, search: any = null;
        for (let w = 0; w < 16 && !search; w++) {
          await cage.sleep(w ? 1500 : 3000);
          inbox = await psnap();
          search = (inbox?.elements || []).find((e: any) => e.tag === "input" && /検索|search|搜索/i.test(e.label || ""));
        }
        if (!search) {
          if (tries % 4 === 0) log.warn(`${email}：收件箱还没就绪（${inbox?.url || "没有地址"}）`);
          continue;
        }
        await clickAndType(P, search, "Anthropic");
        await act(cage, log, "browser_key", { ...P, key: "Enter" });
        await cage.sleep(3000);
        inbox = await psnap();
        if (!inbox || !/keyword=/.test(inbox.url || "")) continue;
        // Only a mail newer than the box's newest at send time is this run's;
        // older rows are earlier runs' expired links. Refresh every few seconds.
        const top = mailStamp(inbox.text || "");
        if (top && cutoff && top < cutoff) {
          await cage.sleep(5000);
          continue;
        }
        // Every result row carries a selection checkbox; the select-all box
        // sits above the list, so the rows are the boxes below it.
        const boxes = (inbox.elements || [])
          .filter((e: any) => e.tag === "input" && e.type === "checkbox" && e.y > 150)
          .sort((a: any, b: any) => a.y - b.y);
        if (!boxes.length) continue;
        log.info(`${email}：收到 Claude 的邮件（搜索结果第 1 行）`);
        await act(cage, log, "browser_click", { ...P, x: boxes[0].x + 250, y: boxes[0].y });
        // The reading pane renders after the click; a single early snapshot
        // misses its toolbar, so poll for the options button like the menu.
        let more: any = null;
        for (let w = 0; w < 8 && !more; w++) {
          await cage.sleep(w ? 1000 : 3000);
          more = ((await psnap())?.elements || []).find((e: any) => e.tag === "button" && /詳細設定を表示|More options|更多选项/i.test(e.label || ""));
        }
        if (!more) throw new Error("打开邮件后找不到“更多选项”");
        await act(cage, log, "browser_click", { ...P, x: more.x, y: more.y });
        // The options menu animates in; a single early snapshot can miss it.
        let html: any = null;
        for (let w = 0; w < 6 && !html; w++) {
          await cage.sleep(w ? 800 : 1000);
          html = ((await psnap())?.elements || []).find((e: any) => e.tag === "button" && /HTML/i.test(e.label || ""));
        }
        if (!html) throw new Error("“更多选项”里找不到“查看 HTML”");
        await act(cage, log, "browser_click", { ...P, x: html.x, y: html.y });
        await cage.sleep(2000);
        const source = (await psnap())?.text || "";
        const links = (source.match(/https:\/\/[^\s"'<>]+/g) || []).map((u: string) => u.replace(/&amp;/g, "&").replace(/[.,;)]+$/, ""));
        link = links.find((u: string) => CLAUDE_HOST.test(hostOf(u)) && /magic|verify|login|auth|token/i.test(u)) || "";
        if (!link) code = (/(?:code|コード|验证码|驗證碼)[^0-9]{0,40}(\d{6})/i.exec(source) || [])[1] || "";
        if (!link && !code) throw new Error("Claude 的邮件里找不到登录链接或验证码");
      } catch (mailErr: any) {
        if (!activeAiCfg.enabled || aiBoxRecoverCount >= 2) throw mailErr;
        aiBoxRecoverCount++;
        log.warn(`${email}：Proton 收信操作异常（${mailErr?.message || mailErr}），交由 AI 协助恢复…`);
        const rec = await aiRecoverStep({
          cage,
          log,
          inst,
          tab: P.tab,
          goal: "关闭 Proton 收件箱遮挡弹窗或重新打开最新的 Anthropic 登录邮件查看 HTML 原文",
          expected: "收件箱恢复正常可操作或已展开 Anthropic 登录邮件详情",
          errorText: String(mailErr?.message || mailErr),
          cfg: activeAiCfg,
          userPrompt: activeAiUserPrompt,
          permissionManager: activeImportAiCtx.permissionManager,
          appTools: activeImportAiCtx.appTools,
          taskContext: buildTaskContext({
            action: "import-account",
            stepName: "claude_login",
            pipelineSteps: IMPORT_PIPELINE_STEPS,
            currentStep: "claude_login",
            account: record,
            username,
            tabs: { proton: P.tab, claude: C.tab, active: P.tab },
          }),
          onEscalateToUser: activeImportAiCtx.onEscalateToUser,
        });
        if (rec?.outcome === "need_human") {
          await awaitHuman(cage, log, inst, P.tab, "Proton", protonCheck);
        }
      }
    }
    cage.status("");
    await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
    if (link) {
      log.info(`${email}：从邮件取到登录链接 ${hideToken(link)}`);
      await actTab(cage, log, inst, C, CLAUDE_HOST, link, "browser_navigate", { url: link });
    } else {
      log.info(`${email}：从邮件取到验证码 ${code.slice(0, 2)}****`);
      const q = await csnap();
      const input = (q?.elements || []).find((e: any) => e.tag === "input" && !e.secret && e.type !== "email" && e.type !== "checkbox");
      if (!input) throw new Error("claude.ai 页面上没有填验证码的输入框");
      await clickAndType(C, input, code);
      await act(cage, log, "browser_key", { ...C, key: "Enter" });
    }
    // The magic-link redirect chain (verify, session, welcome) can take well
    // over half a minute; a short budget gives up on a sign-in that lands.
    p = await settle(cage, log, inst, C, "登录后的 claude.ai", (q) => signedIn(q) || /onboarding|年龄|age|お名前|name/i.test(q.url + " " + (q.text || "")), 90);
    await cage.sleep(1500);
    p = (await csnap()) || p;
    await shot("claude-signed-in", C);
    log.info(`${email}：claude.ai 登录后：${p.title}（${hideToken(p.url || "")}）`);
    record.claude_email = email;
    record.claude = { signed_in_at: new Date().toISOString(), page: { url: hideToken(p.url || ""), title: p.title } };
    await cage.store.set("accounts", accounts);
  });

  // 6. The Session Key is the site's "sessionKey" cookie (HttpOnly, so the
  //    page cannot read it; the browser's cookie manager can). Its value is
  //    never written to the log.
  await cage.step(`${email}：读取 Claude Session Key`, async () => {
    let value = "", info: any = null;
    for (let i = 0; i < 20 && !value; i++) {
      if (i) await cage.sleep(1500);
      const list = await call(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: C.tab, mode: "list", scope: "site", query: "sessionKey" } });
      info = (list.cookies || []).find((c: any) => c.name === "sessionKey" && /(^|\.)claude\.ai$/.test(c.domain));
      if (!info) continue;
      const d = await call(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: C.tab, mode: "details", scope: "site", query: "sessionKey", cookieKey: info.key } });
      value = d.value || "";
    }
    if (!value) throw new Error("读不到 claude.ai 的 sessionKey Cookie");
    log.info(`${email}：已取得 Claude Session Key（${value.length} 个字符，${mask(value.slice(0, 14))}…；${info.expires ? "有效期至 " + new Date(info.expires * 1000).toISOString() : "会话 Cookie"}）`);
    record.claude_session_key = value;
    record.claude_session_key_expires = info.expires ? new Date(info.expires * 1000).toISOString() : null;
    record.claude_session_key_saved_at = new Date().toISOString();
    await cage.store.set("accounts", accounts);
  });

  // 7. What the tester says about the account now that it has a key.
  const { tested, alive } = await testKeys(cage, log, [record]);
  derive(record);
  await cage.store.set("accounts", accounts);
  const cb = await exportSiteSession(cage, log, inst, C.tab, "claude");
  if (cb) {
    await saveAccountSession(cage, importStoreLock, username, "claude", cb).catch((e: any) =>
      log?.warn?.(`${inst.name}：保存 Claude 会话快照失败（不影响继续）：${e?.message || e}`),
    );
  }
  await cage.artifact(`account-${username}.json`, record);
  log.info(`${email}：导入完成${stopWhenDone && startedByUs ? "，即将自动停止实例" : `，实例“${inst.name}”保持运行`}`);
  return { email, instance: inst.name, exit_ip: record.exit_ip, tested, alive, stopped: Boolean(stopWhenDone && startedByUs) };
  } catch (err: any) {
    if (err instanceof RecordAndSkipSignal) {
      record.last_error = err.detail;
      record.fault_category = err.faultCategory;
      record.fault_at = new Date().toISOString();
      record.check_state = record.check_state || (err.status === "skipped" ? "已跳过" : "异常");
      record.check_error = err.detail;
      await cage.store.set("accounts", accounts).catch(() => null);
      log.warn(`${email} [AI 自主记录并跳过] (${err.faultCategory})：${err.detail}`);
      return { email, action: "skipped", skipped: true, reason: err.detail };
    }
    throw err;
  } finally {
    await cleanInstanceEnvironment(cage, log, inst).catch(() => null);
    if (stopWhenDone && startedByUs) {
      log.info(`导入流程结束，正在自动停止本次启动的实例“${inst.name}”…`);
      await call(cage, "instance_close", { instance: inst.id }, 30).catch(() => null);
      await call(cage, "instance_stop", { instance: inst.id }, 120).catch((err: any) =>
        log.warn(`自动停止实例“${inst.name}”失败：${err?.message || err}`),
      );
    }
  }
});
