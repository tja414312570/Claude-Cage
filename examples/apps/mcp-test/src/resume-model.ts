import { isInstanceRunning } from "./batch.ts";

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
  instanceMode: "auto_rolling" | "running_only" | "selected";
  selectedInstanceIds: string[];
  stopWhenDone: boolean;
  includeMarkedInvalid: boolean;
}

export function classifyAccount(acc: any): AccountStage {
  if (!acc) return "unverified_proton";
  if (acc.banned === true) return "banned";
  const hasKey = Boolean(acc.claude_session_key);
  const hasRecVerified = Boolean(acc.recovery_email && (acc.recovery_email_verified !== false || hasKey || acc.claude));
  const protonDone = Boolean(acc.proton_verified || acc.nickname || hasRecVerified || acc.claude || hasKey);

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

export interface RunResumePoolOptions {
  targets: { account: any; stage: AccountStage }[];
  instances: any[];
  cfg: Pick<ResumeConfig, "concurrency" | "instanceMode" | "selectedInstanceIds" | "stopWhenDone">;
  exitIPByProxy?: Map<string, string>;
  startInstance: (inst: any) => Promise<void>;
  stopInstance: (inst: any) => Promise<void>;
  cleanInstance: (inst: any) => Promise<any>;
  runAccount: (target: { account: any; stage: AccountStage }, inst: any, workerIdx: number) => Promise<any>;
  onProgress?: (msg: string) => void;
  log?: { info: (m: string) => void; warn: (m: string) => void };
}

export async function runResumePool(opts: RunResumePoolOptions) {
  const { targets, instances, cfg, exitIPByProxy, startInstance, stopInstance, cleanInstance, runAccount, onProgress, log } = opts;
  const selectedSet = new Set(cfg.selectedInstanceIds || []);

  const pool = (instances || []).filter(inst => {
    if (!inst?.id) return false;
    if (cfg.instanceMode === "running_only") return isInstanceRunning(inst);
    if (cfg.instanceMode === "selected") return selectedSet.has(inst.id);
    return isInstanceRunning(inst) || Boolean(inst.proxy || inst.proxy_name);
  });

  const queue = [...targets];
  const busyInstances = new Set<string>();
  const pausedInstances = new Set<string>();
  const rows: any[] = [];
  let completed = 0;
  let paused = 0;
  let skipped = 0;

  const pickBestFreeInstance = (acc: any) => {
    const free = pool.filter(i => !busyInstances.has(i.id) && !pausedInstances.has(i.id));
    if (!free.length) return null;
    const score = (inst: any) => {
      let s = 0;
      const instIP = (inst.proxy && exitIPByProxy?.get(inst.proxy)) || "";
      if (acc.exit_ip && instIP && acc.exit_ip === instIP) s += 100;
      if (acc.instance_id && inst.id === acc.instance_id) s += 50;
      if (isInstanceRunning(inst)) s += 20;
      if (inst.proxy || inst.proxy_name) s += 5;
      return s;
    };
    return [...free].sort((a, b) => score(b) - score(a))[0];
  };

  const progress = () => {
    onProgress?.(`继续补全进度：已完成 ${completed}/${targets.length}，故障暂停 ${paused}，跳过 ${skipped}`);
  };

  if (pool.length === 0 && targets.length > 0) {
    throw new Error("没有可用于继续补全的实例（请检查实例运行状态或筛选设置）");
  }

  const workerCount = Math.max(1, Math.min(3, Math.max(1, cfg.concurrency || 1), pool.length, targets.length || 1));
  const pendingStops: Promise<void>[] = [];
  type PrewarmInst = { inst: any; promise: Promise<boolean> };
  let prewarm: PrewarmInst | null = null;

  const maybePrewarmNext = () => {
    if (workerCount < 2 || cfg.instanceMode === "running_only" || prewarm || queue.length === 0) return;
    const nextTarget = queue[0];
    const free = pool.filter(i => !busyInstances.has(i.id) && !pausedInstances.has(i.id) && !isInstanceRunning(i));
    if (!free.length) return;
    const cand = pickBestFreeInstance(nextTarget.account);
    if (!cand || isInstanceRunning(cand)) return;
    busyInstances.add(cand.id);
    log?.info?.(`[预开机调度] 任务执行中，提前并行启动下一台实例“${cand.name}”…`);
    const promise = startInstance(cand)
      .then(() => true)
      .catch((err: any) => {
        log?.warn?.(`预启动实例“${cand.name}”失败：${err?.message || err}`);
        return false;
      });
    prewarm = { inst: cand, promise };
  };

  const workers = Array.from({ length: workerCount }, async (_, workerIdx) => {
    for (;;) {
      const target = queue.shift();
      if (!target) break;

      let inst: any = null;
      let prewarmedPromise: Promise<boolean> | null = null;
      if (prewarm) {
        inst = prewarm.inst;
        prewarmedPromise = prewarm.promise;
        prewarm = null;
      } else {
        inst = pickBestFreeInstance(target.account);
        if (!inst) {
          queue.unshift(target);
          break;
        }
        busyInstances.add(inst.id);
      }

      const wasRunning = isInstanceRunning(inst);
      let startedByUs = false;
      progress();
      maybePrewarmNext();

      try {
        if (prewarmedPromise) {
          const booted = await prewarmedPromise;
          if (!booted) throw new Error(`预启动实例“${inst.name}”失败`);
          startedByUs = true;
        } else if (!wasRunning) {
          log?.info?.(`[继续 #${workerIdx + 1}] 为账号 ${target.account.username} 启动实例“${inst.name}”…`);
          await startInstance(inst);
          startedByUs = true;
        }
        await cleanInstance(inst);
        const res = await runAccount(target, inst, workerIdx);
        if (res?.skipped) skipped += 1;
        else completed += 1;
        rows.push({
          username: target.account.username,
          stage: target.stage,
          instance: inst.name,
          instance_id: inst.id,
          ok: true,
          skipped: Boolean(res?.skipped),
          result: res,
        });
      } catch (err: any) {
        paused += 1;
        pausedInstances.add(inst.id);
        const msg = String(err?.message || err);
        const category = err?.category || "error";
        log?.warn?.(`[继续 #${workerIdx + 1}] 实例“${inst.name}”处理 ${target.account.username} 遇到故障，已暂停该实例后续任务：${msg}`);
        rows.push({
          username: target.account.username,
          stage: target.stage,
          instance: inst.name,
          instance_id: inst.id,
          ok: false,
          paused: true,
          category,
          error: msg,
        });
      } finally {
        await cleanInstance(inst).catch(() => null);
        if (startedByUs && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
          log?.info?.(`[继续 #${workerIdx + 1}] 后台异步释放并停机实例“${inst.name}”…`);
          const stopPromise = stopInstance(inst)
            .catch(() => null)
            .then(() => {
              busyInstances.delete(inst.id);
              progress();
            });
          pendingStops.push(stopPromise);
        } else {
          busyInstances.delete(inst.id);
          progress();
        }
      }
    }
  });

  await Promise.all(workers);
  if (prewarm) {
    const unused = prewarm as PrewarmInst;
    prewarm = null;
    const booted = await unused.promise;
    if (booted && cfg.stopWhenDone && cfg.instanceMode !== "running_only") {
      await stopInstance(unused.inst).catch(() => null);
    }
    busyInstances.delete(unused.inst.id);
  }
  await Promise.all(pendingStops);

  return {
    total: targets.length,
    completed,
    paused,
    skipped,
    paused_instances: [...pausedInstances],
    rows,
  };
}
