import { isInstanceRunning } from "./batch.ts";

export type FaultKind =
  | "transient_host"
  | "network_bad_ip"
  | "account_invalid"
  | "human_interrupted"
  | "unknown";

export type BadIPPolicy = "transfer" | "skip";
export type IPChangePolicy = "same_country" | "strict_ip" | "any_healthy";

export interface IPUsageRecord {
  ip: string;
  instance_id?: string;
  instance?: string;
  proxy_id?: string;
  username?: string;
  action: string;
  ok: boolean;
  error_kind?: FaultKind;
  at: string;
}

export interface IPUsageSummary {
  okCount: number;
  failCount: number;
  lastUsedAt: number;
}

export interface SchedulerPolicy {
  ipQuotaWindowHours: number;
  ipQuotaMaxCount: number;
  badIPPolicy: BadIPPolicy;
  autoSwitchBadIP: boolean;
  maxIPFailovers: number;
  autoRetryRounds: number;
  ipChangePolicy: IPChangePolicy;
}

export const DEFAULT_SCHEDULER_POLICY: SchedulerPolicy = {
  ipQuotaWindowHours: 24,
  ipQuotaMaxCount: 3,
  badIPPolicy: "transfer",
  autoSwitchBadIP: true,
  maxIPFailovers: 2,
  autoRetryRounds: 1,
  ipChangePolicy: "strict_ip",
};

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

export function normalizeSchedulerPolicy(inputs: Record<string, any> = {}): SchedulerPolicy {
  const rawPolicy = String(inputs.bad_ip_policy || "").trim().toLowerCase();
  const badIPPolicy: BadIPPolicy = rawPolicy === "skip"
    ? "skip"
    : rawPolicy === "transfer"
      ? "transfer"
      : (toBool(inputs.auto_switch_bad_ip, DEFAULT_SCHEDULER_POLICY.autoSwitchBadIP) ? "transfer" : "skip");
  const rawChangePolicy = String(inputs.ip_change_policy || "").trim().toLowerCase();
  const ipChangePolicy: IPChangePolicy =
    rawChangePolicy === "same_country" || rawChangePolicy === "any_healthy" || rawChangePolicy === "strict_ip"
      ? (rawChangePolicy as IPChangePolicy)
      : DEFAULT_SCHEDULER_POLICY.ipChangePolicy;
  return {
    ipQuotaWindowHours: clampInt(inputs.ip_quota_window_hours, DEFAULT_SCHEDULER_POLICY.ipQuotaWindowHours, 1, 168),
    ipQuotaMaxCount: clampInt(inputs.ip_quota_max_count, DEFAULT_SCHEDULER_POLICY.ipQuotaMaxCount, 0, 20),
    badIPPolicy,
    autoSwitchBadIP: badIPPolicy === "transfer",
    maxIPFailovers: clampInt(inputs.max_ip_failovers, DEFAULT_SCHEDULER_POLICY.maxIPFailovers, 0, 5),
    autoRetryRounds: clampInt(inputs.auto_retry_rounds, DEFAULT_SCHEDULER_POLICY.autoRetryRounds, 0, 3),
    ipChangePolicy,
  };
}

/**
 * Classifies runtime errors so the scheduler can distinguish transient host
 * memory/boot issues, unhealthy proxy/IP failures, invalid accounts, and
 * user-interrupted human checks.
 */
export function classifyFault(err: any): FaultKind {
  const msg = String(err?.message || err || "");
  const cat = String(err?.category || "");
  if (
    /主机可为新实例分配|可用物理内存|系统提交余量|not enough memory|out of memory|instance_start.*(?:超时|context deadline exceeded)|预启动实例.*失败/i.test(msg)
  ) {
    return "transient_host";
  }
  if (
    /人机验证超时|已取消.*人机验证|等待回答超时|用户选择暂停/i.test(msg)
    || cat === "human_timeout"
  ) {
    return "human_interrupted";
  }
  if (
    /已不存在或密码无效|账号不存在|反滥用系统停用|アカウントが停止|suspended|disabled|Incorrect credentials|Invalid credentials/i.test(msg)
    || cat === "account_not_exist"
    || cat === "banned"
  ) {
    return "account_invalid";
  }
  if (
    /Loading Proton Account|外网|代理|proxy|ERR_TIMED_OUT|ERR_CONNECTION|ERR_PROXY|ERR_NAME_NOT_RESOLVED|net::|等待 Claude 登录邮件超时|等待密保验证邮件超时|未能到达|超时|timeout|fetch failed|ECONNRESET|ETIMEDOUT|ECONNREFUSED|socket hang up/i.test(msg)
  ) {
    return "network_bad_ip";
  }
  return "unknown";
}

export function isRecoverableFault(kind: FaultKind): boolean {
  return kind === "transient_host" || kind === "network_bad_ip";
}

