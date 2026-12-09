import { app } from "cage:app";
import { type AiAssistConfig, AiFatalError, AiPermissionManager } from "./ai-assist.ts";
import { buildTaskContext, createAccountAppTools, createEscalateToUserHandler, createToolAuthorizer } from "./ai-app-tools.ts";
import {
  actMcp,
  actTab,
  callMcp,
  cleanInstanceEnvironment,
  createProtonEmailVerifier,
  createSerialLock,
  ensureInstanceInternetOpen,
  hostOf,
  isBrowserHost,
  limitTabs,
  presentInstanceWindow,
  resolveRecoveryConfig,
  takeTab,
  waitForBrowserHumanVerification,
} from "./browser-env.ts";
import { HandoffStepSignal, RecordAndSkipSignal, UserChoiceSignal, loginClaudeWithProton, pickRandomNickname } from "./claude-login.ts";
import {
  deleteAccountSession,
  exportSiteSession,
  findRememberedProtonAccount,
  importSiteSession,
  loadAccountSession,
  saveAccountSession,
} from "./session-store.ts";
import { buildInstanceListFilterArgs, createStoreQueue, normalizeBatchConfig } from "./batch.ts";
import { type AffinityDecisionInfo, runResumePool } from "./resume-model.ts";
import {
  type IPUsageRecord,
  classifyFault,
  normalizeSchedulerPolicy,
  pruneIPUsageHistory,
  resolveInstanceExitIP,
  summarizeIPUsage,
} from "./scheduler.ts";
import { derive, testKeys } from "./tester.ts";

export type CheckItem = "proton_login" | "recovery_email" | "claude_login" | "session_key";

const VALID_ITEMS: CheckItem[] = ["proton_login", "recovery_email", "claude_login", "session_key"];
const PROTON_LOGIN_URL = "https://account.proton.me/login";
const PROTON_SWITCH_URL = "https://account.proton.me/switch";
const LOGGED_IN = /^https:\/\/(mail|account)\.proton\.me\/u\/\d+(\/|$)/;
const VERIFICATION = /Human Verification|人机验证|CAPTCHA/i;
const HUMAN_WAIT_MS = 25 * 60 * 1000;
const CHECK_FAILED = /ブラウザを確認できませんでした|could not verify|couldn't verify|cannot verify|can't verify|verification failed|no se pudo verificar/i;
const CHECK_RETRY = /もう一度試す|try again|再试一次|重试|reintentar/i;
const PROTON_BAD_CREDS = /incorrect login credentials|incorrect|invalid|does not exist|not found|用户名或密码|不正确|无效|不存在|存在しません|見つかりません|アカウントが見つかり|メールアドレスが見つかり|正しくありません|間違|無効な/i;
const PROTON_SUSPENDED = /Account suspended|account has been suspended|suspended due to|アカウントが停止|账号已被(暂停|封禁|停用)/i;

export function normalizeCheckItems(raw: any, inputs?: Record<string, any>): CheckItem[] {
  const fromBools: CheckItem[] = [];
  if (inputs) {
    if (inputs.check_proton) fromBools.push("proton_login");
    if (inputs.check_recovery) fromBools.push("recovery_email");
    if (inputs.check_claude) fromBools.push("claude_login");
    if (inputs.check_session_key) fromBools.push("session_key");
  }
  const arr = Array.isArray(raw)
    ? raw.map(v => String(v || "").trim()).filter((v): v is CheckItem => VALID_ITEMS.includes(v as CheckItem))
    : typeof raw === "string"
      ? raw.split(",").map(v => v.trim()).filter((v): v is CheckItem => VALID_ITEMS.includes(v as CheckItem))
      : [];
  const merged = [...arr, ...fromBools];
  return merged.length > 0 ? [...new Set(merged)] : ["session_key"];
}

