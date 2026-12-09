import { app } from "cage:app";
import { type AiAssistConfig, AiFatalError, AiPermissionManager, aiRecoverStep } from "./ai-assist.ts";
import { buildTaskContext, createAccountAppTools, createEscalateToUserHandler, createToolAuthorizer } from "./ai-app-tools.ts";
import { HandoffStepSignal, RecordAndSkipSignal, UserChoiceSignal, pickRandomNickname } from "./claude-login.ts";
import {
  actMcp,
  actTab,
  callMcp,
  cleanInstanceEnvironment,
  createSerialLock,
  createProtonEmailVerifier,
  dismissProtonWelcome,
  ensureInstanceInternetOpen,
  findProtonRecoveryVerifyLink,
  hideToken,
  hostOf,
  isBrowserHost,
  limitTabs,
  presentInstanceWindow,
  resolveRecoveryConfig,
  takeTab,
  waitForBrowserHumanVerification,
} from "./browser-env.ts";
import { buildInstanceListFilterArgs, createStoreQueue, normalizeBatchConfig } from "./batch.ts";
import {
  type AccountStage,
  type AffinityDecisionInfo,
  type ResumeConfig,
  classifyAccount,
  runResumePool,
  selectResumeTargets,
} from "./resume-model.ts";
import {
  deleteAccountSession,
  exportSiteSession,
  findRememberedProtonAccount,
  importSiteSession,
  loadAccountSession,
  saveAccountSession,
} from "./session-store.ts";
import {
  type IPUsageRecord,
  classifyFault,
  normalizeSchedulerPolicy,
  pruneIPUsageHistory,
  resolveInstanceExitIP,
  summarizeIPUsage,
} from "./scheduler.ts";
import { derive, testKeys } from "./tester.ts";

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
const PROTON_SUSPENDED = /Account suspended|account has been suspended|suspended due to|アカウントが停止|账号已被(暂停|封禁|停用)/i;
const NICKNAMES = [
  "小林", "阿杰", "晓雨", "Mika", "Leo", "Nina", "Kai", "Yuki", "阿明", "小雪",
  "Hana", "Sora", "Ren", "Luna", "明远", "思琪", "Aiko", "Theo", "子涵", "Ivy",
];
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

const RESUME_PIPELINE_STEPS = [
  "proton_verify_or_login",
  "proton_recovery_bind",
  "claude_login",
  "claude_onboarding",
  "extract_session_key",
  "verify_session_key",
];

function parseResumeConfig(inputs: Record<string, any> = {}): ResumeConfig {
  const base = normalizeBatchConfig(inputs);
  const rawStages = Array.isArray(inputs.stages) ? inputs.stages.map(String) : [];
  const validStages: AccountStage[] = ["unverified_proton", "needs_recovery", "needs_claude", "needs_check"];
  const stages = rawStages.filter((s): s is AccountStage => validStages.includes(s as AccountStage));
  const usernames = Array.isArray(inputs.usernames)
    ? inputs.usernames.map((u: any) => String(u || "").trim()).filter(Boolean)
    : [];
  const unverifiedPolicy = inputs.unverified_policy === "reregister"
    ? "reregister"
    : inputs.unverified_policy === "ask_user"
      ? "ask_user"
      : "mark_invalid";
  const policy = normalizeSchedulerPolicy(inputs);
  return {
    stages: stages.length ? stages : validStages,
    usernames,
    unverifiedPolicy,
    concurrency: Math.max(1, Math.min(3, Number(inputs.concurrency) || base.concurrency || 2)),
    maxAccountsPerInstance: Math.max(1, Math.min(5, Math.trunc(Number(inputs.max_accounts_per_instance) || 1))),
    instanceMode: base.instanceMode,
    selectedInstanceIds: base.selectedIds,
    stopWhenDone: base.stopWhenDone,
    includeMarkedInvalid: Boolean(inputs.include_marked_invalid),
    ipQuotaWindowHours: policy.ipQuotaWindowHours,
    ipQuotaMaxCount: policy.ipQuotaMaxCount,
    badIPPolicy: policy.badIPPolicy,
    autoSwitchBadIP: policy.autoSwitchBadIP,
    maxIPFailovers: policy.maxIPFailovers,
    autoRetryRounds: policy.autoRetryRounds,
    ipChangePolicy: policy.ipChangePolicy,
    instanceGroup: base.instanceGroup,
    instanceCountry: base.instanceCountry,
    instanceTag: base.instanceTag,
  };
}

