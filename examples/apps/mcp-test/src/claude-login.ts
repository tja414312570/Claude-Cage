import { type AiAssistConfig, type AiPermissionManager, type AiQuestionField, type AiTaskContext, type AiToolDef, aiRecoverStep } from "./ai-assist.ts";
import { actMcp, actTab, callMcp, dismissProtonWelcome, hideToken, hostOf, takeTab } from "./browser-env.ts";
import { type SessionStateBundle, exportSiteSession, importSiteSession } from "./session-store.ts";

export const CLAUDE_URL = "https://claude.ai/login";
export const CLAUDE_HOST = /(^|\.)claude\.ai$/;
export const MAIL_INBOX_URL = "https://mail.proton.me/inbox";
export const CLAUDE_MAIL_WAIT_MS = 90 * 1000;

export const CLAUDE_NICKNAME_POOL = [
  "Alex", "Mika", "Nina", "Kai", "Yuki", "Noah", "Liam", "Emma",
  "Olivia", "Ethan", "Chloe", "Lucas", "Mia", "Aria", "Zoe", "Owen",
  "Mason", "Sofia", "Hana", "Kenji", "小林", "阿杰", "晓雨", "小雪",
];

export function pickRandomNickname(cage?: any, existing?: string | null): string {
  const cur = String(existing || "").trim();
  if (cur) return cur;
  const idx = typeof cage?.random?.int === "function"
    ? cage.random.int(CLAUDE_NICKNAME_POOL.length)
    : Math.floor(Math.random() * CLAUDE_NICKNAME_POOL.length);
  return CLAUDE_NICKNAME_POOL[idx] || "Alex";
}

const CHECK_FAILED = /ブラウザを確認できませんでした|could not verify|couldn't verify|cannot verify|can't verify|verification failed|no se pudo verificar/i;

export const CLAUDE_CHECK = (p: any) =>
  CHECK_FAILED.test(p?.text || "") ||
  /Just a moment|しばらくお待ちください|请稍候|請稍候/i.test(p?.title || "") ||
  /セキュリティ検証|Performing security verification|Verify you are human|人間であることを確認|正在进行安全验证|确认您是真人|Cloudflare|CAPTCHA|hCaptcha|reCAPTCHA|人机验证/i.test(p?.text || "") ||
  ((p?.frames || []) as string[]).some(s => /arkoselabs|funcaptcha|hcaptcha|recaptcha|challenges\.cloudflare\.com|turnstile/i.test(s));

export const mailStamp = (text: string) => {
  const all = (text || "").match(/\|\s*\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/g) || [];
  return all.map(s => s.replace(/^\|\s*/, "")).sort().pop() || "";
};

export class UserChoiceSignal extends Error {
  choice: string;
  reason: string;
  constructor(choice: string, reason = "") {
    super(reason || `用户选择：${choice}`);
    this.name = "UserChoiceSignal";
    this.choice = choice;
    this.reason = reason;
  }
}

export class HandoffStepSignal extends Error {
  resumeAtStep: string;
  statePatch?: Record<string, any>;
  reason: string;
  constructor(resumeAtStep: string, statePatch?: Record<string, any>, reason = "") {
    super(reason || `AI 交还步骤：${resumeAtStep}`);
    this.name = "HandoffStepSignal";
    this.resumeAtStep = resumeAtStep;
    this.statePatch = statePatch;
    this.reason = reason;
  }
}

export class RecordAndSkipSignal extends Error {
  status: string;
  faultCategory: string;
  detail: string;
  reason: string;
  constructor(opts: { status: string; faultCategory: string; detail: string; reason: string }) {
    super(opts.detail || opts.reason || "AI 记录失败并跳过");
    this.name = "RecordAndSkipSignal";
    this.status = opts.status;
    this.faultCategory = opts.faultCategory;
    this.detail = opts.detail;
    this.reason = opts.reason;
  }
}