export function pruneIPUsageHistory(
  records: IPUsageRecord[] = [],
  retentionDays = 7,
  nowMs = Date.now(),
): IPUsageRecord[] {
  const cutoff = nowMs - Math.max(1, retentionDays) * 24 * 3600 * 1000;
  return (Array.isArray(records) ? records : []).filter(r => {
    if (!r?.ip) return false;
    const t = Date.parse(String(r.at || ""));
    return Number.isFinite(t) && t >= cutoff;
  });
}

/**
 * Summarizes per-IP success/failure counts and last-used timestamps within the
 * configured rolling window (hours). Optionally seeds from existing accounts
 * whose timestamps fall in the window and are not already in `records`.
 */
export function summarizeIPUsage(
  records: IPUsageRecord[] = [],
  windowHours = DEFAULT_SCHEDULER_POLICY.ipQuotaWindowHours,
  nowMs = Date.now(),
  accounts: any[] = [],
): Map<string, IPUsageSummary> {
  const cutoff = nowMs - Math.max(1, windowHours) * 3600 * 1000;
  const out = new Map<string, IPUsageSummary>();
  const seenAccountKeys = new Set<string>();

  const bump = (ip: string, ok: boolean, ts: number) => {
    const clean = String(ip || "").trim();
    if (!clean || !Number.isFinite(ts) || ts < cutoff) return;
    const cur = out.get(clean) || { okCount: 0, failCount: 0, lastUsedAt: 0 };
    if (ok) cur.okCount += 1;
    else cur.failCount += 1;
    if (ts > cur.lastUsedAt) cur.lastUsedAt = ts;
    out.set(clean, cur);
  };

  for (const r of Array.isArray(records) ? records : []) {
    if (!r?.ip) continue;
    const ts = Date.parse(String(r.at || ""));
    if (!Number.isFinite(ts) || ts < cutoff) continue;
    bump(r.ip, Boolean(r.ok), ts);
    if (r.username && r.ok) {
      seenAccountKeys.add(`${String(r.username).toLowerCase()}@${String(r.ip).trim()}`);
    }
  }

  for (const acc of Array.isArray(accounts) ? accounts : []) {
    const ip = String(acc?.claude_exit_ip || acc?.exit_ip || "").trim();
    if (!ip || !acc?.claude_session_key) continue;
    const uname = String(acc?.username || "").toLowerCase();
    if (uname && seenAccountKeys.has(`${uname}@${ip}`)) continue;
    const ts = Date.parse(String(acc?.last_ip_used_at || acc?.checked_at || acc?.recovery_email_checked_at || acc?.created || ""));
    if (Number.isFinite(ts) && ts >= cutoff) {
      bump(ip, true, ts);
    }
  }

  return out;
}

export function hasLoggedIntoClaude(acc: any): boolean {
  if (!acc) return false;
  return Boolean(acc.claude_registered || acc.claude_session_key || acc.claude_exit_ip || acc.claude);
}

export function resolveInstanceExitIP(inst: any, exitIPByProxy?: Map<string, string>): string {
  if (!inst) return "";
  const fromProxy = inst.proxy && exitIPByProxy?.get(inst.proxy);
  return String(fromProxy || inst.exit_ip || "").trim();
}

const COUNTRY_ALIASES: Record<string, string> = {
  japan: "JP",
  "日本": "JP",
  singapore: "SG",
  "新加坡": "SG",
  "united states": "US",
  "united states of america": "US",
  usa: "US",
  "美国": "US",
  taiwan: "TW",
  "台湾": "TW",
  "hong kong": "HK",
  "香港": "HK",
  "united kingdom": "GB",
  uk: "GB",
  britain: "GB",
  "英国": "GB",
  "south korea": "KR",
  korea: "KR",
  "韩国": "KR",
  germany: "DE",
  "德国": "DE",
  france: "FR",
  "法国": "FR",
  canada: "CA",
  "加拿大": "CA",
  australia: "AU",
  "澳大利亚": "AU",
  netherlands: "NL",
  "荷兰": "NL",
};

export function normalizeCountryCode(raw: any): string {
  const s = String(raw || "").trim();
  if (!s) return "";
  if (/^[A-Za-z]{2}$/.test(s)) return s.toUpperCase();
  const lower = s.toLowerCase();
  if (COUNTRY_ALIASES[lower]) return COUNTRY_ALIASES[lower];
  for (const [k, code] of Object.entries(COUNTRY_ALIASES)) {
    if (lower.startsWith(k + " ") || lower.includes(k)) return code;
  }
  return s.toUpperCase();
}

export function countryOfInstance(inst: any): string {
  return normalizeCountryCode(inst?.exit_country) || normalizeCountryCode(inst?.exit_country_name);
}

