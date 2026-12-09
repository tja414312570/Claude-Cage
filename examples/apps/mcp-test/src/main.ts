import { app } from "cage:app";
import { type AiAssistConfig, AiFatalError, AiPermissionManager, aiRecoverStep } from "./ai-assist.ts";
import { buildTaskContext, createAccountAppTools, createEscalateToUserHandler, createToolAuthorizer } from "./ai-app-tools.ts";
import { HandoffStepSignal, RecordAndSkipSignal, UserChoiceSignal, pickRandomNickname } from "./claude-login.ts";
import {
  cleanInstanceEnvironment,
  createProtonEmailVerifier,
  createSerialLock,
  ensureInstanceInternetOpen,
  findProtonRecoveryVerifyLink,
  limitTabs,
  resolveRecoveryConfig,
  waitForBrowserHumanVerification,
} from "./browser-env.ts";
import {
  buildInstanceListFilterArgs,
  createStoreQueue,
  normalizeBatchConfig,
  planCandidates,
  runRollingBatch,
} from "./batch.ts";
import { classifyFault, pruneIPUsageHistory, summarizeIPUsage, type IPUsageRecord } from "./scheduler.ts";
import { deleteAccountSession, exportSiteSession, saveAccountSession } from "./session-store.ts";
import { derive, testKeys } from "./tester.ts";

const REGISTER_PIPELINE_STEPS = [
  "proton_signup",
  "proton_recovery",
  "claude_login",
  "claude_onboarding",
  "extract_session_key",
  "test_keys",
];

// MCP 功能测试 drives Cage only through its MCP server (cage.mcp), the way an
// external AI tool does.
//
// For every running instance:
//   1. send the browser's first web tab to TARGET_URL unless it is on TARGET_HOST;
//   2. switch that page to Chinese and check that it really shows Chinese;
//   3. click "创建免费帐户" and check that Proton's sign-up page opens;
//   4. read the instance's exit IP;
//   5. generate string 1 (username) and string 2 (password-like), save both
//      with the exit IP in the app's local store, and type string 1 into the
//      username box;
//   6. press "立即创建免费账户" and record the page it leads to;
//   7. read the saved data back, check it, and show it in the window;
//   8. type string 2 into both password boxes and press the button below them;
//      when Proton asks for human verification, open the instance window if
//      needed, keep it on top in the middle of the screen, show the tab, and
//      wait for the person to finish (the app never touches the verification);
//   9. on the recovery-phrase page that follows, tick "我明白…" and press "继续".
//  10. on "设置昵称", type a display name picked at random and press "继续".
//  11. on the welcome page, click the Mail icon and check Proton Mail opens.
//  12. step through Proton Mail's "欢迎使用" dialog until it closes;
//  13. 设置 → 所有设置 → 恢复 → 邮箱验证: add RECOVERY_EMAIL, start the
//      verification, read Proton's mail from Cage's Gmail connection and open
//      its verification link in the instance's browser.
//  14. once the recovery email is verified, open claude.ai in the second web
//      tab and sign in with the Proton address: human checks are handed to
//      the person like Proton's; the sign-in mail is read in Proton Mail
//      (tab 1, "查看 HTML") and its link or code is used in the Claude tab.
//      A run that starts on any of these pages goes straight to that step.

const TARGET_URL = "https://proton.me/";
const TARGET_HOST = "proton.me";
// Proton's own Chinese site. Its language menu did not respond to clicks in
// testing, while this address switches reliably.
const CHINESE_URL = "https://proton.me/zh";
// The sign-up link on the Chinese page, and where it leads.
const SIGNUP_LABEL = /创建免费(帐|账)户|Create a free account/;
const SIGNUP_HOST = /^account\.proton\.me$/;
const SIGNUP_URL = "https://account.proton.me/zh-cn/start";
const SUBMIT_LABEL = /立即创建免费(帐|账)户|Create free account|Start using Proton now/;
// The username box sits this many pixels above the submit button's centre.
const USERNAME_ABOVE_SUBMIT = 80;

const LOWER = "abcdefghijklmnopqrstuvwxyz";
const UPPER = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
const DIGITS = "0123456789";
const SPECIAL = "$@#%&*!";

// String 1: 4-6 random letters, then 6 random digits, e.g. "qwtra482019".
const makeUsername = (cage: any) =>
  cage.random.string(4 + cage.random.int(3), LOWER) + cage.random.string(6, DIGITS);

// String 2, shaped like "d$UsJcn3vPo@na4k": 16 characters starting with a
// lowercase letter, with 3 capitals, 2 digits, 2 of "$@#%&*!" and the rest
// lowercase, in random order.
const makePassword = (cage: any) => {
  const rest = [
    ...cage.random.string(3, UPPER),
    ...cage.random.string(2, DIGITS),
    ...cage.random.string(2, SPECIAL),
    ...cage.random.string(8, LOWER),
  ];
  return cage.random.string(1, LOWER) + cage.random.shuffle(rest).join("");
};

// The page's password inputs, top to bottom (the snapshot never returns
// their values).
const passwordFields = (s: any) =>
  ((s && s.elements) || []).filter((e: any) => e.tag === "input" && e.secret).sort((a: any, b: any) => a.y - b.y);