export default app(async ({ inputs, cage, log }: any) => {
  const checkItems = normalizeCheckItems(inputs?.check_items, inputs);
  const itemSet = new Set<CheckItem>(checkItems);
  const onlySessionKey = checkItems.length === 1 && itemSet.has("session_key");

  const base = normalizeBatchConfig(inputs || {});
  const policy = normalizeSchedulerPolicy({ ip_change_policy: "same_country", ...(inputs || {}) });
  const usernames = Array.isArray(inputs?.usernames)
    ? inputs.usernames.map((u: any) => String(u || "").trim().toLowerCase()).filter(Boolean)
    : [];
  const userSet = new Set(usernames);
  const onlyUnchecked = Boolean(inputs?.only_unchecked);

  const storeLock = createStoreQueue();
  const humanLock = createSerialLock();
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
  const deleteAccount = (username: string, reason = "检测发现异常并由用户删除") =>
    storeLock(async () => {
      const saved: any[] = (await cage.store.get("accounts")) || [];
      const removed = saved.filter((r: any) => String(r.username || "").toLowerCase() === username.toLowerCase());
      const filtered = saved.filter((r: any) => String(r.username || "").toLowerCase() !== username.toLowerCase());
      await cage.store.set("accounts", filtered);
      const deletedList: any[] = (await cage.store.get("deleted_accounts")) || [];
      const now = new Date().toISOString();
      for (const item of removed) {
        deletedList.push({
          ...item,
          deleted_at: now,
          deleted_reason: reason,
          deleted_from_action: "check-accounts",
        });
      }
      await cage.store.set("deleted_accounts", deletedList);
    }).then(() => deleteAccountSession(cage, storeLock, username));

  const allAccounts: any[] = (await cage.store.get("accounts")) || [];
  const targets = allAccounts.filter((acc: any) => {
    const uname = String(acc?.username || "").trim().toLowerCase();
    if (!uname) return false;
    if (userSet.size > 0 && !userSet.has(uname)) return false;
    if (onlyUnchecked && acc.checked_at && acc.check_state && acc.check_state !== "未检测" && acc.check_state !== "检测失败") {
      return false;
    }
    if (onlySessionKey && !acc.claude_session_key) return false;
    return true;
  });

  if (targets.length === 0) {
    cage.abort("没有符合条件的待检测账号（请检查账号勾选或是否已有 Session Key）");
  }

  log.info(
    `一键检测开始：待检测 ${targets.length} 个账号，检测项=[${checkItems.join(", ")}]，IP变更策略=${policy.ipChangePolicy}`,
  );

  // Fast path: only Session Key API check (no VM boots).
  if (onlySessionKey) {
    const copies = targets.map(t => ({ ...t }));
    const { tested, alive, summary } = await testKeys(cage, log, copies);
    const now = new Date().toISOString();
    await storeLock(async () => {
      const saved: any[] = (await cage.store.get("accounts")) || [];
      for (const c of copies) {
        const acc = saved.filter((r: any) => String(r.username || "").toLowerCase() === String(c.username || "").toLowerCase()).pop();
        if (acc) {
          Object.assign(acc, c);
          acc.last_checked_items = checkItems.join(", ");
          acc.checked_at = now;
          derive(acc);
        }
      }
      await cage.store.set("accounts", saved);
    });
    log.info(`一键检测完成（仅 Session Key）：共 ${tested} 个，正常 ${alive} 个`);
    return { total: targets.length, tested, alive, summary, check_items: checkItems };
  }

  const aiCfg: AiAssistConfig = {
    enabled: inputs?.ai_assist !== undefined ? Boolean(inputs.ai_assist) : true,
    provider: String(inputs?.ai_provider || "").trim() || undefined,
    maxSteps: 6,
  };
  const aiUserPrompt = String(inputs?.ai_user_prompt || "").trim() || undefined;
  const aiPermissionManager = new AiPermissionManager({
    cage,
    log,
    onPrompt: createToolAuthorizer({ cage, humanLock, label: "一键检测" }),
  });
  const showWindowSetting = String((await cage.settings.get("show_instance_window").catch(() => "")) || "").trim().toLowerCase();
  const alwaysShowWindow = ["on", "1", "true", "yes", "开"].includes(showWindowSetting);
  const recoveryCfg = await resolveRecoveryConfig(cage, log, inputs?.recovery_email).catch(() => null);

  const listArgs = buildInstanceListFilterArgs({
    group: base.instanceGroup,
    country: base.instanceCountry,
    tag: base.instanceTag,
  });
  const allInstances: any[] = (await callMcp(cage, "instance_list", listArgs)) || [];
  const exits: any[] = (await callMcp(cage, "proxy_exits", {}).catch(() => [])) || [];
  const exitIPByProxy = new Map<string, string>();
  for (const ex of exits) {
    if (ex?.id && ex?.verification?.ip) exitIPByProxy.set(ex.id, ex.verification.ip);
  }
  const rawIPHistory: IPUsageRecord[] = (await cage.store.get("ip_usage_history")) || [];
  const ipUsage = summarizeIPUsage(rawIPHistory, policy.ipQuotaWindowHours, Date.now(), allAccounts);

  const summary = await runResumePool({
    targets: targets.map(account => ({ account, stage: "needs_check" as const })),
    instances: allInstances,
    cfg: {
      concurrency: Math.max(1, Math.min(3, Number(inputs?.concurrency) || base.concurrency || 2)),
      maxAccountsPerInstance: Math.max(1, Math.min(5, Number(inputs?.max_accounts_per_instance) || 1)),
      instanceMode: base.instanceMode,
      selectedInstanceIds: base.selectedIds,
      stopWhenDone: base.stopWhenDone,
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
    },
    actionName: "check-accounts",
    exitIPByProxy,
    ipUsage,
    sleep: ms => cage.sleep(ms),
    onRecordIPUsage: async rec =>
      storeLock(async () => {
        const cur: IPUsageRecord[] = (await cage.store.get("ip_usage_history")) || [];
        cur.push(rec);
        await cage.store.set("ip_usage_history", pruneIPUsageHistory(cur, 7));
      }),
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
        if (inst.exit_country) acc.exit_country = inst.exit_country;
        if (inst.exit_country_name) acc.exit_location = inst.exit_country_name;
        acc.last_ip_used_at = new Date().toISOString();
        acc.ip_switch_note = `${modeLabel}：${info.fromIP} → ${info.toIP || inst.name}${inst.exit_country ? ` (${inst.exit_country})` : ""}`;
      });
    },
    onAffinityDecision: async (info: AffinityDecisionInfo) => {
      const uname = info.account?.username || "";
      const alts = info.alternatives || [];
      const optList = alts.slice(0, 3).map(alt => ({
        value: `switch:${alt.inst.id}`,
        label: `切换到 ${alt.inst.name}${alt.ip ? ` (${alt.ip})` : ""}`,
        description: `${alt.inst.exit_country || "未知国家"} · 近${policy.ipQuotaWindowHours}h 已用 ${alt.recentOk} 次`,
      }));
      if (info.kind === "affinity_drift" && info.boundInst) {
        optList.push({
          value: `keep:${info.boundInst.id}`,
          label: `仍使用原实例 ${info.boundInst.name}（${info.actualIP || "未知"}）`,
          description: "原 IP 已变化，继续在同台实例检测",
        });
      }
      optList.push({ value: "skip", label: "跳过此账号", description: "暂不切换 IP" });
      const chosen = await humanLock(async () =>
        String(
          await cage
            .ask({
              title: `IP 变更确认 · ${uname}`,
              message: `账号 ${uname} 原 IP 为 ${info.expectedIP}（${info.reason || "当前不可用或已变动"}），请选择检测实例：`,
              options: optList,
            })
            .catch(() => "skip"),
        ),
      );
      if (chosen.startsWith("switch:")) {
        const hit = alts.find(a => a.inst.id === chosen.slice("switch:".length))?.inst;
        if (hit) {
          const toIP = resolveInstanceExitIP(hit, exitIPByProxy);
          await mutateAccount(uname, acc => {
            acc.instance = hit.name;
            acc.instance_id = hit.id;
            if (toIP) {
              acc.exit_ip = toIP;
              acc.claude_exit_ip = toIP;
            }
            if (hit.exit_country) acc.exit_country = hit.exit_country;
            acc.ip_switch_note = `手动切换：${info.expectedIP} → ${toIP || hit.name}`;
          });
          return { action: "switch_inst", inst: hit };
        }
      }
      if (chosen.startsWith("keep:") && info.boundInst) {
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
      await ensureInstanceInternetOpen(cage, log, inst, "检测前检查外网状态");
      await cleanInstanceEnvironment(cage, log, inst);
    },
    queryHostMemory: () => callMcp(cage, "host_memory", {}, 10).catch(() => null),
    runAccount: async ({ account }, inst, workerIdx) => {
      const username = String(account.username);
      const email = `${username}@proton.me`;
      const password = String(account.password || "");
      const label = `[检测 #${workerIdx + 1} ${inst.name} · ${username}]`;
      if (alwaysShowWindow && !isBrowserHost(cage)) {
        await presentInstanceWindow(cage, log, inst).catch(() => null);
      }

      const escalateToUser = createEscalateToUserHandler({ cage, humanLock, label });

      const protonAssist = new Map<string, (p: any) => Promise<boolean>>();
      const awaitHuman = (tab: string, site: string, shown: (p: any) => boolean) =>
        humanLock(async () => {
          const assist = site === "Proton" && recoveryCfg
            ? (protonAssist.get(tab) || (() => {
                const fn = createProtonEmailVerifier({
                  cage, log, inst, tab, label, username,
                  email: recoveryCfg.forUsername(username),
                  mailAccount: recoveryCfg.mailAccount,
                });
                protonAssist.set(tab, fn);
                return fn;
              })())
            : undefined;
          if (isBrowserHost(cage)) {
            await waitForBrowserHumanVerification({
              cage, log, inst, tab, site,
              message: `${label} 需要完成 ${site} 人机验证`,
              shown, checkFailed: CHECK_FAILED, checkRetry: CHECK_RETRY, humanWaitMs: HUMAN_WAIT_MS, assist,
            });
            return;
          }
          await presentInstanceWindow(cage, log, inst);
          await actMcp(cage, log, "browser_activate", { instance: inst.id, tab, show: true });
          const deadline = Date.now() + HUMAN_WAIT_MS;
          while (Date.now() < deadline) {
            await cage.sleep(3000);
            const p = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
            if (p && (p.text || "").trim() && !shown(p)) return;
            if (p && assist) await assist(p).catch(() => false);
          }
          throw new Error(`${site} 人机验证超时`);
        });

      try {
        await limitTabs(cage, log, inst);

        let ptab = "";
        let protonReady = false;
        let protonLocalId = "0";
        const protonCheck = (p: any) =>
          VERIFICATION.test(p?.text || "") ||
          /人間であることを確認|セキュリティ検証|Verify you are human/i.test(p?.text || "") ||
          ((p?.frames || []) as string[]).some(s => /captcha|hcaptcha|arkose|turnstile|verify\.proton/i.test(s));
        const userBox = (p: any) => {
          const inputs = (p?.elements || []).filter((e: any) => e.tag === "input" && !e.secret && e.type !== "checkbox" && e.type !== "submit");
          return inputs.find((e: any) => e.type === "email" || /mail|邮箱|ユーザー|user|username|メール/i.test(e.label || "")) || inputs[0];
        };
        const passBox = (p: any) => (p?.elements || []).find((e: any) => e.tag === "input" && e.secret);
        const submitBelow = (p: any, box: any) => {
          const below = (p?.elements || []).filter((e: any) =>
            (e.tag === "button" || e.type === "submit")
            && e.y > box.y
            && e.label
            && !/戻る|Back|返回|Google|Apple|SSO|SAML|Microsoft|登録|Sign up|Create|アカウントを作成|問題|ヘルプ|help|忘れ|Forgot|passkey|パスキー|显示|Show|Hide|表示|非表示/i.test(e.label || ""),
          );
          return below.find((e: any) => e.type === "submit" || /続行|続ける|Continue|继续|下一步|Sign in|サインイン|Log in|ログイン/i.test(e.label || ""))
            || below.sort((a: any, b: any) => a.y - b.y)[0];
        };
        const isProtonLoggedInPage = (q: any) =>
          Boolean(q) && (LOGGED_IN.test(q.url || "") || (/(^|\.)proton\.me$/.test(hostOf(q.url || "")) && !/\/login|\/switch|\/mail$/.test(q.url || "") && !userBox(q) && !passBox(q)));

        const exportAndSaveProton = async () => {
          if (!ptab) return;
          const bundle = await exportSiteSession(cage, log, inst, ptab, "proton");
          if (bundle) {
            await saveAccountSession(cage, storeLock, username, "proton", bundle).catch((e: any) =>
              log?.warn?.(`${label} 保存 Proton 会话快照失败（不影响继续）：${e?.message || e}`),
            );
          }
        };

        const ensureProtonLoggedIn = async (): Promise<{ ptab: string; earlyResult?: any }> => {
          if (protonReady && ptab) return { ptab };
          if (!password) throw new Error(`账号 ${email} 缺少 Proton 密码，无法登录 Proton`);
          const savedProton = await loadAccountSession(cage, username, "proton");
          ptab = await takeTab(cage, log, inst, savedProton ? "about:blank" : PROTON_LOGIN_URL, /(^|\.)proton\.me$/);
          const P = { instance: inst.id, tab: ptab };
          const psnap = () => callMcp(cage, "browser_snapshot", P).catch(() => null);
          const clickAndType = async (box: any, text: string) => {
            await actMcp(cage, log, "browser_click", { ...P, x: box.x, y: box.y });
            await cage.sleep(200);
            await actMcp(cage, log, "browser_key", { ...P, key: "a", modifiers: ["ctrl"] });
            await actMcp(cage, log, "browser_type", { ...P, text });
            await cage.sleep(400);
          };

          const handleProtonSignInLoop = async () => {
            for (let i = 0; i < 35; i++) {
              await cage.sleep(1500);
              const q = await psnap();
              if (!q) continue;
              if (protonCheck(q)) {
                await awaitHuman(P.tab, "Proton", protonCheck);
                continue;
              }
              if (PROTON_SUSPENDED.test(q.text || "")) {
                const reason = "Proton 提示 Account suspended（账号已被封禁）";
                await mutateAccount(username, acc => {
                  acc.proton_status = "已封禁";
                  acc.banned = true;
                  acc.check_state = "已封禁";
                  acc.check_error = reason;
                  acc.last_error = reason;
                  acc.fault_category = "banned";
                  acc.fault_at = new Date().toISOString();
                });
                const chosen = await escalateToUser({
                  reason,
                  category: "banned",
                  options: [
                    { value: "delete", label: "删除此账号记录", description: "从账号管理移除并记入已删除记录" },
                    { value: "skip", label: "保留已封禁标记并跳过", description: "继续检测下一个账号" },
                  ],
                });
                if (chosen === "delete") throw new UserChoiceSignal("delete", reason);
                return { earlyResult: { username, proton_status: "已封禁" } };
              }
              if (PROTON_BAD_CREDS.test(q.text || "")) {
                await mutateAccount(username, acc => {
                  acc.proton_verified = false;
                  acc.proton_status = "未注册";
                  acc.check_state = "未创建";
                  acc.check_error = "Proton 密码校验失败";
                });
                return { earlyResult: { username, proton_status: "未注册" } };
              }
              if (isProtonLoggedInPage(q)) {
                const m = /\/u\/(\d+)/.exec(q.url || "");
                if (m) protonLocalId = m[1];
                return { signedIn: true };
              }
            }
            throw new Error("Proton 登录后未进入已登录页面");
          };

          let restored = false;
          let pwAlreadyLoaded: any = null;
          if (savedProton) {
            const imported = await importSiteSession(cage, log, inst, ptab, savedProton, "https://mail.proton.me");
            if (imported?.ok) {
              await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, "https://mail.proton.me/inbox", "browser_activate", { show: true });
              await callMcp(cage, "browser_navigate", { ...P, url: "https://mail.proton.me/inbox" }).catch(() => null);
              for (let i = 0; i < 12; i++) {
                await cage.sleep(1200);
                const q = await psnap();
                if (!q) continue;
                if (isProtonLoggedInPage(q)) {
                  const m = /\/u\/(\d+)/.exec(q.url || "");
                  if (m) protonLocalId = m[1];
                  restored = true;
                  log.info(`${label} 已通过持久化会话免密进入 Proton`);
                  break;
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
                      if (isProtonLoggedInPage(q2)) {
                        const m = /\/u\/(\d+)/.exec(q2.url || "");
                        if (m) protonLocalId = m[1];
                        restored = true;
                        log.info(`${label} 点击已记住账号后直接恢复 Proton 登录`);
                        break;
                      }
                      if (passBox(q2) && !userBox(q2)) {
                        pwAlreadyLoaded = q2;
                        break;
                      }
                    }
                    break;
                  }
                }
                if (userBox(q) || passBox(q)) break;
              }
            } else {
              await callMcp(cage, "browser_navigate", { ...P, url: PROTON_LOGIN_URL }).catch(() => null);
            }
          }

          if (!restored) {
            let p: any = pwAlreadyLoaded;
            let pwOk = Boolean(p && passBox(p));
            if (!pwOk) {
              if (savedProton) log.info(`${label} 已保存的 Proton 会话需要重新认证，回退账号密码登录…`);
              await actTab(cage, log, inst, P, /(^|\.)proton\.me$/, PROTON_LOGIN_URL, "browser_activate", { show: true });
              await callMcp(cage, "browser_navigate", { ...P, url: PROTON_LOGIN_URL });
              for (let i = 0; i < 30; i++) {
                await cage.sleep(1000);
                p = await psnap();
                if (p && !/Loading Proton Account/i.test(p.text || "") && (userBox(p) || passBox(p) || /\/switch/.test(p.url || ""))) break;
              }
              if (p && /\/switch/.test(p.url || "") && !userBox(p) && !passBox(p)) {
                const card = findRememberedProtonAccount(p, email, username);
                if (card) {
                  await actMcp(cage, log, "browser_click", { ...P, x: card.x, y: card.y });
                  for (let i = 0; i < 10; i++) {
                    await cage.sleep(1000);
                    p = await psnap();
                    if (isProtonLoggedInPage(p)) {
                      const m = /\/u\/(\d+)/.exec(p.url || "");
                      if (m) protonLocalId = m[1];
                      restored = true;
                      break;
                    }
                    if (passBox(p)) { pwOk = true; break; }
                  }
                }
              }
              if (!restored && !pwOk) {
                if (!userBox(p)) {
                  await callMcp(cage, "browser_navigate", { ...P, url: PROTON_SWITCH_URL });
                  for (let i = 0; i < 20; i++) {
                    await cage.sleep(1000);
                    p = await psnap();
                    const addBtn = (p?.elements || []).find((e: any) => /Add (a )?(Proton )?account|アカウントを追加|添加/i.test(e.label || ""));
                    if (addBtn) {
                      await actMcp(cage, log, "browser_click", { ...P, x: addBtn.x, y: addBtn.y });
                      break;
                    }
                  }
                  for (let i = 0; i < 20; i++) {
                    await cage.sleep(1000);
                    p = await psnap();
                    if (userBox(p)) break;
                  }
                }
                const ubox = userBox(p);
                if (!ubox) throw new Error("Proton 登录页未出现用户名输入框");
                await clickAndType(ubox, email);
                p = (await psnap()) || p;
                const ugo = submitBelow(p, ubox);
                if (!ugo) throw new Error("Proton 邮箱框下找不到继续按钮");
                await actMcp(cage, log, "browser_click", { ...P, x: ugo.x, y: ugo.y });

                for (let i = 0; i < 25; i++) {
                  await cage.sleep(1200);
                  p = await psnap();
                  if (!p) continue;
                  if (PROTON_BAD_CREDS.test(p.text || "")) {
                    await mutateAccount(username, acc => {
                      acc.proton_verified = false;
                      acc.proton_status = "未注册";
                      acc.check_state = "未创建";
                      acc.check_error = "Proton 检测返回账号不存在或密码不匹配";
                    });
                    log.warn(`${label} Proton 检测：账号不存在或凭据错误`);
                    return { ptab, earlyResult: { username, proton_status: "未注册" } };
                  }
                  if (passBox(p)) { pwOk = true; break; }
                }
              }
            }
            if (!restored && pwOk) {
              const pw = passBox(p);
              await clickAndType(pw, password);
              p = (await psnap()) || p;
              if (protonCheck(p)) await awaitHuman(P.tab, "Proton", protonCheck);
              const pgo = submitBelow(p, pw);
              if (!pgo) throw new Error("Proton 密码框下找不到登录按钮");
              await actMcp(cage, log, "browser_click", { ...P, x: pgo.x, y: pgo.y });
              const res = await handleProtonSignInLoop();
              if (res.earlyResult) return { ptab, earlyResult: res.earlyResult };
            }
          }

          protonReady = true;
          await exportAndSaveProton();
          return { ptab };
        };

        let claudeStartAtStep: "claude_onboarding" | "extract_session_key" | undefined;
        let stepIdx = 0;
        let handoffCount = 0;
        const resolveCheckStepIndex = (target: string): { idx: number; claudeSub?: "claude_onboarding" | "extract_session_key" } => {
          const s = String(target || "").trim();
          if (s === "proton_login" || s === "proton_verify_or_login") return { idx: 0 };
          if (s === "recovery_email" || s === "proton_recovery" || s === "proton_recovery_bind") return { idx: 1 };
          if (s === "claude_login") return { idx: 2 };
          if (s === "claude_onboarding") return { idx: 2, claudeSub: "claude_onboarding" };
          if (s === "extract_session_key") return { idx: 2, claudeSub: "extract_session_key" };
          if (s === "session_key" || s === "verify_session_key" || s === "test_keys") return { idx: 3 };
          return { idx: 2 };
        };

        let earlyOut: any = null;
        while (stepIdx < 4) {
          try {
            if (stepIdx === 0) {
              if (itemSet.has("proton_login") || itemSet.has("recovery_email")) {
                const { earlyResult } = await ensureProtonLoggedIn();
                if (earlyResult) {
                  earlyOut = earlyResult;
                  break;
                }
                if (itemSet.has("proton_login")) {
                  await mutateAccount(username, acc => {
                    acc.proton_verified = true;
                    acc.proton_status = "正常";
                    acc.banned = false;
                  });
                  log.info(`${label} Proton 登录检测正常`);
                }
              }
              stepIdx = 1;
              continue;
            }
            if (stepIdx === 1) {
              if (itemSet.has("recovery_email")) {
                const { earlyResult } = await ensureProtonLoggedIn();
                if (earlyResult) {
                  earlyOut = earlyResult;
                  break;
                }
                const P = { instance: inst.id, tab: ptab };
                await callMcp(cage, "browser_navigate", { ...P, url: `https://account.proton.me/u/${protonLocalId}/mail/recovery` });
                await cage.sleep(2500);
                const recPage = await callMcp(cage, "browser_snapshot", P).catch(() => null);
                const txt = String(recPage?.text || "");
                const verified = /已验证|Verified|確認済み/i.test(txt) && !/未验证|Unverified|未確認/i.test(txt);
                await mutateAccount(username, acc => {
                  acc.recovery_email_verified = verified;
                });
                log.info(`${label} 密保状态检测：${verified ? "已验证" : "未验证或待确认"}`);
              }
              stepIdx = 2;
              continue;
            }
            if (stepIdx === 2) {
              if (itemSet.has("claude_login")) {
                const savedClaude = claudeStartAtStep ? null : await loadAccountSession(cage, username, "claude");
                const res = await loginClaudeWithProton({
                  cage,
                  log,
                  inst,
                  label,
                  email,
                  ptab: ptab || undefined,
                  ensureProtonTab: async () => {
                    const r = await ensureProtonLoggedIn();
                    if (r.earlyResult) {
                      throw new Error(`Proton 账号异常（${r.earlyResult.proton_status || "不可用"}），无法接收 Claude 登录邮件`);
                    }
                    return r.ptab;
                  },
                  savedSession: savedClaude,
                  onSessionExport: bundle => saveAccountSession(cage, storeLock, username, "claude", bundle),
                  aiCfg,
                  userPrompt: aiUserPrompt,
                  startAtStep: claudeStartAtStep,
                  permissionManager: aiPermissionManager,
                  taskContext: buildTaskContext({
                    action: "check-accounts",
                    stepName: claudeStartAtStep || "claude_login",
                    pipelineSteps: checkItems,
                    currentStep: claudeStartAtStep || "claude_login",
                    account,
                    username,
                    tabs: { proton: ptab || undefined },
                    extra: { check_items: checkItems },
                  }),
                  appTools: createAccountAppTools({
                    cage,
                    log,
                    inst,
                    defaultTab: ptab || "",
                    username,
                    getAccount: () => mutateAccount(username, () => {}),
                    mutateAccount: fn => mutateAccount(username, fn),
                    deleteAccount: reason => deleteAccount(username, reason),
                  }),
                  awaitHuman,
                  escalateToUser,
                  getNickname: async () => {
                    const latestAcc = await mutateAccount(username, () => {});
                    const existing = String(latestAcc?.nickname || account.nickname || "").trim();
                    if (existing) return existing;
                    const picked = pickRandomNickname(cage);
                    await mutateAccount(username, acc => {
                      if (!String(acc.nickname || "").trim()) acc.nickname = picked;
                    });
                    return picked;
                  },
                  sendHello: false,
                });
                claudeStartAtStep = undefined;
                await mutateAccount(username, acc => {
                  acc.claude_session_key = res.sessionKey;
                  acc.claude_session_key_expires = res.sessionKeyExpires;
                  acc.claude_verified = true;
                  acc.claude_status = "正常";
                });
                if (protonReady) await exportAndSaveProton();
                log.info(`${label} Claude 登录检测正常（已提取 Session Key）`);
              }
              stepIdx = 3;
              continue;
            }
            if (stepIdx === 3) {
              const latest = await mutateAccount(username, acc => {
                acc.last_checked_items = checkItems.join(", ");
                acc.checked_at = new Date().toISOString();
                delete acc.last_error;
                delete acc.fault_category;
                delete acc.fault_at;
              });

              if (itemSet.has("session_key") && latest?.claude_session_key) {
                const copy = { ...latest };
                await testKeys(cage, log, [copy]);
                await mutateAccount(username, acc => Object.assign(acc, copy));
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
              const resolved = resolveCheckStepIndex(err.resumeAtStep);
              claudeStartAtStep = resolved.claudeSub;
              stepIdx = resolved.idx;
              log.info(`${label} [AI 交还步骤 #${handoffCount}] 目标=${err.resumeAtStep}（${err.reason}），继续执行后续步骤`);
              continue;
            }
            throw err;
          }
        }
        if (earlyOut) return earlyOut;

        return { username, ok: true, check_items: checkItems };
      } catch (err: any) {
        if (err instanceof RecordAndSkipSignal) {
          await mutateAccount(username, acc => {
            acc.last_checked_items = checkItems.join(", ");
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
            await deleteAccount(username, err.reason);
            log.info(`${label} 已按用户决策删除并记录到「已删除记录」`);
            return { username, action: "deleted", skipped: true };
          }
          if (err.choice === "skip") {
            await mutateAccount(username, acc => {
              acc.last_checked_items = checkItems.join(", ");
              acc.last_error = err.reason || "用户选择跳过";
              acc.fault_category = "user_skipped";
              acc.fault_at = new Date().toISOString();
              acc.check_state = acc.check_state || "已跳过";
              acc.check_error = acc.last_error;
            }).catch(() => null);
            log.info(`${label} 已按用户决策跳过`);
            return { username, action: "skipped", skipped: true };
          }
        }
        const msg = String(err?.message || err);
        const cat = err instanceof AiFatalError ? err.category : classifyFault(err);
        await mutateAccount(username, acc => {
          acc.last_checked_items = checkItems.join(", ");
          acc.last_error = msg;
          acc.fault_category = cat;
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

  log.info(`一键检测完成：通过 ${summary.completed}，异常/暂停 ${summary.paused}，跳过 ${summary.skipped}`);
  return { ...summary, check_items: checkItems };
});
