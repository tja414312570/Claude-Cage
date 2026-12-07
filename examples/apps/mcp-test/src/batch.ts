export type FlowMode = "full" | "proton_only" | "claude_only";
export type InstanceMode = "auto_rolling" | "running_only" | "selected";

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
  ok: boolean;
  started_instance: boolean;
  stopped_instance?: boolean;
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
  succeeded: number;
  failed: number;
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
  };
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

export function planCandidates(instances: any[], accounts: any[], cfg: BatchConfig): BatchCandidate[] {
  const stats = instanceAccountStats(accounts);
  const selectedSet = new Set(cfg.selectedIds);
  const list: BatchCandidate[] = [];

  for (const inst of instances || []) {
    const id = String(inst?.id || "").trim();
    if (!id) continue;
    const running = isInstanceRunning(inst);
    const hasProxy = Boolean(inst?.proxy || inst?.proxy_name);
    if (cfg.instanceMode === "running_only" && !running) continue;
    if (cfg.instanceMode === "selected" && !selectedSet.has(id)) continue;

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
    });
  }

  list.sort((a, b) => {
    if (a.running !== b.running) return a.running ? -1 : 1;
    if (a.hasProxy !== b.hasProxy) return a.hasProxy ? -1 : 1;
    if (a.existingCount !== b.existingCount) return a.existingCount - b.existingCount;
    return String(a.instance.name || a.instance.id).localeCompare(String(b.instance.name || b.instance.id));
  });

  return list;
}

export interface RunRollingBatchOptions {
  candidates: BatchCandidate[];
  cfg: BatchConfig;
  startInstance: (inst: any) => Promise<void>;
  stopInstance: (inst: any) => Promise<void>;
  runSlot: (inst: any, ctx: { slotIndex: number; instanceSlot: number; batchTotal: number; startedByUs: boolean }) => Promise<any>;
  onProgress?: (msg: string) => void;
  log?: { info: (m: string) => void; warn: (m: string) => void };
}

