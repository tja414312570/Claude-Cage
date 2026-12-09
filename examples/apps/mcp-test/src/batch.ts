import {
  classifyFault,
  isRecoverableFault,
  resolveInstanceExitIP,
  startInstanceWithMemoryRetry,
  type BadIPPolicy,
  type FaultKind,
  type IPUsageRecord,
  type IPUsageSummary,
} from "./scheduler.ts";

export type FlowMode = "full" | "proton_only" | "claude_only";
export type InstanceMode = "auto_rolling" | "running_only" | "selected";

export interface InstancePoolFilter {
  group?: string;
  country?: string;
  tag?: string;
}

export interface BatchConfig {
  flowMode: FlowMode;
  instanceMode: InstanceMode;
  targetCount: number;
  concurrency: number;
  maxPerInstance: number;
  stopWhenDone: boolean;
  resetBrowser: boolean;
  testAfter: boolean;
  selectedIds: string[];
  ipQuotaWindowHours?: number;
  ipQuotaMaxCount?: number;
  badIPPolicy: BadIPPolicy;
  autoRetryRounds: number;
  instanceGroup?: string;
  instanceCountry?: string;
  instanceTag?: string;
}

export interface BatchCandidate {
  instance: any;
  running: boolean;
  hasProxy: boolean;
  existingCount: number;
  remainingSlots: number;
}

export interface BatchSlotResult {
  slot: number;
  instance_id: string;
  instance: string;
  exit_ip?: string;
  ok: boolean;
  started_instance: boolean;
  stopped_instance?: boolean;
  fault_kind?: FaultKind;
  recoverable?: boolean;
  error?: string;
  value?: any;
}

export interface BatchSummary {
  flow_mode: FlowMode;
  instance_mode: InstanceMode;
  target: number;
  concurrency: number;
  max_per_instance: number;
  stop_when_done: boolean;
  bad_ip_policy: BadIPPolicy;
  succeeded: number;
  failed: number;
  retried_rounds: number;
  bad_ips: string[];
  skipped_slots: number;
  remaining_shortfall: number;
  started_instances: number;
  stopped_instances: number;
  candidates: number;
  rows: BatchSlotResult[];
}

export function createStoreQueue() {
  let tail: Promise<void> = Promise.resolve();
  return function withLock<T>(fn: () => Promise<T>): Promise<T> {
    const next = tail.then(fn, fn);
    tail = next.then(() => undefined, () => undefined);
    return next;
  };
}

function clampInt(raw: any, fallback: number, min: number, max: number): number {
  const n = Number(raw);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(max, Math.max(min, Math.trunc(n)));
}

function toBool(raw: any, fallback: boolean): boolean {
  if (typeof raw === "boolean") return raw;
  if (typeof raw === "string") {
    const v = raw.trim().toLowerCase();
    if (["true", "1", "on", "yes"].includes(v)) return true;
    if (["false", "0", "off", "no"].includes(v)) return false;
  }
  return fallback;
}

export function normalizeBatchConfig(inputs: Record<string, any> = {}): BatchConfig {
  const flowRaw = String(inputs.flow_mode || "full").trim();
  const flowMode: FlowMode = flowRaw === "proton_only" || flowRaw === "claude_only" ? flowRaw : "full";

  const instRaw = String(inputs.instance_mode || "auto_rolling").trim();
  const instanceMode: InstanceMode = instRaw === "running_only" || instRaw === "selected" ? instRaw : "auto_rolling";

  const selectedIds = Array.isArray(inputs.instances)
    ? inputs.instances.map((v: any) => String(v || "").trim()).filter(Boolean)
    : [];

  const badIPRaw = String(inputs.bad_ip_policy || "").trim().toLowerCase();
  const badIPPolicy: BadIPPolicy = badIPRaw === "skip" ? "skip" : "transfer";

  return {
    flowMode,
    instanceMode,
    targetCount: clampInt(inputs.target_count, 2, 1, 100),
    concurrency: clampInt(inputs.concurrency, 2, 1, 8),
    maxPerInstance: clampInt(inputs.max_accounts_per_instance, 1, 1, 10),
    stopWhenDone: toBool(inputs.stop_when_done, true),
    resetBrowser: toBool(inputs.reset_browser, true),
    testAfter: toBool(inputs.test_after, true),
    selectedIds,
    ipQuotaWindowHours: clampInt(inputs.ip_quota_window_hours, 24, 1, 168),
    ipQuotaMaxCount: clampInt(inputs.ip_quota_max_count, 3, 0, 20),
    badIPPolicy,
    autoRetryRounds: clampInt(inputs.auto_retry_rounds, 1, 0, 3),
    instanceGroup: String(inputs.instance_group || "").trim(),
    instanceCountry: String(inputs.instance_country || "").trim().toUpperCase(),
    instanceTag: String(inputs.instance_tag || "").trim(),
  };
}