// Proton's anti-abuse check after the password step.
const VERIFICATION = /Human Verification|人机验证|CAPTCHA/i;
// How long the app waits for the person to finish the verification.
const VERIFICATION_WAIT_MS = 25 * 60 * 1000;
// The page Proton shows once the verification passes: save the recovery
// phrase, tick "我明白…", then "继续" (disabled until the box is ticked).
const RECOVERY = /保存您的恢复短语|Save your recovery phrase/;
const UNDERSTAND = /我明白|I understand/;
const CONTINUE_LABEL = /^\s*(继续|Continue)\s*$/;
// The page after that asks for a display name.
const NICKNAME = /设置昵称|Set a display name|Choose a display name/;
// The welcome page of a finished sign-up, its Mail icon, and where it leads.
const MAIL_LINK = /前往 Proton Mail|Go to Proton Mail/;
const MAIL_HOST = /^mail\.proton\.me$/;
const isWelcome = (s: any) => !!s && (s.elements || []).some((e: any) => e.tag === "a" && MAIL_LINK.test(e.label || ""));
// Proton Mail's "欢迎使用 Proton Mail" dialog: a carousel with panel dots
// ("转到面板 N") and one button that moves on, then closes it.
const PANEL_DOT = /^\s*(转到面板|Go to (panel|slide))\s*\d+\s*$/i;
const WELCOME_NEXT = /^\s*(立即开始|下一步|继续|开始使用|开始|完成|确定使用|确定|知道了|好的|关闭|跳过|以后再说|Get started|Next|Continue|Start|Done|Use this|OK|Got it|Close|Skip|Maybe later)\s*$/i;
// Step 13: the recovery email added under 设置 → 所有设置 → 恢复 → 邮箱验证,
// and verified with the link Proton mails to it (read through Cage's Gmail
// connection, the mail_* MCP tools).
const MAIL_INBOX_URL = "https://mail.proton.me/u/1/inbox";
const LOGGED_IN = /^https:\/\/(mail|account)\.proton\.me\/u\/\d+(\/|$)/;
const VERIFY_MAIL_WAIT_MS = 5 * 60 * 1000;
// A verification link carries its token in the query and the fragment;
// logs show only where it points.
const hideToken = (u: string) => {
  const m = /^([^?#]*)(\?[^#]*)?(#.*)?$/.exec(u || "");
  return m ? m[1] + (m[2] ? "?…" : "") + (m[3] ? "#…" : "") : "";
};
// The lines under "您的密保邮箱" on the 邮箱验证 page: the address controls
// and its state (未验证 / 已验证 / 验证邮件已发至 …).
const emailSection = (p: any, n: number) => {
  const lines = String(p?.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean);
  const at = lines.indexOf("您的密保邮箱");
  return (at >= 0 ? lines.slice(at + 1, at + 1 + n) : lines.slice(-n)).join(" / ");
};
// Step 14: claude.ai in the second web tab, signed in with the Proton address.
const CLAUDE_URL = "https://claude.ai/login";
const CLAUDE_HOST = /(^|\.)claude\.ai$/;
// Cloudflare's check in front of claude.ai (the page follows the exit IP's
// language, so Japanese from Tokyo).
const CLOUDFLARE = (p: any) =>
  /Just a moment|しばらくお待ちください|请稍候|請稍候/i.test(p.title || "") ||
  /セキュリティ検証|Performing security verification|Verify you are human|人間であることを確認|正在进行安全验证|确认您是真人|Cloudflare によるパフォーマンス|Performance (&|and) security by Cloudflare/i.test(p.text || "");
// Any human check on the Claude side: Cloudflare, or a CAPTCHA on its pages.
const CLAUDE_CHECK = (p: any) => CLOUDFLARE(p) || /CAPTCHA|hCaptcha|reCAPTCHA|人机验证/i.test(p.text || "");
const CLAUDE_MAIL = /Anthropic|Claude/i;
const CLAUDE_MAIL_WAIT_MS = 5 * 60 * 1000;
// Display names the app picks from at random.
const NICKNAMES = [
  "小林", "阿杰", "晓雨", "Mika", "Leo", "Nina", "Kai", "Yuki", "阿明", "小雪",
  "Hana", "Sora", "Ren", "Luna", "明远", "思琪", "Aiko", "Theo", "子涵", "Ivy",
];

const windowSummary = (w: any) =>
  !w?.open ? "未打开" : `${w.minimized ? "最小化" : w.visible ? "显示中" : "未显示"}，${w.topmost ? "已置顶" : "未置顶"}，${w.centered ? "居中" : "未居中"}` +
    (w.bounds ? `（${w.bounds.x}, ${w.bounds.y}，${w.bounds.width}×${w.bounds.height}）` : "");

// awaitVerification hands the human verification to the person: it makes
// sure the instance window is open, on top and in the middle of the screen,
// shows the tab holding the verification in it, and waits until it is done.
// It never touches the verification itself.
const sharedHumanLock = createSerialLock();
const sharedMailVerifyLock = createSerialLock();

const awaitVerification = async (
  cage: any,
  log: any,
  inst: any,
  tab: string,
  site = "Proton",
  shown = (p: any) => VERIFICATION.test(p.text || ""),
  assist?: (p: any) => Promise<boolean>,
  assistEmail?: string,
) =>
  sharedHumanLock(async () => {
  const W = { instance: inst.id };
  const result: any = { steps: [] };
  if (cage?.app?.host_mode === "browser") {
    const started = Date.now();
    await waitForBrowserHumanVerification({
      cage,
      log,
      inst,
      tab,
      site,
      message: `${inst.name} 需要完成 ${site} 人机验证。当前在浏览器环境运行，请在新标签页打开实例工作台完成操作。${assist && assistEmail ? `（若显示邮箱验证表单，程序会自动填写 ${assistEmail} 并从邮箱读取验证码完成验证）` : ""}`,
      shown,
      humanWaitMs: VERIFICATION_WAIT_MS,
      assist,
    });
    const after = await call(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    result.steps.push("已在浏览器完成人机验证");
    result.done = { after_seconds: Math.round((Date.now() - started) / 1000), url: after?.url || "", title: after?.title || "" };
    log.info(`${inst.name}：人机认证已完成，用时 ${result.done.after_seconds} 秒；当前页面：${after?.title || ""}（${after?.url || ""}）`);
    return result;
  } else {
    cage.status("检测到人机验证，正在把实例窗口置顶居中…");
    let w = await call(cage, "instance_window_state", W);
    result.before = w;
    log.info(`${inst.name}：实例窗口：${windowSummary(w)}`);
    if (!w.open || !w.bounds) {
      log.info(`${inst.name}：实例窗口没有打开，正在打开`);
      await call(cage, "instance_open", W);
      for (let i = 0; i < 90 && !(w.open && w.bounds); i++) {
        await cage.sleep(1000);
        w = await call(cage, "instance_window_state", W);
      }
      if (!w.open || !w.bounds) throw new Error("实例窗口没有打开");
      result.steps.push("打开了实例窗口");
      // Give the window's page a moment to connect before asking it to show a tab.
      await cage.sleep(4000);
    }
    if (w.minimized || !w.visible || !w.topmost || !w.centered) {
      w = await call(cage, "instance_arrange", { ...W, center: true, topmost: true });
      result.steps.push("置顶并居中");
    }
    // Show the tab with the verification in the instance window.
    await act(cage, log, "browser_activate", { instance: inst.id, tab, show: true });
    result.steps.push("切换到浏览器标签");
    await cage.mcp.call("instance_focus", { ...W, wait_seconds: 10 }).catch(() => null);
    await cage.sleep(1000);
    w = await call(cage, "instance_window_state", W);
    if (!w.topmost || !w.centered) w = await call(cage, "instance_arrange", { ...W, center: true, topmost: true });
    result.after = w;
    log.info(`${inst.name}：${result.steps.join("、") || "窗口已经置顶居中"}；实例窗口现在：${windowSummary(w)}`);
    if (!w.topmost || !w.centered) throw new Error(`实例窗口没有置顶居中：${windowSummary(w)}`);
  }

  // Wait for the person.
  cage.status(cage?.app?.host_mode === "browser"
    ? `等待人机认证：请在新标签页打开的“${inst.name}”实例中完成 ${site} 的人机验证`
    : `等待人机认证：请在已置顶居中的“${inst.name}”窗口里完成 ${site} 的人机验证`);
  log.info(`${inst.name}：等待人机认证……（最多 ${VERIFICATION_WAIT_MS / 60000} 分钟）`);
  const started = Date.now();
  for (;;) {
    await cage.sleep(2000);
    const p = await call(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    // A page still loading (no text yet) is not done.
    if (p && (p.text || "").trim() && !shown(p)) {
      result.done = { after_seconds: Math.round((Date.now() - started) / 1000), url: p.url, title: p.title };
      cage.status("");
      log.info(`${inst.name}：人机认证已完成，用时 ${result.done.after_seconds} 秒；当前页面：${p.title}（${p.url}）`);
      return result;
    }
    if (p && assist) {
      await assist(p).catch((e: any) => log.warn(`${inst.name}：邮箱验证辅助出错：${e?.message || e}`));
    }
    if (Date.now() - started > VERIFICATION_WAIT_MS) {
      cage.status("");
      throw new Error(`等待人机认证超过 ${VERIFICATION_WAIT_MS / 60000} 分钟`);
    }
  }
});

// describe summarises a page for the run record. Password fields are left
// out, and the password never appears even if an older browser build still
// put a field's value in its label.
const describe = (p: any, password: string, outcome: string) => {
  const hide = (t: string) => (password ? String(t || "").split(password).join("******") : String(t || ""));
  const lines = (p.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean);
  return {
    outcome: outcome || undefined,
    url: p.url, title: hide(p.title),
    text: hide(lines.slice(0, 8).join(" / ")),
    controls: (p.elements || []).filter((e: any) => !e.secret && e.label).map((e: any) => hide(e.label)).slice(0, 12),
  };
};

// Logs and the window show only the first and last character.
const mask = (s: string) => (s.length > 2 ? s[0] + "*".repeat(s.length - 2) + s[s.length - 1] : "**");

// The app runtime has no URL class; take the host from the address itself.
const hostOf = (url: string) => {
  const m = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/@?#]*@)?(\[[^\]]+\]|[^/:?#]+)/i.exec(url || "");
  return m ? m[1].toLowerCase() : "";
};
const onTarget = (url: string) => {
  const host = hostOf(url);
  return host === TARGET_HOST || host.endsWith("." + TARGET_HOST);
};
// A page counts as Chinese when most of its visible letters are Chinese.
const looksChinese = (text: string) => {
  const sample = (text || "").slice(0, 3000);
  const han = (sample.match(/[\u4e00-\u9fff]/g) || []).length;
  const latin = (sample.match(/[A-Za-z]/g) || []).length;
  return han > 30 && han * 2 > latin;
};

// call runs one MCP tool and returns its JSON, or throws its message.
const call = async (cage: any, tool: string, args: any, timeoutSeconds = 90) => {
  const r = await cage.mcp.call(tool, args, { timeout_seconds: timeoutSeconds });
  if (r.is_error) throw new Error(`${tool}：${r.text}`);
  try { return JSON.parse(r.text); } catch { return r.text; }
};

const resetBrowser = async (cage: any, log: any, inst: any, _tab: string) =>
  cleanInstanceEnvironment(cage, log, inst);

// act runs a browser input (click, key, type). The browser sometimes refuses
// the first input after other requests with HTTP 400; it works on retry.
const act = async (cage: any, log: any, tool: string, args: any) => {
  for (let attempt = 1; ; attempt++) {
    try {
      return await call(cage, tool, args);
    } catch (e: any) {
      if (attempt >= 4) throw e;
      log.warn(`${tool} 第 ${attempt} 次没有成功，重试`);
      await cage.sleep(700 * attempt);
    }
  }
};

export default app(async ({ inputs, cage, log }: any) => {
  const cfg = normalizeBatchConfig(inputs || {});
  const recoveryCfg = cfg.flowMode === "claude_only"
    ? null
    : await resolveRecoveryConfig(cage, log, inputs?.recovery_email);
  const showWindowSetting = String((await cage.settings.get("show_instance_window").catch(() => "")) || "").trim().toLowerCase();
  const alwaysShowWindow = ["on", "1", "true", "yes", "开"].includes(showWindowSetting);
  const aiCfg: AiAssistConfig = {
    enabled: inputs?.ai_assist !== undefined ? Boolean(inputs.ai_assist) : true,
    provider: String(inputs?.ai_provider || "").trim() || undefined,
    maxSteps: 6,
  };
  const aiUserPrompt = String(inputs?.ai_user_prompt || "").trim() || undefined;
  const aiPermissionManager = new AiPermissionManager({
    cage,
    log,
    onPrompt: createToolAuthorizer({ cage, humanLock: sharedHumanLock, label: "批量注册" }),
  });

  const withStoreLock = createStoreQueue();
  const usedArtifactNames = new Map<string, number>();
  const saveArtifact = async (name: string, data: any) => {
    const count = (usedArtifactNames.get(name) || 0) + 1;
    usedArtifactNames.set(name, count);
    const dot = name.lastIndexOf(".");
    const uniqueName = count === 1
      ? name
      : (dot > 0 ? `${name.slice(0, dot)}-${count}${name.slice(dot)}` : `${name}-${count}`);
    await cage.artifact(uniqueName, data).catch((err: any) => {
      log.warn(`保存产物 ${uniqueName} 失败（忽略继续）：${err?.message || err}`);
    });
  };
  const listArgs = buildInstanceListFilterArgs({
    group: cfg.instanceGroup,
    country: cfg.instanceCountry,
    tag: cfg.instanceTag,
  });
  const all = await call(cage, "instance_list", listArgs);
  const initialAccounts: any[] = (await cage.store.get("accounts")) || [];
  const rawExits: any[] = (await call(cage, "proxy_exits", {}).catch(() => [])) || [];
  const exitIPByProxy = new Map<string, string>();
  for (const ex of rawExits) {
    if (ex?.id && ex?.verification?.ip) exitIPByProxy.set(ex.id, ex.verification.ip);
  }
  const rawIPHistory: any[] = (await cage.store.get("ip_usage_history")) || [];
  const ipUsage = summarizeIPUsage(rawIPHistory, cfg.ipQuotaWindowHours, Date.now(), initialAccounts);
  const candidates = planCandidates(all || [], initialAccounts, cfg, { exitIPByProxy, ipUsage });
  if (candidates.length === 0) {
    cage.abort(
      cfg.instanceMode === "running_only"
        ? "没有符合条件的运行中实例（或已达到每实例账号上限）"
        : "没有符合条件的实例（请检查实例筛选、分组/国家/标签限制、代理绑定或每实例账号上限）",
    );
  }
  const poolFilterNote = [
    cfg.instanceGroup ? `分组=${cfg.instanceGroup === "__ungrouped__" ? "未分组" : cfg.instanceGroup}` : "",
    cfg.instanceCountry ? `国家=${cfg.instanceCountry}` : "",
    cfg.instanceTag ? `标签=${cfg.instanceTag}` : "",
  ].filter(Boolean).join("，");
  log.info(
    `批量任务开始：方式=${cfg.flowMode}，调度=${cfg.instanceMode}，目标=${cfg.targetCount}，并发=${cfg.concurrency}，每实例上限=${cfg.maxPerInstance}，IP限额=${cfg.ipQuotaMaxCount ? `${cfg.ipQuotaMaxCount}次/${cfg.ipQuotaWindowHours}h` : "不限"}，坏IP策略=${cfg.badIPPolicy}，自动重试=${cfg.autoRetryRounds}轮${poolFilterNote ? `，实例过滤=${poolFilterNote}` : ""}，候选实例=${candidates.length}，密保邮箱=${recoveryCfg ? `${recoveryCfg.template}（收件=${recoveryCfg.mailAccount}）` : "跳过"}`,
  );

  // Instances on one proxy share its exit; ask each proxy once.
  const exits = new Map<string, Promise<any>>();
  const exitOf = (proxy: string) => {
    if (!exits.has(proxy)) exits.set(proxy, call(cage, "proxy_verify", { proxy }));
    return exits.get(proxy)!;
  };

  const summary = await runRollingBatch({
    candidates,
    cfg,
    exitIPByProxy,
    ipUsage,
    sleep: (ms: number) => cage.sleep(ms),
    onRecordIPUsage: async (rec: IPUsageRecord) => {
      // Successful usage with full username is recorded inside runSlot; persist failures here for cooling/audit.
      if (rec.ok) return;
      await withStoreLock(async () => {
        const hist: any[] = (await cage.store.get("ip_usage_history")) || [];
        hist.push(rec);
        await cage.store.set("ip_usage_history", pruneIPUsageHistory(hist, 7));
      });
    },
    log,
    onProgress: msg => cage.status(msg),
    startInstance: async inst => {
      await call(cage, "instance_start", { instance: inst.id }, 600);
    },
    stopInstance: async inst => {
      await call(cage, "instance_close", { instance: inst.id }, 30).catch(() => null);
      await call(cage, "instance_stop", { instance: inst.id }, 120);
    },
    queryHostMemory: () => call(cage, "host_memory", {}).catch(() => null),
    runSlot: async (inst, ctx) => {
      let generated: { username: string; password: string } | null = null;
      let known: any = null;
      const loadAccounts = () => withStoreLock(async () => ((await cage.store.get("accounts")) || []) as any[]);
      const pickAccountLocked = (saved: any[], targetUsername?: string) => {
        if (targetUsername) {
          return saved.filter((r: any) => r.instance_id === inst.id && r.username === targetUsername).pop()
            || saved.filter((r: any) => String(r.username || "").toLowerCase() === targetUsername.toLowerCase()).pop();
        }
        return saved.filter((r: any) => r.instance_id === inst.id).pop();
      };
      const mutateAccount = (targetUsername: string | undefined, fn: (acc: any, saved: any[]) => void | Promise<void>) =>
        withStoreLock(async () => {
          const saved: any[] = (await cage.store.get("accounts")) || [];
          const acc = pickAccountLocked(saved, targetUsername);
          if (acc) {
            await fn(acc, saved);
            derive(acc);
            await cage.store.set("accounts", saved);
          }
          return { acc, total: saved.length };
        });
      const deleteAccount = (targetUsername: string, reason = "用户决策删除") =>
        withStoreLock(async () => {
          const saved: any[] = (await cage.store.get("accounts")) || [];
          const removed = saved.filter(
            (r: any) => String(r.username || "").toLowerCase() === targetUsername.toLowerCase(),
          );
          const filtered = saved.filter(
            (r: any) => String(r.username || "").toLowerCase() !== targetUsername.toLowerCase(),
          );
          await cage.store.set("accounts", filtered);
          const deletedList: any[] = (await cage.store.get("deleted_accounts")) || [];
          const now = new Date().toISOString();
          if (removed.length > 0) {
            for (const item of removed) {
              deletedList.push({
                ...item,
                deleted_at: now,
                deleted_reason: reason,
                deleted_from_action: "test",
              });
            }
          } else {
            deletedList.push({
              username: targetUsername,
              instance: inst.name,
              instance_id: inst.id,
              deleted_at: now,
              deleted_reason: reason,
              deleted_from_action: "test",
            });
          }
          await cage.store.set("deleted_accounts", deletedList);
        }).then(() => deleteAccountSession(cage, withStoreLock, targetUsername));

      try {
      const row: any = { slot: ctx.slotIndex, instance_slot: ctx.instanceSlot, instance: inst.name, id: inst.id, proxy: inst.proxy_name || inst.proxy };
      if (alwaysShowWindow && cage?.app?.host_mode !== "browser") {
        await call(cage, "instance_open", { instance: inst.id }).catch(() => null);
        await cage.sleep(2000);
        await call(cage, "instance_arrange", { instance: inst.id, center: true, topmost: true }).catch(() => null);
      }

      if (cfg.flowMode === "claude_only") {
        const saved = await loadAccounts();
        known = saved.filter((r: any) => r.instance_id === inst.id && !r.claude_session_key && (r.recovery_email || r.password)).pop();
        if (!known) throw new Error(`实例“${inst.name}”没有可继续注册 Claude 的 Proton 账号`);
      }

      await ensureInstanceInternetOpen(cage, log, inst, "使用实例前检查外网状态");

      // 1. Prepare first web tab (and reset browser for fresh signups when configured or running 2nd+ slot).
      const tab = await cage.step(`${inst.name} #${ctx.slotIndex}：准备浏览器`, async () => {
        const state = await call(cage, "browser_tabs", { instance: inst.id });
        const webList = (state.tabs || []).filter((t: any) => !t.kind || t.kind === "web");
        const first = webList[0];
        let tabId = first?.id || "";
        if (!tabId) {
          const opened = await call(cage, "browser_open", { instance: inst.id, url: known ? MAIL_INBOX_URL : TARGET_URL });
          tabId = opened.id;
          row.tab = { id: tabId, from: "", action: "已新开网页标签" };
        } else {
          row.tab = { id: tabId, from: first.url, action: "复用第一个标签页" };
        }
        if (!known && (cfg.resetBrowser || ctx.instanceSlot > 1)) {
          await resetBrowser(cage, log, inst, tabId);
          for (const extra of webList.slice(1)) {
            await call(cage, "browser_close", { instance: inst.id, tab: extra.id }).catch(() => null);
          }
          await call(cage, "browser_navigate", { instance: inst.id, tab: tabId, url: TARGET_URL });
          row.tab.action = "已清理环境并打开 " + TARGET_URL;
        } else if (!known && !onTarget(first?.url || "")) {
          await call(cage, "browser_navigate", { instance: inst.id, tab: tabId, url: TARGET_URL });
          row.tab.action = "已换为 " + TARGET_URL;
        }
        log.info(`${inst.name}：${row.tab.from || "(无)"} → ${row.tab.action}`);
        await act(cage, log, "browser_activate", { instance: inst.id, tab: tabId });
        await cage.sleep(800);
        return tabId;
      });

      if (known) {
        log.info(`${inst.name}：使用已有 Proton 账户 ${known.username}@proton.me 继续登录 Claude`);
        const first = await call(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
        if (!first || !(MAIL_HOST.test(hostOf(first.url)) || LOGGED_IN.test(first.url || ""))) {
          log.info(`${inst.name}：第一个标签页在 ${first?.url || "(未知)"}，回到 Proton Mail 收件箱`);
          await call(cage, "browser_navigate", { instance: inst.id, tab, url: MAIL_INBOX_URL });
          for (let i = 0; i < 30; i++) {
            await cage.sleep(1000);
            const p = await call(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
            if (p && MAIL_HOST.test(hostOf(p.url)) && (p.text || "").includes(`${known.username}@proton.me`)) break;
            if (p && /\/login|signin/i.test(p.url || "")) throw new Error(`Proton 已退出登录（${p.url}），需要重新登录 ${known.username}@proton.me`);
          }
        }
        if (known.recovery_email && known.recovery_email_verified) {
          row.recoveryEmail = { email: known.recovery_email, verified: true, already: true };
        }
      }

    // 2. Chinese, checked on the page itself.
    if (!known) await cage.step(`${inst.name}：页面语言改为中文`, async () => {
      const T = { instance: inst.id, tab };
      let s: any = await call(cage, "browser_snapshot", T).catch(() => null);
      if (s && looksChinese(s.text)) {
        row.language = `页面已经是中文：${s.title}`;
      } else {
        await call(cage, "browser_navigate", { ...T, url: CHINESE_URL });
        s = null;
        for (let i = 0; i < 20 && !(s && looksChinese(s.text)); i++) {
          await cage.sleep(700);
          s = await call(cage, "browser_snapshot", T).catch(() => null);
        }
        if (!(s && looksChinese(s.text))) throw new Error(`打开 ${CHINESE_URL} 后页面仍然不是中文`);
        row.language = `已切换为中文：${s.title}（${s.url}）`;
      }
      log.info(`${inst.name}：${row.language}`);
    });

    // 3. Click "创建免费帐户" and check that the sign-up page opens.
    if (!known) await cage.step(`${inst.name}：点击创建免费帐户`, async () => {
      const T = { instance: inst.id, tab };
      const s = await call(cage, "browser_snapshot", T);
      if (MAIL_HOST.test(hostOf(s.url))) {
        row.signup = { tab, url: s.url, title: s.title, newTab: false };
        log.info(`${inst.name}：已经在 Proton Mail ${s.url}`);
        return;
      }
      if (SIGNUP_HOST.test(hostOf(s.url))) {
        row.signup = { tab, url: s.url, title: s.title, newTab: false };
        log.info(`${inst.name}：已经在注册页 ${s.url}`);
        return;
      }
      const link = s.elements.find((e: any) => SIGNUP_LABEL.test(e.label || ""));
      if (!link) throw new Error("页面上找不到“创建免费帐户”");
      log.info(`${inst.name}：点击“${link.label}”（${link.x}, ${link.y}）${link.href ? " → " + link.href : ""}`);
      const before = await call(cage, "browser_tabs", { instance: inst.id });
      const known = new Set((before.tabs || []).map((t: any) => t.id));
      await act(cage, log, "browser_click", { ...T, x: link.x, y: link.y });
      // The sign-up page may open in this tab or in a new one.
      for (let i = 0; i < 25; i++) {
        await cage.sleep(600);
        const state = await call(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
        const hit = (state?.tabs || []).find((t: any) => (t.id === tab || !known.has(t.id)) && SIGNUP_HOST.test(hostOf(t.url)));
        if (hit) {
          row.signup = { tab: hit.id, url: hit.url, title: hit.title, newTab: hit.id !== tab };
          if (hit.id !== tab) await act(cage, log, "browser_activate", { instance: inst.id, tab: hit.id });
          log.info(`${inst.name}：已打开注册页 ${hit.url}${hit.id !== tab ? "（新标签页）" : ""}`);
          return;
        }
      }
      throw new Error("点击后没有打开注册页");
    });

    // 4. The exit IP the instance's traffic leaves from.
    await cage.step(`${inst.name}：出口 IP`, async () => {
      if (!inst.proxy) { row.exit = "没有绑定代理"; return; }
      const v = await exitOf(inst.proxy);
      row.exit = { ip: v.ip, country: v.country || v.country_code, region: v.region, city: v.city, policy: v.policy_state };
      log.info(`${inst.name}：出口 IP ${v.ip}（${[v.country || v.country_code, v.region, v.city].filter(Boolean).join(" ")}）`);
    });

    // 5. Generate the strings, save them with the exit IP on this computer,
    //    and type string 1 into the username box.
    // A sign-up that already passed the verification (an earlier run) is
    // finished from the recovery-phrase page; steps 5-8 would start it over.
    const landing = await call(cage, "browser_snapshot", { instance: inst.id, tab: row.signup?.tab || tab }).catch(() => null);
    // Signed in already (Proton Mail, or account settings from an earlier run).
    const onMail = !!known || !!landing && (MAIL_HOST.test(hostOf(landing.url)) || LOGGED_IN.test(landing.url || ""));
    const onWelcome = onMail || isWelcome(landing);
    const onNickname = onWelcome || (!!landing && NICKNAME.test(landing.text || ""));
    const resume = onNickname || (!!landing && RECOVERY.test(landing.text || ""));
    if (known) log.info(`${inst.name}：已复用现有 Proton 账户 ${known.username}@proton.me`);
    else if (onMail) log.info(`${inst.name}：页面已在 Proton Mail，直接处理“欢迎使用”弹窗`);
    else if (onWelcome) log.info(`${inst.name}：注册已完成，页面在“欢迎”页，直接点击邮箱图标`);
    else if (onNickname) log.info(`${inst.name}：页面已在“设置昵称”页，直接填写昵称并继续`);
    else if (resume) log.info(`${inst.name}：页面已在人机验证之后的“保存您的恢复短语”页，直接勾选“我明白”并继续`);
    if (!resume) await cage.step(`${inst.name}：生成并填写用户名`, async () => {
      // A sign-up left on the password step belongs to a username this run
      // cannot read back (the box is in a frame). Start that sign-up over so
      // the username and string 2 on the page always come from one record.
      const here = { instance: inst.id, tab: row.signup?.tab || tab };
      const page = await call(cage, "browser_snapshot", here);
      if (passwordFields(page).length >= 2) {
        log.info(`${inst.name}：页面停在之前一次注册的设置密码页，重新打开注册页`);
        await call(cage, "browser_navigate", { ...here, url: SIGNUP_URL });
        await cage.sleep(2000);
      }
      const username = makeUsername(cage);
      const password = makePassword(cage);
      generated = { username, password };
      const record = {
        created: new Date().toISOString(),
        instance: inst.name, instance_id: inst.id,
        exit_ip: row.exit?.ip || null, exit_location: row.exit ? [row.exit.country, row.exit.region, row.exit.city].filter(Boolean).join(" ") : null,
        exit_country: row.exit?.country || null,
        username, password,
        signup_url: row.signup?.url || null,
        run: cage.app.run_id,
      };
      row.username = username;
      row.password = mask(password);

      // The username box lives in an embedded frame the snapshot cannot read,
      // directly above the "立即创建免费账户" button. A page that just opened
      // may not show the button yet.
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      let s: any = null, submit: any = null;
      for (let i = 0; i < 25 && !submit; i++) {
        if (i) await cage.sleep(600);
        s = await call(cage, "browser_snapshot", T).catch(() => null);
        submit = s?.elements?.find((e: any) => SUBMIT_LABEL.test(e.label || ""));
      }
      if (!s || !SIGNUP_HOST.test(hostOf(s.url))) throw new Error(`当前页面不是注册页：${s?.url}`);
      if (!submit) throw new Error("注册页上找不到“立即创建免费账户”按钮");
      // Wait briefly for Proton's embedded username iframe to mount and finish layout.
      await cage.sleep(1500);
      s = (await call(cage, "browser_snapshot", T).catch(() => s)) || s;
      submit = s?.elements?.find((e: any) => SUBMIT_LABEL.test(e.label || "")) || submit;
      const box = { x: submit.x, y: submit.y - USERNAME_ABOVE_SUBMIT };
      await act(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
      await cage.sleep(300);
      await act(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
      await act(cage, log, "browser_type", { ...T, text: username });
      await cage.sleep(500);
      const shot = await cage.mcp.call("browser_screenshot", T);
      if (shot.images?.[0]) await saveArtifact(`signup-${inst.name}.jpg`, shot.images[0]);
      log.info(`${inst.name}：已在用户名输入框填入 ${username}（点击位置 ${box.x}, ${box.y}，截图已保存）`);

      // Saved once the username is in the box, so failed attempts leave no record.
      const totalSaved = await withStoreLock(async () => {
        const saved: any[] = (await cage.store.get("accounts")) || [];
        derive(record);
        saved.push(record);
        await cage.store.set("accounts", saved);
        return saved.length;
      });
      await saveArtifact(`account-${inst.name}.json`, record);
      log.info(`${inst.name}：已保存到本地（第 ${totalSaved} 条）：用户名 ${username}，字符串2 ${mask(password)}，出口 IP ${record.exit_ip}`);
    });

    // 6. Press "立即创建免费账户" and see where the sign-up goes next.
    if (!resume) await cage.step(`${inst.name}：点击立即创建免费账户`, async () => {
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      let before = await call(cage, "browser_snapshot", T);
      let submit = before.elements.find((e: any) => SUBMIT_LABEL.test(e.label || ""));
      if (!submit) throw new Error("注册页上找不到“立即创建免费账户”按钮");
      const shape = (s: any) => `${s.url}|${s.title}|${s.elements.map((e: any) => e.label).join(",")}`;
      const movedNext = (s: any) =>
        Boolean(s) && (passwordFields(s).length >= 2 || VERIFICATION.test(s.text || "") || !(s.elements || []).some((e: any) => SUBMIT_LABEL.test(e.label || "")));

      let after: any = before;
      for (let attempt = 1; attempt <= 3; attempt++) {
        if (attempt > 1) {
          log.warn(`${inst.name}：点击后仍停留在用户名页（可能输入框 iframe 未聚焦），重试填入用户名并提交（第 ${attempt}/3 次）`);
          await cage.sleep(1500);
          before = (await call(cage, "browser_snapshot", T).catch(() => after)) || after;
          submit = (before.elements || []).find((e: any) => SUBMIT_LABEL.test(e.label || "")) || submit;
          const retryBox = { x: submit.x, y: submit.y - USERNAME_ABOVE_SUBMIT };
          await act(cage, log, "browser_click", { ...T, x: retryBox.x, y: retryBox.y });
          await cage.sleep(300);
          await act(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
          await act(cage, log, "browser_type", { ...T, text: generated!.username });
          await cage.sleep(500);
        }
        log.info(`${inst.name}：点击“${submit.label}”（${submit.x}, ${submit.y}）`);
        await act(cage, log, "browser_click", { ...T, x: submit.x, y: submit.y });
        after = before;
        for (let i = 0; i < 20; i++) {
          await cage.sleep(600);
          const s = await call(cage, "browser_snapshot", T).catch(() => null);
          if (s && (movedNext(s) || shape(s) !== shape(before))) {
            after = s;
            if (movedNext(s)) {
              await cage.sleep(1200);
              after = await call(cage, "browser_snapshot", T).catch(() => s);
              break;
            }
          }
        }
        if (movedNext(after)) break;
      }
      const shot = await cage.mcp.call("browser_screenshot", T);
      if (shot.images?.[0]) await saveArtifact(`after-submit-${inst.name}.jpg`, shot.images[0]);
      const headline = (after.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      row.afterSubmit = describe(after, generated?.password || "", "");
      if (!movedNext(after)) log.warn(`${inst.name}：点击后页面仍未离开用户名页`);
      else log.info(`${inst.name}：点击后页面：${after.title}（${after.url}）：${headline}`);
    });

    // 7. Read the saved data back and show it in the window.
    if (!resume) await cage.step(`${inst.name}：读取已保存的数据`, async () => {
      const saved = await loadAccounts();
      const mine = pickAccountLocked(saved, generated?.username);
      if (!mine) throw new Error("本地存储里没有找到这次保存的数据");
      if (!generated || mine.username !== generated.username || mine.password !== generated.password) {
        throw new Error("读回的数据与刚生成的不一致");
      }
      row.saved = mine;
      log.info(`${inst.name}：已从本地读回（共 ${saved.length} 条）：用户名 ${mine.username}，字符串2 ${mask(mine.password)}，出口 IP ${mine.exit_ip}（${mine.exit_location}），保存于 ${mine.created}；与生成的一致`);
    });

    // 8. Type string 2 into both password boxes and press the button below them.
    if (!resume) await cage.step(`${inst.name}：填写密码并点击注册`, async () => {
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      const password = generated!.password;
      let s: any = null;
      for (let i = 0; i < 10 && passwordFields(s).length < 2; i++) {
        if (i) await cage.sleep(600);
        s = await call(cage, "browser_snapshot", T).catch(() => null);
      }
      const protonAssistEmail = recoveryCfg && generated?.username ? recoveryCfg.forUsername(generated.username) : "";
      const protonAssist = recoveryCfg && generated?.username
        ? createProtonEmailVerifier({
            cage,
            log,
            inst,
            tab: T.tab,
            label: `${inst.name}：`,
            username: generated.username,
            email: protonAssistEmail,
            mailAccount: recoveryCfg.mailAccount,
          })
        : undefined;
      if (s && VERIFICATION.test(s.text || "")) {
        row.afterRegister = describe(s, password, "verification");
        log.info(`${inst.name}：已在 Proton 的人机验证这一步，不再填写或点击`);
        row.verification = await awaitVerification(cage, log, inst, T.tab, "Proton", undefined, protonAssist, protonAssistEmail);
        return;
      }
      const fields = passwordFields(s);
      if (fields.length < 2) throw new Error("页面上没有两个密码框");
      for (const [n, field] of fields.slice(0, 2).entries()) {
        await act(cage, log, "browser_click", { ...T, x: field.x, y: field.y });
        await cage.sleep(200);
        await act(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
        await act(cage, log, "browser_type", { ...T, text: password });
        log.info(`${inst.name}：已在第 ${n + 1} 个密码框填入字符串2（${mask(password)}）`);
      }
      await cage.sleep(400);
      // The register button is the first button below the password boxes.
      s = await call(cage, "browser_snapshot", T);
      const lowest = Math.max(...passwordFields(s).map((f: any) => f.y));
      const button = s.elements
        .filter((e: any) => e.tag === "button" && e.y > lowest && !/显示密码|Show password/.test(e.label || ""))
        .sort((a: any, b: any) => a.y - b.y)[0];
      if (!button) throw new Error("密码框下面找不到注册按钮");
      log.info(`${inst.name}：点击注册按钮“${button.label}”（${button.x}, ${button.y}）`);
      await act(cage, log, "browser_click", { ...T, x: button.x, y: button.y });
      // Watch what happens next: Proton's human verification, a new page, or nothing.
      let after: any = s, outcome = "unchanged";
      for (let i = 0; i < 35 && outcome === "unchanged"; i++) {
        await cage.sleep(700);
        const p = await call(cage, "browser_snapshot", T).catch(() => null);
        if (!p) continue;
        after = p;
        if (VERIFICATION.test(p.text || "") || VERIFICATION.test(p.title || "")) outcome = "verification";
        else if (p.url !== s.url) outcome = "moved";
      }
      const shot = await cage.mcp.call("browser_screenshot", T);
      if (shot.images?.[0]) await saveArtifact(`after-register-${inst.name}.jpg`, shot.images[0]);
      row.afterRegister = describe(after, password, outcome);
      if (outcome === "verification") {
        log.info(`${inst.name}：Proton 要求人机验证（CAPTCHA 或邮箱验证）`);
        row.verification = await awaitVerification(cage, log, inst, T.tab, "Proton", undefined, protonAssist, protonAssistEmail);
      } else if (outcome === "moved") {
        log.info(`${inst.name}：点击注册后页面：${after.title}（${after.url}）`);
      } else {
        log.warn(`${inst.name}：点击注册后 25 秒内没有看到人机验证或新页面，截图已保存`);
      }
    });
    // 9. After the verification: tick "我明白…" and press "继续".
    if (!onNickname) await cage.step(`${inst.name}：勾选我明白并继续`, async () => {
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      let s: any = null;
      for (let i = 0; i < 40 && !(s && RECOVERY.test(s.text || "")); i++) {
        if (i) await cage.sleep(750);
        s = await call(cage, "browser_snapshot", T).catch(() => null);
      }
      if (!s || !RECOVERY.test(s.text || "")) throw new Error(`没有看到“保存您的恢复短语”页：${s?.title}（${s?.url}）`);
      if (!UNDERSTAND.test(s.text || "")) throw new Error("页面上没有“我明白…”这一项");
      const boxes = () => (s.elements || []).filter((e: any) => e.tag === "input" && e.type === "checkbox");
      if (boxes().length !== 1) throw new Error(`“我明白”的勾选框应有 1 个，页面上有 ${boxes().length} 个`);
      for (let attempt = 0; attempt < 3 && !boxes()[0].checked; attempt++) {
        const box = boxes()[0];
        log.info(`${inst.name}：勾选“我明白，如果丢失了恢复短语…”（${box.x}, ${box.y}）`);
        await act(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
        await cage.sleep(600);
        s = await call(cage, "browser_snapshot", T);
        if (boxes().length === 0) break;
      }
      if (boxes()[0] && !boxes()[0].checked) throw new Error("“我明白”没有勾选上");
      // "继续" only becomes clickable (and so shows in the snapshot) once ticked.
      let next: any = null;
      for (let i = 0; i < 10 && !next; i++) {
        if (i) { await cage.sleep(500); s = await call(cage, "browser_snapshot", T); }
        next = (s.elements || []).find((e: any) => e.tag === "button" && CONTINUE_LABEL.test(e.label || ""));
      }
      if (!next) throw new Error("勾选后找不到可点击的“继续”按钮");
      log.info(`${inst.name}：已勾选；点击“${next.label.trim()}”（${next.x}, ${next.y}）`);
      await act(cage, log, "browser_click", { ...T, x: next.x, y: next.y });
      let after: any = s;
      for (let i = 0; i < 30; i++) {
        await cage.sleep(700);
        const p = await call(cage, "browser_snapshot", T).catch(() => null);
        if (p && (!RECOVERY.test(p.text || "") || p.url !== s.url)) { after = p; await cage.sleep(1500); after = await call(cage, "browser_snapshot", T).catch(() => p); break; }
      }
      const shot = await cage.mcp.call("browser_screenshot", T);
      if (shot.images?.[0]) await saveArtifact(`after-continue-${inst.name}.jpg`, shot.images[0]);
      row.afterContinue = describe(after, generated?.password || "", "");
      if (after === s) throw new Error("点击“继续”后 20 秒内页面没有变化");
      const headline = (after.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      log.info(`${inst.name}：点击继续后页面：${after.title}（${after.url}）：${headline}`);
    });

    // 10. Type a random display name and press "继续".
    if (!onWelcome) await cage.step(`${inst.name}：填写昵称并继续`, async () => {
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      let s: any = null;
      for (let i = 0; i < 30 && !(s && NICKNAME.test(s.text || "")); i++) {
        if (i) await cage.sleep(700);
        s = await call(cage, "browser_snapshot", T).catch(() => null);
      }
      if (!s || !NICKNAME.test(s.text || "")) throw new Error(`没有看到“设置昵称”页：${s?.title}（${s?.url}）`);
      const inputs = (s.elements || []).filter((e: any) => e.tag === "input" && !e.secret && (!e.type || e.type === "text"));
      if (inputs.length !== 1) throw new Error(`“称呼”输入框应有 1 个，页面上有 ${inputs.length} 个`);
      const nickname = NICKNAMES[cage.random.int(NICKNAMES.length)];
      const field = inputs[0];
      await act(cage, log, "browser_click", { ...T, x: field.x, y: field.y });
      await cage.sleep(200);
      await act(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
      await act(cage, log, "browser_type", { ...T, text: nickname });
      await cage.sleep(400);
      s = await call(cage, "browser_snapshot", T);
      const typed = (s.elements || []).find((e: any) => e.tag === "input" && e.x === field.x && e.y === field.y);
      if (typed && typed.value !== undefined && typed.value !== nickname) throw new Error(`昵称框里是“${typed.value}”，不是“${nickname}”`);
      row.nickname = nickname;
      log.info(`${inst.name}：已在“称呼”框填入昵称 ${nickname}（${field.x}, ${field.y}）`);

      // Keep the nickname with the account it belongs to: this run's record,
      // or, for a run that resumed here, the instance's latest record.
      const { acc: nickAcc } = await mutateAccount(generated?.username, acc => {
        acc.nickname = nickname;
      });
      if (nickAcc) {
        log.info(`${inst.name}：昵称已保存到本地记录（用户名 ${nickAcc.username}）`);
      }

      const next = (s.elements || []).find((e: any) => e.tag === "button" && CONTINUE_LABEL.test(e.label || ""));
      if (!next) throw new Error("“设置昵称”页上找不到“继续”按钮");
      log.info(`${inst.name}：点击“${next.label.trim()}”（${next.x}, ${next.y}）`);
      await act(cage, log, "browser_click", { ...T, x: next.x, y: next.y });
      let after: any = s;
      for (let i = 0; i < 30; i++) {
        await cage.sleep(700);
        const p = await call(cage, "browser_snapshot", T).catch(() => null);
        if (p && (!NICKNAME.test(p.text || "") || p.url !== s.url)) { after = p; await cage.sleep(1500); after = await call(cage, "browser_snapshot", T).catch(() => p); break; }
      }
      const shot = await cage.mcp.call("browser_screenshot", T);
      if (shot.images?.[0]) await saveArtifact(`after-nickname-${inst.name}.jpg`, shot.images[0]);
      row.afterNickname = describe(after, generated?.password || "", "");
      if (after === s) throw new Error("点击“继续”后 20 秒内页面没有变化");
      const headline = (after.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      log.info(`${inst.name}：点击继续后页面：${after.title}（${after.url}）：${headline}`);
    });

    // 11. Click the Mail icon on the welcome page and check Proton Mail opens.
    if (!onMail) await cage.step(`${inst.name}：点击邮箱图标`, async () => {
      const T = { instance: inst.id, tab: row.signup?.tab || tab };
      let s: any = null;
      for (let i = 0; i < 30 && !isWelcome(s); i++) {
        if (i) await cage.sleep(700);
        s = await call(cage, "browser_snapshot", T).catch(() => null);
      }
      if (!isWelcome(s)) throw new Error(`没有看到带邮箱图标的“欢迎”页：${s?.title}（${s?.url}）`);
      const mail = s.elements.find((e: any) => e.tag === "a" && MAIL_LINK.test(e.label || ""));
      log.info(`${inst.name}：点击邮箱图标“${mail.label}”（${mail.x}, ${mail.y}）${mail.href ? " → " + mail.href : ""}`);
      const before = await call(cage, "browser_tabs", { instance: inst.id });
      const known = new Set((before.tabs || []).map((t: any) => t.id));
      await act(cage, log, "browser_click", { ...T, x: mail.x, y: mail.y });
      // Proton Mail may open in this tab or in a new one.
      let hit: any = null;
      for (let i = 0; i < 40 && !hit; i++) {
        await cage.sleep(750);
        const state = await call(cage, "browser_tabs", { instance: inst.id }).catch(() => null);
        hit = (state?.tabs || []).find((t: any) => (t.id === T.tab || !known.has(t.id)) && MAIL_HOST.test(hostOf(t.url)));
      }
      if (!hit) throw new Error("点击邮箱图标后 30 秒内没有打开 Proton Mail");
      if (hit.id !== T.tab) await act(cage, log, "browser_activate", { instance: inst.id, tab: hit.id });
      // Give the mailbox time to load before recording it.
      const M = { instance: inst.id, tab: hit.id };
      let p: any = null;
      for (let i = 0; i < 30; i++) {
        await cage.sleep(1000);
        p = await call(cage, "browser_snapshot", M).catch(() => null);
        if (p && (p.elements || []).length > 5 && (p.text || "").trim().length > 40) break;
      }
      await cage.sleep(1500);
      p = await call(cage, "browser_snapshot", M).catch(() => p);
      const shot = await cage.mcp.call("browser_screenshot", M);
      if (shot.images?.[0]) await saveArtifact(`mail-${inst.name}.jpg`, shot.images[0]);
      row.mail = { tab: hit.id, newTab: hit.id !== T.tab, ...describe(p || hit, generated?.password || "", "") };
      const headline = ((p?.text) || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      log.info(`${inst.name}：已打开 Proton Mail${hit.id !== T.tab ? "（新标签页）" : ""}：${p?.title || hit.title}（${p?.url || hit.url}）：${headline}`);
    });

    // 12. Step through Proton Mail's "欢迎使用" dialog until it closes.
    if (!known) await cage.step(`${inst.name}：关闭欢迎使用弹窗`, async () => {
      const M = { instance: inst.id, tab: row.mail?.tab || row.signup?.tab || tab };
      const buttons = (s: any) => ((s && s.elements) || []).filter((e: any) => e.tag === "button" && e.label);
      const dotsOf = (s: any) => buttons(s).filter((e: any) => PANEL_DOT.test(e.label));
      // The dialog's own button: one of WELCOME_NEXT, preferring the one in
      // the dialog (just above its panel dots, or where the last one was).
      const nextOf = (s: any, near: any) => {
        const dots = dotsOf(s);
        const anchor = dots.length
          ? { x: dots.reduce((n: number, d: any) => n + d.x, 0) / dots.length, y: dots[0].y }
          : near;
        if (!anchor) return null;
        // Without dots (the last panel), only a button where the last one was
        // counts, so nothing on the mailbox behind the dialog is clicked.
        const inDialog = dots.length
          // The dialog's button is centred over its dots, just above them
          // (the mailbox behind has its own "以后再说" nearby).
          ? (e: any) => Math.abs(e.x - anchor.x) < 40 && e.y < anchor.y && e.y > anchor.y - 300
          : (e: any) => Math.abs(e.x - anchor.x) < 40 && Math.abs(e.y - anchor.y) < 120;
        return buttons(s)
          .filter((e: any) => WELCOME_NEXT.test(e.label) && inDialog(e))
          .sort((a: any, b: any) => Math.abs(a.y - anchor.y) - Math.abs(b.y - anchor.y))[0] || null;
      };

      // The dialog appears a moment after the mailbox loads.
      let s: any = null, button: any = null;
      for (let i = 0; i < 10 && !button; i++) {
        if (i) await cage.sleep(1000);
        s = await call(cage, "browser_snapshot", M).catch(() => null);
        if (s && dotsOf(s).length) button = nextOf(s, null);
      }
      if (!button) {
        row.welcome = { shown: false };
        log.info(`${inst.name}：没有出现“欢迎使用”弹窗`);
        return;
      }
      log.info(`${inst.name}：出现“欢迎使用”弹窗（${dotsOf(s).length} 页）`);
      const clicked: string[] = [];
      let last: any = button;
      for (let n = 1; button; n++) {
        if (n > 12) throw new Error(`点了 ${n - 1} 次弹窗仍未关闭：${clicked.join(" → ")}`);
        const label = button.label.trim();
        log.info(`${inst.name}：弹窗第 ${n} 步：点击“${label}”（${button.x}, ${button.y}）`);
        await act(cage, log, "browser_click", { ...M, x: button.x, y: button.y });
        clicked.push(label);
        last = button;
        await cage.sleep(1200);
        s = await call(cage, "browser_snapshot", M);
        button = nextOf(s, last);
        // One more look after a moment: a panel may still be sliding in.
        if (!button && dotsOf(s).length) {
          await cage.sleep(1500);
          s = await call(cage, "browser_snapshot", M);
          button = nextOf(s, last);
          if (!button) {
            const near = buttons(s).filter((e: any) => !PANEL_DOT.test(e.label) && Math.abs(e.x - last.x) < 300 && Math.abs(e.y - last.y) < 400);
            throw new Error(`弹窗这一页没有可点的下一步按钮：${near.map((e: any) => e.label).join("、") || "(无)"}`);
          }
        }
      }
      const shot = await cage.mcp.call("browser_screenshot", M);
      if (shot.images?.[0]) await saveArtifact(`mail-after-welcome-${inst.name}.jpg`, shot.images[0]);
      if (dotsOf(s).length) throw new Error("弹窗仍然显示");
      row.welcome = { shown: true, clicked };
      log.info(`${inst.name}：“欢迎使用”弹窗已关闭，共点击 ${clicked.length} 次：${clicked.join(" → ")}；当前页面：${s.title}`);
    });

    // 13. Add and verify the recovery email.
    if (!row.recoveryEmail?.verified) await cage.step(`${inst.name}：添加并验证密保邮箱`, async () => sharedMailVerifyLock(async () => {
      const M = { instance: inst.id, tab: row.mail?.tab || row.signup?.tab || tab };
      const snap = () => call(cage, "browser_snapshot", M).catch(() => null);
      // waitFor polls the page until pick returns something.
      const waitFor = async (what: string, pick: (s: any) => any, tries = 20) => {
        for (let i = 0; i < tries; i++) {
          if (i) await cage.sleep(750);
          const s = await snap();
          const hit = s && pick(s);
          if (hit) return { s, hit };
        }
        throw new Error(`等不到${what}`);
      };
      const el = (s: any, test: (e: any) => boolean) => (s.elements || []).find(test);
      const click = async (what: string, e: any) => {
        log.info(`${inst.name}：点击“${what}”（${e.x}, ${e.y}）`);
        await act(cage, log, "browser_click", { ...M, x: e.x, y: e.y });
      };

      // The account on the page, and its string 2 for Proton's identity check.
      let s: any = await snap();
      if (!MAIL_HOST.test(hostOf(s?.url))) {
        log.info(`${inst.name}：先回到 Proton Mail 收件箱`);
        await call(cage, "browser_navigate", { ...M, url: MAIL_INBOX_URL });
      }
      const gear = await waitFor("Proton Mail 的设置按钮", (p) => el(p, (e) => e.tag === "button" && /打开\/关闭设置|Settings/.test(e.label || "")), 40);
      const saved = await loadAccounts();
      const targetUser = generated?.username || known?.username;
      const account = (targetUser ? saved.filter((r: any) => r.instance_id === inst.id && r.username === targetUser).pop() : null)
        || saved.filter((r: any) => r.instance_id === inst.id && (gear.s.text || "").includes(`${r.username}@proton.me`)).pop();
      if (!account) throw new Error("本地记录里没有页面上这个 Proton 账户");
      const activeUsername = account.username;
      log.info(`${inst.name}：当前账户 ${activeUsername}@proton.me（本地第 ${saved.indexOf(account) + 1} 条记录）`);

      // 设置 → 所有设置 → 恢复 → 邮箱验证
      // The gear is the rightmost "打开/关闭设置" in the top bar. The mailbox
      // shifts while it loads (banners come and go), so read it fresh and try
      // again if the settings panel does not open.
      const allLink = (p: any) => el(p, (e) => e.tag === "a" && /^\s*(所有设置|All settings)\s*$/.test(e.label || ""));
      let all: any = null;
      for (let attempt = 1; attempt <= 3 && !all; attempt++) {
        await cage.sleep(attempt === 1 ? 1500 : 1000);
        const p = await snap();
        const g = ((p && p.elements) || [])
          .filter((e: any) => e.tag === "button" && /打开\/关闭设置|Settings/.test(e.label || ""))
          .sort((a: any, b: any) => b.x - a.x)[0];
        if (!g) continue;
        await click("设置", g);
        all = await waitFor("“所有设置”", (q) => allLink(q), 8).catch(() => null);
        if (!all) log.warn(`${inst.name}：设置面板没有打开，重试`);
      }
      if (!all) throw new Error("等不到“所有设置”");
      await click("所有设置", all.hit);
      const rec = await waitFor("“恢复”", (p) => el(p, (e) => e.tag === "a" && /\/mail\/recovery$/.test(e.href || "")), 30);
      await click("恢复", rec.hit);
      const ev = await waitFor("“邮箱验证”", (p) => el(p, (e) => e.tag === "a" && /\/recovery\/email$/.test(e.href || "") && /邮箱验证|Email/.test(e.label || "")), 30);
      await click("邮箱验证", ev.hit);
      const box = await waitFor("密保邮箱输入框", (p) => /\/recovery\/email/.test(p.url || "") && el(p, (e) => e.tag === "input" && e.type === "email"), 30);

      const accountRecoveryEmail = recoveryCfg!.forUsername(activeUsername);
      const recoveryMailAccount = recoveryCfg!.mailAccount;
      // Proton saves the address, asks for the account password (string 2),
      // then asks "验证密保邮箱？" before it mails the link. Each round reads the
      // page and does the one thing it asks for, so a run can pick up anywhere.
      const btn = (p: any, re: RegExp) => el(p, (e) => e.tag === "button" && re.test(e.label || ""));
      let started = 0, done: string[] = [], current: any = box.s;
      for (let round = 0; !started; round++) {
        if (round >= 12) throw new Error(`邮箱验证没有发起：${done.join(" → ")}`);
        const p = round ? await snap() : current;
        if (!p) { await cage.sleep(750); continue; }
        const email = el(p, (e) => e.tag === "input" && e.type === "email");
        const pw = el(p, (e) => e.tag === "input" && e.secret);
        const confirm = btn(p, /^\s*(邮箱验证|Verify email)\s*$/);
        const add = btn(p, /^\s*(添加并验证|Add and verify)\s*$/);
        const verify = btn(p, /^\s*(验证|Verify)\s*$/);
        const changeBtn = btn(p, /^\s*(更改|Change|Edit)\s*$/);
        const set = !!changeBtn;
        if (pw) {
          await act(cage, log, "browser_click", { ...M, x: pw.x, y: pw.y });
          await cage.sleep(200);
          await act(cage, log, "browser_type", { ...M, text: account.password });
          log.info(`${inst.name}：“验证您的身份”：已填入 Proton 账户密码（字符串2 ${mask(account.password)}）`);
          const ok = btn(p, /^\s*(身份验证|Authenticate)\s*$/);
          if (!ok) throw new Error("“验证您的身份”里找不到“身份验证”按钮");
          await click(ok.label.trim(), ok);
          done.push("身份验证");
          const after = await waitFor("身份验证完成", (q) => !el(q, (e) => e.tag === "input" && e.secret) ? q : null, 30);
          const err = /密码错误|密码不正确|Incorrect password/.exec(after.s.text || "");
          if (err) throw new Error(`身份验证没有通过：${err[0]}`);
        } else if (confirm) {
          await click(confirm.label.trim(), confirm);
          done.push("邮箱验证");
          started = Date.now();
        } else if (set && email?.value && email.value !== accountRecoveryEmail) {
          await click(changeBtn!.label.trim(), changeBtn);
          done.push("更改");
        } else if (set && /已验证|Verified/.test(p.text || "") && !/未验证|Not verified|Unverified/.test(p.text || "")) {
          log.info(`${inst.name}：密保邮箱 ${accountRecoveryEmail} 已经验证过`);
          started = -1;
        } else if (set && verify) {
          await click("验证", verify);
          done.push("验证");
        } else if (!set && email && email.value !== accountRecoveryEmail) {
          await act(cage, log, "browser_click", { ...M, x: email.x, y: email.y });
          await cage.sleep(200);
          await act(cage, log, "browser_key", { ...M, key: "a", modifiers: ["ctrl"] });
          await act(cage, log, "browser_type", { ...M, text: accountRecoveryEmail });
          log.info(`${inst.name}：已填写密保邮箱 ${accountRecoveryEmail}`);
          done.push("填写邮箱");
        } else if (!set && add) {
          await click(add.label.trim(), add);
          done.push("添加并验证");
        }
        await cage.sleep(1200);
      }
      if (started < 0) {
        await mutateAccount(activeUsername, acc => {
          acc.recovery_email = accountRecoveryEmail;
          acc.recovery_email_verified = true;
          acc.recovery_email_checked_at = new Date().toISOString();
        });
        row.recoveryEmail = { email: accountRecoveryEmail, verified: true, already: true };
        return;
      }
      await cage.sleep(1500);
      s = await snap();
      const pageNote = emailSection(s, 6);
      log.info(`${inst.name}：已发起邮箱验证（${done.join(" → ")}）；页面：${pageNote}`);
      const shotSent = await cage.mcp.call("browser_screenshot", M);
      if (shotSent.images?.[0]) await saveArtifact(`recovery-email-sent-${inst.name}.jpg`, shotSent.images[0]);

      // Read Proton's verification mail from Cage's Gmail connection.
      cage.status(`正在 ${recoveryMailAccount} 里等待 ${accountRecoveryEmail} 的转发验证邮件…`);
      log.info(`${inst.name}：在 Gmail（${recoveryMailAccount}）里等待 ${accountRecoveryEmail} 的 Proton 验证邮件…`);
      let link = "", mail: any = null;
      while (!link) {
        if (Date.now() - started > VERIFY_MAIL_WAIT_MS) { cage.status(""); throw new Error(`${VERIFY_MAIL_WAIT_MS / 60000} 分钟内没有收到 Proton 的验证邮件`); }
        await cage.sleep(5000);
        const hit = await findProtonRecoveryVerifyLink(
          cage,
          recoveryMailAccount,
          accountRecoveryEmail,
          activeUsername,
          started,
          msg => log.warn(msg),
        );
        if (hit) { link = hit.link; mail = hit.mail; }
      }
      cage.status("");
      const shown = hideToken(link);
      log.info(`${inst.name}：收到验证邮件“${mail.subject}”（${mail.date}），验证链接 ${shown}`);

      // Open the link in the instance's browser, in a new tab.
      const opened = await call(cage, "browser_open", { instance: inst.id, url: link });
      const V = { instance: inst.id, tab: opened.id };
      await act(cage, log, "browser_activate", V);
      let v: any = null;
      for (let i = 0; i < 30; i++) {
        await cage.sleep(1000);
        v = await call(cage, "browser_snapshot", V).catch(() => null);
        if (v && (v.text || "").trim().length > 20 && !/加载中|Loading/.test(v.text || "")) break;
      }
      await cage.sleep(1500);
      v = await call(cage, "browser_snapshot", V).catch(() => v);
      const shot = await cage.mcp.call("browser_screenshot", V);
      if (shot.images?.[0]) await saveArtifact(`recovery-email-verified-${inst.name}.jpg`, shot.images[0]);
      const headline = (v?.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      log.info(`${inst.name}：已在实例浏览器打开验证链接：${v?.title}（${hideToken(v?.url || "")}）：${headline}`);

      // Check the result where it is shown: the 邮箱验证 settings page.
      await call(cage, "browser_navigate", { ...M, url: "https://account.proton.me/u/1/mail/recovery/email" });
      await act(cage, log, "browser_activate", M);
      const check = await waitFor("邮箱验证页", (p) => /\/recovery\/email/.test(p.url || "") && el(p, (e) => e.tag === "input" && e.type === "email") ? p : null, 30);
      await cage.sleep(1500);
      const final = (await snap()) || check.s;
      const status = emailSection(final, 4);
      const verified = /已验证|Verified/i.test(status) && !/未验证|Not verified|Unverified/i.test(status);
      const shotDone = await cage.mcp.call("browser_screenshot", M);
      if (shotDone.images?.[0]) await saveArtifact(`recovery-email-status-${inst.name}.jpg`, shotDone.images[0]);
      log.info(`${inst.name}：邮箱验证页现在显示：${status}`);

      await mutateAccount(activeUsername, acc => {
        acc.recovery_email = accountRecoveryEmail;
        acc.recovery_email_verified = verified;
        acc.recovery_email_checked_at = new Date().toISOString();
      });
      row.recoveryEmail = { email: accountRecoveryEmail, verified, status, mail: { subject: mail.subject, date: mail.date }, page: v ? { url: (v.url || "").split("?")[0], title: v.title, text: headline } : null };
      if (!verified) log.warn(`${inst.name}：邮箱验证页没有显示“已验证”，请查看截图`);
      else log.info(`${inst.name}：密保邮箱 ${accountRecoveryEmail} 已验证`);
      const pBundle = await exportSiteSession(cage, log, inst, M.tab, "proton");
      if (pBundle) {
        await saveAccountSession(cage, withStoreLock, activeUsername, "proton", pBundle).catch((e: any) =>
          log?.warn?.(`${inst.name}：保存 Proton 会话快照失败（不影响继续）：${e?.message || e}`),
        );
      }
    }));

    const targetUsername = generated?.username || known?.username;
    if (cfg.flowMode === "proton_only") {
      const saved = await loadAccounts();
      const account = pickAccountLocked(saved, targetUsername);
      if (!account) throw new Error("本地记录里没有这个 Proton 账户");
      row.account = {
        proton_email: `${account.username}@proton.me`,
        proton_username: account.username,
        proton_password: account.password,
        nickname: account.nickname,
        exit_ip: account.exit_ip,
        exit_location: account.exit_location,
        recovery_email: account.recovery_email,
        recovery_email_verified: account.recovery_email_verified,
        saved: account.created,
        run: account.run,
        instance: inst.name,
      };
      return row;
    }

    let mainStepIdx = 0;
    let mainHandoffCount = 0;
    let mainHandoffSub: "claude_onboarding" | "extract_session_key" | "" = "";
    const resolveMainStep = (target: string): { idx: number; sub?: "claude_onboarding" | "extract_session_key" | "" } => {
      const s = String(target || "").trim();
      if (s === "claude_login") return { idx: 0, sub: "" };
      if (s === "claude_onboarding") return { idx: 1, sub: "claude_onboarding" };
      if (s === "extract_session_key") return { idx: 1, sub: "extract_session_key" };
      if (s === "test_keys" || s === "verify_session_key" || s === "session_key") return { idx: 1, sub: "extract_session_key" };
      return { idx: 0, sub: "" };
    };
    while (mainStepIdx < 2) {
      try {
        if (mainStepIdx === 0) {
          // 14. claude.ai in the second web tab, signed in with the Proton address.
          await cage.step(`${inst.name}：用 Proton 邮箱登录 claude.ai`, async () => {
      if (!row.recoveryEmail?.verified) throw new Error("密保邮箱还没有确认绑定成功，不打开 claude.ai");
      const mailTab = row.mail?.tab || row.signup?.tab || tab;
      const P = { instance: inst.id, tab: mailTab };
      const saved = await loadAccounts();
      const account = (targetUsername ? pickAccountLocked(saved, targetUsername) : null)
        || saved.filter((r: any) => r.instance_id === inst.id && r.recovery_email === recoveryCfg!.forUsername(r.username || "")).pop();
      if (!account) throw new Error("本地记录里没有这个账户");
      const address = `${account.username}@proton.me`;

      // The second web tab, or a new one.
      await limitTabs(cage, log, inst, [mailTab]);
      const state = await call(cage, "browser_tabs", { instance: inst.id });
      const webTabs = (state.tabs || []).filter((t: any) => !t.kind || t.kind === "web");
      const second = webTabs.filter((t: any) => t.id !== mailTab)[0];
      let ctab: string;
      if (second) {
        ctab = second.id;
        if (CLAUDE_HOST.test(hostOf(second.url))) log.info(`${inst.name}：第二个标签页已经在 ${second.url}`);
        else {
          await call(cage, "browser_navigate", { instance: inst.id, tab: ctab, url: CLAUDE_URL });
          log.info(`${inst.name}：第二个标签页 ${second.url} → ${CLAUDE_URL}`);
        }
      } else {
        ctab = (await call(cage, "browser_open", { instance: inst.id, url: CLAUDE_URL })).id;
        log.info(`${inst.name}：没有第二个标签页，新开 ${CLAUDE_URL}`);
      }
      const C = { instance: inst.id, tab: ctab };
      await act(cage, log, "browser_activate", C);
      row.claude = { tab: ctab, address, checks: [] };
      const csnap = () => call(cage, "browser_snapshot", C).catch(() => null);
      const shotC = async (name: string) => {
        const shot = await cage.mcp.call("browser_screenshot", C);
        if (shot.images?.[0]) await saveArtifact(`${name}-${inst.name}.jpg`, shot.images[0]);
      };
      // settle waits for a loaded page; a human check found on the way is
      // handed to the person and waited for, then the page is read again.
      const settle = async (what: string, ready: (p: any) => boolean, tries = 40) => {
        for (let i = 0; i < tries; i++) {
          if (i) await cage.sleep(1000);
          const p = await csnap();
          if (!p || !(p.text || "").trim()) continue;
          if (CLAUDE_CHECK(p)) {
            // Cloudflare often clears itself in a few seconds; hand it over only if it stays.
            await cage.sleep(6000);
            const again = await csnap();
            if (again && CLAUDE_CHECK(again)) {
              log.info(`${inst.name}：claude.ai 要求人机验证（${again.title}）`);
              await shotC("claude-check");
              row.claude.checks.push(await awaitVerification(cage, log, inst, ctab, "claude.ai", CLAUDE_CHECK));
              await act(cage, log, "browser_activate", C);
            }
            i = 0;
            continue;
          }
          if (ready(p)) return p;
        }
        const rec = await aiRecoverStep({
          cage,
          log,
          inst,
          tab: ctab,
          goal: what,
          expected: `达成“${what}”预期状态`,
          errorText: `等不到${what}`,
          checkReady: ready,
          cfg: aiCfg,
          userPrompt: aiUserPrompt,
          permissionManager: aiPermissionManager,
          taskContext: buildTaskContext({
            action: "register-batch",
            stepName: what,
            pipelineSteps: REGISTER_PIPELINE_STEPS,
            currentStep: what,
            account: row,
            username: generated?.username || known?.username || "",
            tabs: { proton: row.mail?.tab || row.signup?.tab, claude: ctab, active: ctab },
          }),
          appTools: createAccountAppTools({
            cage,
            log,
            inst,
            defaultTab: ctab,
            username: generated?.username || known?.username || "",
            getAccount: async () => (await loadAccounts()).pop() || row,
            deleteAccount: reason => deleteAccount(generated?.username || known?.username || "", reason),
          }),
          onEscalateToUser: createEscalateToUserHandler({ cage, humanLock: sharedHumanLock, label: inst.name }),
        });
        if (rec.outcome === "need_human") {
          row.claude.checks.push(await awaitVerification(cage, log, inst, ctab, "claude.ai", q => !ready(q)));
          await act(cage, log, "browser_activate", C);
          return (await csnap()) || rec.snapshot;
        }
        if (rec.outcome === "user_choice") {
          throw new UserChoiceSignal(rec.choice, rec.reason);
        }
        if (rec.outcome === "handoff_step") {
          throw new HandoffStepSignal(rec.resumeAtStep, rec.statePatch, rec.reason);
        }
        if (rec.outcome === "record_and_skip") {
          throw new RecordAndSkipSignal(rec);
        }
        return rec.snapshot;
      };
      const emailInput = (p: any) => (p.elements || []).find((e: any) => e.tag === "input" && (e.type === "email" || /mail|メール|邮箱|郵件/i.test(e.label || "")));
      const signedIn = (p: any) => CLAUDE_HOST.test(hostOf(p.url)) && !/\/(login|magic-link|verify)/.test(p.url || "") && !emailInput(p);

      let p = await settle("claude.ai 登录页", (q) => !!emailInput(q) || signedIn(q));
      if (signedIn(p)) { log.info(`${inst.name}：claude.ai 已经登录：${p.title}（${p.url}）`); row.claude.signedIn = true; await shotC("claude"); return; }

      // Type the Proton address and press the email button under it.
      const box = emailInput(p);
      await act(cage, log, "browser_click", { ...C, x: box.x, y: box.y });
      await cage.sleep(200);
      await act(cage, log, "browser_key", { ...C, key: "a", modifiers: ["ctrl"] });
      await act(cage, log, "browser_type", { ...C, text: address });
      log.info(`${inst.name}：已在 claude.ai 填入邮箱 ${address}（${box.x}, ${box.y}）`);
      await cage.sleep(500);
      p = (await csnap()) || p;
      const go = (p.elements || [])
        .filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label && !/Google|Apple|SSO|SAML|Microsoft/i.test(e.label))
        .sort((a: any, b: any) => a.y - b.y)[0];
      if (!go) throw new Error("邮箱输入框下面找不到继续按钮");
      log.info(`${inst.name}：点击“${go.label}”（${go.x}, ${go.y}）`);
      let sentAt = Date.now();
      await act(cage, log, "browser_click", { ...C, x: go.x, y: go.y });

      // Claude now mails a sign-in link (and on some pages asks for a code).
      p = await settle("发送登录邮件后的页面", (q) => !emailInput(q) || q.url !== p.url || /check|確認|查收|检查/i.test(q.text || ""), 30);
      const note = (p.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 5).join(" / ");
      log.info(`${inst.name}：claude.ai：${note}`);
      await shotC("claude-sent");
      if (signedIn(p)) { row.claude.signedIn = true; log.info(`${inst.name}：claude.ai 已登录`); return; }

      // Read the mail in Proton Mail: newest message from Anthropic/Claude,
      // shown as HTML source so the link is readable (the message itself
      // renders in a frame the snapshot cannot see).
      cage.status(`正在 ${address} 的 Proton 收件箱里等待 Claude 的登录邮件…`);
      log.info(`${inst.name}：在 Proton 收件箱（第一个标签页）里等待 Claude 的登录邮件…`);
      let link = "", code = "", subject = "";
      let checkedRecoveryRetry = false;
      for (let tries = 0; !link && !code; tries++) {
        if (Date.now() - sentAt > CLAUDE_MAIL_WAIT_MS) {
          if (checkedRecoveryRetry) {
            cage.status("");
            throw new Error(`${CLAUDE_MAIL_WAIT_MS / 60000} 分钟内 Proton 收件箱没有收到 Claude 的登录邮件（已检查恢复邮箱并重发）`);
          }
          checkedRecoveryRetry = true;
          log.warn(`${inst.name}：等待 Claude 登录邮件超时，先检查 Proton 恢复邮箱状态…`);
          await sharedMailVerifyLock(async () => {
            const retryRecoveryEmail = recoveryCfg ? recoveryCfg.forUsername(account.username) : (account.recovery_email || "");
            const retryMailAccount = recoveryCfg ? recoveryCfg.mailAccount : "";
            if (!retryRecoveryEmail || !retryMailAccount) return;
            await call(cage, "browser_navigate", { ...P, url: "https://account.proton.me/u/1/mail/recovery/email" }).catch(() => null);
            await cage.sleep(2500);
            const rp = await call(cage, "browser_snapshot", P).catch(() => null);
            const recOk = /已验证|Verified/i.test(rp?.text || "") && !/未验证|Not verified|Unverified/i.test(rp?.text || "");
            log.info(`${inst.name}：恢复邮箱页面状态=${recOk ? "已验证" : "未验证或未绑定"}`);
            if (!recOk) {
              const inp = (rp?.elements || []).find((e: any) => e.tag === "input" && e.type === "email");
              if (inp && inp.value !== retryRecoveryEmail) {
                await act(cage, log, "browser_click", { ...P, x: inp.x, y: inp.y });
                await act(cage, log, "browser_key", { ...P, key: "a", modifiers: ["ctrl"] });
                await act(cage, log, "browser_type", { ...P, text: retryRecoveryEmail });
                await cage.sleep(600);
              }
              const pwInp = (rp?.elements || []).find((e: any) => e.tag === "input" && e.secret);
              if (pwInp && account.password) {
                await act(cage, log, "browser_click", { ...P, x: pwInp.x, y: pwInp.y });
                await act(cage, log, "browser_type", { ...P, text: String(account.password) });
                const authBtn = (rp?.elements || []).find((e: any) => e.tag === "button" && /^\s*(身份验证|Authenticate)\s*$/.test(e.label || ""));
                if (authBtn) await act(cage, log, "browser_click", { ...P, x: authBtn.x, y: authBtn.y });
              }
              const vBtn = (rp?.elements || []).find((e: any) => e.tag === "button" && /^\s*(邮箱验证|Verify email|添加并验证|Add and verify|验证|Verify)\s*$/.test(e.label || ""));
              if (vBtn) {
                const vStarted = Date.now();
                await act(cage, log, "browser_click", { ...P, x: vBtn.x, y: vBtn.y });
                for (let waitV = 0; waitV < 20; waitV++) {
                  await cage.sleep(4500);
                  const hit = await findProtonRecoveryVerifyLink(cage, retryMailAccount, retryRecoveryEmail, account.username, vStarted);
                  const vLink = hit?.link || "";
                  if (vLink) {
                    const vtab = await call(cage, "browser_open", { instance: inst.id, url: vLink }).catch(() => null);
                    await cage.sleep(3000);
                    if (vtab?.id) await call(cage, "browser_close", { instance: inst.id, tab: vtab.id }).catch(() => null);
                    break;
                  }
                }
              }
            }
          });
          await act(cage, log, "browser_activate", C);
          await call(cage, "browser_navigate", { ...C, url: CLAUDE_URL }).catch(() => null);
          const rp = await settle("claude.ai 重发登录页", q => !!emailInput(q) || signedIn(q), 25);
          if (signedIn(rp)) { row.claude.signedIn = true; return; }
          const rbox = emailInput(rp);
          if (rbox) {
            await act(cage, log, "browser_click", { ...C, x: rbox.x, y: rbox.y });
            await act(cage, log, "browser_key", { ...C, key: "a", modifiers: ["ctrl"] });
            await act(cage, log, "browser_type", { ...C, text: address });
            const rp2 = (await csnap()) || rp;
            const rgo = (rp2.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > rbox.y && e.label && !/Google|Apple|SSO|SAML|Microsoft/i.test(e.label)).sort((a: any, b: any) => a.y - b.y)[0];
            if (rgo) {
              sentAt = Date.now();
              await act(cage, log, "browser_click", { ...C, x: rgo.x, y: rgo.y });
              await settle("重发登录邮件后的页面", q => !emailInput(q) || /check|確認|查收|检查/i.test(q.text || ""), 25);
            }
          }
          continue;
        }
        await call(cage, "browser_navigate", { ...P, url: MAIL_INBOX_URL });
        await cage.sleep(5000);
        const inbox = await call(cage, "browser_snapshot", P).catch(() => null);
        if (!inbox) continue;
        // Each row starts with its "星标会话" button; the text between two of
        // them is that row's sender, subject and time.
        const stars = (inbox.elements || []).filter((e: any) => e.tag === "button" && /^星标会话|^Star conversation/.test(e.label || ""));
        const rows = (inbox.text || "").split(/星标会话|Star conversation/).slice(1);
        const at = rows.findIndex((r: string) => CLAUDE_MAIL.test(r));
        if (at < 0 || !stars[at]) { await cage.sleep(5000); continue; }
        subject = rows[at].split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 4).join(" / ");
        log.info(`${inst.name}：收到 Claude 的邮件：${subject}`);
        // Input only reaches the tab the browser is showing.
        await act(cage, log, "browser_activate", P);
        await cage.sleep(800);
        await act(cage, log, "browser_click", { ...P, x: 700, y: stars[at].y });
        await cage.sleep(3000);
        const opened = await call(cage, "browser_snapshot", P);
        const more = (opened.elements || []).find((e: any) => e.tag === "button" && /^\s*(更多选项|More options)\s*$/.test(e.label || ""));
        if (!more) throw new Error("打开邮件后找不到“更多选项”");
        await act(cage, log, "browser_click", { ...P, x: more.x, y: more.y });
        await cage.sleep(1000);
        const menu = await call(cage, "browser_snapshot", P);
        const html = (menu.elements || []).find((e: any) => e.tag === "button" && /^\s*(查看 HTML|View HTML)\s*$/.test(e.label || ""));
        if (!html) throw new Error("“更多选项”里找不到“查看 HTML”");
        await act(cage, log, "browser_click", { ...P, x: html.x, y: html.y });
        await cage.sleep(2000);
        const source = (await call(cage, "browser_snapshot", P)).text || "";
        const links = (source.match(/https:\/\/[^\s"'<>]+/g) || []).map((u: string) => u.replace(/&amp;/g, "&").replace(/[.,;)]+$/, ""));
        link = links.find((u: string) => CLAUDE_HOST.test(hostOf(u)) && /magic|verify|login|auth|token/i.test(u)) || "";
        if (!link) code = (/(?:code|コード|验证码|驗證碼)[^0-9]{0,40}(\d{6})/i.exec(source) || [])[1] || "";
        if (!link && !code) throw new Error("Claude 的邮件里找不到登录链接或验证码");
      }
      cage.status("");
      row.claude.mail = subject;
      await act(cage, log, "browser_activate", C);

      if (link) {
        log.info(`${inst.name}：从邮件取到登录链接 ${hideToken(link)}，在第二个标签页打开`);
        await call(cage, "browser_navigate", { ...C, url: link });
      } else {
        log.info(`${inst.name}：从邮件取到验证码 ${code.slice(0, 2)}****，填入 claude.ai`);
        const q = await csnap();
        const input = (q?.elements || []).find((e: any) => e.tag === "input" && !e.secret && e.type !== "email" && e.type !== "checkbox");
        if (!input) throw new Error("claude.ai 页面上没有填验证码的输入框");
        await act(cage, log, "browser_click", { ...C, x: input.x, y: input.y });
        await act(cage, log, "browser_type", { ...C, text: code });
        await act(cage, log, "browser_key", { ...C, key: "Enter" });
      }
      p = await settle("登录后的 claude.ai", (q) => signedIn(q) || /onboarding|年龄|age|お名前|name/i.test(q.url + " " + (q.text || "")), 40);
      await cage.sleep(1500);
      p = (await csnap()) || p;
      await shotC("claude-signed-in");
      row.claude.signedIn = signedIn(p);
      row.claude.page = { url: hideToken(p.url || ""), title: p.title };
      const head = (p.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
      log.info(`${inst.name}：claude.ai 登录后：${p.title}（${hideToken(p.url || "")}）：${head}`);
      await mutateAccount(account.username, acc => {
        acc.claude = { signed_in_at: new Date().toISOString(), page: row.claude.page };
      });
    });
          mainStepIdx = 1;
          continue;
        }

        if (mainStepIdx === 1) {
          const curSub = mainHandoffSub;
          mainHandoffSub = "";
          // 15. Finish claude.ai's account page, read the Claude Session Key, keep it
          //     with the Proton sign-up data and show everything in the window.
          await cage.step(`${inst.name}：创建 Claude 账户并获取 Session Key`, async () => {
            if (!row.claude?.signedIn && curSub !== "extract_session_key" && curSub !== "claude_onboarding") {
              throw new Error("claude.ai 还没有登录");
            }
            const C = { instance: inst.id, tab: row.claude.tab };
            const csnap = () => call(cage, "browser_snapshot", C).catch(() => null);
            const headOf = (p: any) => (p?.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
            const shotC = async (name: string) => {
              const shot = await cage.mcp.call("browser_screenshot", C);
              if (shot.images?.[0]) await saveArtifact(`${name}-${inst.name}.jpg`, shot.images[0]);
            };
            await act(cage, log, "browser_activate", C);
            let p: any = await csnap();

            // claude.ai's first pages, one round per page: terms (tick every box,
            // アカウントを作成), plan (the free one), then whatever else it asks,
            // until the chat box shows. Human checks go to the person.
            const btnOf = (q: any, re: RegExp) => (q?.elements || []).find((e: any) => (e.tag === "button" || e.type === "button" || e.type === "submit") && re.test(e.label || ""));
            // The chat box: a contenteditable element (or textarea) named for the
            // prompt; the snapshot lists it with its aria-label or placeholder.
            const composer = (q: any) => (q?.elements || []).find((e: any) =>
              !["a", "button", "input"].includes(e.tag) && e.type !== "button" &&
              /話しかけ|プロンプト|prompt|How can I help|返信|Reply|聞いて|メッセージを|message|输入|Write/i.test(e.label || ""));
            const pages: string[] = [];
            let lastShape = "", same = 0;
            for (let round = 0; curSub !== "extract_session_key"; round++) {
        if (round >= 40) throw new Error(`claude.ai 的引导页没有走完：${pages.join(" → ")}；当前：${headOf(p)}`);
        await cage.sleep(round ? 1500 : 0);
        p = (await csnap()) || p;
        if (!(p?.text || "").trim()) continue;
        if (CLAUDE_CHECK(p)) {
          await cage.sleep(6000);
          const again = await csnap();
          if (again && CLAUDE_CHECK(again)) {
            log.info(`${inst.name}：claude.ai 要求人机验证（${again.title}）`);
            await shotC("claude-check");
            (row.claude.checks ||= []).push(await awaitVerification(cage, log, inst, row.claude.tab, "claude.ai", CLAUDE_CHECK));
            await act(cage, log, "browser_activate", C);
          }
          continue;
        }
        if (!/\/onboarding/.test(p.url || "") && composer(p)) break;
        const shape = `${p.url}|${(p.elements || []).map((e: any) => e.label).join(",")}`;
        same = shape === lastShape ? same + 1 : 0;
        lastShape = shape;
        if (same >= 1 && same < 6) continue; // the page has not moved on yet

        const boxes = (p.elements || []).filter((e: any) => e.type === "checkbox");
        const create = btnOf(p, /アカウントを作成|Create account|创建账户|建立帳戶/i);
        const free = btnOf(p, /^\s*(Claude を無料で使う|Use Claude for free|Start with Free|Continue with Free|免费使用 Claude|無料で始める)\s*$/i);
        const next = btnOf(p, /^\s*(続ける|続行|次へ|始めましょう|はじめる|始める|Continue|Next|Let's go|Get started|继续|下一步|开始)\s*$/i);
        const skip = (p.elements || []).find((e: any) => e.tag !== "input" && /^\s*(スキップ|Skip|跳过|略過|後で|後で設定する|今はしない|Not now|Maybe later|Set up later|Do this later|稍后设置)\s*$/i.test(e.label || ""));
        const askName = (p.elements || []).find((e: any) => (e.tag === "input" || e.tag === "textarea") && !e.secret && e.type !== "checkbox" && /お名前|名前|your name|What should|怎么称呼|名字/i.test(e.label || ""));
        if (boxes.length && create) {
          log.info(`${inst.name}：Claude 账户页有 ${boxes.length} 个勾选框，全部勾选`);
          for (let n = 0; n < boxes.length; n++) {
            // A custom checkbox reports its state only with a current browser
            // agent. Without it the state is unknown, and one click would flip
            // a box that is already ticked, so such a box is clicked once.
            const box = (q: any) => (q.elements || []).filter((e: any) => e.type === "checkbox")[n];
            const known = box(p).checked !== undefined;
            for (let attempt = 0; attempt < (known ? 3 : 1) && box(p).checked !== true; attempt++) {
              await act(cage, log, "browser_click", { ...C, x: box(p).x, y: box(p).y });
              await cage.sleep(500);
              p = (await csnap()) || p;
            }
            if (known && !box(p).checked) throw new Error(`第 ${n + 1} 个勾选框没有勾上`);
            log.info(`${inst.name}：第 ${n + 1} 个勾选框已勾选（${box(p).x}, ${box(p).y}${known ? "，已读回确认" : "，状态不可读，点击了一次"}）`);
          }
          await shotC("claude-terms-ticked");
          const go = btnOf(p, /アカウントを作成|Create account|创建账户|建立帳戶/i);
          log.info(`${inst.name}：点击“${go.label.trim()}”（${go.x}, ${go.y}）`);
          await act(cage, log, "browser_click", { ...C, x: go.x, y: go.y });
          pages.push("条款");
        } else if (free) {
          await shotC("claude-plans");
          log.info(`${inst.name}：计划选择页：点击免费计划“${free.label.trim()}”（${free.x}, ${free.y}）`);
          await act(cage, log, "browser_click", { ...C, x: free.x, y: free.y });
          pages.push("免费计划");
        } else if (skip) {
          // Offers (desktop app download and the like) are skipped.
          log.info(`${inst.name}：引导页“${headOf(p).slice(0, 40)}”：点击“${skip.label.trim()}”`);
          await act(cage, log, "browser_click", { ...C, x: skip.x, y: skip.y });
          pages.push(skip.label.trim());
        } else if (next) {
          // A page asking for a name gets the Proton nickname.
          const name = (p.elements || []).find((e: any) => (e.tag === "input" || e.tag === "textarea") && !e.secret && e.type !== "checkbox" && !e.value);
          if (name) {
            const saved = await loadAccounts();
            const nick = pickRandomNickname(cage, saved.filter((r: any) => `${r.username}@proton.me` === row.claude.address).pop()?.nickname);
            await act(cage, log, "browser_click", { ...C, x: name.x, y: name.y });
            await act(cage, log, "browser_type", { ...C, text: nick });
            log.info(`${inst.name}：引导页“${headOf(p).slice(0, 40)}”：填入 ${nick}`);
            await cage.sleep(400);
          }
          log.info(`${inst.name}：引导页“${headOf(p).slice(0, 60)}”：点击“${next.label.trim()}”`);
          await act(cage, log, "browser_click", { ...C, x: next.x, y: next.y });
          pages.push(next.label.trim());
        } else if (askName && !askName.value) {
          // "お名前を教えてください": its 続ける appears once a name is typed.
          const saved = await loadAccounts();
          const nick = pickRandomNickname(cage, saved.filter((r: any) => `${r.username}@proton.me` === row.claude.address).pop()?.nickname);
          await act(cage, log, "browser_click", { ...C, x: askName.x, y: askName.y });
          await act(cage, log, "browser_type", { ...C, text: nick });
          log.info(`${inst.name}：引导页“${headOf(p).slice(0, 30)}”：填入昵称 ${nick}`);
          pages.push(`名字 ${nick}`);
          same = 0; lastShape = "";
        } else if (same >= 6) {
          await shotC("claude-stuck");
          const labels = (p.elements || []).map((e: any) => e.label).filter(Boolean).slice(0, 12).join("、");
          throw new Error(`claude.ai 停在一个不认识的页面：${headOf(p)}；可点：${labels}`);
        }
      }
      await shotC("claude-account");
      log.info(`${inst.name}：已进入 Claude：${p?.title}（${hideToken(p?.url || "")}）${pages.length ? "；经过：" + pages.join(" → ") : ""}`);

      // Send "hello" once per account and wait for Claude's answer.
      const savedNow = await loadAccounts();
      const mine = savedNow.filter((r: any) => `${r.username}@proton.me` === row.claude.address).pop();
      if (mine?.claude_hello_sent_at) {
        log.info(`${inst.name}：这个账户已在 ${mine.claude_hello_sent_at} 发过 hello，不再重复发送`);
      } else {
        const box = composer(p);
        await act(cage, log, "browser_click", { ...C, x: box.x, y: box.y });
        await cage.sleep(300);
        await act(cage, log, "browser_type", { ...C, text: "hello" });
        await cage.sleep(400);
        await act(cage, log, "browser_key", { ...C, key: "Enter" });
        const sentAt = new Date().toISOString();
        log.info(`${inst.name}：已在 Claude 输入框（${box.x}, ${box.y}）发送“hello”`);
        let reply = "";
        for (let i = 0; i < 60 && !reply; i++) {
          await cage.sleep(1500);
          const q = await csnap();
          if (!q || !/\/chat\//.test(q.url || "")) continue;
          const busy = btnOf(q, /停止|Stop/i);
          const lines = (q.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean);
          const at = lines.lastIndexOf("hello");
          const after = at >= 0 ? lines.slice(at + 1).filter((l: string) => l.length > 3 && !/^(Claude の応答|あなたの入力|コピー|Copy|再試行|Retry|編集|Edit|返信|Reply|Claude は AI|Claude can make mistakes)/i.test(l)) : [];
          if (!busy && after.length && i > 1) reply = after.slice(0, 3).join(" / ");
          p = q;
        }
        await shotC("claude-hello");
        if (!reply) throw new Error(`发送 hello 后 90 秒内没有看到 Claude 的回复：${headOf(p)}`);
        log.info(`${inst.name}：Claude 回复：${reply}（${hideToken(p.url || "")}）`);
        if (mine) {
          const chatUrl = p.url;
          await mutateAccount(mine.username, acc => {
            acc.claude_hello_sent_at = sentAt;
            acc.claude_hello_reply = reply;
            acc.claude_chat_url = chatUrl;
          });
        }
        row.claude.hello = { reply, url: p.url };
      }

      // The Session Key is the site's "sessionKey" cookie (HttpOnly, so the
      // page cannot read it; the browser's cookie manager can). Its value is
      // never written to the log.
      let value = "", keyInfo: any = null;
      for (let i = 0; i < 10 && !value; i++) {
        if (i) await cage.sleep(1500);
        const list = await call(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: row.claude.tab, mode: "list", scope: "site", query: "sessionKey" } });
        keyInfo = (list.cookies || []).find((c: any) => c.name === "sessionKey" && /(^|\.)claude\.ai$/.test(c.domain));
        if (!keyInfo) continue;
        const d = await call(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: row.claude.tab, mode: "details", scope: "site", query: "sessionKey", cookieKey: keyInfo.key } });
        value = d.value || "";
      }
      if (!value) throw new Error("读不到 claude.ai 的 sessionKey Cookie");
      log.info(`${inst.name}：已取得 Claude Session Key（${value.length} 个字符，${value.slice(0, 14)}…；${keyInfo.expires ? "有效期至 " + new Date(keyInfo.expires * 1000).toISOString() : "会话 Cookie"}）`);

      // Keep it with the Proton sign-up record.
      const matchedUser = row.claude.address.split("@")[0];
      const { acc: account, total } = await mutateAccount(matchedUser, (acc, saved) => {
        acc.claude_email = row.claude.address;
        acc.claude_session_key = value;
        acc.claude_session_key_expires = keyInfo.expires ? new Date(keyInfo.expires * 1000).toISOString() : null;
        acc.claude_session_key_saved_at = new Date().toISOString();
        const usedIP = String(acc.exit_ip || (inst.proxy && exitIPByProxy.get(inst.proxy)) || "").trim();
        if (usedIP) {
          acc.exit_ip = usedIP;
          acc.claude_exit_ip = usedIP;
        }
        acc.last_ip_used_at = new Date().toISOString();
        delete acc.last_error;
        delete acc.fault_category;
        delete acc.fault_at;
        if (acc.check_state === "异常") {
          delete acc.check_state;
          delete acc.check_error;
        }
        void saved;
      });
      if (account && (account.claude_exit_ip || account.exit_ip)) {
        await withStoreLock(async () => {
          const hist: any[] = (await cage.store.get("ip_usage_history")) || [];
          hist.push({
            ip: account.claude_exit_ip || account.exit_ip,
            instance_id: inst.id,
            instance: inst.name,
            proxy_id: inst.proxy || "",
            username: account.username,
            action: "test",
            ok: true,
            at: new Date().toISOString(),
          });
          await cage.store.set("ip_usage_history", pruneIPUsageHistory(hist, 7));
        });
      }
      if (!account) throw new Error("本地记录里没有这个 Proton 账户");
      if (cfg.testAfter) {
        try {
          const testedCopy = { ...account };
          await testKeys(cage, log, [testedCopy]);
          await mutateAccount(account.username, acc => {
            Object.assign(acc, testedCopy);
          });
          Object.assign(account, testedCopy);
        } catch (err: any) {
          log.warn(`${inst.name}：自动检测 Session Key 失败（账号已保存）：${err?.message || err}`);
        }
      }
      await saveArtifact(`account-${inst.name}.json`, account);
      const back = (await loadAccounts()).filter((r: any) => r.run === account.run && r.username === account.username).pop();
      if (back?.claude_session_key !== value) throw new Error("读回的 Session Key 与取得的不一致");
      log.info(`${inst.name}：Session Key 已和 Proton 注册数据保存在一起（本地第 ${total} 条）；读回一致`);
      const claudeBundle = await exportSiteSession(cage, log, inst, row.claude.tab, "claude");
      if (claudeBundle) {
        await saveAccountSession(cage, withStoreLock, account.username, "claude", claudeBundle).catch((e: any) =>
          log?.warn?.(`${inst.name}：保存 Claude 会话快照失败（不影响继续）：${e?.message || e}`),
        );
      }
      const protonTabForExport = row.mail?.tab || row.signup?.tab || tab;
      if (protonTabForExport) {
        const protonBundle = await exportSiteSession(cage, log, inst, protonTabForExport, "proton");
        if (protonBundle) {
          await saveAccountSession(cage, withStoreLock, account.username, "proton", protonBundle).catch((e: any) =>
            log?.warn?.(`${inst.name}：保存 Proton 会话快照失败（不影响继续）：${e?.message || e}`),
          );
        }
      }

      // Everything about this account, in full, for the window.
      row.account = {
        proton_email: `${account.username}@proton.me`,
        proton_username: account.username,
        proton_password: account.password,
        nickname: account.nickname,
        exit_ip: account.exit_ip,
        exit_location: account.exit_location,
        recovery_email: account.recovery_email,
        recovery_email_verified: account.recovery_email_verified,
        claude_email: account.claude_email,
        claude_session_key: account.claude_session_key,
        claude_session_key_expires: account.claude_session_key_expires,
        saved: account.created,
        run: account.run,
        instance: inst.name,
      };
    });
          mainStepIdx = 2;
        }
      } catch (err: any) {
        if (err instanceof HandoffStepSignal && mainHandoffCount < 4) {
          mainHandoffCount += 1;
          const activeUser = generated?.username || known?.username;
          if (activeUser && err.statePatch && typeof err.statePatch === "object") {
            await mutateAccount(activeUser, acc => {
              for (const k of ["proton_status", "claude_status", "check_state", "check_error", "last_error", "fault_category"]) {
                if (typeof err.statePatch?.[k] === "string") acc[k] = err.statePatch[k];
              }
            }).catch(() => null);
          }
          const resolved = resolveMainStep(err.resumeAtStep);
          mainHandoffSub = resolved.sub || "";
          mainStepIdx = resolved.idx;
          log.info(`${inst.name}：[AI 交还步骤 #${mainHandoffCount}] 目标=${err.resumeAtStep}（${err.reason}），继续执行后续步骤`);
          continue;
        }
        throw err;
      }
    }
    return row;
      } catch (err: any) {
        const activeUser = generated?.username || known?.username;
        if (err instanceof RecordAndSkipSignal) {
          if (activeUser) {
            await mutateAccount(activeUser, acc => {
              acc.last_error = err.detail;
              acc.fault_category = err.faultCategory;
              acc.fault_at = new Date().toISOString();
              acc.check_state = acc.check_state || (err.status === "skipped" ? "已跳过" : "异常");
              acc.check_error = err.detail;
            }).catch(() => null);
          }
          log.warn(`${inst.name}：[AI 自主记录并跳过] (${err.faultCategory})：${err.detail}`);
          return { slot: ctx.slotIndex, instance_slot: ctx.instanceSlot, instance: inst.name, id: inst.id, username: activeUser || "", action: "skipped", skipped: true, reason: err.detail };
        }
        if (err instanceof UserChoiceSignal) {
          if (err.choice === "delete" && activeUser) {
            await deleteAccount(activeUser, err.reason || "用户决策删除");
            log.info(`${inst.name}：按用户决策已从账号管理中删除 ${activeUser}（已记入「已删除记录」）`);
            return { slot: ctx.slotIndex, instance_slot: ctx.instanceSlot, instance: inst.name, id: inst.id, username: activeUser, action: "deleted", skipped: true };
          }
          if (err.choice === "skip" && activeUser) {
            await mutateAccount(activeUser, acc => {
              acc.last_error = err.reason || "用户选择跳过";
              acc.fault_category = "user_skipped";
              acc.fault_at = new Date().toISOString();
              acc.check_state = acc.check_state || "已跳过";
              acc.check_error = acc.last_error;
            }).catch(() => null);
            log.info(`${inst.name}：按用户决策跳过 ${activeUser}`);
            return { slot: ctx.slotIndex, instance_slot: ctx.instanceSlot, instance: inst.name, id: inst.id, username: activeUser, action: "skipped", skipped: true };
          }
        }
        if (activeUser) {
          const msg = String(err?.message || err);
          const cat = err instanceof AiFatalError ? err.category : classifyFault(err);
          await mutateAccount(activeUser, acc => {
            acc.last_error = msg;
            acc.fault_category = cat;
            acc.fault_at = new Date().toISOString();
            if (!acc.claude_session_key && (!acc.check_state || acc.check_state === "未检测")) {
              acc.check_state = "异常";
            }
            acc.check_error = msg;
          }).catch(() => null);
        }
        throw err;
      } finally {
        await cleanInstanceEnvironment(cage, log, inst).catch(() => null);
      }
    },
  });

  cage.status("");
  const extraNotes = [
    summary.retried_rounds > 0 ? `批末重试 ${summary.retried_rounds} 轮` : "",
    summary.bad_ips.length > 0 ? `坏IP冷却 ${summary.bad_ips.length} 个` : "",
    summary.skipped_slots > 0 ? `跳过坏IP配额 ${summary.skipped_slots} 个` : "",
  ].filter(Boolean);
  log.info(
    `批量完成：成功 ${summary.succeeded}/${summary.target}，失败 ${summary.failed}，自动启动 ${summary.started_instances} 台，自动停止 ${summary.stopped_instances} 台${extraNotes.length ? `（${extraNotes.join("，")}）` : ""}`,
  );
  return { target: TARGET_URL, ...summary };
});