export interface BrowserUiContext {
  cage: any;
  log: any;
  inst: any;
  label: string;
  aiCfg: AiAssistConfig;
  userPrompt?: string;
  taskContext?: AiTaskContext;
  appTools?: AiToolDef[];
  permissionManager?: AiPermissionManager;
  awaitHuman: (tab: string, site: string, shown: (p: any) => boolean) => Promise<void>;
  escalateToUser: (info: {
    reason: string;
    category: string;
    markdown?: string;
    fields?: AiQuestionField[];
    options: { value: string; label: string; description?: string }[];
  }) => Promise<string>;
}

export function createBrowserUiHelpers(ctx: BrowserUiContext) {
  const { cage, log, inst, label, aiCfg, userPrompt, taskContext, appTools, permissionManager, awaitHuman, escalateToUser } = ctx;

  const settleWithAi = async (
    T: { instance: string; tab: string },
    goal: string,
    expected: string,
    ready: (p: any) => boolean,
    check: (p: any) => boolean,
    site: string,
    tries = 40,
  ) => {
    for (let retryRound = 0; retryRound < 3; retryRound++) {
      let last: any = null;
      for (let i = 0; i < tries; i++) {
        if (i) await cage.sleep(1000);
        const p = await callMcp(cage, "browser_snapshot", T).catch(() => null);
        if (!p || !(p.text || "").trim()) continue;
        last = p;
        if (check(p)) {
          await cage.sleep(5000);
          const again = await callMcp(cage, "browser_snapshot", T).catch(() => null);
          if (again && check(again)) {
            await awaitHuman(T.tab, site, check);
          }
          continue;
        }
        if (ready(p)) return p;
      }
      const errMsg = `等不到${goal}（当前：${last?.title || "无页面"} ${hideToken(last?.url || "")}）`;
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: T.tab,
        goal,
        expected,
        errorText: errMsg,
        checkReady: ready,
        cfg: aiCfg,
        userPrompt,
        taskContext,
        appTools,
        permissionManager,
        onEscalateToUser: escalateToUser,
      });
      if (rec.outcome === "retry_step") continue;
      if (rec.outcome === "need_human") {
        await awaitHuman(T.tab, site, p => !ready(p));
        return (await callMcp(cage, "browser_snapshot", T).catch(() => rec.snapshot)) || rec.snapshot;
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
    }
    throw new Error(`重试后仍等不到${goal}`);
  };

  const safeClick = async (
    T: { instance: string; tab: string },
    box: any,
    desc: string,
    readyCheck: (p: any) => boolean,
    checkHuman: (p: any) => boolean,
    site: string,
  ) => {
    if (!box || !(box.x > 0) || !(box.y > 0)) {
      return await settleWithAi(T, desc, `${desc}成功提交`, readyCheck, checkHuman, site, 3);
    }
    try {
      await actMcp(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
      return null;
    } catch (err: any) {
      log.warn(`${label} ${desc}点击失败，交由 AI 协助恢复：${err?.message || err}`);
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: T.tab,
        goal: desc,
        expected: `${desc}成功并进入下一步`,
        errorText: String(err?.message || err),
        checkReady: readyCheck,
        cfg: aiCfg,
        userPrompt,
        taskContext,
        appTools,
        permissionManager,
        onEscalateToUser: escalateToUser,
      });
      if (rec.outcome === "retry_step") {
        return await settleWithAi(T, desc, `${desc}成功提交`, readyCheck, checkHuman, site, 10);
      }
      if (rec.outcome === "need_human") {
        await awaitHuman(T.tab, site, p => !readyCheck(p));
        return (await callMcp(cage, "browser_snapshot", T).catch(() => rec.snapshot)) || rec.snapshot;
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
    }
  };

  const clickAndType = async (T: { instance: string; tab: string }, box: any, text: string) => {
    await actMcp(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
    await cage.sleep(200);
    await actMcp(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
    await actMcp(cage, log, "browser_type", { ...T, text });
    await cage.sleep(400);
  };

  return { settleWithAi, safeClick, clickAndType };
}

export interface ClaudeLoginOptions extends BrowserUiContext {
  email: string;
  ptab?: string;
  ensureProtonTab?: () => Promise<string>;
  getNickname?: () => Promise<string>;
  onMailTimeout?: () => Promise<void>;
  savedSession?: SessionStateBundle | null;
  onSessionExport?: (bundle: SessionStateBundle) => Promise<void>;
  sendHello?: boolean;
  existingHelloSentAt?: string | null;
  startAtStep?: "claude_onboarding" | "extract_session_key";
}

export interface ClaudeLoginResult {
  ctab: string;
  page: any;
  sessionKey: string;
  sessionKeyExpires: string | null;
  onboardingPages: string[];
  restoredFromSession: boolean;
  helloSentAt?: string;
  helloReply?: string;
}

export async function loginClaudeWithProton(opts: ClaudeLoginOptions): Promise<ClaudeLoginResult> {
  const { cage, log, inst, label, email, aiCfg, userPrompt, awaitHuman, escalateToUser } = opts;
  const { settleWithAi, safeClick, clickAndType } = createBrowserUiHelpers(opts);

  const ctab = await takeTab(
    cage,
    log,
    inst,
    opts.savedSession ? "about:blank" : CLAUDE_URL,
    CLAUDE_HOST,
    opts.ptab ? [opts.ptab] : [],
  );
  const C = { instance: inst.id, tab: ctab };
  const csnap = () => callMcp(cage, "browser_snapshot", C).catch(() => null);

  let cachedNick = "";
  const resolveNick = async () => {
    if (cachedNick) return cachedNick;
    const fromCaller = opts.getNickname ? String((await opts.getNickname()) || "").trim() : "";
    cachedNick = pickRandomNickname(cage, fromCaller);
    return cachedNick;
  };
  let restoredFromSession = false;
  let injectedOk = false;
  if (opts.savedSession) {
    const imported = await importSiteSession(cage, log, inst, ctab, opts.savedSession, "https://claude.ai");
    if (imported?.ok) {
      injectedOk = true;
      await callMcp(cage, "browser_navigate", { ...C, url: "https://claude.ai/" }).catch(() => null);
      await cage.sleep(2500);
    } else {
      await callMcp(cage, "browser_navigate", { ...C, url: CLAUDE_URL }).catch(() => null);
    }
  }
  await actTab(cage, log, inst, C, CLAUDE_HOST, injectedOk ? "https://claude.ai/" : CLAUDE_URL, "browser_activate", { show: true });

  const emailBox = (p: any) =>
    (p?.elements || []).find((e: any) => e.tag === "input" && (e.type === "email" || /mail|メール|邮箱|郵件/i.test(e.label || "")));
  const signedIn = (p: any) =>
    CLAUDE_HOST.test(hostOf(p?.url || "")) && !/\/(login|magic-link|verify)/.test(p?.url || "") && !emailBox(p);

  let p: any = null;
  if (opts.startAtStep === "extract_session_key") {
    p = await csnap();
  } else if (opts.startAtStep === "claude_onboarding") {
    p = await csnap();
  } else {
    p = await settleWithAi(C, "claude.ai 登录页", "显示邮箱输入框或已登录主页", q => !!emailBox(q) || signedIn(q), CLAUDE_CHECK, "claude.ai", 40);

    if (signedIn(p) && opts.savedSession) {
      restoredFromSession = true;
      log.info(`${label} 已通过持久化会话免密进入 Claude`);
    }

    if (!signedIn(p)) {
    if (opts.savedSession) {
      log.info(`${label} 已保存的 Claude 会话已失效，回退邮箱登录…`);
    }
    const resolvedPtab = opts.ptab || (opts.ensureProtonTab ? await opts.ensureProtonTab() : "");
    if (!resolvedPtab) throw new Error("缺少 Proton 邮箱标签页，无法接收 Claude 登录验证邮件");
    const P = { instance: inst.id, tab: resolvedPtab };
    const psnap = () => callMcp(cage, "browser_snapshot", P).catch(() => null);
    const box = emailBox(p);
    await clickAndType(C, box, email);
    p = (await csnap()) || p;
    const go = (p.elements || [])
      .filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label && !/Google|Apple|SSO/i.test(e.label))
      .sort((a: any, b: any) => a.y - b.y)[0];
    if (!go) throw new Error("claude.ai 邮箱框下找不到继续按钮");

    const clock = await callMcp(cage, "cage_call", {
      instance: inst.id,
      operation: "guest.exec",
      input: { command: "date -d '-5 seconds' '+%Y-%m-%d %H:%M:%S'", timeout_seconds: 15 },
    }).catch(() => null);
    const cutoff = String(clock?.stdout || "").trim();
    let sentAt = Date.now();
    await safeClick(
      C,
      go,
      "点击 claude.ai 继续按钮",
      q => !emailBox(q) || /check|確認|查收|检查/i.test(q?.text || ""),
      CLAUDE_CHECK,
      "claude.ai",
    );
    await settleWithAi(C, "发送登录邮件确认页", "跳转查收邮件页", q => !emailBox(q) || /check|確認|查收|检查/i.test(q.text || ""), CLAUDE_CHECK, "claude.ai", 30);

    let link = "";
    let code = "";
    let checkedRecoveryRetry = false;
    while (!link && !code) {
      if (Date.now() - sentAt > CLAUDE_MAIL_WAIT_MS) {
        if (checkedRecoveryRetry) {
          throw new Error("等待 Claude 登录邮件超时（已重发，仍未收到）");
        }
        checkedRecoveryRetry = true;
        if (opts.onMailTimeout) {
          await opts.onMailTimeout();
        } else {
          log.warn(`${label} 等待 Claude 登录邮件超时，回到 claude.ai 重新发送登录邮件…`);
        }
        await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
        await callMcp(cage, "browser_navigate", { ...C, url: CLAUDE_URL }).catch(() => null);
        const rp = await settleWithAi(C, "claude.ai 重发登录页", "显示邮箱输入框或已登录主页", q => !!emailBox(q) || signedIn(q), CLAUDE_CHECK, "claude.ai", 30);
        if (signedIn(rp)) break;
        const rbox = emailBox(rp);
        if (rbox) {
          await clickAndType(C, rbox, email);
          const rp2 = (await csnap()) || rp;
          const rgo = (rp2.elements || [])
            .filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > rbox.y && e.label && !/Google|Apple|SSO/i.test(e.label))
            .sort((a: any, b: any) => a.y - b.y)[0];
          if (rgo) {
            sentAt = Date.now();
            await safeClick(C, rgo, "重发 claude.ai 登录邮件", q => !emailBox(q) || /check|確認|查收|检查/i.test(q?.text || ""), CLAUDE_CHECK, "claude.ai");
            await settleWithAi(C, "重发邮件确认页", "跳转查收邮件页", q => !emailBox(q) || /check|確認|查收|检查/i.test(q.text || ""), CLAUDE_CHECK, "claude.ai", 25);
          }
        }
        continue;
      }

      await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, MAIL_INBOX_URL, "browser_activate", { show: true });
      await callMcp(cage, "browser_navigate", { ...P, url: MAIL_INBOX_URL }).catch(() => null);
      await dismissProtonWelcome(cage, log, inst, P).catch(() => false);
      let inbox: any = null;
      let search: any = null;
      for (let w = 0; w < 14 && !search; w++) {
        await cage.sleep(w ? 1500 : 2500);
        inbox = await psnap();
        search = (inbox?.elements || []).find((e: any) => e.tag === "input" && /検索|search|搜索/i.test(e.label || ""));
      }
      if (!search) continue;
      await clickAndType(P, search, "Anthropic");
      await actMcp(cage, log, "browser_key", { ...P, key: "Enter" });
      await cage.sleep(2500);
      inbox = await psnap();
      const top = mailStamp(inbox?.text || "");
      if (top && cutoff && top < cutoff) {
        await cage.sleep(4000);
        continue;
      }
      const boxes = (inbox?.elements || [])
        .filter((e: any) => e.tag === "input" && e.type === "checkbox" && e.y > 150)
        .sort((a: any, b: any) => a.y - b.y);
      if (!boxes.length) continue;
      await actMcp(cage, log, "browser_click", { ...P, x: boxes[0].x + 250, y: boxes[0].y });
      let more: any = null;
      for (let w = 0; w < 8 && !more; w++) {
        await cage.sleep(1000);
        more = ((await psnap())?.elements || []).find((e: any) => e.tag === "button" && /詳細設定を表示|More options|更多选项/i.test(e.label || ""));
      }
      if (!more) continue;
      await actMcp(cage, log, "browser_click", { ...P, x: more.x, y: more.y });
      await cage.sleep(1000);
      const html = ((await psnap())?.elements || []).find((e: any) => e.tag === "button" && /HTML/i.test(e.label || ""));
      if (!html) continue;
      await actMcp(cage, log, "browser_click", { ...P, x: html.x, y: html.y });
      await cage.sleep(1500);
      const source = (await psnap())?.text || "";
      const links = (source.match(/https:\/\/[^\s"'<>]+/g) || []).map(u => u.replace(/&amp;/g, "&").replace(/[.,;)]+$/, ""));
      link = links.find(u => CLAUDE_HOST.test(hostOf(u)) && /magic|verify|login|auth|token/i.test(u)) || "";
      if (!link) code = (/(?:code|コード|验证码|驗證碼)[^0-9]{0,40}(\d{6})/i.exec(source) || [])[1] || "";
    }

    await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
    if (link) {
      await actTab(cage, log, inst, C, CLAUDE_HOST, link, "browser_navigate", { url: link });
    } else if (code) {
      const q = await csnap();
      const inp = (q?.elements || []).find((e: any) => e.tag === "input" && !e.secret && e.type !== "email" && e.type !== "checkbox");
      if (!inp) throw new Error("claude.ai 找不到验证码输入框");
      await clickAndType(C, inp, code);
      await actMcp(cage, log, "browser_key", { ...C, key: "Enter" });
    }
      p = await settleWithAi(
        C,
        "Claude 登录后主页或引导页",
        "URL 离开 /login 且页面完成加载",
        q => signedIn(q) || /onboarding|お名前|name|age/i.test(q.url + " " + (q.text || "")),
        CLAUDE_CHECK,
        "claude.ai",
        60,
      );
    }
  }

  const btnOf = (q: any, re: RegExp) =>
    (q?.elements || []).find((e: any) => (e.tag === "button" || e.type === "button" || e.type === "submit") && re.test(e.label || ""));
  const composer = (q: any) =>
    (q?.elements || []).find(
      (e: any) =>
        !["a", "button", "input"].includes(e.tag) &&
        e.type !== "button" &&
        /話しかけ|プロンプト|prompt|How can I help|返信|Reply|聞いて|メッセージを|message|输入|Write/i.test(e.label || ""),
    );
  const headOf = (q: any) =>
    (q?.text || "")
      .split("\n")
      .map((l: string) => l.trim())
      .filter(Boolean)
      .slice(0, 6)
      .join(" / ");
  const onboardingPages: string[] = [];
  let lastShape = "";
  let same = 0;

  if (opts.startAtStep !== "extract_session_key") {
    for (let step = 0; step < 30; step++) {
    if (step) await cage.sleep(1200);
    p = (await csnap()) || p;
    if (!p) continue;
    if (CLAUDE_CHECK(p)) {
      await cage.sleep(6000);
      const again = await csnap();
      if (again && CLAUDE_CHECK(again)) {
        await awaitHuman(C.tab, "claude.ai", CLAUDE_CHECK);
      }
      p = (await csnap()) || p;
    }
    if (composer(p)) break;

    const shape = `${p.url}|${(p.elements || []).map((e: any) => `${e.label}:${e.checked}`).join(",")}`;
    same = shape === lastShape ? same + 1 : 0;
    lastShape = shape;

    const boxes = (p.elements || []).filter((e: any) => e.type === "checkbox");
    const create = btnOf(p, /アカウントを作成|Create account|创建账户|建立帳戶/i);
    const free = btnOf(p, /^\s*(Claude を無料で使う|Use Claude for free|Start with Free|Continue with Free|免费使用 Claude|無料で始める)\s*$/i);
    const next = btnOf(p, /^\s*(続ける|続行|次へ|始めましょう|はじめる|始める|Continue|Next|Let's go|Get started|继续|下一步|开始)\s*$/i);
    const skip = (p.elements || []).find(
      (e: any) =>
        e.tag !== "input" &&
        /^\s*(スキップ|Skip|跳过|略過|後で|後で設定する|今はしない|Not now|Maybe later|Set up later|Do this later|稍后设置)\s*$/i.test(e.label || ""),
    );
    const askName = (p.elements || []).find(
      (e: any) =>
        (e.tag === "input" || e.tag === "textarea") &&
        !e.secret &&
        e.type !== "checkbox" &&
        /お名前|名前|your name|What should|怎么称呼|名字/i.test(e.label || ""),
    );

    if (boxes.length && create) {
      log.info(`${label} Claude 账户页有 ${boxes.length} 个勾选框，全部勾选`);
      for (let n = 0; n < boxes.length; n++) {
        const boxAt = (q: any) => (q?.elements || []).filter((e: any) => e.type === "checkbox")[n];
        const curBox = boxAt(p);
        if (!curBox) continue;
        const known = curBox.checked !== undefined;
        for (let attempt = 0; attempt < (known ? 3 : 1) && boxAt(p)?.checked !== true; attempt++) {
          await actMcp(cage, log, "browser_click", { ...C, x: boxAt(p).x, y: boxAt(p).y });
          await cage.sleep(500);
          p = (await csnap()) || p;
        }
        if (known && !boxAt(p)?.checked) throw new Error(`第 ${n + 1} 个勾选框没有勾上`);
      }
      const go = btnOf(p, /アカウントを作成|Create account|创建账户|建立帳戶/i);
      if (go) {
        log.info(`${label} 点击“${go.label.trim()}”（${go.x}, ${go.y}）`);
        await actMcp(cage, log, "browser_click", { ...C, x: go.x, y: go.y });
        onboardingPages.push("条款");
      }
    } else if (free) {
      log.info(`${label} 计划选择页：点击免费计划“${free.label.trim()}”`);
      await actMcp(cage, log, "browser_click", { ...C, x: free.x, y: free.y });
      onboardingPages.push("免费计划");
    } else if (skip) {
      log.info(`${label} 引导页“${headOf(p).slice(0, 40)}”：点击“${skip.label.trim()}”`);
      await actMcp(cage, log, "browser_click", { ...C, x: skip.x, y: skip.y });
      onboardingPages.push(skip.label.trim());
    } else if (next) {
      const nameInp = (p.elements || []).find((e: any) => (e.tag === "input" || e.tag === "textarea") && !e.secret && e.type !== "checkbox" && !e.value);
      if (nameInp) {
        const nick = await resolveNick();
        await clickAndType(C, nameInp, nick);
        log.info(`${label} 引导页填入昵称 ${nick}`);
      }
      log.info(`${label} 引导页：点击“${next.label.trim()}”`);
      await actMcp(cage, log, "browser_click", { ...C, x: next.x, y: next.y });
      onboardingPages.push(next.label.trim());
    } else if (askName && !askName.value) {
      const nick = await resolveNick();
      await clickAndType(C, askName, nick);
      log.info(`${label} 引导页填入昵称 ${nick}`);
      onboardingPages.push(`名字 ${nick}`);
      same = 0;
      lastShape = "";
    } else if (same >= 6) {
      const rec = await aiRecoverStep({
        cage,
        log,
        inst,
        tab: C.tab,
        goal: "完成 Claude 引导页并进入聊天输入框页",
        expected: "页面显示 Claude 聊天输入框",
        errorText: `claude.ai 停在引导页：${headOf(p)}`,
        checkReady: q => !!composer(q),
        cfg: aiCfg,
        userPrompt,
        taskContext: {
          ...(opts.taskContext || {}),
          stepName: "claude_onboarding",
          currentStep: "claude_onboarding",
          tabs: { proton: opts.ptab, claude: C.tab, active: C.tab },
        },
        appTools: opts.appTools,
        permissionManager: opts.permissionManager,
        onEscalateToUser: escalateToUser,
      });
      if (rec.outcome === "need_human") {
        await awaitHuman(C.tab, "claude.ai", q => CLAUDE_CHECK(q) || !composer(q));
      } else if (rec.outcome === "retry_step") {
        step = Math.max(-1, step - 6);
      } else if (rec.outcome === "user_choice") {
        throw new UserChoiceSignal(rec.choice, rec.reason);
      } else if (rec.outcome === "handoff_step") {
        throw new HandoffStepSignal(rec.resumeAtStep, rec.statePatch, rec.reason);
      } else if (rec.outcome === "record_and_skip") {
        throw new RecordAndSkipSignal(rec);
      }
      p = (await csnap()) || rec.snapshot || p;
      same = 0;
      lastShape = "";
    }
    }
  }

  let helloSentAt: string | undefined;
  let helloReply: string | undefined;
  if (composer(p)) {
    log.info(`${label} 已进入 Claude：${p?.title}（${hideToken(p?.url || "")}）${onboardingPages.length ? `；经过：${onboardingPages.join(" → ")}` : ""}`);
    if (opts.sendHello && !opts.existingHelloSentAt) {
      const box = composer(p);
      await actMcp(cage, log, "browser_click", { ...C, x: box.x, y: box.y });
      await cage.sleep(300);
      await actMcp(cage, log, "browser_type", { ...C, text: "hello" });
      await cage.sleep(400);
      await actMcp(cage, log, "browser_key", { ...C, key: "Enter" });
      helloSentAt = new Date().toISOString();
      log.info(`${label} 已在 Claude 输入框（${box.x}, ${box.y}）发送“hello”`);
      for (let i = 0; i < 60 && !helloReply; i++) {
        await cage.sleep(1500);
        const q = await csnap();
        if (!q || !/\/chat\//.test(q.url || "")) continue;
        const lines = (q.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean);
        const hi = lines.indexOf("hello");
        if (hi >= 0) {
          const tail = lines.slice(hi + 1).filter((l: string) => !/^(\d+\s*\/\s*\d+|Claude|Sonnet|Opus|Haiku|Retry|Copy|Edit|New chat|新しいチャット|新对话)/i.test(l));
          if (tail.length) helloReply = tail.join(" ").slice(0, 120);
        }
      }
      if (helloReply) log.info(`${label} 收到 Claude 回复：${helloReply}`);
    }
  }

  const list = await callMcp(cage, "cage_call", {
    instance: inst.id,
    operation: "browser.cookies",
    input: { id: ctab, mode: "list", scope: "site", query: "sessionKey" },
  }).catch(() => null);
  const keyInfo = (list?.cookies || []).find((c: any) => c.name === "sessionKey" && /(^|\.)claude\.ai$/.test(c.domain));
  if (!keyInfo) throw new Error("读不到 claude.ai 的 sessionKey Cookie");
  const d = await callMcp(cage, "cage_call", {
    instance: inst.id,
    operation: "browser.cookies",
    input: { id: ctab, mode: "details", scope: "site", query: "sessionKey", cookieKey: keyInfo.key },
  }).catch(() => null);
  const sessionKey = String(d?.value || "");
  if (!sessionKey) throw new Error("读不到 claude.ai 的 sessionKey Cookie 值");

  if (opts.onSessionExport) {
    const exported = await exportSiteSession(cage, log, inst, ctab, "claude");
    if (exported) {
      await opts.onSessionExport(exported).catch((e: any) => {
        log?.warn?.(`${label} 保存 Claude 会话快照失败（不影响继续）：${e?.message || e}`);
      });
    }
  }

  return {
    ctab,
    page: p,
    sessionKey,
    sessionKeyExpires: keyInfo.expires ? new Date(keyInfo.expires * 1000).toISOString() : null,
    onboardingPages,
    restoredFromSession,
    helloSentAt,
    helloReply,
  };
}