export function buildInstanceListFilterArgs(filter?: InstancePoolFilter): Record<string, string> {
  const args: Record<string, string> = {};
  const group = String(filter?.group || "").trim();
  const country = String(filter?.country || "").trim().toUpperCase();
  const tag = String(filter?.tag || "").trim();
  if (group) args.group = group;
  if (country) args.country = country;
  if (tag) args.tag = tag;
  return args;
}

export function matchesInstancePoolFilter(inst: any, filter?: InstancePoolFilter): boolean {
  if (!inst) return false;
  const group = String(filter?.group || "").trim();
  if (group) {
    const instGroup = String(inst?.group || "").trim();
    if (group === "__ungrouped__") {
      if (instGroup !== "") return false;
    } else if (instGroup.toLowerCase() !== group.toLowerCase()) {
      return false;
    }
  }
  const country = String(filter?.country || "").trim().toUpperCase();
  if (country) {
    const instCountry = String(inst?.exit_country || "").trim().toUpperCase();
    if (!instCountry || instCountry !== country) return false;
  }
  const tag = String(filter?.tag || "").trim();
  if (tag) {
    const tags: any[] = Array.isArray(inst?.tags) ? inst.tags : [];
    const hit = tags.some(t => String(t || "").trim().toLowerCase() === tag.toLowerCase());
    if (!hit) return false;
  }
  return true;
}

export function isInstanceRunning(inst: any): boolean {
  if (!inst) return false;
  if (typeof inst.running === "boolean") return inst.running;
  if (typeof inst.state === "string") return inst.state === "running";
  return Boolean(inst.state?.service && inst.state?.vm);
}

export function instanceAccountStats(accounts: any[]) {
  const byId = new Map<string, { total: number; claudeDone: number; pendingClaude: number }>();
  for (const r of accounts || []) {
    const id = String(r?.instance_id || "").trim();
    if (!id) continue;
    const entry = byId.get(id) || { total: 0, claudeDone: 0, pendingClaude: 0 };
    entry.total += 1;
    const hasClaude = Boolean(r?.claude_session_key || r?.claude_registered);
    if (hasClaude) {
      entry.claudeDone += 1;
    } else if (r?.recovery_email || r?.password) {
      entry.pendingClaude += 1;
    }
    byId.set(id, entry);
  }
  return byId;
}

export interface PlanCandidatesExtra {
  exitIPByProxy?: Map<string, string>;
  ipUsage?: Map<string, { okCount: number; lastUsedAt: number }>;
}

