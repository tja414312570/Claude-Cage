import { isInstanceRunning, matchesInstancePoolFilter } from "./batch.ts";
import {
  type BadIPPolicy,
  type FaultKind,
  type IPChangePolicy,
  type IPUsageRecord,
  type IPUsageSummary,
  classifyFault,
  hasLoggedIntoClaude,
  isRecoverableFault,
  normalizeSchedulerPolicy,
  resolveInstanceExitIP,
  selectInstanceForAccount,
  startInstanceWithMemoryRetry,
} from "./scheduler.ts";

export type AccountStage =
  | "unverified_proton"
  | "needs_recovery"
  | "needs_claude"
  | "needs_check"
  | "banned"
  | "complete";

export type UnverifiedPolicy = "mark_invalid" | "reregister" | "ask_user";

export interface ResumeConfig {
  stages: AccountStage[];
  usernames: string[];
  unverifiedPolicy: UnverifiedPolicy;
  concurrency: number;
  maxAccountsPerInstance?: number;
  instanceMode: "auto_rolling" | "running_only" | "selected";
  selectedInstanceIds: string[];
  stopWhenDone: boolean;
  includeMarkedInvalid: boolean;
  ipQuotaWindowHours?: number;
  ipQuotaMaxCount?: number;
  badIPPolicy?: BadIPPolicy;
  autoSwitchBadIP?: boolean;
  maxIPFailovers?: number;
  autoRetryRounds?: number;
  ipChangePolicy?: IPChangePolicy;
  instanceGroup?: string;
  instanceCountry?: string;
  instanceTag?: string;
}

export function classifyAccount(acc: any): AccountStage {
  if (!acc) return "unverified_proton";
  if (acc.banned === true) return "banned";
  const keyExpired = acc.claude_session_key_expires
    ? (Number.isFinite(Date.parse(String(acc.claude_session_key_expires))) && Date.parse(String(acc.claude_session_key_expires)) <= Date.now())
    : false;
  const keyInvalid = acc.check_state === "密钥无效" || acc.tester_status === "invalid" || keyExpired;
  const hasKey = Boolean(acc.claude_session_key) && !keyInvalid;
  const hasRecVerified = Boolean(acc.recovery_email && (acc.recovery_email_verified !== false || Boolean(acc.claude_session_key) || acc.claude));
  const protonDone = Boolean(acc.proton_verified || acc.nickname || hasRecVerified || acc.claude || Boolean(acc.claude_session_key));

  if (!protonDone) return "unverified_proton";
  if (!acc.recovery_email || acc.recovery_email_verified === false) return "needs_recovery";
  if (!hasKey) return "needs_claude";
  if (!acc.checked_at || !acc.check_state || acc.check_state === "未检测") return "needs_check";
  return "complete";
}

export function summarizeIncomplete(accounts: any[]) {
  const counts = {
    total: (accounts || []).length,
    unverified_proton: 0,
    needs_recovery: 0,
    needs_claude: 0,
    needs_check: 0,
    banned: 0,
    complete: 0,
    marked_invalid: 0,
  };
  for (const acc of accounts || []) {
    const stage = classifyAccount(acc);
    counts[stage] += 1;
    if (acc.proton_status === "未注册") counts.marked_invalid += 1;
  }
  return counts;
}

export function selectResumeTargets(accounts: any[], cfg: ResumeConfig) {
  const stageSet = new Set(
    cfg.stages?.length ? cfg.stages : ["unverified_proton", "needs_recovery", "needs_claude", "needs_check"],
  );
  const userSet = new Set((cfg.usernames || []).map(u => String(u || "").trim().toLowerCase()).filter(Boolean));
  const out: { account: any; stage: AccountStage }[] = [];

  for (const acc of accounts || []) {
    const stage = classifyAccount(acc);
    if (stage === "complete" || stage === "banned") continue;
    const uname = String(acc.username || "").trim().toLowerCase();
    if (!uname) continue;
    if (userSet.size > 0 && !userSet.has(uname)) continue;
    if (acc.proton_status === "未注册" && !cfg.includeMarkedInvalid && userSet.size === 0) continue;
    if (!stageSet.has(stage)) continue;
    out.push({ account: acc, stage });
  }
  return out;
}

