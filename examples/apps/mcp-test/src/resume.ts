import { app } from "cage:app";
import { AiAssistConfig, AiFatalError, aiRecoverStep } from "./ai-assist.ts";
import {
  actMcp,
  actTab,
  callMcp,
  cleanInstanceEnvironment,
  createSerialLock,
  dismissProtonWelcome,
  hideToken,
  hostOf,
  limitTabs,
  presentInstanceWindow,
  takeTab,
} from "./browser-env.ts";
import { createStoreQueue, normalizeBatchConfig } from "./batch.ts";
import {
  AccountStage,
  ResumeConfig,
  classifyAccount,
  runResumePool,
  selectResumeTargets,
} from "./resume-model.ts";
import { derive, testKeys } from "./tester.ts";

const DEFAULT_RECOVERY_EMAIL = "tja414312570@gmail.com";
const PROTON_LOGIN_URL = "https://account.proton.me/login";
const PROTON_SWITCH_URL = "https://account.proton.me/switch";
const PROTON_SIGNUP_URL = "https://account.proton.me/zh-cn/start";
const MAIL_INBOX_URL = "https://mail.proton.me/inbox";
const LOGGED_IN = /^https:\/\/(mail|account)\.proton\.me\/u\/\d+(\/|$)/;
const MAIL_HOST = /^mail\.proton\.me$/;
const CLAUDE_URL = "https://claude.ai/login";
const CLAUDE_HOST = /(^|\.)claude\.ai$/;

const VERIFICATION = /Human Verification|人机验证|CAPTCHA/i;
const HUMAN_WAIT_MS = 25 * 60 * 1000;
const VERIFY_MAIL_WAIT_MS = 5 * 60 * 1000;
const CLAUDE_MAIL_WAIT_MS = 90 * 1000;

const CHECK_FAILED = /ブラウザを確認できませんでした|could not verify|couldn't verify|cannot verify|can't verify|verification failed|no se pudo verificar/i;
const CHECK_RETRY = /もう一度試す|try again|再试一次|重试|reintentar/i;
const PROTON_BAD_CREDS = /incorrect login credentials|incorrect|invalid|does not exist|not found|用户名或密码|不正确|无效|不存在|存在しません|見つかりません|アカウントが見つかり|メールアドレスが見つかり|正しくありません|間違|無効な/i;
const CLAUDE_CHECK = (p: any) =>
  CHECK_FAILED.test(p?.text || "") ||
  /Just a moment|しばらくお待ちください|请稍候|請稍候/i.test(p?.title || "") ||
  /セキュリティ検証|Performing security verification|Verify you are human|人間であることを確認|正在进行安全验证|确认您是真人|Cloudflare|CAPTCHA|hCaptcha|reCAPTCHA|人机验证/i.test(p?.text || "") ||
  ((p?.frames || []) as string[]).some(s => /arkoselabs|funcaptcha|hcaptcha|recaptcha|challenges\.cloudflare\.com|turnstile/i.test(s));

const mask = (s: string) => (s.length > 2 ? s[0] + "*".repeat(s.length - 2) + s[s.length - 1] : "**");

const mailStamp = (text: string) => {
  const all = (text || "").match(/\|\s*\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/g) || [];
  return all.map(s => s.replace(/^\|\s*/, "")).sort().pop() || "";
};

class UserChoiceSignal extends Error {
  choice: string;
  reason: string;
  constructor(choice: string, reason = "") {
    super(reason || `用户选择：${choice}`);
    this.name = "UserChoiceSignal";
    this.choice = choice;
    this.reason = reason;
  }
}

function parseResumeConfig(inputs: Record<string, any> = {}): ResumeConfig {
  const base = normalizeBatchConfig(inputs);
  const rawStages = Array.isArray(inputs.stages) ? inputs.stages.map(String) : [];
  const validStages: AccountStage[] = ["unverified_proton", "needs_recovery", "needs_claude", "needs_check"];
  const stages = rawStages.filter((s): s is AccountStage => validStages.includes(s as AccountStage));
  const usernames = Array.isArray(inputs.usernames)
    ? inputs.usernames.map((u: any) => String(u || "").trim()).filter(Boolean)
    : [];
  const policy = inputs.unverified_policy === "reregister"
    ? "reregister"
    : inputs.unverified_policy === "ask_user"
      ? "ask_user"
      : "mark_invalid";
  return {
    stages: stages.length ? stages : validStages,
    usernames,
    unverifiedPolicy: policy,
    concurrency: Math.max(1, Math.min(3, Number(inputs.concurrency) || base.concurrency || 2)),
    instanceMode: base.instanceMode,
    selectedInstanceIds: base.selectedIds,
    stopWhenDone: base.stopWhenDone,
    includeMarkedInvalid: Boolean(inputs.include_marked_invalid),
  };
}