export function planCandidates(
  instances: any[],
  accounts: any[],
  cfg: BatchConfig,
  extra?: PlanCandidatesExtra,
): BatchCandidate[] {
  const stats = instanceAccountStats(accounts);
  const selectedSet = new Set(cfg.selectedIds);
  const maxQuota = Number.isFinite(cfg.ipQuotaMaxCount as number) ? Number(cfg.ipQuotaMaxCount) : 3;
  const list: (BatchCandidate & { ipRecent: number; lastUsedAt: number })[] = [];

  for (const inst of instances || []) {
    const id = String(inst?.id || "").trim();
    if (!id) continue;
    if (!matchesInstancePoolFilter(inst, { group: cfg.instanceGroup, country: cfg.instanceCountry, tag: cfg.instanceTag })) continue;
    const running = isInstanceRunning(inst);
    const hasProxy = Boolean(inst?.proxy || inst?.proxy_name);
    if (cfg.instanceMode === "running_only" && !running) continue;
    if (cfg.instanceMode === "selected" && !selectedSet.has(id)) continue;

    const ip = String((inst?.proxy && extra?.exitIPByProxy?.get(inst.proxy)) || inst?.exit_ip || "").trim();
    const usage = ip ? extra?.ipUsage?.get(ip) : undefined;
    const ipRecent = usage?.okCount || 0;
    if (maxQuota > 0 && ip && ipRecent >= maxQuota && cfg.flowMode !== "claude_only") continue;

    const st = stats.get(id) || { total: 0, claudeDone: 0, pendingClaude: 0 };
    let existingCount = st.total;
    let remainingSlots = Math.max(0, cfg.maxPerInstance - st.total);
    if (cfg.flowMode === "claude_only") {
      existingCount = st.claudeDone;
      remainingSlots = Math.min(st.pendingClaude, Math.max(0, cfg.maxPerInstance - st.claudeDone));
    }
    if (remainingSlots <= 0) continue;

    list.push({
      instance: inst,
      running,
      hasProxy,
      existingCount,
      remainingSlots,
      ipRecent,
      lastUsedAt: usage?.lastUsedAt || 0,
    });
  }

  list.sort((a, b) => {
    if (a.running !== b.running) return a.running ? -1 : 1;
    if (a.hasProxy !== b.hasProxy) return a.hasProxy ? -1 : 1;
    if (a.ipRecent !== b.ipRecent) return a.ipRecent - b.ipRecent;
    if (a.lastUsedAt !== b.lastUsedAt) return a.lastUsedAt - b.lastUsedAt;
    if (a.existingCount !== b.existingCount) return a.existingCount - b.existingCount;
    return String(a.instance.name || a.instance.id).localeCompare(String(b.instance.name || b.instance.id));
  });

  return list;
}

export interface RunRollingBatchOptions {
  candidates: BatchCandidate[];
  cfg: BatchConfig;
  exitIPByProxy?: Map<string, string>;
  ipUsage?: Map<string, IPUsageSummary>;
  onRecordIPUsage?: (rec: IPUsageRecord) => Promise<void>;
  sleep?: (ms: number) => Promise<void>;
  backoffMs?: number[];
  startInstance: (inst: any) => Promise<void>;
  stopInstance: (inst: any) => Promise<void>;
  queryHostMemory?: () => Promise<{ guest_gib?: number; min_guest_gib?: number; budget_known?: boolean } | null>;
  runSlot: (inst: any, ctx: { slotIndex: number; instanceSlot: number; batchTotal: number; startedByUs: boolean }) => Promise<any>;
  onProgress?: (msg: string) => void;
  log?: { info: (m: string) => void; warn: (m: string) => void };
}