export interface AffinityDecisionInfo {
  account: any;
  kind: "affinity_drift" | "affinity_unavailable";
  expectedIP: string;
  actualIP?: string;
  boundInst?: any;
  reason?: string;
  alternatives: { inst: any; ip: string; recentOk: number }[];
}

export interface RunResumePoolOptions {
  targets: { account: any; stage: AccountStage }[];
  instances: any[];
  cfg: Pick<
    ResumeConfig,
    | "concurrency"
    | "maxAccountsPerInstance"
    | "instanceMode"
    | "selectedInstanceIds"
    | "stopWhenDone"
    | "ipQuotaWindowHours"
    | "ipQuotaMaxCount"
    | "badIPPolicy"
    | "autoSwitchBadIP"
    | "maxIPFailovers"
    | "autoRetryRounds"
    | "ipChangePolicy"
    | "instanceGroup"
    | "instanceCountry"
    | "instanceTag"
  >;
  actionName?: string;
  exitIPByProxy?: Map<string, string>;
  existingCompletedByInst?: Map<string, number>;
  ipUsage?: Map<string, IPUsageSummary>;
  sleep?: (ms: number) => Promise<void>;
  onRecordIPUsage?: (rec: IPUsageRecord) => Promise<void>;
  onAffinityDecision?: (info: AffinityDecisionInfo) => Promise<{ action: "use_inst" | "switch_inst" | "skip"; inst?: any }>;
  onAccountSwitched?: (account: any, inst: any, info: { fromIP: string; toIP: string; reason: string }) => Promise<void>;
  startInstance: (inst: any) => Promise<void>;
  stopInstance: (inst: any) => Promise<void>;
  cleanInstance: (inst: any) => Promise<any>;
  queryHostMemory?: () => Promise<{ guest_gib?: number; min_guest_gib?: number; budget_known?: boolean } | null>;
  runAccount: (target: { account: any; stage: AccountStage }, inst: any, workerIdx: number) => Promise<any>;
  onProgress?: (msg: string) => void;
  log?: { info: (m: string) => void; warn: (m: string) => void };
}