export default app(async ({ inputs, cage, log }: any) => {
  const cfg = parseResumeConfig(inputs || {});
  const showWindowSetting = String((await cage.settings.get("show_instance_window").catch(() => "")) || "").trim().toLowerCase();
  const alwaysShowWindow = ["on", "1", "true", "yes", "开"].includes(showWindowSetting);
  const testAfter = inputs?.test_after !== undefined ? Boolean(inputs.test_after) : true;
  const aiCfg: AiAssistConfig = {
    enabled: inputs?.ai_assist !== undefined ? Boolean(inputs.ai_assist) : true,
    provider: String(inputs?.ai_provider || "").trim() || undefined,
    maxSteps: 5,
  };
  const aiUserPrompt = String(inputs?.ai_user_prompt || "").trim() || undefined;

  const storeLock = createStoreQueue();
  const humanLock = createSerialLock();
  const mailVerifyLock = createSerialLock();
  const aiPermissionManager = new AiPermissionManager({
    cage,
    log,
    onPrompt: createToolAuthorizer({ cage, humanLock, label: "继续未完成账号" }),
  });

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

  const deleteAccount = (username: string, reason = "用户决策删除") =>
    storeLock(async () => {
      const saved: any[] = (await cage.store.get("accounts")) || [];
      const removed = saved.filter((r: any) => String(r.username || "").toLowerCase() === username.toLowerCase());
      const filtered = saved.filter((r: any) => String(r.username || "").toLowerCase() !== username.toLowerCase());
      await cage.store.set("accounts", filtered);
      const deletedList: any[] = (await cage.store.get("deleted_accounts")) || [];
      const now = new Date().toISOString();
      if (removed.length > 0) {
        for (const item of removed) {
          deletedList.push({
            ...item,
            deleted_at: now,
            deleted_reason: reason,
            deleted_from_action: "resume-accounts",
          });
        }
      } else {
        deletedList.push({
          username,
          deleted_at: now,
          deleted_reason: reason,
          deleted_from_action: "resume-accounts",
        });
      }
      await cage.store.set("deleted_accounts", deletedList);
    }).then(() => deleteAccountSession(cage, storeLock, username));

  const allAccounts: any[] = (await cage.store.get("accounts")) || [];
  const allTargets = selectResumeTargets(allAccounts, cfg);
  if (allTargets.length === 0) {
    cage.abort("没有符合条件的可继续账号（请检查阶段筛选或账号勾选）");
  }

  const checkOnlyTargets = allTargets.filter(t => t.stage === "needs_check");
  const vmTargets = allTargets.filter(t => t.stage !== "needs_check");
  const needsRecovery = vmTargets.some(t => t.stage === "needs_recovery" || (t.stage === "unverified_proton" && cfg.unverifiedPolicy !== "mark_invalid"));
  const recoveryCfg = needsRecovery
    ? await resolveRecoveryConfig(cage, log, inputs?.recovery_email)
    : (vmTargets.length ? await resolveRecoveryConfig(cage, log, inputs?.recovery_email).catch(() => null) : null);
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

  const listArgs = buildInstanceListFilterArgs({
    group: cfg.instanceGroup,
    country: cfg.instanceCountry,
    tag: cfg.instanceTag,
  });
  const allInstances: any[] = (await callMcp(cage, "instance_list", listArgs)) || [];
  const exits: any[] = (await callMcp(cage, "proxy_exits", {}).catch(() => [])) || [];
  const exitIPByProxy = new Map<string, string>();
  for (const ex of exits) {
    if (ex?.id && ex?.verification?.ip) exitIPByProxy.set(ex.id, ex.verification.ip);
  }
  const existingCompletedByInst = new Map<string, number>();
  for (const a of allAccounts) {
    if (a?.instance_id && classifyAccount(a) === "complete") {
      existingCompletedByInst.set(a.instance_id, (existingCompletedByInst.get(a.instance_id) || 0) + 1);
    }
  }
  const rawIPHistory: IPUsageRecord[] = (await cage.store.get("ip_usage_history")) || [];
  const ipUsage = summarizeIPUsage(rawIPHistory, cfg.ipQuotaWindowHours, Date.now(), allAccounts);
  const recordIPUsage = async (rec: IPUsageRecord) =>
    storeLock(async () => {
      const cur: IPUsageRecord[] = (await cage.store.get("ip_usage_history")) || [];
      cur.push(rec);
      await cage.store.set("ip_usage_history", pruneIPUsageHistory(cur, 7));
    });

  const poolFilterNote = [
    cfg.instanceGroup ? `分组=${cfg.instanceGroup === "__ungrouped__" ? "未分组" : cfg.instanceGroup}` : "",
    cfg.instanceCountry ? `国家=${cfg.instanceCountry}` : "",
    cfg.instanceTag ? `标签=${cfg.instanceTag}` : "",
  ].filter(Boolean).join("，");
  log.info(
    `继续未完成账号：待操作 ${vmTargets.length} 条，并发=${cfg.concurrency}，每实例上限=${cfg.maxAccountsPerInstance}，IP限额=${cfg.ipQuotaMaxCount ? `${cfg.ipQuotaMaxCount}次/${cfg.ipQuotaWindowHours}h` : "不限"}，坏IP策略=${cfg.badIPPolicy}，批末重试=${cfg.autoRetryRounds}轮，调度=${cfg.instanceMode}${poolFilterNote ? `，实例过滤=${poolFilterNote}` : ""}，未创建策略=${cfg.unverifiedPolicy}${recoveryCfg ? `，密保邮箱=${recoveryCfg.template}（收件=${recoveryCfg.mailAccount}）` : ""}，AI协助=${aiCfg.enabled ? (aiCfg.provider || "默认服务") : "关闭"}`,
  );

  const summary = await runResumePool({
    targets: vmTargets,
    instances: allInstances,
    cfg,
    actionName: "resume-accounts",
    exitIPByProxy,
    existingCompletedByInst,
    ipUsage,
    sleep: ms => cage.sleep(ms),
    onRecordIPUsage: recordIPUsage,
    onAccountSwitched: async (account, inst, info) => {
      const uname = String(account?.username || "").trim();
      if (!uname) return;
      await mutateAccount(uname, acc => {
        const modeLabel = info.reason === "same_country" ? "同国家自动切换" : "健康IP自动切换";
        acc.instance = inst.name;
        acc.instance_id = inst.id;
        if (info.toIP) {
          acc.exit_ip = info.toIP;
          acc.claude_exit_ip = info.toIP;
        }
        if (inst.exit_country) {
          acc.exit_country = inst.exit_country;
        }
        if (inst.exit_country_name) {
          acc.exit_location = inst.exit_country_name;
        }
        acc.last_ip_used_at = new Date().toISOString();
        acc.ip_switch_note = `${modeLabel}：${info.fromIP} → ${info.toIP || inst.name}${inst.exit_country ? ` (${inst.exit_country})` : ""}`;
      });
    },
    onAffinityDecision: async (info: AffinityDecisionInfo) => {
      const uname = info.account?.username || "";
      const alts = info.alternatives || [];
      const optList: { value: string; label: string; description?: string }[] = [];
      for (const alt of alts.slice(0, 3)) {
        optList.push({
          value: `switch:${alt.inst.id}`,
          label: `切换到 ${alt.inst.name}${alt.ip ? ` (${alt.ip})` : ""}`,
          description: `近${cfg.ipQuotaWindowHours}h 已用 ${alt.recentOk} 次`,
        });
      }
      if (info.kind === "affinity_drift" && info.boundInst) {
        optList.push({
          value: `keep:${info.boundInst.id}`,
          label: `仍使用原实例 ${info.boundInst.name} 的新 IP（${info.actualIP || "未知"}）`,
          description: "原登录 IP 已变化，继续在同台实例运行",
        });
      }
      optList.push({ value: "skip", label: "跳过此账号", description: "保留记录暂不切换 IP" });
      const msg = info.kind === "affinity_drift"
        ? `账号 ${uname} 此前在 ${info.expectedIP} 登录过 Claude，但原实例当前 IP 已变为 ${info.actualIP}，是否切换 IP 继续？`
        : `账号 ${uname} 此前在 ${info.expectedIP} 登录过 Claude（${info.reason || "原 IP 当前不可用"}），请选择处理方式：`;
      const ans = await humanLock(async () => {
        cage.status(`账号 ${uname} 原登录 IP 不可用或已变化，等待决定是否切换 IP…`);
        const chosen = await cage
          .ask({ title: `IP 亲和确认 · ${uname}`, message: msg, options: optList })
          .catch(() => "skip");
        cage.status("");
        return String(chosen || "skip");
      });
      if (ans.startsWith("switch:")) {
        const id = ans.slice("switch:".length);
        const hit = alts.find(a => a.inst.id === id)?.inst;
        if (hit) return { action: "switch_inst", inst: hit };
      }
      if (ans.startsWith("keep:") && info.boundInst) {
        return { action: "use_inst", inst: info.boundInst };
      }
      return { action: "skip" };
    },
    log,
    onProgress: msg => cage.status(msg),
    startInstance: async inst => {
      await callMcp(cage, "instance_start", { instance: inst.id }, 600);
      await ensureInstanceInternetOpen(cage, log, inst, "启动实例后检查外网状态");
    },
    stopInstance: async inst => {
      await callMcp(cage, "instance_close", { instance: inst.id }, 30).catch(() => null);
      await callMcp(cage, "instance_stop", { instance: inst.id }, 120);
    },
    cleanInstance: async inst => {
      await ensureInstanceInternetOpen(cage, log, inst, "操作前检查外网状态");
      await cleanInstanceEnvironment(cage, log, inst);
    },
    queryHostMemory: () => callMcp(cage, "host_memory", {}, 10).catch(() => null),
    runAccount: async ({ account, stage }, inst, workerIdx) => {
      const username = String(account.username);
      const email = `${username}@proton.me`;
      const password = String(account.password || "");
      const label = `[#${workerIdx + 1} ${inst.name} · ${username}]`;

      if (alwaysShowWindow && !isBrowserHost(cage)) {
        await presentInstanceWindow(cage, log, inst).catch((e: any) => {
          log.warn(`${label} 打开实例窗口失败：${e?.message || e}`);
        });
      }

      const escalateToUser = createEscalateToUserHandler({ cage, humanLock, label });

      const protonEmailAssist = new Map<string, (p: any) => Promise<boolean>>();
      const assistFor = (tab: string, site: string) => {
        if (site !== "Proton" || !recoveryCfg) return undefined;
        if (!protonEmailAssist.has(tab)) {
          protonEmailAssist.set(tab, createProtonEmailVerifier({
            cage, log, inst, tab, label, username,
            email: recoveryCfg.forUsername(username),
            mailAccount: recoveryCfg.mailAccount,
          }));
        }
        return protonEmailAssist.get(tab);
      };

      const awaitHuman = (tab: string, site: string, shown: (p: any) => boolean) =>
        humanLock(async () => {
          const assist = assistFor(tab, site);
          if (isBrowserHost(cage)) {
            await waitForBrowserHumanVerification({
              cage,
              log,
              inst,
              tab,
              site,
              message: `${label} 需要完成 ${site} 人机验证。当前在浏览器环境运行，请在新标签页打开实例工作台完成操作，完成后程序会自动继续。${assist ? `（若选择「邮箱」验证方式，程序会自动填写 ${recoveryCfg!.forUsername(username)} 并读取验证码）` : ""}`,
              shown,
              checkFailed: CHECK_FAILED,
              checkRetry: CHECK_RETRY,
              humanWaitMs: HUMAN_WAIT_MS,
              assist,
            });
            return;
          }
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
            } else if (p && assist) {
              await assist(p).catch((e: any) => log.warn(`${label} 邮箱验证辅助出错：${e?.message || e}`));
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
            userPrompt: aiUserPrompt,
            permissionManager: aiPermissionManager,
            taskContext: buildTaskContext({
              action: "resume-accounts",
              stepName: goal,
              pipelineSteps: RESUME_PIPELINE_STEPS,
              currentStep: goal,
              account,
              username,
              tabs: { proton: ptab, active: T.tab },
            }),
            appTools: createAccountAppTools({
              cage,
              log,
              inst,
              defaultTab: T.tab,
              username,
              getAccount: () => mutateAccount(username, () => {}),
              mutateAccount: fn => mutateAccount(username, fn),
              deleteAccount: reason => deleteAccount(username, reason),
            }),
            onEscalateToUser: escalateToUser,
          });
          if (rec.outcome === "retry_step") continue;
          if (rec.outcome === "need_human") {
            await awaitHuman(T.tab, site, p => !(ready(p)));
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
            userPrompt: aiUserPrompt,
            permissionManager: aiPermissionManager,
            taskContext: buildTaskContext({
              action: "resume-accounts",
              stepName: desc,
              pipelineSteps: RESUME_PIPELINE_STEPS,
              currentStep: desc,
              account,
              username,
              tabs: { proton: ptab, active: T.tab },
            }),
            appTools: createAccountAppTools({
              cage,
              log,
              inst,
              defaultTab: T.tab,
              username,
              getAccount: () => mutateAccount(username, () => {}),
              mutateAccount: fn => mutateAccount(username, fn),
              deleteAccount: reason => deleteAccount(username, reason),
            }),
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
      const savedProtonSnapshot = await loadAccountSession(cage, username, "proton");
      const ptab = await takeTab(cage, log, inst, savedProtonSnapshot ? "about:blank" : PROTON_LOGIN_URL, /(^|\.)proton\.me$/);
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
      const protonCheck = (p: any) =>
        VERIFICATION.test(p?.text || "") ||
        /人間であることを確認|セキュリティ検証|Verify you are human/i.test(p?.text || "") ||
        ((p?.frames || []) as string[]).some(s => /captcha|hcaptcha|arkose|turnstile|verify\.proton/i.test(s));

      const exportAndSaveProton = async () => {
        const bundle = await exportSiteSession(cage, log, inst, ptab, "proton");
        if (bundle) {
          await saveAccountSession(cage, storeLock, username, "proton", bundle).catch((e: any) =>
            log?.warn?.(`${label} 保存 Proton 会话快照失败（不影响继续）：${e?.message || e}`),
          );
        }
      };

      // Helper: sign into Proton; tries saved session first, then detects non-existent credentials cleanly.
      const signInProton = async () => {
        if (!password) throw new Error(`账号 ${email} 缺少 Proton 密码`);
        const isSignedInProton = (q: any) =>
          Boolean(q) && (LOGGED_IN.test(q.url || "") || (/(^|\.)proton\.me$/.test(hostOf(q.url || "")) && !/\/login|\/switch|\/mail$/.test(q.url || "") && !userBox(q) && !passBox(q)));

        let p: any = null;
        let skipToPassword = false;
        const savedProton = savedProtonSnapshot || (await loadAccountSession(cage, username, "proton"));
        if (savedProton) {
          const imported = await importSiteSession(cage, log, inst, ptab, savedProton, "https://mail.proton.me");
          if (imported?.ok) {
            await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, "https://mail.proton.me/inbox", "browser_activate", { show: true });
            await callMcp(cage, "browser_navigate", { ...P, url: "https://mail.proton.me/inbox" }).catch(() => null);
            for (let i = 0; i < 12; i++) {
              await cage.sleep(1200);
              const q = await psnap();
              if (!q) continue;
              if (isSignedInProton(q)) {
                log.info(`${label} 已通过持久化会话免密进入 Proton`);
                await exportAndSaveProton();
                return { exists: true };
              }
              if (/\/switch/.test(q.url || "")) {
                const card = findRememberedProtonAccount(q, email, username);
                if (card) {
                  log.info(`${label} 在 Proton 账号选择页点击已记住账号 ${email}`);
                  await actMcp(cage, log, "browser_click", { ...P, x: card.x, y: card.y });
                  for (let j = 0; j < 10; j++) {
                    await cage.sleep(1200);
                    const q2 = await psnap();
                    if (!q2) continue;
                    if (isSignedInProton(q2)) {
                      log.info(`${label} 点击已记住账号后直接恢复 Proton 登录`);
                      await exportAndSaveProton();
                      return { exists: true };
                    }
                    if (passBox(q2) && !userBox(q2)) {
                      p = q2;
                      skipToPassword = true;
                      break;
                    }
                  }
                  break;
                }
              }
              if (userBox(q) || passBox(q)) break;
            }
          }
          if (!skipToPassword) {
            log.info(`${label} 已保存的 Proton 会话需要重新认证，回退账号密码登录…`);
          }
        }

        if (!skipToPassword) {
          await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, PROTON_LOGIN_URL, "browser_activate", { show: true });
          await callMcp(cage, "browser_navigate", { ...P, url: PROTON_LOGIN_URL });
          const onLogin = (q: any) => protonLoaded(q) && !!userBox(q);
          const onSwitch = (q: any) => protonLoaded(q) && (!!addAccount(q) || !!signOutAll(q) || /\/switch/.test(q.url || ""));
          p = await settleWithAi(P, "打开 Proton 登录页", "显示用户名/邮箱输入框", q => onLogin(q) || onSwitch(q), protonCheck, "Proton", 45);
          if (!onLogin(p)) {
            if (/\/switch/.test(p?.url || "")) {
              const card = findRememberedProtonAccount(p, email, username);
              if (card) {
                await actMcp(cage, log, "browser_click", { ...P, x: card.x, y: card.y });
                for (let i = 0; i < 10; i++) {
                  await cage.sleep(1000);
                  const q2 = await psnap();
                  if (q2 && isSignedInProton(q2)) {
                    await exportAndSaveProton();
                    return { exists: true };
                  }
                  if (q2 && passBox(q2)) {
                    p = q2;
                    skipToPassword = true;
                    break;
                  }
                }
              }
            }
          }
          if (!skipToPassword) {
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
          }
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
            if (PROTON_SUSPENDED.test(q.text || "")) {
              const reason = "Proton 弹窗提示 Account suspended（账号已被反滥用系统封禁），无法继续登录。";
              await mutateAccount(username, acc => {
                acc.proton_status = "已封禁";
                acc.banned = true;
                acc.last_error = reason;
                acc.fault_category = "banned";
                acc.fault_at = new Date().toISOString();
                acc.check_state = "已封禁";
                acc.check_error = reason;
              }).catch(() => null);
              const chosen = await escalateToUser({
                reason,
                category: "banned",
                options: [
                  { value: "delete", label: "删除此账号记录", description: "从「账号管理」移除并记入「已删除记录」" },
                  { value: "skip", label: "标记已封禁并跳过", description: "保留记录（标记为已封禁），继续处理下一个账号" },
                  { value: "pause", label: "仅暂停此实例任务", description: "停止本实例，让其他并发实例继续运行" },
                ],
              });
              if (chosen === "delete" || chosen === "skip") {
                throw new UserChoiceSignal(chosen, reason);
              }
              throw new AiFatalError(reason, "banned");
            }
            if (PROTON_BAD_CREDS.test(q.text || "")) return { exists: false };
            const ok = LOGGED_IN.test(q.url || "") || (/(^|\.)proton\.me$/.test(hostOf(q.url || "")) && !/\/login|\/switch/.test(q.url || "") && !passBox(q));
            if (ok) {
              await exportAndSaveProton();
              return { exists: true };
            }
          }
          const rec = await aiRecoverStep({
            cage,
            log,
            inst,
            tab: P.tab,
            goal: "完成 Proton 登录并进入收件箱或控制台",
            expected: "URL 进入 account.proton.me/u/ 或 mail.proton.me",
            errorText: "提交 Proton 密码后未进入已登录页面",
            checkReady: q => LOGGED_IN.test(q?.url || "") || MAIL_HOST.test(hostOf(q?.url || "")) || PROTON_BAD_CREDS.test(q?.text || ""),
            cfg: aiCfg,
            userPrompt: aiUserPrompt,
            permissionManager: aiPermissionManager,
            taskContext: buildTaskContext({
              action: "resume-accounts",
              stepName: "proton_login",
              pipelineSteps: RESUME_PIPELINE_STEPS,
              currentStep: "proton_verify_or_login",
              account,
              username,
              tabs: { proton: P.tab, active: P.tab },
            }),
            appTools: createAccountAppTools({
              cage,
              log,
              inst,
              defaultTab: P.tab,
              username,
              getAccount: () => mutateAccount(username, () => {}),
              mutateAccount: fn => mutateAccount(username, fn),
              deleteAccount: reason => deleteAccount(username, reason),
            }),
            onEscalateToUser: escalateToUser,
          });
          if (rec.outcome === "need_human" || rec.outcome === "retry_step") {
            await awaitHuman(
              P.tab,
              "Proton",
              q =>
                protonCheck(q) ||
                !(
                  LOGGED_IN.test(q?.url || "") ||
                  (/(^|\.)proton\.me$/.test(hostOf(q?.url || "")) && !/\/login|\/switch/.test(q?.url || "") && !passBox(q)) ||
                  PROTON_BAD_CREDS.test(q?.text || "")
                ),
            );
          } else if (rec.outcome === "user_choice") {
            if (rec.choice === "reregister") return { exists: false, forceReregister: true };
            throw new UserChoiceSignal(rec.choice, rec.reason);
          } else if (rec.outcome === "handoff_step") {
            throw new HandoffStepSignal(rec.resumeAtStep, rec.statePatch, rec.reason);
          } else if (rec.outcome === "record_and_skip") {
            throw new RecordAndSkipSignal(rec);
          }
          const after = (await psnap()) || rec.snapshot;
          if (PROTON_BAD_CREDS.test(after?.text || "")) return { exists: false };
          const signedInNow =
            LOGGED_IN.test(after?.url || "") ||
            (/(^|\.)proton\.me$/.test(hostOf(after?.url || "")) && !/\/login|\/switch/.test(after?.url || "") && !passBox(after));
          if (!signedInNow) {
            throw new Error(`完成恢复/人机验证后仍未进入 Proton 已登录页（当前：${after?.title || "未知"} ${hideToken(after?.url || "")}）`);
          }
        }
        await exportAndSaveProton();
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
                await deleteAccount(username, "探测登录时 Proton 账号不存在，用户选择删除");
                log.info(`${label} 用户选择删除不存在的账号记录（已记入「已删除记录」）`);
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
              await cage.sleep(1500);
              s = (await psnap()) || s;
              const sub = subBtn(s);
              if (!sub) throw new Error("找不到 Proton 注册提交按钮");
              for (let tryFill = 0; tryFill < 3; tryFill++) {
                const curSub = subBtn((await psnap()) || s) || sub;
                await clickAndType(P, { x: curSub.x, y: curSub.y - 80 }, username);
                await actMcp(cage, log, "browser_click", { ...P, x: curSub.x, y: curSub.y });
                await cage.sleep(4000);
                const afterClick = await psnap();
                if (!afterClick || protonCheck(afterClick) || ((afterClick.elements || []).filter((e: any) => e.tag === "input" && e.secret)).length >= 2 || !subBtn(afterClick)) {
                  break;
                }
                log.warn(`${label} 注册页点击提交后仍在当前页，重试填写用户名（第 ${tryFill + 1} 次）`);
              }
              s = await settleWithAi(P, "Proton 密码设置页", "显示两个密码输入框", q => ((q.elements || []).filter((e: any) => e.tag === "input" && e.secret)).length >= 2, protonCheck, "Proton", 35);
              const pws = (s.elements || []).filter((e: any) => e.tag === "input" && e.secret).sort((a: any, b: any) => a.y - b.y);
              await clickAndType(P, pws[0], password);
              await clickAndType(P, pws[1], password);
              const nextBtn = submitBelow(s, pws[1]);
              if (nextBtn) await actMcp(cage, log, "browser_click", { ...P, x: nextBtn.x, y: nextBtn.y });
              let done = await settleWithAi(
                P,
                "Proton 注册完成页",
                "进入恢复短语、设置昵称、欢迎页或 Proton Mail",
                q => /保存您的恢复短语|Save your recovery|设置昵称|Set a display name|Choose a display name|前往 Proton Mail|Go to Proton Mail/i.test(q.text || "") || MAIL_HOST.test(hostOf(q.url || "")),
                protonCheck,
                "Proton",
                60,
              );
              log.info(`${label} Proton 重注册到达：${done?.title}`);

              // Match fresh registration post-signup steps: recovery phrase -> display name -> welcome mail -> dismiss welcome modal.
              if (/保存您的恢复短语|Save your recovery phrase/i.test(done?.text || "")) {
                let sRec = done;
                const boxes = () => (sRec?.elements || []).filter((e: any) => e.tag === "input" && e.type === "checkbox");
                for (let attempt = 0; attempt < 3 && boxes()[0] && !boxes()[0].checked; attempt++) {
                  const box = boxes()[0];
                  await actMcp(cage, log, "browser_click", { ...P, x: box.x, y: box.y });
                  await cage.sleep(600);
                  sRec = (await psnap()) || sRec;
                }
                let nextBtn: any = null;
                for (let w = 0; w < 10 && !nextBtn; w++) {
                  if (w) { await cage.sleep(500); sRec = (await psnap()) || sRec; }
                  nextBtn = (sRec?.elements || []).find((e: any) => e.tag === "button" && /^\s*(继续|Continue)\s*$/.test(e.label || ""));
                }
                if (nextBtn) {
                  await actMcp(cage, log, "browser_click", { ...P, x: nextBtn.x, y: nextBtn.y });
                  done = await settleWithAi(
                    P,
                    "Proton 设置昵称或欢迎页",
                    "离开恢复短语页",
                    q => !/保存您的恢复短语|Save your recovery phrase/i.test(q.text || ""),
                    protonCheck,
                    "Proton",
                    30,
                  );
                }
              }

              if (/设置昵称|Set a display name|Choose a display name/i.test(done?.text || "")) {
                const nickField = (done?.elements || []).find((e: any) => e.tag === "input" && !e.secret && (!e.type || e.type === "text"));
                const chosenNick = String(account.nickname || "").trim() || NICKNAMES[cage.random.int(NICKNAMES.length)];
                if (nickField) {
                  await clickAndType(P, nickField, chosenNick);
                  await mutateAccount(username, acc => {
                    acc.nickname = chosenNick;
                  });
                }
                const sNick = (await psnap()) || done;
                const nextBtn = (sNick?.elements || []).find((e: any) => e.tag === "button" && /^\s*(继续|Continue)\s*$/.test(e.label || ""));
                if (nextBtn) {
                  await actMcp(cage, log, "browser_click", { ...P, x: nextBtn.x, y: nextBtn.y });
                  done = await settleWithAi(
                    P,
                    "Proton 欢迎页或邮箱页",
                    "离开设置昵称页",
                    q => !/设置昵称|Set a display name|Choose a display name/i.test(q.text || ""),
                    protonCheck,
                    "Proton",
                    30,
                  );
                }
              }

              const mailLink = (done?.elements || []).find((e: any) => e.tag === "a" && /前往 Proton Mail|Go to Proton Mail/i.test(e.label || ""));
              if (mailLink) {
                await actMcp(cage, log, "browser_click", { ...P, x: mailLink.x, y: mailLink.y });
                await settleWithAi(
                  P,
                  "打开 Proton Mail 收件箱",
                  "进入 mail.proton.me",
                  q => MAIL_HOST.test(hostOf(q?.url || "")) || LOGGED_IN.test(q?.url || ""),
                  protonCheck,
                  "Proton",
                  30,
                );
              }
              await dismissProtonWelcome(cage, log, inst, P).catch(() => false);

              await mutateAccount(username, acc => {
                acc.proton_verified = true;
                acc.proton_status = "已创建";
                acc.instance = inst.name;
                acc.instance_id = inst.id;
                delete acc.last_error;
                delete acc.fault_category;
              });
              await exportAndSaveProton();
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
          const accountRecoveryEmail = recoveryCfg ? recoveryCfg.forUsername(username) : "";
          const recoveryMailAccount = recoveryCfg ? recoveryCfg.mailAccount : "";
          if (!accountRecoveryEmail || !recoveryMailAccount) {
            throw new Error("未配置辅助邮箱或收件邮箱，无法绑定 Proton 恢复邮箱");
          }
          let newlyBound = false;
          await mailVerifyLock(async () => {
            await callMcp(cage, "browser_navigate", { ...P, url: "https://account.proton.me/u/1/mail/recovery/email" });
            const emailInp = (q: any) => (q?.elements || []).find((e: any) => e.tag === "input" && e.type === "email");
            let rp = await settleWithAi(P, "Proton 密保邮箱页", "URL 包含 /recovery/email 且显示邮箱输入框", q => /\/recovery\/email/.test(q.url || "") && !!emailInp(q), protonCheck, "Proton", 35);
            let started = 0;
            for (let r = 0; !started && r < 12; r++) {
              rp = (await psnap()) || rp;
              const pw = passBox(rp);
              const btn = (re: RegExp) => (rp.elements || []).find((e: any) => e.tag === "button" && re.test(e.label || ""));
              const inp = emailInp(rp);
              const confirmBtn = btn(/^\s*(邮箱验证|Verify email)\s*$/);
              const changeBtn = btn(/^\s*(更改|Change|Edit)\s*$/);
              if (pw) {
                await clickAndType(P, pw, password);
                const ok = btn(/^\s*(身份验证|Authenticate)\s*$/);
                if (ok) await actMcp(cage, log, "browser_click", { ...P, x: ok.x, y: ok.y });
              } else if (confirmBtn) {
                await actMcp(cage, log, "browser_click", { ...P, x: confirmBtn.x, y: confirmBtn.y });
                started = Date.now();
                newlyBound = true;
                log.info(`${label} 已触发 Proton 验证邮件发送至 ${accountRecoveryEmail}（由 ${recoveryMailAccount} 查收）`);
              } else if (/已验证|Verified/i.test(rp.text || "") && !/未验证|Not verified|Unverified/i.test(rp.text || "") && inp?.value === accountRecoveryEmail) {
                log.info(`${label} 密保邮箱 ${accountRecoveryEmail} 已处于已验证状态`);
                started = -1;
                break;
              } else if (changeBtn && inp && inp.value !== accountRecoveryEmail) {
                await actMcp(cage, log, "browser_click", { ...P, x: changeBtn.x, y: changeBtn.y });
              } else if (inp && inp.value !== accountRecoveryEmail && !changeBtn) {
                await clickAndType(P, inp, accountRecoveryEmail);
                log.info(`${label} 已填写密保邮箱 ${accountRecoveryEmail}`);
                newlyBound = true;
              } else {
                const actBtn = btn(/^\s*(添加并验证|Add and verify|保存|Save|验证|Verify)\s*$/);
                if (actBtn) {
                  await actMcp(cage, log, "browser_click", { ...P, x: actBtn.x, y: actBtn.y });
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
                const hit = await findProtonRecoveryVerifyLink(
                  cage,
                  recoveryMailAccount,
                  accountRecoveryEmail,
                  username,
                  started,
                  msg => log.warn(`${label} ${msg}`),
                );
                if (hit) {
                  link = hit.link;
                  log.info(`${label} 已在 ${recoveryMailAccount} 收到转发验证邮件“${hit.mail?.subject || ""}”`);
                }
              }
              const vtab = await takeTab(cage, log, inst, link, /(^|\.)proton\.me$/, [ptab]);
              await cage.sleep(3000);
              if (vtab && vtab !== ptab) {
                await callMcp(cage, "browser_close", { instance: inst.id, tab: vtab }).catch(() => null);
              }
              await callMcp(cage, "browser_navigate", { ...P, url: "https://account.proton.me/u/1/mail/recovery/email" }).catch(() => null);
              await cage.sleep(1500);
              const checkSnap = await psnap();
              if (checkSnap && /已验证|Verified/i.test(checkSnap.text || "") && !/未验证|Not verified|Unverified/i.test(checkSnap.text || "")) {
                log.info(`${label} 密保邮箱 ${accountRecoveryEmail} 验证成功`);
              }
            }
            await mutateAccount(username, acc => {
              acc.recovery_email = accountRecoveryEmail;
              acc.recovery_email_verified = true;
              acc.recovery_email_checked_at = new Date().toISOString();
            });
          });
          return newlyBound;
        };

              if (stepIdx === 1) {
                // Stage 2: Recovery email binding & verification under MailVerifyLock.
                if (currentStage === "needs_recovery" || forceRecovery) {
                  forceRecovery = false;
                  await cage.step(`${label} 绑定并验证密保邮箱`, async () => {
                    await ensureRecoveryEmailVerified();
                  });
                  currentStage = classifyAccount(await mutateAccount(username, () => {}));
                }
                stepIdx = 2;
                continue;
              }

              if (stepIdx === 2) {
                // Stage 3: Claude registration / login & sessionKey capture.
                if (currentStage === "needs_claude" || forceClaude) {
                  forceClaude = false;
                  const subStep = claudeHandoffSub;
                  claudeHandoffSub = "";
                  await cage.step(`${label} 登录 Claude 并提取 Session Key`, async () => {
                    const savedClaude = subStep ? null : await loadAccountSession(cage, username, "claude");
                    const ctab = await takeTab(cage, log, inst, savedClaude ? "about:blank" : CLAUDE_URL, CLAUDE_HOST, [ptab]);
                    const C = { instance: inst.id, tab: ctab };
                    const csnap = () => callMcp(cage, "browser_snapshot", C).catch(() => null);
                    let p: any = null;
                    if (subStep === "extract_session_key") {
                      p = await csnap();
                    } else {
                      let claudeInjected = false;
                      if (savedClaude) {
                        const imported = await importSiteSession(cage, log, inst, ctab, savedClaude, "https://claude.ai");
                        if (imported?.ok) {
                          claudeInjected = true;
                          await callMcp(cage, "browser_navigate", { ...C, url: "https://claude.ai/" }).catch(() => null);
                          await cage.sleep(2500);
                        } else {
                          await callMcp(cage, "browser_navigate", { ...C, url: CLAUDE_URL }).catch(() => null);
                        }
                      }
                      await actTab(cage, log, inst, C, CLAUDE_HOST, claudeInjected ? "https://claude.ai/" : CLAUDE_URL, "browser_activate", { show: true });
                      const emailBox = (p: any) => (p?.elements || []).find((e: any) => e.tag === "input" && (e.type === "email" || /mail|メール|邮箱|郵件/i.test(e.label || "")));
                      const signedIn = (p: any) => CLAUDE_HOST.test(hostOf(p?.url || "")) && !/\/(login|magic-link|verify)/.test(p?.url || "") && !emailBox(p);
                      if (subStep === "claude_onboarding") {
                        p = await csnap();
                      } else {
                        p = await settleWithAi(C, "claude.ai 登录页", "显示邮箱输入框或已登录主页", q => !!emailBox(q) || signedIn(q), CLAUDE_CHECK, "claude.ai", 40);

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

            // Complete Claude account onboarding (terms, free plan, nickname/skip) until composer appears,
            // then send "hello" and capture reply just like fresh registration.
            const btnOf = (q: any, re: RegExp) =>
              (q?.elements || []).find((e: any) => (e.tag === "button" || e.type === "button" || e.type === "submit") && re.test(e.label || ""));
            const composer = (q: any) =>
              (q?.elements || []).find((e: any) =>
                !["a", "button", "input"].includes(e.tag)
                && e.type !== "button"
                && /話しかけ|プロンプト|prompt|How can I help|返信|Reply|聞いて|メッセージを|message|输入|Write/i.test(e.label || ""),
              );
            const headOf = (q: any) =>
              (q?.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean).slice(0, 6).join(" / ");
            const onboardingPages: string[] = [];
            let lastShape = "";
            let same = 0;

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
              const skip = (p.elements || []).find((e: any) =>
                e.tag !== "input" && /^\s*(スキップ|Skip|跳过|略過|後で|後で設定する|今はしない|Not now|Maybe later|Set up later|Do this later|稍后设置)\s*$/i.test(e.label || ""),
              );
              const askName = (p.elements || []).find((e: any) =>
                (e.tag === "input" || e.tag === "textarea") && !e.secret && e.type !== "checkbox"
                && /お名前|名前|your name|What should|怎么称呼|名字/i.test(e.label || ""),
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
                  const latestAcc = await mutateAccount(username, () => {});
                  const existing = String(latestAcc?.nickname || account.nickname || "").trim();
                  const nick = existing || pickRandomNickname(cage);
                  if (!existing) {
                    await mutateAccount(username, acc => {
                      if (!String(acc.nickname || "").trim()) acc.nickname = nick;
                    });
                  }
                  await clickAndType(C, nameInp, nick);
                  log.info(`${label} 引导页填入昵称 ${nick}`);
                }
                log.info(`${label} 引导页：点击“${next.label.trim()}”`);
                await actMcp(cage, log, "browser_click", { ...C, x: next.x, y: next.y });
                onboardingPages.push(next.label.trim());
              } else if (askName && !askName.value) {
                const latestAcc = await mutateAccount(username, () => {});
                const existing = String(latestAcc?.nickname || account.nickname || "").trim();
                const nick = existing || pickRandomNickname(cage);
                if (!existing) {
                  await mutateAccount(username, acc => {
                    if (!String(acc.nickname || "").trim()) acc.nickname = nick;
                  });
                }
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
                  userPrompt: aiUserPrompt,
                  permissionManager: aiPermissionManager,
                  taskContext: buildTaskContext({
                    action: "resume-accounts",
                    stepName: "claude_onboarding",
                    pipelineSteps: RESUME_PIPELINE_STEPS,
                    currentStep: "claude_onboarding",
                    account,
                    username,
                    tabs: { proton: ptab, claude: C.tab, active: C.tab },
                  }),
                  appTools: createAccountAppTools({
                    cage,
                    log,
                    inst,
                    defaultTab: C.tab,
                    username,
                    getAccount: () => mutateAccount(username, () => {}),
                    mutateAccount: fn => mutateAccount(username, fn),
                    deleteAccount: reason => deleteAccount(username, reason),
                  }),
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
                    same = 0;
                    lastShape = "";
                  }
                }
              }

              if (subStep !== "extract_session_key") {
                if (composer(p)) {
                  log.info(`${label} 已进入 Claude：${p?.title}（${hideToken(p?.url || "")}）${onboardingPages.length ? `；经过：${onboardingPages.join(" → ")}` : ""}`);
                  const mine = await mutateAccount(username, () => {});
                  if (mine?.claude_hello_sent_at) {
                    log.info(`${label} 该账户已在 ${mine.claude_hello_sent_at} 发过 hello，不再重复发送`);
                  } else {
                    const box = composer(p);
                    await actMcp(cage, log, "browser_click", { ...C, x: box.x, y: box.y });
                    await cage.sleep(300);
                    await actMcp(cage, log, "browser_type", { ...C, text: "hello" });
                    await cage.sleep(400);
                    await actMcp(cage, log, "browser_key", { ...C, key: "Enter" });
                    const sentAt = new Date().toISOString();
                    log.info(`${label} 已在 Claude 输入框（${box.x}, ${box.y}）发送“hello”`);
                    let reply = "";
                    for (let i = 0; i < 60 && !reply; i++) {
                      await cage.sleep(1500);
                      const q = await csnap();
                      if (!q || !/\/chat\//.test(q.url || "")) continue;
                      const busy = btnOf(q, /停止|Stop/i);
                      const lines = (q.text || "").split("\n").map((l: string) => l.trim()).filter(Boolean);
                      const at = lines.lastIndexOf("hello");
                      const after = at >= 0
                        ? lines.slice(at + 1).filter((l: string) =>
                            l.length > 3 && !/^(Claude の応答|あなたの入力|コピー|Copy|再試行|Retry|編集|Edit|返信|Reply|Claude は AI|Claude can make mistakes)/i.test(l),
                          )
                        : [];
                      if (!busy && after.length && i > 1) reply = after.slice(0, 3).join(" / ");
                      p = q;
                    }
                    if (!reply) throw new Error(`发送 hello 后 90 秒内没有看到 Claude 的回复：${headOf(p)}`);
                    log.info(`${label} Claude 回复：${reply}（${hideToken(p.url || "")}）`);
                    const chatUrl = p.url;
                    await mutateAccount(username, acc => {
                      acc.claude_hello_sent_at = sentAt;
                      acc.claude_hello_reply = reply;
                      acc.claude_chat_url = chatUrl;
                    });
                  }
                } else {
                  log.warn(`${label} 尚未看到 Claude 聊天输入框（${headOf(p)}），尝试直接读取 sessionKey Cookie`);
                }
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

              await mutateAccount(username, acc => {
                acc.claude_email = email;
                acc.claude_session_key = value;
                acc.claude_session_key_expires = info.expires ? new Date(info.expires * 1000).toISOString() : null;
                acc.claude_session_key_saved_at = new Date().toISOString();
                acc.instance = inst.name;
                acc.instance_id = inst.id;
                const instExit = resolveInstanceExitIP(inst, exitIPByProxy);
                if (instExit) {
                  acc.exit_ip = instExit;
                  acc.claude_exit_ip = instExit;
                }
                acc.last_ip_used_at = new Date().toISOString();
                delete acc.last_error;
                delete acc.fault_category;
              });
              log.info(`${label} 已保存 Claude Session Key（${mask(value.slice(0, 14))}…）`);
              const claudeBundle = await exportSiteSession(cage, log, inst, ctab, "claude");
              if (claudeBundle) {
                await saveAccountSession(cage, storeLock, username, "claude", claudeBundle).catch((e: any) =>
                  log?.warn?.(`${label} 保存 Claude 会话快照失败（不影响继续）：${e?.message || e}`),
                );
              }
              await exportAndSaveProton();
                  });
                }
                stepIdx = 3;
                continue;
              }

              if (stepIdx === 3) {
                const curAcc = await mutateAccount(username, () => {});
                if (testAfter && curAcc?.claude_session_key) {
                  try {
                    const tested = { ...curAcc };
                    await testKeys(cage, log, [tested]);
                    await mutateAccount(username, acc => Object.assign(acc, tested));
                  } catch (e: any) {
                    log.warn(`${label} 状态检测失败（密钥已保留）：${e?.message || e}`);
                  }
                }
                stepIdx = 4;
              }
          } catch (err: any) {
            if (err instanceof HandoffStepSignal && handoffCount < 4) {
              handoffCount += 1;
              if (err.statePatch && typeof err.statePatch === "object") {
                await mutateAccount(username, acc => {
                  for (const k of ["proton_status", "claude_status", "check_state", "check_error", "last_error", "fault_category"]) {
                    if (typeof err.statePatch?.[k] === "string") acc[k] = err.statePatch[k];
                  }
                }).catch(() => null);
              }
              const resolved = resolveResumeStep(err.resumeAtStep);
              if (resolved.rec) forceRecovery = true;
              if (resolved.claude) forceClaude = true;
              claudeHandoffSub = resolved.sub || "";
              stepIdx = resolved.idx;
              log.info(`${label} [AI 交还步骤 #${handoffCount}] 目标=${err.resumeAtStep}（${err.reason}），继续执行后续步骤`);
              continue;
            }
            throw err;
          }
        }
        if (earlyReturn) return earlyReturn;

        const latest = await mutateAccount(username, () => {});
        return { username, final_stage: classifyAccount(latest), check_state: latest?.check_state || null };
      } catch (err: any) {
        if (err instanceof RecordAndSkipSignal) {
          await mutateAccount(username, acc => {
            acc.last_error = err.detail;
            acc.fault_category = err.faultCategory;
            acc.fault_at = new Date().toISOString();
            acc.check_state = acc.check_state || (err.status === "skipped" ? "已跳过" : "异常");
            acc.check_error = err.detail;
          }).catch(() => null);
          log.warn(`${label} [AI 自主记录并跳过] (${err.faultCategory})：${err.detail}`);
          return { username, action: "skipped", skipped: true, reason: err.detail };
        }
        if (err instanceof UserChoiceSignal) {
          if (err.choice === "delete") {
            await deleteAccount(username, err.reason || "用户决策删除");
            log.info(`${label} 按用户决策已从账号管理中删除（已记入「已删除记录」）`);
            return { username, action: "deleted", skipped: true };
          }
          if (err.choice === "skip") {
            await mutateAccount(username, acc => {
              acc.last_error = err.reason || "用户选择跳过";
              acc.fault_category = "user_skipped";
              acc.fault_at = new Date().toISOString();
              acc.check_state = acc.check_state || "已跳过";
              acc.check_error = acc.last_error;
            });
            log.info(`${label} 按用户决策跳过`);
            return { username, action: "skipped", skipped: true };
          }
        }
        await mutateAccount(username, acc => {
          const msg = String(err?.message || err);
          acc.last_error = msg;
          acc.fault_category = err instanceof AiFatalError ? err.category : classifyFault(err);
          acc.fault_at = new Date().toISOString();
          if (!acc.claude_session_key && (!acc.check_state || acc.check_state === "未检测")) {
            acc.check_state = "异常";
          }
          acc.check_error = msg;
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
    paused_instances: summary.paused_instances,
    rows: allRows,
  };
});