export async function runRollingBatch(opts: RunRollingBatchOptions): Promise<BatchSummary> {
  const {
    candidates,
    cfg,
    exitIPByProxy,
    ipUsage,
    onRecordIPUsage,
    sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms)),
    backoffMs,
    startInstance,
    stopInstance,
    queryHostMemory,
    runSlot,
    onProgress,
    log,
  } = opts;

  const badIPPolicy: BadIPPolicy = cfg.badIPPolicy === "skip" ? "skip" : "transfer";
  const maxQuota = Number.isFinite(cfg.ipQuotaMaxCount as number) ? Number(cfg.ipQuotaMaxCount) : 3;
  const maxRetryRounds = clampInt(cfg.autoRetryRounds, 1, 0, 3);

  const rows: BatchSlotResult[] = [];
  let succeeded = 0;
  let failed = 0;
  let effectiveTarget = cfg.targetCount;
  let skippedSlots = 0;
  let inFlight = 0;
  let nextSlotNumber = 0;
  let startedInstances = 0;
  let stoppedInstances = 0;
  let retriedRounds = 0;

  const badIPs = new Set<string>();
  const badInstanceIds = new Set<string>();
  const busyInstanceIds = new Set<string>();
  const succeededByInst = new Map<string, number>();
  const transferAttemptsByInst = new Map<string, number>();
  const failedTransferInstIds = new Set<string>();
  const sessionOkByIP = new Map<string, number>();
  const reservedIPSlots = new Map<string, number>();
  const runningNowByInst = new Map<string, boolean>();
  for (const c of candidates) {
    runningNowByInst.set(c.instance.id, Boolean(c.running));
  }

  const pendingStops = new Set<Promise<void>>();
  const waitPendingStops = async () => {
    while (pendingStops.size > 0) {
      await Promise.all([...pendingStops]);
    }
  };

  const ipOf = (inst: any): string => resolveInstanceExitIP(inst, exitIPByProxy);

  const recentOkForIP = (ip: string): number => {
    if (!ip) return 0;
    return (ipUsage?.get(ip)?.okCount || 0) + (sessionOkByIP.get(ip) || 0);
  };

  const effectiveIPCount = (ip: string): number => {
    if (!ip) return 0;
    return recentOkForIP(ip) + (reservedIPSlots.get(ip) || 0);
  };

  const canClaimIP = (ip: string): boolean => {
    if (!ip) return true;
    if (badIPs.has(ip)) return false;
    if (maxQuota > 0 && effectiveIPCount(ip) >= maxQuota) return false;
    return true;
  };

  const isHealthyCandidate = (c: BatchCandidate): boolean => {
    const id = c.instance.id;
    if (badInstanceIds.has(id) || busyInstanceIds.has(id)) return false;
    const ip = ipOf(c.instance);
    return canClaimIP(ip);
  };

  const reserveIPSlot = (ip: string) => {
    if (!ip) return;
    reservedIPSlots.set(ip, (reservedIPSlots.get(ip) || 0) + 1);
  };

  const releaseIPSlot = (ip: string) => {
    if (!ip) return;
    reservedIPSlots.set(ip, Math.max(0, (reservedIPSlots.get(ip) || 1) - 1));
  };

  const recordUsage = async (inst: any, ip: string, ok: boolean, errorKind?: FaultKind) => {
    if (ok && ip) {
      sessionOkByIP.set(ip, (sessionOkByIP.get(ip) || 0) + 1);
    }
    if (!onRecordIPUsage || !ip) return;
    await onRecordIPUsage({
      ip,
      instance_id: inst?.id,
      instance: inst?.name || inst?.id,
      proxy_id: inst?.proxy || "",
      action: "test",
      ok,
      ...(errorKind ? { error_kind: errorKind } : {}),
      at: new Date().toISOString(),
    }).catch(() => null);
  };

  const updateProgress = () => {
    if (onProgress) {
      const skipNote = skippedSlots > 0 ? `，已跳过坏IP ${skippedSlots}` : "";
      onProgress(`批量进度：已完成 ${succeeded}/${effectiveTarget}，进行中 ${inFlight}，已失败 ${failed}${skipNote}`);
    }
  };

  const workerCount = Math.max(1, Math.min(cfg.concurrency, cfg.targetCount, candidates.length));

  let transientRetryNeeded = false;
  const transientInstIds = new Set<string>();

  const runRound = async (initialQueue: { cand: BatchCandidate; maxSlots: number; isTransfer?: boolean }[]) => {
    const queue = [...initialQueue];
    const activeRemainingByInst = new Map<string, number>();

    type PrewarmResult = { ok: boolean; error?: any };
    type PrewarmEntry = {
      cand: BatchCandidate;
      maxSlots: number;
      isTransfer?: boolean;
      promise: Promise<PrewarmResult>;
    };
    const prewarmPool: PrewarmEntry[] = [];
    let prewarmCheckInFlight = false;

    const tryClaimTransferCandidate = (): { cand: BatchCandidate; maxSlots: number; isTransfer: true } | null => {
      if (badIPPolicy !== "transfer" || badInstanceIds.size === 0) return null;
      if (succeeded + inFlight >= effectiveTarget) return null;

      const eligible = candidates
        .filter(c => {
          if (!isHealthyCandidate(c)) return false;
          if (transientInstIds.has(c.instance.id)) return false;
          if (failedTransferInstIds.has(c.instance.id)) return false;
          if (maxQuota <= 0 && (transferAttemptsByInst.get(c.instance.id) || 0) >= Math.max(1, cfg.maxPerInstance)) {
            return false;
          }
          // When running_only, keep only instances still running.
          if (cfg.instanceMode === "running_only" && !runningNowByInst.get(c.instance.id)) return false;
          return true;
        })
        .sort((a, b) => {
          const ipA = ipOf(a.instance);
          const ipB = ipOf(b.instance);
          const cntA = effectiveIPCount(ipA);
          const cntB = effectiveIPCount(ipB);
          if (cntA !== cntB) return cntA - cntB;
          const usedA = succeededByInst.get(a.instance.id) || 0;
          const usedB = succeededByInst.get(b.instance.id) || 0;
          if (usedA !== usedB) return usedA - usedB;
          const runA = runningNowByInst.get(a.instance.id) ? 0 : 1;
          const runB = runningNowByInst.get(b.instance.id) ? 0 : 1;
          if (runA !== runB) return runA - runB;
          return String(a.instance.name || a.instance.id).localeCompare(String(b.instance.name || b.instance.id));
        });

      const chosen = eligible[0];
      if (!chosen) return null;
      transferAttemptsByInst.set(chosen.instance.id, (transferAttemptsByInst.get(chosen.instance.id) || 0) + 1);
      busyInstanceIds.add(chosen.instance.id);
      reserveIPSlot(ipOf(chosen.instance));
      inFlight += 1;
      return { cand: chosen, maxSlots: 1, isTransfer: true };
    };

    const tryClaimNextCandidate = (): { cand: BatchCandidate; maxSlots: number; isTransfer?: boolean } | null => {
      while (queue.length > 0) {
        if (succeeded + inFlight >= effectiveTarget) return null;
        const item = queue.shift()!;
        if (item.maxSlots <= 0) continue;
        if (!isHealthyCandidate(item.cand)) continue;
        busyInstanceIds.add(item.cand.instance.id);
        reserveIPSlot(ipOf(item.cand.instance));
        inFlight += 1;
        return item;
      }
      return tryClaimTransferCandidate();
    };

    const tryReserveMoreOnSame = (usedOnInstance: number, maxSlots: number, cand: BatchCandidate): boolean => {
      if (usedOnInstance >= maxSlots) return false;
      if (succeeded + inFlight >= effectiveTarget) return false;
      if (badInstanceIds.has(cand.instance.id)) return false;
      const ip = ipOf(cand.instance);
      if (!canClaimIP(ip)) return false;
      reserveIPSlot(ip);
      inFlight += 1;
      return true;
    };

    const extraSlotsNeeded = () => {
      let potentialOnActive = 0;
      for (const rem of activeRemainingByInst.values()) potentialOnActive += rem;
      return effectiveTarget - succeeded - inFlight - potentialOnActive;
    };

    const maybeSchedulePrewarm = async () => {
      if (cfg.instanceMode === "running_only" || prewarmCheckInFlight) return;
      if (pendingStops.size > 0) return;
      if (extraSlotsNeeded() <= prewarmPool.length || prewarmPool.length >= Math.min(workerCount, queue.length) || queue.length === 0) return;
      prewarmCheckInFlight = true;
      try {
        while (
          pendingStops.size === 0
          && extraSlotsNeeded() > prewarmPool.length
          && prewarmPool.length < Math.min(workerCount, queue.length)
          && queue.length > 0
        ) {
          if (queryHostMemory) {
            const mem = await queryHostMemory().catch(() => null);
            if (mem && mem.budget_known !== false && typeof mem.guest_gib === "number") {
              const minPerVm = Math.max(1, Number(mem.min_guest_gib || 2));
              if (Math.floor(mem.guest_gib / minPerVm) < 1) break;
            }
          }
          const nextIdx = queue.findIndex(item =>
            item.maxSlots > 0
            && !runningNowByInst.get(item.cand.instance.id)
            && isHealthyCandidate(item.cand),
          );
          if (nextIdx < 0) break;
          const [item] = queue.splice(nextIdx, 1);
          const { cand, maxSlots, isTransfer } = item;
          const instName = String(cand.instance.name || cand.instance.id);
          busyInstanceIds.add(cand.instance.id);
          reserveIPSlot(ipOf(cand.instance));
          log?.info(`预开机调度：任务执行中，提前并行启动下一台实例“${instName}”…`);
          const promise = startInstanceWithMemoryRetry({
            inst: cand.instance,
            startInstance,
            waitPendingStops,
            sleep,
            backoffMs,
            log,
          })
            .then(() => {
              startedInstances += 1;
              runningNowByInst.set(cand.instance.id, true);
              return { ok: true } as PrewarmResult;
            })
            .catch((err: any) => {
              log?.warn(`预启动实例“${instName}”失败：${err?.message || err}`);
              if (classifyFault(err) === "transient_host") {
                transientRetryNeeded = true;
                transientInstIds.add(cand.instance.id);
              }
              return { ok: false, error: err } as PrewarmResult;
            });
          prewarmPool.push({ cand, maxSlots, isTransfer, promise });
          if (!queryHostMemory) break;
        }
      } finally {
        prewarmCheckInFlight = false;
      }
    };

    const claimCandidate = async (): Promise<{
      cand: BatchCandidate;
      maxSlots: number;
      isTransfer?: boolean;
      prewarmedPromise: Promise<PrewarmResult> | null;
    } | null> => {
      if (succeeded + inFlight >= effectiveTarget) return null;
      if (prewarmPool.length > 0) {
        const taken = prewarmPool.shift()!;
        inFlight += 1;
        return { cand: taken.cand, maxSlots: taken.maxSlots, isTransfer: taken.isTransfer, prewarmedPromise: taken.promise };
      }
      const next = tryClaimNextCandidate();
      if (!next) return null;
      return { cand: next.cand, maxSlots: next.maxSlots, isTransfer: next.isTransfer, prewarmedPromise: null };
    };

    const releaseStopAsync = (inst: any, instName: string) => {
      log?.info(`实例“${instName}”任务已结束，后台异步停机释放并立即切换下一台实例…`);
      let p: Promise<void>;
      p = stopInstance(inst)
        .then(() => {
          stoppedInstances += 1;
          runningNowByInst.set(inst.id, false);
          for (const row of rows) {
            if (row.instance_id === inst.id && row.started_instance) {
              row.stopped_instance = true;
            }
          }
        })
        .catch((stopErr: any) => {
          log?.warn(`停止实例“${instName}”失败：${stopErr?.message || stopErr}`);
        })
        .then(() => {
          busyInstanceIds.delete(inst.id);
          pendingStops.delete(p);
          void maybeSchedulePrewarm();
        });
      pendingStops.add(p);
    };

    const workers = Array.from({ length: workerCount }, async () => {
      for (;;) {
        const claimed = await claimCandidate();
        if (!claimed) break;
        const { cand, maxSlots, isTransfer, prewarmedPromise } = claimed;

        const inst = cand.instance;
        const instName = String(inst.name || inst.id);
        const instIP = ipOf(inst);
        const wasRunning = Boolean(runningNowByInst.get(inst.id));
        let startedByUs = false;
        let reserved = true;
        let usedOnInstance = 0;
        let deferBusyReleaseToAsyncStop = false;
        activeRemainingByInst.set(inst.id, Math.max(0, maxSlots - 1));

        if (isTransfer) {
          log?.info(`坏 IP 转移补跑：分配剩余配额到健康实例“${instName}”${instIP ? `（出口 ${instIP}，近${cfg.ipQuotaWindowHours || 24}h 已用 ${recentOkForIP(instIP)}/${maxQuota || "不限"}）` : ""}…`);
        }

        try {
          if (prewarmedPromise) {
            const booted = await prewarmedPromise;
            if (!booted.ok) throw (booted.error || new Error(`预启动实例“${instName}”失败`));
            startedByUs = true;
          } else if (!wasRunning) {
            log?.info(`实例“${instName}”当前未运行，自动启动…`);
            updateProgress();
            await startInstanceWithMemoryRetry({
              inst,
              startInstance,
              waitPendingStops,
              sleep,
              backoffMs,
              log,
            });
            startedByUs = true;
            startedInstances += 1;
            runningNowByInst.set(inst.id, true);
          }

          while (reserved) {
            usedOnInstance += 1;
            activeRemainingByInst.set(inst.id, Math.max(0, maxSlots - usedOnInstance));
            nextSlotNumber += 1;
            const slotIndex = nextSlotNumber;
            updateProgress();
            void maybeSchedulePrewarm();
            try {
              const value = await runSlot(inst, {
                slotIndex,
                instanceSlot: (succeededByInst.get(inst.id) || 0) + 1,
                batchTotal: cfg.targetCount,
                startedByUs,
              });
              releaseIPSlot(instIP);
              inFlight -= 1;
              reserved = false;
              if (value?.skipped) {
                failed += 1;
                rows.push({
                  slot: slotIndex,
                  instance_id: inst.id,
                  instance: instName,
                  ...(instIP ? { exit_ip: instIP } : {}),
                  ok: false,
                  started_instance: startedByUs,
                  error: value?.action === "deleted" ? "用户选择删除该账号" : "用户选择跳过该账号",
                  value,
                });
              } else {
                succeeded += 1;
                succeededByInst.set(inst.id, (succeededByInst.get(inst.id) || 0) + 1);
                await recordUsage(inst, instIP, true);
                rows.push({
                  slot: slotIndex,
                  instance_id: inst.id,
                  instance: instName,
                  ...(instIP ? { exit_ip: instIP } : {}),
                  ok: true,
                  started_instance: startedByUs,
                  value,
                });
              }
            } catch (err: any) {
              failed += 1;
              releaseIPSlot(instIP);
              inFlight -= 1;
              reserved = false;
              const msg = String(err?.message || err);
              const faultKind = classifyFault(err);
              await recordUsage(inst, instIP, false, faultKind);
              rows.push({
                slot: slotIndex,
                instance_id: inst.id,
                instance: instName,
                ...(instIP ? { exit_ip: instIP } : {}),
                ok: false,
                started_instance: startedByUs,
                fault_kind: faultKind,
                recoverable: isRecoverableFault(faultKind),
                error: msg,
              });
              if (faultKind === "network_bad_ip") {
                badInstanceIds.add(inst.id);
                if (instIP) badIPs.add(instIP);
                if (badIPPolicy === "skip") {
                  skippedSlots += 1;
                  effectiveTarget = Math.max(succeeded, effectiveTarget - 1);
                  log?.warn(`${instName} 第 ${slotIndex} 个任务网络/IP 异常（${msg}），冷却 IP ${instIP || instName} 并按策略跳过该配额（不向其他机器加量）`);
                } else {
                  log?.warn(`${instName} 第 ${slotIndex} 个任务网络/IP 异常（${msg}），冷却 IP ${instIP || instName} 并将配额转移给健康实例继续补跑`);
                }
              } else if (faultKind === "transient_host") {
                transientRetryNeeded = true;
                transientInstIds.add(inst.id);
                log?.warn(`${instName} 第 ${slotIndex} 个任务遇到主机瞬时故障（${msg}），将在批末可恢复重试`);
              } else {
                if (isTransfer) failedTransferInstIds.add(inst.id);
                log?.warn(`${instName} 第 ${slotIndex} 个任务失败：${msg}`);
              }
              break;
            }
            if (tryReserveMoreOnSame(usedOnInstance, maxSlots, cand)) {
              reserved = true;
              activeRemainingByInst.set(inst.id, Math.max(0, maxSlots - usedOnInstance - 1));
            }
          }
        } catch (startErr: any) {
          if (reserved) {
            failed += 1;
            releaseIPSlot(instIP);
            inFlight -= 1;
            reserved = false;
          }
          nextSlotNumber += 1;
          const msg = String(startErr?.message || startErr);
          const faultKind = classifyFault(startErr);
          await recordUsage(inst, instIP, false, faultKind);
          if (faultKind === "transient_host") {
            transientRetryNeeded = true;
            transientInstIds.add(inst.id);
          } else if (faultKind === "network_bad_ip") {
            badInstanceIds.add(inst.id);
            if (instIP) badIPs.add(instIP);
            if (badIPPolicy === "skip") {
              skippedSlots += 1;
              effectiveTarget = Math.max(succeeded, effectiveTarget - 1);
            }
          }
          log?.warn(`启动实例“${instName}”失败（${faultKind}）：${msg}`);
          rows.push({
            slot: nextSlotNumber,
            instance_id: inst.id,
            instance: instName,
            ...(instIP ? { exit_ip: instIP } : {}),
            ok: false,
            started_instance: false,
            fault_kind: faultKind,
            recoverable: isRecoverableFault(faultKind),
            error: msg,
          });
        } finally {
          activeRemainingByInst.delete(inst.id);
          if (startedByUs && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
            deferBusyReleaseToAsyncStop = true;
            releaseStopAsync(inst, instName);
          }
          if (!deferBusyReleaseToAsyncStop) {
            busyInstanceIds.delete(inst.id);
          }
          updateProgress();
        }
      }
    });

    await Promise.all(workers);
    while (prewarmPool.length > 0) {
      const unused = prewarmPool.shift()!;
      const unusedIP = ipOf(unused.cand.instance);
      releaseIPSlot(unusedIP);
      const booted = await unused.promise;
      if (booted.ok && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
        await stopInstance(unused.cand.instance)
          .then(() => {
            stoppedInstances += 1;
            runningNowByInst.set(unused.cand.instance.id, false);
          })
          .catch(() => {});
      }
      busyInstanceIds.delete(unused.cand.instance.id);
    }
    await waitPendingStops();
  };

  await runRound(candidates.map(cand => ({ cand, maxSlots: cand.remainingSlots })));

  while (
    succeeded < effectiveTarget
    && transientRetryNeeded
    && retriedRounds < maxRetryRounds
  ) {
    const nextQueue: { cand: BatchCandidate; maxSlots: number }[] = [];
    for (const cand of candidates) {
      if (badInstanceIds.has(cand.instance.id)) continue;
      const ip = ipOf(cand.instance);
      if (!canClaimIP(ip)) continue;
      if (cfg.instanceMode === "running_only" && !runningNowByInst.get(cand.instance.id)) continue;
      const rem = Math.max(0, cand.remainingSlots - (succeededByInst.get(cand.instance.id) || 0));
      if (rem > 0) {
        nextQueue.push({ cand, maxSlots: rem });
      }
    }
    if (nextQueue.length === 0) break;

    nextQueue.sort((a, b) => {
      const ta = transientInstIds.has(a.cand.instance.id) ? 0 : 1;
      const tb = transientInstIds.has(b.cand.instance.id) ? 0 : 1;
      return ta - tb;
    });

    retriedRounds += 1;
    transientRetryNeeded = false;
    transientInstIds.clear();
    log?.info(`批末自动重试第 ${retriedRounds}/${maxRetryRounds} 轮（当前完成 ${succeeded}/${effectiveTarget}，待重试实例 ${nextQueue.length} 台）…`);
    await runRound(nextQueue);
  }

  // Drain any remaining bad-IP transfer shortfall after async stops & retries settle.
  while (
    badIPPolicy === "transfer"
    && badInstanceIds.size > 0
    && succeeded < effectiveTarget
  ) {
    const needed = effectiveTarget - succeeded;
    const transferEligible = candidates
      .filter(c => {
        if (badInstanceIds.has(c.instance.id) || failedTransferInstIds.has(c.instance.id)) return false;
        const ip = ipOf(c.instance);
        if (!canClaimIP(ip)) return false;
        if (maxQuota <= 0 && (transferAttemptsByInst.get(c.instance.id) || 0) >= Math.max(1, cfg.maxPerInstance)) return false;
        if (cfg.instanceMode === "running_only" && !runningNowByInst.get(c.instance.id)) return false;
        return true;
      })
      .sort((a, b) => effectiveIPCount(ipOf(a.instance)) - effectiveIPCount(ipOf(b.instance)));
    if (transferEligible.length === 0) break;
    const passQueue = transferEligible.slice(0, needed).map(cand => {
      transferAttemptsByInst.set(cand.instance.id, (transferAttemptsByInst.get(cand.instance.id) || 0) + 1);
      return { cand, maxSlots: 1, isTransfer: true };
    });
    await runRound(passQueue);
  }

  return {
    flow_mode: cfg.flowMode,
    instance_mode: cfg.instanceMode,
    target: cfg.targetCount,
    concurrency: cfg.concurrency,
    max_per_instance: cfg.maxPerInstance,
    stop_when_done: cfg.stopWhenDone,
    bad_ip_policy: badIPPolicy,
    succeeded,
    failed,
    retried_rounds: retriedRounds,
    bad_ips: [...badIPs],
    skipped_slots: skippedSlots,
    remaining_shortfall: Math.max(0, cfg.targetCount - succeeded),
    started_instances: startedInstances,
    stopped_instances: stoppedInstances,
    candidates: candidates.length,
    rows: rows.sort((a, b) => a.slot - b.slot),
  };
}