export async function runResumePool(opts: RunResumePoolOptions) {
  const {
    targets,
    instances,
    cfg,
    actionName = "resume-accounts",
    exitIPByProxy,
    existingCompletedByInst,
    ipUsage = new Map<string, IPUsageSummary>(),
    sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms)),
    onRecordIPUsage,
    onAffinityDecision,
    onAccountSwitched,
    startInstance,
    stopInstance,
    cleanInstance,
    queryHostMemory,
    runAccount,
    onProgress,
    log,
  } = opts;
  const selectedSet = new Set(cfg.selectedInstanceIds || []);
  const maxPerInst = Math.max(1, Math.trunc(Number(cfg.maxAccountsPerInstance) || 1));
  const policy = normalizeSchedulerPolicy({
    ip_quota_window_hours: cfg.ipQuotaWindowHours,
    ip_quota_max_count: cfg.ipQuotaMaxCount,
    bad_ip_policy: cfg.badIPPolicy,
    auto_switch_bad_ip: cfg.autoSwitchBadIP,
    max_ip_failovers: cfg.maxIPFailovers,
    auto_retry_rounds: cfg.autoRetryRounds,
    ip_change_policy: cfg.ipChangePolicy,
  });

  const poolFilter = {
    group: cfg.instanceGroup,
    country: cfg.instanceCountry,
    tag: cfg.instanceTag,
  };
  const pool = (instances || []).filter(inst => {
    if (!inst?.id) return false;
    if (!matchesInstancePoolFilter(inst, poolFilter)) return false;
    if (cfg.instanceMode === "running_only") return isInstanceRunning(inst);
    if (cfg.instanceMode === "selected") return selectedSet.has(inst.id);
    return isInstanceRunning(inst) || Boolean(inst.proxy || inst.proxy_name);
  });

  if (pool.length === 0 && targets.length > 0) {
    throw new Error("没有可用于继续补全的实例（请检查实例运行状态或筛选设置）");
  }

  const busyInstances = new Set<string>();
  const pausedInstances = new Set<string>();
  const runningNowByInst = new Map<string, boolean>(pool.map(i => [i.id, isInstanceRunning(i)]));
  const badIPs = new Set<string>();
  const usedCountByInst = new Map<string, number>();
  const usedCountByIP = new Map<string, number>();
  const failoverCounts = new Map<string, number>();
  const affinityOverride = new Map<string, { inst?: any; allowAny?: boolean; skip?: boolean }>();
  const rowByUser = new Map<string, any>();
  const targetByUser = new Map<string, { account: any; stage: AccountStage }>();
  for (const t of targets) {
    const uname = String(t?.account?.username || "").trim().toLowerCase();
    if (uname) targetByUser.set(uname, t);
  }

  const pendingStops = new Set<Promise<void>>();
  const waitPendingStops = async () => {
    while (pendingStops.size > 0) {
      await Promise.all([...pendingStops]);
    }
  };

  const countStats = () => {
    let completed = 0;
    let paused = 0;
    let skipped = 0;
    for (const row of rowByUser.values()) {
      if (row.skipped) skipped += 1;
      else if (row.ok) completed += 1;
      else paused += 1;
    }
    return { completed, paused, skipped };
  };

  const progress = () => {
    const { completed, paused, skipped } = countStats();
    onProgress?.(`继续补全进度：已完成 ${completed}/${targets.length}，故障暂停 ${paused}，跳过 ${skipped}`);
  };

  const workerCount = Math.max(1, Math.min(3, Math.max(1, cfg.concurrency || 1), pool.length, targets.length || 1));

  const recordUsage = async (inst: any, ip: string, username: string, ok: boolean, errorKind?: FaultKind) => {
    const cleanIP = String(ip || resolveInstanceExitIP(inst, exitIPByProxy) || "").trim();
    if (ok && cleanIP) {
      usedCountByIP.set(cleanIP, (usedCountByIP.get(cleanIP) || 0) + 1);
    }
    if (!onRecordIPUsage || !cleanIP) return;
    await onRecordIPUsage({
      ip: cleanIP,
      instance_id: inst?.id,
      instance: inst?.name || inst?.id,
      proxy_id: inst?.proxy || "",
      username,
      action: actionName,
      ok,
      ...(errorKind ? { error_kind: errorKind } : {}),
      at: new Date().toISOString(),
    }).catch(() => null);
  };

  const runRound = async (roundTargets: { account: any; stage: AccountStage }[]) => {
    const queue = [...roundTargets];
    type PrewarmResult = { ok: boolean; error?: any };
    type PrewarmInst = { inst: any; ip: string; forUsername: string; promise: Promise<PrewarmResult> };
    const prewarmPool: PrewarmInst[] = [];
    let prewarmCheckInFlight = false;

    const reserveSync = (inst: any) => {
      busyInstances.add(inst.id);
      usedCountByInst.set(inst.id, (usedCountByInst.get(inst.id) || 0) + 1);
    };

    const claimNextJob = async (): Promise<{
      target: { account: any; stage: AccountStage };
      inst: any | null;
      ip: string;
      prewarmedPromise: Promise<PrewarmResult> | null;
      skippedReason?: string;
      noHealthy?: boolean;
    } | null> => {
      const target = queue.shift();
      if (!target) return null;
      const uname = String(target.account?.username || "").trim().toLowerCase();

      const override = affinityOverride.get(uname);
      if (override?.skip) return { target, inst: null, ip: "", prewarmedPromise: null, skippedReason: "用户选择跳过" };

      const preIdx = !override
        ? prewarmPool.findIndex(item => item.forUsername === uname)
        : -1;
      if (preIdx >= 0) {
        const [taken] = prewarmPool.splice(preIdx, 1);
        return { target, inst: taken.inst, ip: taken.ip, prewarmedPromise: taken.promise };
      }

      if (override?.inst) {
        const chosen = override.inst;
        affinityOverride.delete(uname);
        if (!busyInstances.has(chosen.id) && !pausedInstances.has(chosen.id) && (usedCountByInst.get(chosen.id) || 0) < maxPerInst) {
          reserveSync(chosen);
          return { target, inst: chosen, ip: resolveInstanceExitIP(chosen, exitIPByProxy), prewarmedPromise: null };
        }
      }

      const sel = selectInstanceForAccount({
        account: target.account,
        pool,
        busyIds: busyInstances,
        pausedIds: pausedInstances,
        badIPs,
        usedCountByInst,
        usedCountByIP,
        existingCompletedByInst,
        maxPerInst,
        ipUsage,
        policy,
        exitIPByProxy,
        enforceClaudeAffinity: !override?.allowAny,
      });

      if (sel.kind === "matched") {
        // Reserve synchronously before any await so concurrent workers never double-book.
        reserveSync(sel.inst);
        if (sel.switchedFromIP && sel.switchedReason) {
          const modeLabel = sel.switchedReason === "same_country" ? "同国家实例" : "健康实例";
          log?.info(`账号 ${target.account?.username || ""} 原 IP ${sel.switchedFromIP} 不可用或已变动，按策略「${modeLabel}」自动切换至 ${sel.inst.name || sel.inst.id}（${sel.ip || "未知"}）`);
          await onAccountSwitched?.(target.account, sel.inst, {
            fromIP: sel.switchedFromIP,
            toIP: sel.ip,
            reason: sel.switchedReason,
          }).catch(() => null);
        }
        return { target, inst: sel.inst, ip: sel.ip, prewarmedPromise: null };
      }
      if (sel.kind === "none") {
        return { target, inst: null, ip: "", prewarmedPromise: null, noHealthy: true, skippedReason: sel.reason };
      }

      if (onAffinityDecision) {
        const dec = await onAffinityDecision({
          account: target.account,
          kind: sel.kind,
          expectedIP: sel.expectedIP,
          actualIP: sel.kind === "affinity_drift" ? sel.actualIP : undefined,
          boundInst: sel.kind === "affinity_drift" ? sel.inst : undefined,
          reason: sel.kind === "affinity_unavailable" ? sel.reason : undefined,
          alternatives: sel.alternatives,
        });
        if (dec.action === "skip") {
          return { target, inst: null, ip: "", prewarmedPromise: null, skippedReason: "原登录 IP 变化或不可用，用户选择跳过" };
        }
        const chosen = dec.inst || (dec.action === "use_inst" && sel.kind === "affinity_drift" ? sel.inst : sel.alternatives[0]?.inst);
        if (chosen && !busyInstances.has(chosen.id) && !pausedInstances.has(chosen.id) && (usedCountByInst.get(chosen.id) || 0) < maxPerInst) {
          reserveSync(chosen);
          return { target, inst: chosen, ip: resolveInstanceExitIP(chosen, exitIPByProxy), prewarmedPromise: null };
        }
        return { target, inst: null, ip: "", prewarmedPromise: null, noHealthy: true, skippedReason: "没有可用的替代健康实例" };
      }

      const fallbackInst = sel.alternatives[0]?.inst || (sel.kind === "affinity_drift" ? sel.inst : null);
      if (fallbackInst && !busyInstances.has(fallbackInst.id) && !pausedInstances.has(fallbackInst.id) && (usedCountByInst.get(fallbackInst.id) || 0) < maxPerInst) {
        reserveSync(fallbackInst);
        return { target, inst: fallbackInst, ip: resolveInstanceExitIP(fallbackInst, exitIPByProxy), prewarmedPromise: null };
      }
      return { target, inst: null, ip: "", prewarmedPromise: null, noHealthy: true, skippedReason: sel.kind === "affinity_unavailable" ? sel.reason : "原登录 IP 不可用" };
    };

    const maybePrewarmNext = async () => {
      if (cfg.instanceMode === "running_only" || prewarmCheckInFlight) return;
      if (prewarmPool.length >= Math.min(workerCount, queue.length) || queue.length <= prewarmPool.length) return;
      if (pendingStops.size > 0) return;
      prewarmCheckInFlight = true;
      try {
        while (prewarmPool.length < Math.min(workerCount, queue.length) && pendingStops.size === 0) {
          if (queryHostMemory) {
            const mem = await queryHostMemory().catch(() => null);
            if (mem && mem.budget_known !== false && typeof mem.guest_gib === "number") {
              const minPerVm = Math.max(1, Number(mem.min_guest_gib || 2));
              if (Math.floor(mem.guest_gib / minPerVm) < 1) break;
            }
          }
          const nextTarget = queue.find(t => {
            const tu = String(t.account?.username || "").trim().toLowerCase();
            return !affinityOverride.get(tu) && !prewarmPool.some(p => p.forUsername === tu);
          });
          if (!nextTarget) break;
          const nextUname = String(nextTarget.account?.username || "").trim().toLowerCase();
          const sel = selectInstanceForAccount({
            account: nextTarget.account,
            pool: pool.filter(i => !runningNowByInst.get(i.id)),
            busyIds: busyInstances,
            pausedIds: pausedInstances,
            badIPs,
            usedCountByInst,
            usedCountByIP,
            existingCompletedByInst,
            maxPerInst,
            ipUsage,
            policy,
            exitIPByProxy,
          });
          if (sel.kind !== "matched" || runningNowByInst.get(sel.inst.id)) break;
          const cand = sel.inst;
          reserveSync(cand);
          log?.info?.(`[预开机调度] 任务执行中，提前并行启动下一台实例“${cand.name}”…`);
          const promise: Promise<PrewarmResult> = startInstanceWithMemoryRetry({
            inst: cand,
            startInstance,
            waitPendingStops,
            sleep,
            log,
          })
            .then(() => {
              runningNowByInst.set(cand.id, true);
              return { ok: true };
            })
            .catch((err: any) => {
              log?.warn?.(`预启动实例“${cand.name}”失败：${err?.message || err}`);
              return { ok: false, error: err };
            });
          prewarmPool.push({ inst: cand, ip: sel.ip, forUsername: nextUname, promise });
          if (!queryHostMemory) break;
        }
      } finally {
        prewarmCheckInFlight = false;
      }
    };

    const workers = Array.from({ length: workerCount }, async (_, workerIdx) => {
      for (;;) {
        const job = await claimNextJob();
        if (!job) break;
        const { target, inst, ip: instIP, prewarmedPromise } = job;
        const uname = String(target.account.username || "").trim().toLowerCase();

        if (!inst) {
          if (!job.noHealthy) {
            rowByUser.set(uname, {
              username: target.account.username,
              stage: target.stage,
              instance: "-",
              instance_id: "",
              ok: true,
              skipped: true,
              result: { username: target.account.username, action: "skipped", skipped: true },
            });
            progress();
            continue;
          }
          rowByUser.set(uname, {
            username: target.account.username,
            stage: target.stage,
            instance: "-",
            instance_id: "",
            ok: false,
            paused: true,
            fault_kind: "network_bad_ip" as FaultKind,
            recoverable: false,
            error: job.skippedReason || "没有满足 IP 调度策略的可用实例",
          });
          progress();
          continue;
        }

        const wasRunning = Boolean(runningNowByInst.get(inst.id));
        let startedByUs = false;
        let runEntered = false;
        progress();

        try {
          if (prewarmedPromise) {
            const booted = await prewarmedPromise;
            if (!booted.ok) throw (booted.error || new Error(`预启动实例“${inst.name}”失败`));
            startedByUs = true;
          } else if (!wasRunning) {
            await waitPendingStops();
            log?.info?.(`[继续 #${workerIdx + 1}] 为账号 ${target.account.username} 启动实例“${inst.name}”${instIP ? `（出口 ${instIP}）` : ""}…`);
            await startInstanceWithMemoryRetry({
              inst,
              startInstance,
              waitPendingStops,
              sleep,
              log,
            });
            runningNowByInst.set(inst.id, true);
            startedByUs = true;
          }
          runEntered = true;
          await cleanInstance(inst);
          void maybePrewarmNext();
          const res = await runAccount(target, inst, workerIdx);
          await recordUsage(inst, instIP, target.account.username, true);
          rowByUser.set(uname, {
            username: target.account.username,
            stage: target.stage,
            instance: inst.name,
            instance_id: inst.id,
            exit_ip: instIP || undefined,
            ok: true,
            skipped: Boolean(res?.skipped),
            result: res,
          });
        } catch (err: any) {
          const msg = String(err?.message || err);
          const faultKind = classifyFault(err);
          await recordUsage(inst, instIP, target.account.username, false, faultKind);

          if (faultKind === "transient_host") {
            usedCountByInst.set(inst.id, Math.max(0, (usedCountByInst.get(inst.id) || 1) - 1));
            rowByUser.set(uname, {
              username: target.account.username,
              stage: target.stage,
              instance: inst.name,
              instance_id: inst.id,
              ok: false,
              paused: true,
              fault_kind: faultKind,
              recoverable: true,
              error: msg,
            });
          } else if (faultKind === "network_bad_ip") {
            pausedInstances.add(inst.id);
            if (instIP) badIPs.add(instIP);
            const failovers = failoverCounts.get(uname) || 0;
            if (policy.autoSwitchBadIP && failovers < policy.maxIPFailovers) {
              if (!hasLoggedIntoClaude(target.account)) {
                failoverCounts.set(uname, failovers + 1);
                log?.warn?.(`[继续 #${workerIdx + 1}] ${target.account.username} 在“${inst.name}”遇到网络/IP 异常（${msg}），冷却 IP ${instIP || inst.name} 并自动换健康 IP 重试（第 ${failovers + 1}/${policy.maxIPFailovers} 次）`);
                queue.push(target);
              } else if (onAffinityDecision) {
                const altList = pool
                  .filter(i => !busyInstances.has(i.id) && !pausedInstances.has(i.id) && (usedCountByInst.get(i.id) || 0) < maxPerInst)
                  .map(i => ({ inst: i, ip: resolveInstanceExitIP(i, exitIPByProxy), recentOk: 0 }))
                  .filter(x => !x.ip || !badIPs.has(x.ip));
                const dec = await onAffinityDecision({
                  account: target.account,
                  kind: "affinity_unavailable",
                  expectedIP: String(target.account?.claude_exit_ip || instIP || ""),
                  reason: `${inst.name}（${instIP || "未知 IP"}）遇到网络异常：${msg}`,
                  alternatives: altList,
                });
                if (dec.action === "switch_inst" && dec.inst) {
                  failoverCounts.set(uname, failovers + 1);
                  affinityOverride.set(uname, { inst: dec.inst });
                  queue.push(target);
                } else {
                  rowByUser.set(uname, {
                    username: target.account.username,
                    stage: target.stage,
                    instance: inst.name,
                    instance_id: inst.id,
                    ok: false,
                    paused: true,
                    fault_kind: faultKind,
                    recoverable: true,
                    error: msg,
                  });
                }
              } else {
                rowByUser.set(uname, {
                  username: target.account.username,
                  stage: target.stage,
                  instance: inst.name,
                  instance_id: inst.id,
                  ok: false,
                  paused: true,
                  fault_kind: faultKind,
                  recoverable: true,
                  error: msg,
                });
              }
            } else {
              log?.warn?.(
                `[继续 #${workerIdx + 1}] ${target.account.username} 在“${inst.name}”（${instIP || "未知 IP"}）遇到网络/IP 异常（${msg}），${policy.badIPPolicy === "skip" ? "坏 IP 策略为跳过，冷却该 IP 且不向其他实例转移" : "已冷却该 IP"}`,
              );
              rowByUser.set(uname, {
                username: target.account.username,
                stage: target.stage,
                instance: inst.name,
                instance_id: inst.id,
                ok: false,
                paused: true,
                fault_kind: faultKind,
                recoverable: policy.autoSwitchBadIP && isRecoverableFault(faultKind),
                error: msg,
              });
            }
          } else {
            pausedInstances.add(inst.id);
            log?.warn?.(`[继续 #${workerIdx + 1}] 实例“${inst.name}”处理 ${target.account.username} 遇到故障，已暂停该实例后续任务：${msg}`);
            rowByUser.set(uname, {
              username: target.account.username,
              stage: target.stage,
              instance: inst.name,
              instance_id: inst.id,
              ok: false,
              paused: true,
              fault_kind: faultKind,
              recoverable: isRecoverableFault(faultKind),
              error: msg,
            });
          }
        } finally {
          if (runEntered) {
            await cleanInstance(inst).catch(() => null);
          }
          if (startedByUs && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
            log?.info?.(`[继续 #${workerIdx + 1}] 后台异步释放并停机实例“${inst.name}”…`);
            let stopPromise: Promise<void>;
            stopPromise = stopInstance(inst)
              .then(() => {
                runningNowByInst.set(inst.id, false);
              })
              .catch(() => null)
              .then(() => {
                busyInstances.delete(inst.id);
                pendingStops.delete(stopPromise);
                progress();
                void maybePrewarmNext();
              });
            pendingStops.add(stopPromise);
          } else {
            busyInstances.delete(inst.id);
            progress();
          }
        }
      }
    });

    await Promise.all(workers);
    while (prewarmPool.length > 0) {
      const unused = prewarmPool.shift()!;
      const booted = await unused.promise;
      usedCountByInst.set(unused.inst.id, Math.max(0, (usedCountByInst.get(unused.inst.id) || 1) - 1));
      if (booted.ok && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
        await stopInstance(unused.inst).then(() => runningNowByInst.set(unused.inst.id, false)).catch(() => null);
      }
      busyInstances.delete(unused.inst.id);
    }
    await waitPendingStops();
  };

  await runRound(targets);

  let retryRoundsRun = 0;
  while (retryRoundsRun < policy.autoRetryRounds) {
    const recoverableTargets = [...rowByUser.entries()]
      .filter(([, row]) => !row.ok && !row.skipped && row.recoverable)
      .map(([uname]) => targetByUser.get(uname))
      .filter((t): t is { account: any; stage: AccountStage } => Boolean(t));
    if (recoverableTargets.length === 0) break;

    const anyHealthy = pool.some(i => {
      if (pausedInstances.has(i.id) || (usedCountByInst.get(i.id) || 0) >= maxPerInst) return false;
      const ip = resolveInstanceExitIP(i, exitIPByProxy);
      if (ip && badIPs.has(ip)) return false;
      const recentOk = ip ? (ipUsage.get(ip)?.okCount || 0) + (usedCountByIP.get(ip) || 0) : 0;
      if (policy.ipQuotaMaxCount > 0 && ip && recentOk >= policy.ipQuotaMaxCount) return false;
      return true;
    });
    if (!anyHealthy) break;

    retryRoundsRun += 1;
    log?.info?.(`[批末自动重试 第 ${retryRoundsRun}/${policy.autoRetryRounds} 轮] 对 ${recoverableTargets.length} 个可恢复失败账号再试一次…`);
    await runRound(recoverableTargets);
  }

  progress();
  const rows = [...rowByUser.values()];
  const { completed, paused, skipped } = countStats();
  const failed_usernames = rows.filter(r => !r.ok && !r.skipped).map(r => r.username);
  return {
    total: targets.length,
    completed,
    paused,
    skipped,
    paused_instances: [...pausedInstances],
    failed_usernames,
    retry_rounds_run: retryRoundsRun,
    bad_ips: [...badIPs],
    rows,
  };
}