export function countryOfAccount(acc: any): string {
  return normalizeCountryCode(acc?.exit_country) || normalizeCountryCode(acc?.exit_location);
}

export type InstanceSelectionResult =
  | { kind: "matched"; inst: any; ip: string; affinityUsed?: boolean; switchedFromIP?: string; switchedReason?: IPChangePolicy }
  | { kind: "affinity_drift"; inst: any; expectedIP: string; actualIP: string; alternatives: { inst: any; ip: string; recentOk: number }[] }
  | { kind: "affinity_unavailable"; expectedIP: string; reason: string; alternatives: { inst: any; ip: string; recentOk: number }[] }
  | { kind: "none"; reason: string };

export interface SelectInstanceOptions {
  account: any;
  pool: any[];
  busyIds: Set<string>;
  pausedIds: Set<string>;
  badIPs: Set<string>;
  usedCountByInst: Map<string, number>;
  usedCountByIP: Map<string, number>;
  existingCompletedByInst?: Map<string, number>;
  maxPerInst: number;
  ipUsage: Map<string, IPUsageSummary>;
  policy: SchedulerPolicy;
  exitIPByProxy?: Map<string, string>;
  nowMs?: number;
  enforceClaudeAffinity?: boolean;
}

export function selectInstanceForAccount(opts: SelectInstanceOptions): InstanceSelectionResult {
  const {
    account,
    pool,
    busyIds,
    pausedIds,
    badIPs,
    usedCountByInst,
    usedCountByIP,
    existingCompletedByInst,
    maxPerInst,
    ipUsage,
    policy,
    exitIPByProxy,
    nowMs = Date.now(),
    enforceClaudeAffinity = true,
  } = opts;

  const recentOkForIP = (ip: string) => {
    if (!ip) return 0;
    return (ipUsage.get(ip)?.okCount || 0) + (usedCountByIP.get(ip) || 0);
  };

  const freeAll = pool.filter(i => !busyIds.has(i.id) && !pausedIds.has(i.id) && (usedCountByInst.get(i.id) || 0) < maxPerInst);
  if (!freeAll.length) {
    return { kind: "none", reason: "当前没有空闲且未达单实例上限的候选实例" };
  }

  const healthyAndUnderQuota = freeAll.filter(i => {
    const ip = resolveInstanceExitIP(i, exitIPByProxy);
    if (ip && badIPs.has(ip)) return false;
    if (policy.ipQuotaMaxCount > 0 && ip && recentOkForIP(ip) >= policy.ipQuotaMaxCount) return false;
    return true;
  });

  const accPreferredIP = String(account?.exit_ip || "").trim();
  const scoreFresh = (inst: any) => {
    const ip = resolveInstanceExitIP(inst, exitIPByProxy);
    const ipRecent = recentOkForIP(ip);
    const instUsed = usedCountByInst.get(inst.id) || 0;
    const doneBefore = existingCompletedByInst?.get(inst.id) || 0;
    const lastUsedAt = ip ? (ipUsage.get(ip)?.lastUsedAt || 0) : 0;
    const ageHours = lastUsedAt > 0 ? Math.min(policy.ipQuotaWindowHours, Math.max(0, (nowMs - lastUsedAt) / 3600_000)) : policy.ipQuotaWindowHours + 1;

    let s = 0;
    s -= ipRecent * 2000;
    s -= instUsed * 1000;
    s -= doneBefore * 300;
    if (accPreferredIP && ip && accPreferredIP === ip) s += 100;
    if (account?.instance_id && inst.id === account.instance_id) s += 50;
    s += ageHours * 10;
    if (isInstanceRunning(inst)) s += 15;
    if (inst.proxy || inst.proxy_name) s += 5;
    return s;
  };

  const rankedAlternatives = [...healthyAndUnderQuota]
    .sort((a, b) => scoreFresh(b) - scoreFresh(a))
    .map(inst => {
      const ip = resolveInstanceExitIP(inst, exitIPByProxy);
      return { inst, ip, recentOk: recentOkForIP(ip) };
    });

  // Track B: Already logged into Claude -> enforce IP affinity and apply ipChangePolicy on drift/fault.
  const expectedIP = String(account?.claude_exit_ip || (hasLoggedIntoClaude(account) ? account?.exit_ip : "") || "").trim();
  if (enforceClaudeAffinity && hasLoggedIntoClaude(account) && expectedIP) {
    const accCountry = countryOfAccount(account);
    const sameCountryAlts = accCountry
      ? rankedAlternatives.filter(a => countryOfInstance(a.inst) === accCountry)
      : [];

    const tryAutoSwitch = (): InstanceSelectionResult | null => {
      if (policy.ipChangePolicy === "same_country") {
        if (sameCountryAlts.length > 0) {
          const picked = sameCountryAlts[0];
          return { kind: "matched", inst: picked.inst, ip: picked.ip, affinityUsed: false, switchedFromIP: expectedIP, switchedReason: "same_country" };
        }
        return null;
      }
      if (policy.ipChangePolicy === "any_healthy") {
        const picked = sameCountryAlts[0] || rankedAlternatives[0];
        if (picked) {
          return { kind: "matched", inst: picked.inst, ip: picked.ip, affinityUsed: false, switchedFromIP: expectedIP, switchedReason: "any_healthy" };
        }
      }
      return null;
    };

    if (badIPs.has(expectedIP)) {
      const switched = tryAutoSwitch();
      if (switched) return switched;
      return {
        kind: "affinity_unavailable",
        expectedIP,
        reason: `原登录 IP（${expectedIP}）在本轮出现网络异常`,
        alternatives: rankedAlternatives,
      };
    }
    const exactMatch = freeAll.find(i => resolveInstanceExitIP(i, exitIPByProxy) === expectedIP);
    if (exactMatch) {
      return { kind: "matched", inst: exactMatch, ip: expectedIP, affinityUsed: true };
    }
    const boundInst = account?.instance_id ? freeAll.find(i => i.id === account.instance_id) : null;
    if (boundInst) {
      const actualIP = resolveInstanceExitIP(boundInst, exitIPByProxy);
      if (actualIP && actualIP !== expectedIP) {
        const switched = tryAutoSwitch();
        if (switched) return switched;
        return {
          kind: "affinity_drift",
          inst: boundInst,
          expectedIP,
          actualIP,
          alternatives: rankedAlternatives,
        };
      }
      return { kind: "matched", inst: boundInst, ip: actualIP || expectedIP, affinityUsed: true };
    }
    const switched = tryAutoSwitch();
    if (switched) return switched;
    return {
      kind: "affinity_unavailable",
      expectedIP,
      reason: policy.ipChangePolicy === "same_country" && accCountry
        ? `未找到原 IP（${expectedIP}）或同国家（${accCountry}）的可用实例`
        : `未找到出口 IP 为 ${expectedIP} 的可用实例`,
      alternatives: rankedAlternatives,
    };
  }

  // Track A: New / not yet logged into Claude -> spread across healthy IPs under quota.
  if (!rankedAlternatives.length) {
    const quotaBlocked = freeAll.filter(i => {
      const ip = resolveInstanceExitIP(i, exitIPByProxy);
      return ip && policy.ipQuotaMaxCount > 0 && recentOkForIP(ip) >= policy.ipQuotaMaxCount;
    }).length;
    const badCount = freeAll.filter(i => {
      const ip = resolveInstanceExitIP(i, exitIPByProxy);
      return ip && badIPs.has(ip);
    }).length;
    return {
      kind: "none",
      reason: quotaBlocked > 0
        ? `候选实例的 IP 在最近 ${policy.ipQuotaWindowHours} 小时内均已达到上限（${policy.ipQuotaMaxCount} 次）`
        : badCount > 0
          ? "候选实例的 IP 在本轮均因网络异常进入冷却"
          : "没有满足 IP 调度策略的可用实例",
    };
  }

  const best = rankedAlternatives[0];
  return { kind: "matched", inst: best.inst, ip: best.ip, affinityUsed: false };
}