export default app(async ({ inputs, cage, log }: any) => {
  const cfg = parseResumeConfig(inputs || {});
  const settingRecovery = String((await cage.settings.get("recovery_email").catch(() => "")) || "").trim();
  const RECOVERY_EMAIL = String(inputs?.recovery_email || settingRecovery || DEFAULT_RECOVERY_EMAIL).trim();
  const showWindowSetting = String((await cage.settings.get("show_instance_window").catch(() => "")) || "").trim().toLowerCase();
  const alwaysShowWindow = ["on", "1", "true", "yes", "开"].includes(showWindowSetting);
  const testAfter = inputs?.test_after !== undefined ? Boolean(inputs.test_after) : true;
  const aiCfg: AiAssistConfig = {
    enabled: inputs?.ai_assist !== undefined ? Boolean(inputs.ai_assist) : true,
    provider: String(inputs?.ai_provider || "").trim() || undefined,
    maxSteps: 5,
  };

  const storeLock = createStoreQueue();
  const humanLock = createSerialLock();
  const mailVerifyLock = createSerialLock();

  const mutateAccount = (username: string, fn: (acc: any) => void) =>
    storeLock(async () => {
      const saved: any[] = (await cage.store.get("accounts")) || [];
      const acc = saved.filter((r: any) => String(r.username || "").toLowerCase() === username.toLowerCase()).pop();
      if (acc) {
        fn(acc);
        derive(acc);
        await cage.store.set("accounts", saved);
      }
      return acc;
    });

  const deleteAccount = (username: string) =>
    storeLock(async () => {
      const saved: any[] = (await cage.store.get("accounts")) || [];
      const filtered = saved.filter((r: any) => String(r.username || "").toLowerCase() !== username.toLowerCase());
      await cage.store.set("accounts", filtered);
    });

  const allAccounts: any[] = (await cage.store.get("accounts")) || [];
  const allTargets = selectResumeTargets(allAccounts, cfg);
  if (allTargets.length === 0) {
    cage.abort("没有符合条件的可继续账号（请检查阶段筛选或账号勾选）");
  }

  const checkOnlyTargets = allTargets.filter(t => t.stage === "needs_check");
  const vmTargets = allTargets.filter(t => t.stage !== "needs_check");
  const checkRows: any[] = [];

  // Run pure API session-key checks directly without booting instances.
  if (checkOnlyTargets.length > 0) {
    log.info(`先直接检测 ${checkOnlyTargets.length} 个已有 Session Key 但未检测状态的账号…`);
    const copies = checkOnlyTargets.map(t => ({ ...t.account }));
    try {
      await testKeys(cage, log, copies);
      await storeLock(async () => {
        const saved: any[] = (await cage.store.get("accounts")) || [];
        for (const c of copies) {
          const acc = saved.filter((r: any) => r.username === c.username).pop();
          if (acc) {
            Object.assign(acc, c);
            derive(acc);
          }
        }
        await cage.store.set("accounts", saved);
      });
      for (const c of copies) {
        checkRows.push({ username: c.username, stage: "needs_check", instance: "(检测服务)", ok: true, result: { check_state: c.check_state } });
      }
    } catch (err: any) {
      log.warn(`批量状态检测失败：${err?.message || err}`);
      for (const t of checkOnlyTargets) {
        checkRows.push({ username: t.account.username, stage: "needs_check", instance: "(检测服务)", ok: false, error: err?.message || String(err) });
      }
    }
  }

  if (vmTargets.length === 0) {
    const okCount = checkRows.filter(r => r.ok).length;
    return {
      total: checkRows.length,
      completed: okCount,
      paused: checkRows.length - okCount,
      skipped: 0,
      rows: checkRows,
    };
  }

  const allInstances: any[] = (await callMcp(cage, "instance_list", {})) || [];
  const exits: any[] = (await callMcp(cage, "proxy_exits", {}).catch(() => [])) || [];
  const exitIPByProxy = new Map<string, string>();
  for (const ex of exits) {
    if (ex?.id && ex?.verification?.ip) exitIPByProxy.set(ex.id, ex.verification.ip);
  }

  log.info(`继续未完成账号：待操作 ${vmTargets.length} 条，并发=${cfg.concurrency}，调度=${cfg.instanceMode}，未创建策略=${cfg.unverifiedPolicy}，AI协助=${aiCfg.enabled ? (aiCfg.provider || "默认服务") : "关闭"}`);

  const summary = await runResumePool({
    targets: vmTargets,
    instances: allInstances,
    cfg,
    exitIPByProxy,
    log,
    onProgress: msg => cage.status(msg),
    startInstance: async inst => {
      await callMcp(cage, "instance_start", { instance: inst.id }, 300);
    },
    stopInstance: async inst => {
      await callMcp(cage, "instance_close", { instance: inst.id }, 30).catch(() => null);
      await callMcp(cage, "instance_stop", { instance: inst.id }, 120);
    },
    cleanInstance: async inst => {
      await cleanInstanceEnvironment(cage, log, inst);
    },
    runAccount: async ({ account, stage }, inst, workerIdx) => {
      const username = String(account.username);
      const email = `${username}@proton.me`;
      const password = String(account.password || "");
      const label = `[#${workerIdx + 1} ${inst.name} · ${username}]`;

      if (alwaysShowWindow) {
        await presentInstanceWindow(cage, log, inst).catch((e: any) => {
          log.warn(`${label} 打开实例窗口失败：${e?.message || e}`);
        });
      }

      const escalateToUser = async (info: { reason: string; category: string; options: { value: string; label: string; description?: string }[] }) =>
        humanLock(async () => {
          cage.status(`${label} 等待你决定下一步：${info.reason}`);
          const chosen = await cage
            .ask({
              title: `${label} · AI 异常诊断建议`,
              message: `${info.reason}\n\n请从以下 AI 建议中选择如何处理：`,
              options: info.options,
            })
            .catch(() => "pause");
          cage.status("");
          return String(chosen || "pause");
        });

      const awaitHuman = (tab: string, site: string, shown: (p: any) => boolean) =>
        humanLock(async () => {
          cage.status(`${label} 等待人工处理 ${site} 验证（正在置顶“${inst.name}”窗口…）`);
          await presentInstanceWindow(cage, log, inst);
          cage.status(`${label} 等待人工处理 ${site} 验证（已置顶“${inst.name}”窗口）`);
          await actMcp(cage, log, "browser_activate", { instance: inst.id, tab, show: true });
          const deadline = Date.now() + HUMAN_WAIT_MS;
          for (;;) {
            await cage.sleep(3500);
            const p = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
            if (p && CHECK_FAILED.test(p.text || "")) {
              const retry = (p.elements || []).find((e: any) => CHECK_RETRY.test(e.label || "") && e.x > 0 && e.y > 0);
              if (retry) {
                await callMcp(cage, "browser_click", { instance: inst.id, tab, x: retry.x, y: retry.y }).catch(() => null);
              }
            } else if (p && (p.text || "").trim() && !shown(p)) {
              break;
            }
            if (Date.now() > deadline) {
              cage.status("");
              throw new Error(`${site} 人机验证超时`);
            }
          }
          cage.status("");
          await actMcp(cage, log, "browser_activate", { instance: inst.id, tab });
        });

      const settleWithAi = async (T: any, goal: string, expected: string, ready: (p: any) => boolean, check: (p: any) => boolean, site: string, tries = 40) => {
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
          onEscalateToUser: escalateToUser,
        });
        if (rec.outcome === "need_human") {
          await awaitHuman(T.tab, site, p => !(ready(p)));
          return (await callMcp(cage, "browser_snapshot", T).catch(() => rec.snapshot)) || rec.snapshot;
        }
        if (rec.outcome === "user_choice") {
          throw new UserChoiceSignal(rec.choice, rec.reason);
        }
        return rec.snapshot;
      };

      const safeClick = async (T: any, box: any, desc: string, readyCheck: (p: any) => boolean, checkHuman: (p: any) => boolean, site: string) => {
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
            onEscalateToUser: escalateToUser,
          });
          if (rec.outcome === "need_human") {
            await awaitHuman(T.tab, site, p => !readyCheck(p));
            return (await callMcp(cage, "browser_snapshot", T).catch(() => rec.snapshot)) || rec.snapshot;
          }
          if (rec.outcome === "user_choice") {
            throw new UserChoiceSignal(rec.choice, rec.reason);
          }
          return rec.snapshot;
        }
      };

      const clickAndType = async (T: any, box: any, text: string) => {
        await actMcp(cage, log, "browser_click", { ...T, x: box.x, y: box.y });
        await cage.sleep(200);
        await actMcp(cage, log, "browser_key", { ...T, key: "a", modifiers: ["ctrl"] });
        await actMcp(cage, log, "browser_type", { ...T, text });
        await cage.sleep(400);
      };

      const submitBelow = (p: any, box: any) => {
        const below = (p.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label
          && !/戻る|Back|返回|Google|Apple|SSO|SAML|Microsoft|登録|Sign up|Create|アカウントを作成|問題|ヘルプ|help|忘れ|Forgot/i.test(e.label || ""));
        return below.find((e: any) => e.type === "submit" || /続行|続ける|Continue|继续|下一步|Sign in|サインイン|Log in|ログイン/i.test(e.label || ""))
          || below.sort((a: any, b: any) => a.y - b.y)[0];
      };

      await limitTabs(cage, log, inst);
      const ptab = await takeTab(cage, log, inst, PROTON_LOGIN_URL, /(^|\.)proton\.me$/);
      const P = { instance: inst.id, tab: ptab };
      const psnap = () => callMcp(cage, "browser_snapshot", P).catch(() => null);

      const userBox = (p: any) => {
        const inputs = (p.elements || []).filter((e: any) => e.tag === "input" && !e.secret && e.type !== "checkbox" && e.type !== "submit");
        return inputs.find((e: any) => e.type === "email" || /mail|邮箱|ユーザー|user|username|メール/i.test(e.label || "")) || inputs[0];
      };
      const passBox = (q: any) => (q.elements || []).find((e: any) => e.tag === "input" && e.secret);
      const protonLoaded = (q: any) => !/Loading Proton Account/i.test(q.text || "");
      const addAccount = (q: any) => (q.elements || []).find((e: any) => /アカウントを追加|Add (a )?(Proton )?account|添加.*(账号|帳戶|账户)/i.test(e.label || ""));
      const signOutAll = (q: any) => (q.elements || []).find((e: any) => /すべてのアカウントからサインアウト|Sign out of all|退出所有/i.test(e.label || ""));
      const protonCheck = (p: any) => VERIFICATION.test(p?.text || "");

      // Helper: sign into Proton; detects non-existent credentials cleanly.
      const signInProton = async () => {
        if (!password) throw new Error(`账号 ${email} 缺少 Proton 密码`);
        await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, PROTON_LOGIN_URL, "browser_activate", { show: true });
        await callMcp(cage, "browser_navigate", { ...P, url: PROTON_LOGIN_URL });
        const onLogin = (q: any) => protonLoaded(q) && !!userBox(q);
        const onSwitch = (q: any) => protonLoaded(q) && (!!addAccount(q) || !!signOutAll(q) || /\/switch/.test(q.url || ""));
        let p = await settleWithAi(P, "打开 Proton 登录页", "显示用户名/邮箱输入框", q => onLogin(q) || onSwitch(q), protonCheck, "Proton", 45);
        if (!onLogin(p)) {
          if (!addAccount(p) && !signOutAll(p)) {
            await callMcp(cage, "browser_navigate", { ...P, url: PROTON_SWITCH_URL });
            p = await settleWithAi(P, "Proton 账号切换页", "显示添加账号或退出所有账号按钮", onSwitch, protonCheck, "Proton", 40);
          }
          const btn = addAccount(p) || signOutAll(p);
          if (!btn) throw new Error("Proton 未给出登录表单");
          await actMcp(cage, log, "browser_click", { ...P, x: btn.x, y: btn.y });
          p = await settleWithAi(P, "Proton 登录表单", "显示邮箱输入框", onLogin, protonCheck, "Proton", 40);
        }
        const box = userBox(p);
        await clickAndType(P, box, email);
        p = (await psnap()) || p;
        const go = submitBelow(p, box);
        if (!go) throw new Error("Proton 邮箱框下找不到继续按钮");
        await actMcp(cage, log, "browser_click", { ...P, x: go.x, y: go.y });

        p = await settleWithAi(P, "Proton 密码框", "显示密码输入框或提示账号不存在", q => protonLoaded(q) && (!!passBox(q) || PROTON_BAD_CREDS.test(q.text || "") || LOGGED_IN.test(q.url || "")), protonCheck, "Proton", 35);
        if (PROTON_BAD_CREDS.test(p.text || "") && !passBox(p)) {
          return { exists: false };
        }
        const pw = passBox(p);
        if (pw) {
          await clickAndType(P, pw, password);
          p = (await psnap()) || p;
          if (protonCheck(p)) await awaitHuman(P.tab, "Proton", protonCheck);
          const sub = submitBelow(p, pw);
          if (!sub) throw new Error("Proton 密码框下找不到登录按钮");
          await actMcp(cage, log, "browser_click", { ...P, x: sub.x, y: sub.y });

          for (let i = 0; i < 45; i++) {
            await cage.sleep(1500);
            const q = await psnap();
            if (!q) continue;
            if (protonCheck(q)) {
              await awaitHuman(P.tab, "Proton", protonCheck);
              continue;
            }
            if (PROTON_BAD_CREDS.test(q.text || "")) return { exists: false };
            const ok = LOGGED_IN.test(q.url || "") || (/(^|\.)proton\.me$/.test(hostOf(q.url || "")) && !/\/login|\/switch/.test(q.url || "") && !passBox(q));
            if (ok) return { exists: true };
          }
          const rec = await aiRecoverStep({
            cage,
            log,
            inst,
            tab: P.tab,
            goal: "完成 Proton 登录并进入收件箱或控制台",
            expected: "URL 进入 account.proton.me/u/ 或 mail.proton.me",
            errorText: "提交 Proton 密码后未进入已登录页面",
            checkReady: q => LOGGED_IN.test(q?.url || "") || MAIL_HOST.test(hostOf(q?.url || "")),
            cfg: aiCfg,
            onEscalateToUser: escalateToUser,
          });
          if (rec.outcome === "user_choice") {
            if (rec.choice === "reregister") return { exists: false, forceReregister: true };
            throw new UserChoiceSignal(rec.choice, rec.reason);
          }
        }
        return { exists: true };
      };

      try {
        // Stage 1: Probe or create Proton account when unverified.
        let currentStage: AccountStage = stage;
        if (currentStage === "unverified_proton") {
          const probe = await cage.step(`${label} 探测 Proton 账号`, signInProton);
          if (!probe.exists) {
            let effectivePolicy = (probe as any).forceReregister ? "reregister" : cfg.unverifiedPolicy;
            if (effectivePolicy === "ask_user") {
              const choice = await escalateToUser({
                reason: `账号 ${email} 在 Proton 上不存在或凭据不匹配，无法直接登录。`,
                category: "account_not_exist",
                options: [
                  { value: "reregister", label: "重新注册此账号", description: `清空浏览器并沿用 ${username} / 原密码重新注册 Proton` },
                  { value: "skip", label: "标记“未创建”并跳过", description: "记录状态为「未创建」，继续处理下一个账号" },
                  { value: "delete", label: "删除此账号记录", description: "从「账号管理」中永久删除该记录" },
                  { value: "pause", label: "仅暂停此实例任务", description: "停止本实例，让其他并发实例继续运行" },
                ],
              });
              if (choice === "delete") {
                await deleteAccount(username);
                log.info(`${label} 用户选择删除不存在的账号记录`);
                return { stage: "unverified_proton", action: "deleted", skipped: true };
              }
              if (choice === "pause") {
                throw new AiFatalError(`用户选择暂停：${email} 在 Proton 上不存在`, "account_not_exist");
              }
              effectivePolicy = choice === "reregister" ? "reregister" : "mark_invalid";
            }

            if (effectivePolicy === "mark_invalid") {
              await mutateAccount(username, acc => {
                acc.proton_verified = false;
                acc.proton_status = "未注册";
                acc.check_state = "未创建";
                acc.check_error = "探测登录时 Proton 返回账号不存在或密码不匹配";
                acc.checked_at = new Date().toISOString();
              });
              log.info(`${label} Proton 账号不存在，按策略标记为“未创建”并跳过`);
              return { stage: "unverified_proton", action: "marked_invalid", skipped: true };
            }
            // Policy: reregister using existing username/password on clean browser.
            await cage.step(`${label} 重新注册 Proton 账号`, async () => {
              await cleanInstanceEnvironment(cage, log, inst);
              await callMcp(cage, "browser_navigate", { ...P, url: PROTON_SIGNUP_URL });
              const subBtn = (q: any) => (q?.elements || []).find((e: any) => /立即创建免费(帐|账)户|Create free account|Start using Proton now/i.test(e.label || ""));
              let s = await settleWithAi(P, "Proton 注册页", "显示创建免费账户按钮", q => !!subBtn(q), protonCheck, "Proton", 35);
              const sub = subBtn(s);
              if (!sub) throw new Error("找不到 Proton 注册提交按钮");
              await clickAndType(P, { x: sub.x, y: sub.y - 80 }, username);
              await actMcp(cage, log, "browser_click", { ...P, x: sub.x, y: sub.y });
              s = await settleWithAi(P, "Proton 密码设置页", "显示两个密码输入框", q => ((q.elements || []).filter((e: any) => e.tag === "input" && e.secret)).length >= 2, protonCheck, "Proton", 35);
              const pws = (s.elements || []).filter((e: any) => e.tag === "input" && e.secret).sort((a: any, b: any) => a.y - b.y);
              await clickAndType(P, pws[0], password);
              await clickAndType(P, pws[1], password);
              const nextBtn = submitBelow(s, pws[1]);
              if (nextBtn) await actMcp(cage, log, "browser_click", { ...P, x: nextBtn.x, y: nextBtn.y });
              const done = await settleWithAi(
                P,
                "Proton 注册完成页",
                "进入恢复短语、设置昵称、欢迎页或 Proton Mail",
                q => /保存您的恢复短语|Save your recovery|设置昵称|Set a display name|前往 Proton Mail|Go to Proton Mail/i.test(q.text || "") || MAIL_HOST.test(hostOf(q.url || "")),
                protonCheck,
                "Proton",
                60,
              );
              log.info(`${label} Proton 重注册到达：${done?.title}`);
              await mutateAccount(username, acc => {
                acc.proton_verified = true;
                acc.proton_status = "已创建";
                acc.instance = inst.name;
                acc.instance_id = inst.id;
                delete acc.last_error;
                delete acc.fault_category;
              });
            });
          } else {
            await mutateAccount(username, acc => {
              acc.proton_verified = true;
              acc.proton_status = "已创建";
              acc.instance = inst.name;
              acc.instance_id = inst.id;
              delete acc.last_error;
              delete acc.fault_category;
            });
          }
          currentStage = classifyAccount(await mutateAccount(username, () => {}));
        } else {
          // Ensure Proton Mail is signed in for needs_recovery or needs_claude.
          await cage.step(`${label} 登录 Proton`, async () => {
            const r = await signInProton();
            if (!r.exists) throw new Error(`账号 ${email} 在 Proton 上已不存在或密码无效`);
          });
        }

        const ensureRecoveryEmailVerified = async (): Promise<boolean> => {
          let newlyBound = false;
          await mailVerifyLock(async () => {
            await callMcp(cage, "browser_navigate", { ...P, url: "https://account.proton.me/u/1/mail/recovery/email" });
            const emailInp = (q: any) => (q?.elements || []).find((e: any) => e.tag === "input" && e.type === "email");
            let rp = await settleWithAi(P, "Proton 密保邮箱页", "URL 包含 /recovery/email 且显示邮箱输入框", q => /\/recovery\/email/.test(q.url || "") && !!emailInp(q), protonCheck, "Proton", 35);
            let started = 0;
            for (let r = 0; !started && r < 10; r++) {
              rp = (await psnap()) || rp;
              const pw = passBox(rp);
              const btn = (re: RegExp) => (rp.elements || []).find((e: any) => e.tag === "button" && re.test(e.label || ""));
              const inp = emailInp(rp);
              if (pw) {
                await clickAndType(P, pw, password);
                const ok = btn(/^\s*(身份验证|Authenticate)\s*$/);
                if (ok) await actMcp(cage, log, "browser_click", { ...P, x: ok.x, y: ok.y });
              } else if (/已验证|Verified/i.test(rp.text || "") && !/未验证|Not verified|Unverified/i.test(rp.text || "") && inp?.value === RECOVERY_EMAIL) {
                started = -1;
                break;
              } else if (inp && inp.value !== RECOVERY_EMAIL && !btn(/^\s*(更改|Change|Edit)\s*$/)) {
                await clickAndType(P, inp, RECOVERY_EMAIL);
                newlyBound = true;
              } else {
                const actBtn = btn(/^\s*(邮箱验证|Verify email|添加并验证|Add and verify|验证|Verify)\s*$/);
                if (actBtn) {
                  await actMcp(cage, log, "browser_click", { ...P, x: actBtn.x, y: actBtn.y });
                  if (/邮箱验证|Verify email/.test(actBtn.label || "")) {
                    started = Date.now();
                    newlyBound = true;
                  }
                }
              }
              await cage.sleep(1200);
            }
            if (started > 0) {
              newlyBound = true;
              let link = "";
              while (!link) {
                if (Date.now() - started > VERIFY_MAIL_WAIT_MS) throw new Error("等待密保验证邮件超时");
                await cage.sleep(4500);
                const found = await callMcp(cage, "mail_search", {
                  account: RECOVERY_EMAIL,
                  query: `to:${RECOVERY_EMAIL} from:(proton.me OR protonmail.com) newer_than:1h`,
                  limit: 10,
                }).catch(() => null);
                for (const m of found?.messages || []) {
                  if (Date.parse(m.date) < started - 60_000) continue;
                  const detail = await callMcp(cage, "mail_read", { account: RECOVERY_EMAIL, id: m.id }).catch(() => null);
                  const body = `${detail?.body || ""}\n${m.snippet || ""}`;
                  if (!body.includes(username) && !/verif|验证/i.test(`${m.subject} ${body}`)) continue;
                  const links = (body.match(/https:\/\/[^\s"'<>\)\]]+/g) || []).map(u => u.replace(/[.,;]+$/, ""));
                  link = links.find(u => /proton\.me|protonmail\.com/.test(hostOf(u)) && /verif|token|confirm/i.test(u)) || "";
                  if (link) break;
                }
              }
              const vtab = await takeTab(cage, log, inst, link, /(^|\.)proton\.me$/, [ptab]);
              await cage.sleep(3000);
              await callMcp(cage, "browser_close", { instance: inst.id, tab: vtab }).catch(() => null);
            }
            await mutateAccount(username, acc => {
              acc.recovery_email = RECOVERY_EMAIL;
              acc.recovery_email_verified = true;
              acc.recovery_email_checked_at = new Date().toISOString();
            });
          });
          return newlyBound;
        };

        // Stage 2: Recovery email binding & verification under MailVerifyLock.
        if (currentStage === "needs_recovery") {
          await cage.step(`${label} 绑定并验证密保邮箱`, async () => {
            await ensureRecoveryEmailVerified();
          });
          currentStage = classifyAccount(await mutateAccount(username, () => {}));
        }

        // Stage 3: Claude registration / login & sessionKey capture.
        if (currentStage === "needs_claude") {
          await cage.step(`${label} 登录 Claude 并提取 Session Key`, async () => {
            const ctab = await takeTab(cage, log, inst, CLAUDE_URL, CLAUDE_HOST, [ptab]);
            const C = { instance: inst.id, tab: ctab };
            const csnap = () => callMcp(cage, "browser_snapshot", C).catch(() => null);
            await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
            const emailBox = (p: any) => (p?.elements || []).find((e: any) => e.tag === "input" && (e.type === "email" || /mail|メール|邮箱|郵件/i.test(e.label || "")));
            const signedIn = (p: any) => CLAUDE_HOST.test(hostOf(p?.url || "")) && !/\/(login|magic-link|verify)/.test(p?.url || "") && !emailBox(p);
            let p = await settleWithAi(C, "claude.ai 登录页", "显示邮箱输入框或已登录主页", q => !!emailBox(q) || signedIn(q), CLAUDE_CHECK, "claude.ai", 40);

            if (!signedIn(p)) {
              const box = emailBox(p);
              await clickAndType(C, box, email);
              p = (await csnap()) || p;
              const go = (p.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > box.y && e.label && !/Google|Apple|SSO/i.test(e.label)).sort((a: any, b: any) => a.y - b.y)[0];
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

              let link = "", code = "";
              let checkedRecoveryRetry = false;
              for (let tries = 0; !link && !code; tries++) {
                if (Date.now() - sentAt > CLAUDE_MAIL_WAIT_MS) {
                  if (checkedRecoveryRetry) {
                    throw new Error("等待 Claude 登录邮件超时（已确认恢复邮箱并重发，仍未收到）");
                  }
                  checkedRecoveryRetry = true;
                  log.warn(`${label} 等待 Claude 登录邮件超时，先检查 Proton 恢复邮箱绑定/验证状态…`);
                  const newlyBound = await ensureRecoveryEmailVerified().catch((recErr: any) => {
                    log.warn(`${label} 恢复邮箱复检出现提示：${recErr?.message || recErr}`);
                    return false;
                  });
                  log.info(`${label} 恢复邮箱复检完成（${newlyBound ? "已补绑或新验证恢复邮箱" : "恢复邮箱已处于已验证状态"}），回到 claude.ai 重新发送登录邮件…`);
                  await actTab(cage, log, inst, C, CLAUDE_HOST, CLAUDE_URL, "browser_activate", { show: true });
                  await callMcp(cage, "browser_navigate", { ...C, url: CLAUDE_URL }).catch(() => null);
                  const rp = await settleWithAi(C, "claude.ai 重发登录页", "显示邮箱输入框或已登录主页", q => !!emailBox(q) || signedIn(q), CLAUDE_CHECK, "claude.ai", 30);
                  if (signedIn(rp)) break;
                  const rbox = emailBox(rp);
                  if (rbox) {
                    await clickAndType(C, rbox, email);
                    const rp2 = (await csnap()) || rp;
                    const rgo = (rp2.elements || []).filter((e: any) => (e.tag === "button" || e.type === "submit") && e.y > rbox.y && e.label && !/Google|Apple|SSO/i.test(e.label)).sort((a: any, b: any) => a.y - b.y)[0];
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
                let inbox: any = null, search: any = null;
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
                const boxes = (inbox?.elements || []).filter((e: any) => e.tag === "input" && e.type === "checkbox" && e.y > 150).sort((a: any, b: any) => a.y - b.y);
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
              } else {
                const q = await csnap();
                const inp = (q?.elements || []).find((e: any) => e.tag === "input" && !e.secret && e.type !== "email" && e.type !== "checkbox");
                if (!inp) throw new Error("claude.ai 找不到验证码输入框");
                await clickAndType(C, inp, code);
                await actMcp(cage, log, "browser_key", { ...C, key: "Enter" });
              }
              p = await settleWithAi(C, "Claude 登录后主页或引导页", "URL 离开 /login 且页面完成加载", q => signedIn(q) || /onboarding|お名前|name|age/i.test(q.url + " " + (q.text || "")), CLAUDE_CHECK, "claude.ai", 60);
            }

            // Finish simple onboarding if needed so sessionKey cookie settles.
            for (let step = 0; step < 8 && /onboarding/i.test(p?.url || ""); step++) {
              const goBtn = (p?.elements || []).find((e: any) => e.tag === "button" && /無料プラン|Free|続行|次へ|Continue|Next|Agree|同意|スキップ|Skip/i.test(e.label || ""));
              if (goBtn) await actMcp(cage, log, "browser_click", { ...C, x: goBtn.x, y: goBtn.y });
              await cage.sleep(1500);
              p = (await csnap()) || p;
            }

            let value = "", info: any = null;
            for (let i = 0; i < 15 && !value; i++) {
              if (i) await cage.sleep(1500);
              const list = await callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: ctab, mode: "list", scope: "site", query: "sessionKey" } });
              info = (list.cookies || []).find((c: any) => c.name === "sessionKey" && /(^|\.)claude\.ai$/.test(c.domain));
              if (!info) continue;
              const d = await callMcp(cage, "cage_call", { instance: inst.id, operation: "browser.cookies", input: { id: ctab, mode: "details", scope: "site", query: "sessionKey", cookieKey: info.key } });
              value = d.value || "";
            }
            if (!value) throw new Error("读不到 claude.ai 的 sessionKey Cookie");

            const savedAcc = await mutateAccount(username, acc => {
              acc.claude_email = email;
              acc.claude_session_key = value;
              acc.claude_session_key_expires = info.expires ? new Date(info.expires * 1000).toISOString() : null;
              acc.claude_session_key_saved_at = new Date().toISOString();
              delete acc.last_error;
              delete acc.fault_category;
            });
            log.info(`${label} 已保存 Claude Session Key（${mask(value.slice(0, 14))}…）`);

            if (testAfter && savedAcc) {
              try {
                const tested = { ...savedAcc };
                await testKeys(cage, log, [tested]);
                await mutateAccount(username, acc => Object.assign(acc, tested));
              } catch (e: any) {
                log.warn(`${label} 状态检测失败（密钥已保留）：${e?.message || e}`);
              }
            }
          });
        }

        const latest = await mutateAccount(username, () => {});
        return { username, final_stage: classifyAccount(latest), check_state: latest?.check_state || null };
      } catch (err: any) {
        if (err instanceof UserChoiceSignal) {
          if (err.choice === "delete") {
            await deleteAccount(username);
            log.info(`${label} 按用户决策已从账号管理中删除`);
            return { username, action: "deleted", skipped: true };
          }
          if (err.choice === "skip") {
            await mutateAccount(username, acc => {
              acc.check_state = acc.check_state || "已跳过";
              acc.check_error = err.reason || "用户选择跳过";
            });
            log.info(`${label} 按用户决策跳过`);
            return { username, action: "skipped", skipped: true };
          }
        }
        await mutateAccount(username, acc => {
          acc.last_error = String(err?.message || err);
          acc.fault_category = err instanceof AiFatalError ? err.category : "runtime_error";
          acc.fault_at = new Date().toISOString();
        }).catch(() => null);
        throw err;
      }
    },
  });

  cage.status("");
  const allRows = [...checkRows, ...summary.rows];
  log.info(`继续补全完成：已完成 ${summary.completed + checkRows.filter(r => r.ok).length}，故障暂停 ${summary.paused + checkRows.filter(r => !r.ok).length}，跳过 ${summary.skipped}`);
  return {
    total: allTargets.length,
    completed: summary.completed + checkRows.filter(r => r.ok).length,
    paused: summary.paused + checkRows.filter(r => !r.ok).length,
    skipped: summary.skipped,
    rows: allRows,
  };
});