export async function runRollingBatch(opts: RunRollingBatchOptions): Promise<BatchSummary> {
  const { candidates, cfg, startInstance, stopInstance, runSlot, onProgress, log } = opts;
  const queue = [...candidates];
  const rows: BatchSlotResult[] = [];
  let succeeded = 0;
  let failed = 0;
  let inFlight = 0;
  let nextSlotNumber = 0;
  let startedInstances = 0;
  let stoppedInstances = 0;

  const tryClaimNextCandidate = (): BatchCandidate | null => {
    while (queue.length > 0) {
      if (succeeded + inFlight >= cfg.targetCount) return null;
      const next = queue.shift()!;
      if (next.remainingSlots <= 0) continue;
      inFlight += 1;
      return next;
    }
    return null;
  };

  const tryReserveMoreOnSame = (usedOnInstance: number, cand: BatchCandidate): boolean => {
    if (usedOnInstance >= cand.remainingSlots) return false;
    if (succeeded + inFlight >= cfg.targetCount) return false;
    inFlight += 1;
    return true;
  };

  const updateProgress = () => {
    if (onProgress) {
      onProgress(`批量进度：已完成 ${succeeded}/${cfg.targetCount}，进行中 ${inFlight}，已失败 ${failed}`);
    }
  };

  const workerCount = Math.max(1, Math.min(cfg.concurrency, cfg.targetCount, candidates.length));
  const pendingStops: Promise<void>[] = [];
  const activeRemainingByInst = new Map<string, number>();

  type PrewarmEntry = {
    cand: BatchCandidate;
    promise: Promise<boolean>;
  };
  let prewarm: PrewarmEntry | null = null;

  const extraSlotsNeeded = () => {
    let potentialOnActive = 0;
    for (const rem of activeRemainingByInst.values()) potentialOnActive += rem;
    return cfg.targetCount - succeeded - inFlight - potentialOnActive;
  };

  const maybeSchedulePrewarm = () => {
    if (workerCount < 2 || cfg.instanceMode === "running_only" || prewarm) return;
    if (extraSlotsNeeded() <= 0 || queue.length === 0) return;
    const nextIdx = queue.findIndex(c => c.remainingSlots > 0 && !c.running);
    if (nextIdx < 0) return;
    const [cand] = queue.splice(nextIdx, 1);
    const instName = String(cand.instance.name || cand.instance.id);
    log?.info(`预开机调度：任务执行中，提前并行启动下一台实例“${instName}”…`);
    const promise = startInstance(cand.instance)
      .then(() => {
        startedInstances += 1;
        return true;
      })
      .catch((err: any) => {
        log?.warn(`预启动实例“${instName}”失败：${err?.message || err}`);
        return false;
      });
    prewarm = { cand, promise };
  };

  const claimCandidate = async (): Promise<{ cand: BatchCandidate; prewarmedPromise: Promise<boolean> | null } | null> => {
    if (succeeded + inFlight >= cfg.targetCount) return null;
    if (prewarm) {
      const taken = prewarm;
      prewarm = null;
      inFlight += 1;
      return { cand: taken.cand, prewarmedPromise: taken.promise };
    }
    const cand = tryClaimNextCandidate();
    if (!cand) return null;
    return { cand, prewarmedPromise: null };
  };

  const releaseStopAsync = (inst: any, instName: string) => {
    log?.info(`实例“${instName}”任务已结束，后台异步停机释放并立即切换下一台实例…`);
    const p = stopInstance(inst)
      .then(() => {
        stoppedInstances += 1;
        for (const row of rows) {
          if (row.instance_id === inst.id && row.started_instance) {
            row.stopped_instance = true;
          }
        }
      })
      .catch((stopErr: any) => {
        log?.warn(`停止实例“${instName}”失败：${stopErr?.message || stopErr}`);
      });
    pendingStops.push(p);
  };

  const workers = Array.from({ length: workerCount }, async () => {
    for (;;) {
      const claimed = await claimCandidate();
      if (!claimed) break;
      const { cand, prewarmedPromise } = claimed;

      const inst = cand.instance;
      const instName = String(inst.name || inst.id);
      let startedByUs = false;
      let reserved = true;
      let usedOnInstance = 0;
      activeRemainingByInst.set(inst.id, Math.max(0, cand.remainingSlots - 1));
      maybeSchedulePrewarm();

      try {
        if (prewarmedPromise) {
          const booted = await prewarmedPromise;
          if (!booted) throw new Error(`预启动实例“${instName}”失败`);
          startedByUs = true;
        } else if (!cand.running) {
          log?.info(`实例“${instName}”当前未运行，自动启动…`);
          updateProgress();
          await startInstance(inst);
          startedByUs = true;
          startedInstances += 1;
        }

        while (reserved) {
          usedOnInstance += 1;
          activeRemainingByInst.set(inst.id, Math.max(0, cand.remainingSlots - usedOnInstance));
          nextSlotNumber += 1;
          const slotIndex = nextSlotNumber;
          updateProgress();
          maybeSchedulePrewarm();
          try {
            const value = await runSlot(inst, {
              slotIndex,
              instanceSlot: usedOnInstance,
              batchTotal: cfg.targetCount,
              startedByUs,
            });
            succeeded += 1;
            inFlight -= 1;
            reserved = false;
            rows.push({
              slot: slotIndex,
              instance_id: inst.id,
              instance: instName,
              ok: true,
              started_instance: startedByUs,
              value,
            });
          } catch (err: any) {
            failed += 1;
            inFlight -= 1;
            reserved = false;
            const msg = String(err?.message || err);
            log?.warn(`${instName} 第 ${slotIndex} 个任务失败：${msg}`);
            rows.push({
              slot: slotIndex,
              instance_id: inst.id,
              instance: instName,
              ok: false,
              started_instance: startedByUs,
              error: msg,
            });
            break;
          }
          if (tryReserveMoreOnSame(usedOnInstance, cand)) {
            reserved = true;
            activeRemainingByInst.set(inst.id, Math.max(0, cand.remainingSlots - usedOnInstance - 1));
          }
        }
      } catch (startErr: any) {
        if (reserved) {
          failed += 1;
          inFlight -= 1;
        }
        nextSlotNumber += 1;
        const msg = String(startErr?.message || startErr);
        log?.warn(`启动实例“${instName}”失败：${msg}`);
        rows.push({
          slot: nextSlotNumber,
          instance_id: inst.id,
          instance: instName,
          ok: false,
          started_instance: false,
          error: msg,
        });
      } finally {
        activeRemainingByInst.delete(inst.id);
        if (startedByUs && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
          releaseStopAsync(inst, instName);
        }
        updateProgress();
      }
    }
  });

  await Promise.all(workers);
  if (prewarm) {
    const unused = prewarm as PrewarmEntry;
    prewarm = null;
    const booted = await unused.promise;
    if (booted && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
      await stopInstance(unused.cand.instance)
        .then(() => { stoppedInstances += 1; })
        .catch(() => {});
    }
  }
  await Promise.all(pendingStops);

  return {
    flow_mode: cfg.flowMode,
    instance_mode: cfg.instanceMode,
    target: cfg.targetCount,
    concurrency: cfg.concurrency,
    max_per_instance: cfg.maxPerInstance,
    stop_when_done: cfg.stopWhenDone,
    succeeded,
    failed,
    started_instances: startedInstances,
    stopped_instances: stoppedInstances,
    candidates: candidates.length,
    rows: rows.sort((a, b) => a.slot - b.slot),
  };
}