export interface StartWithRetryOptions {
  inst: any;
  startInstance: (inst: any) => Promise<void>;
  waitPendingStops?: () => Promise<void>;
  sleep: (ms: number) => Promise<void>;
  log?: { info?: (m: string) => void; warn?: (m: string) => void };
  maxAttempts?: number;
  backoffMs?: number[];
}

/**
 * Starts a VM instance, draining pending async stops first and retrying with
 * backoff when the host temporarily lacks free physical RAM.
 */
export async function startInstanceWithMemoryRetry(opts: StartWithRetryOptions): Promise<void> {
  const {
    inst,
    startInstance,
    waitPendingStops,
    sleep,
    log,
    maxAttempts = 3,
    backoffMs = [5000, 10000, 15000],
  } = opts;

  let lastErr: any = null;
  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    if (waitPendingStops) {
      await waitPendingStops().catch(() => null);
    }
    try {
      await startInstance(inst);
      return;
    } catch (err: any) {
      lastErr = err;
      if (classifyFault(err) !== "transient_host" || attempt >= maxAttempts) {
        throw err;
      }
      const wait = backoffMs[Math.min(attempt - 1, backoffMs.length - 1)] || 5000;
      log?.warn?.(`启动实例“${inst?.name || inst?.id}”遇到主机瞬时内存不足，等待 ${Math.round(wait / 1000)} 秒释放后重试（第 ${attempt}/${maxAttempts - 1} 次）…`);
      await sleep(wait);
    }
  }
  throw lastErr;
}
