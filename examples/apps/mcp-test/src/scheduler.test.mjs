import test from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_SCHEDULER_POLICY,
  classifyFault,
  isRecoverableFault,
  normalizeSchedulerPolicy,
  pruneIPUsageHistory,
  selectInstanceForAccount,
  startInstanceWithMemoryRetry,
  summarizeIPUsage,
} from "./scheduler.ts";
import { runResumePool } from "./resume-model.ts";

test("normalizeSchedulerPolicy defaults to 3 completions per 24h", () => {
  assert.equal(DEFAULT_SCHEDULER_POLICY.ipQuotaWindowHours, 24);
  assert.equal(DEFAULT_SCHEDULER_POLICY.ipQuotaMaxCount, 3);
  const p = normalizeSchedulerPolicy({});
  assert.equal(p.ipQuotaWindowHours, 24);
  assert.equal(p.ipQuotaMaxCount, 3);
  assert.equal(p.badIPPolicy, "transfer");
  assert.equal(p.autoSwitchBadIP, true);
  assert.equal(p.autoRetryRounds, 1);

  const pSkip = normalizeSchedulerPolicy({ bad_ip_policy: "skip" });
  assert.equal(pSkip.badIPPolicy, "skip");
  assert.equal(pSkip.autoSwitchBadIP, false);
});

test("classifyFault categorizes host RAM, bad network/IP, invalid account, and human interruptions", () => {
  assert.equal(classifyFault(new Error("instance_start：主机可为新实例分配约 1 GiB，实例需要 2 GiB")), "transient_host");
  assert.equal(classifyFault(new Error("等待 Claude 登录邮件超时")), "network_bad_ip");
  assert.equal(classifyFault(new Error("Proton 网页一直 Loading Proton Account")), "network_bad_ip");
  assert.equal(classifyFault(new Error("账号 x@proton.me 在 Proton 上已不存在或密码无效")), "account_invalid");
  assert.equal(classifyFault(new Error("Proton 人机验证超时")), "human_interrupted");
  assert.equal(isRecoverableFault("transient_host"), true);
  assert.equal(isRecoverableFault("network_bad_ip"), true);
  assert.equal(isRecoverableFault("account_invalid"), false);
});

test("pruneIPUsageHistory & summarizeIPUsage respect 24h rolling window and seed account completions", () => {
  const now = Date.parse("2026-12-08T15:00:00Z");
  const records = [
    { ip: "1.1.1.1", username: "u1", action: "resume", ok: true, at: new Date(now - 2 * 3600_000).toISOString() },
    { ip: "1.1.1.1", username: "u2", action: "resume", ok: true, at: new Date(now - 1 * 3600_000).toISOString() },
    { ip: "1.1.1.1", username: "old", action: "resume", ok: true, at: new Date(now - 30 * 3600_000).toISOString() },
    { ip: "1.1.1.1", username: "veryold", action: "resume", ok: true, at: new Date(now - 10 * 24 * 3600_000).toISOString() },
  ];
  const pruned = pruneIPUsageHistory(records, 7, now);
  assert.equal(pruned.length, 3);

  const accounts = [
    // Already counted in records as u1@1.1.1.1 -> must not double count.
    { username: "u1", claude_session_key: "sk-1", claude_exit_ip: "1.1.1.1", last_ip_used_at: new Date(now - 2 * 3600_000).toISOString() },
    // Not in records -> seeded cleanly.
    { username: "u3", claude_session_key: "sk-2", exit_ip: "2.2.2.2", claude_session_key_saved_at: new Date(now - 3 * 3600_000).toISOString(), checked_at: new Date(now - 3 * 3600_000).toISOString() },
  ];
  const sum = summarizeIPUsage(pruned, 24, now, accounts);
  assert.equal(sum.get("1.1.1.1")?.okCount, 2);
  assert.equal(sum.get("2.2.2.2")?.okCount, 1);
});

test("selectInstanceForAccount enforces 3/24h quota, LRU spread, and Claude IP affinity", () => {
  const now = Date.parse("2026-12-08T15:00:00Z");
  const instances = [
    { id: "i1", name: "jp-01", proxy: "p1", state: { vm: false, service: false } },
    { id: "i2", name: "jp-02", proxy: "p2", state: { vm: false, service: false } },
    { id: "i3", name: "jp-03", proxy: "p3", state: { vm: false, service: false } },
  ];
  const exitIPByProxy = new Map([["p1", "10.0.0.1"], ["p2", "10.0.0.2"], ["p3", "10.0.0.3"]]);
  const ipUsage = new Map([
    ["10.0.0.1", { okCount: 3, failCount: 0, lastUsedAt: now - 3600_000 }], // At 3/24h quota!
    ["10.0.0.2", { okCount: 1, failCount: 0, lastUsedAt: now - 1000_000 }],
    ["10.0.0.3", { okCount: 0, failCount: 0, lastUsedAt: 0 }],
  ]);

  // Fresh account skips quota-full 10.0.0.1 and picks 0-count 10.0.0.3.
  const fresh = selectInstanceForAccount({
    account: { username: "newuser" },
    pool: instances,
    busyIds: new Set(),
    pausedIds: new Set(),
    badIPs: new Set(),
    usedCountByInst: new Map(),
    usedCountByIP: new Map(),
    maxPerInst: 1,
    ipUsage,
    policy: DEFAULT_SCHEDULER_POLICY,
    exitIPByProxy,
    nowMs: now,
  });
  assert.equal(fresh.kind, "matched");
  assert.equal(fresh.inst.id, "i3");

  // Claude-logged account matches its original claude_exit_ip even if used elsewhere.
  const claudeAcc = selectInstanceForAccount({
    account: { username: "c1", claude_session_key: "sk-1", claude_exit_ip: "10.0.0.2", instance_id: "i2" },
    pool: instances,
    busyIds: new Set(),
    pausedIds: new Set(),
    badIPs: new Set(),
    usedCountByInst: new Map(),
    usedCountByIP: new Map(),
    maxPerInst: 1,
    ipUsage,
    policy: DEFAULT_SCHEDULER_POLICY,
    exitIPByProxy,
    nowMs: now,
  });
  assert.equal(claudeAcc.kind, "matched");
  assert.equal(claudeAcc.inst.id, "i2");

  // Claude-logged account detects IP drift when bound instance exit IP changed.
  const drifted = selectInstanceForAccount({
    account: { username: "c2", claude_session_key: "sk-2", claude_exit_ip: "10.0.0.99", instance_id: "i2" },
    pool: instances,
    busyIds: new Set(),
    pausedIds: new Set(),
    badIPs: new Set(),
    usedCountByInst: new Map(),
    usedCountByIP: new Map(),
    maxPerInst: 1,
    ipUsage,
    policy: DEFAULT_SCHEDULER_POLICY,
    exitIPByProxy,
    nowMs: now,
  });
  assert.equal(drifted.kind, "affinity_drift");
  assert.equal(drifted.expectedIP, "10.0.0.99");
  assert.equal(drifted.actualIP, "10.0.0.2");
});

test("startInstanceWithMemoryRetry drains stops and retries transient RAM failures", async () => {
  let stopDrained = false;
  let attempts = 0;
  await startInstanceWithMemoryRetry({
    inst: { id: "i1", name: "jp-01" },
    waitPendingStops: async () => { stopDrained = true; },
    startInstance: async () => {
      assert.equal(stopDrained, true);
      attempts += 1;
      if (attempts < 2) throw new Error("主机可为新实例分配约 1 GiB，实例需要 2 GiB");
    },
    sleep: async () => {},
    backoffMs: [1, 1],
  });
  assert.equal(attempts, 2);
});

test("runResumePool auto-fails over network_bad_ip to healthy IP and asks on Claude affinity drift", async () => {
  const instances = [
    { id: "i1", name: "jp-01", proxy: "p1", state: { vm: false, service: false } },
    { id: "i2", name: "jp-02", proxy: "p2", state: { vm: false, service: false } },
    { id: "i3", name: "jp-03", proxy: "p3", state: { vm: false, service: false } },
  ];
  const exitIPByProxy = new Map([["p1", "1.1.1.1"], ["p2", "2.2.2.2"], ["p3", "3.3.3.3"]]);
  const calls = [];
  const affinityPrompts = [];
  const ipRecords = [];

  const summary = await runResumePool({
    targets: [
      { account: { username: "fresh1" }, stage: "unverified_proton" },
      { account: { username: "claude1", claude_session_key: "sk-1", claude_exit_ip: "9.9.9.9", instance_id: "i2" }, stage: "needs_check" },
    ],
    instances,
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      selectedInstanceIds: [],
      stopWhenDone: true,
      autoSwitchBadIP: true,
      maxIPFailovers: 2,
      autoRetryRounds: 1,
    },
    exitIPByProxy,
    sleep: async () => {},
    onRecordIPUsage: async rec => { ipRecords.push(rec); },
    onAffinityDecision: async info => {
      affinityPrompts.push(info.kind);
      return { action: "switch_inst", inst: info.alternatives[0].inst };
    },
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async (target, inst) => {
      calls.push(`${target.account.username}@${inst.id}`);
      if (target.account.username === "fresh1" && inst.id === "i1") {
        throw new Error("等待 Claude 登录邮件超时");
      }
      return { username: target.account.username, final_stage: "complete" };
    },
  });

  assert.equal(summary.completed, 2);
  assert.equal(summary.paused, 0);
  assert.ok(summary.bad_ips.includes("1.1.1.1"));
  assert.deepEqual(affinityPrompts, ["affinity_drift"]);
  assert.equal(calls.filter(c => c.startsWith("fresh1@")).length, 2);
  assert.equal(ipRecords.some(r => r.ip === "1.1.1.1" && r.ok === false), true);
  assert.equal(ipRecords.some(r => r.username === "fresh1" && r.ok === true), true);
});

test("runResumePool badIPPolicy=skip cools bad IP and does not fail over or transfer at batch end", async () => {
  const instances = [
    { id: "i1", name: "jp-01", proxy: "p1", state: { vm: false, service: false } },
    { id: "i2", name: "jp-02", proxy: "p2", state: { vm: false, service: false } },
  ];
  const exitIPByProxy = new Map([["p1", "1.1.1.1"], ["p2", "2.2.2.2"]]);
  const calls = [];

  const summary = await runResumePool({
    targets: [
      { account: { username: "fresh1" }, stage: "unverified_proton" },
      { account: { username: "fresh2" }, stage: "unverified_proton" },
    ],
    instances,
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      selectedInstanceIds: [],
      stopWhenDone: true,
      badIPPolicy: "skip",
      autoRetryRounds: 1,
    },
    exitIPByProxy,
    sleep: async () => {},
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async (target, inst) => {
      calls.push(`${target.account.username}@${inst.id}`);
      if (inst.id === "i1") {
        throw new Error("等待 Claude 登录邮件超时");
      }
      return { username: target.account.username, final_stage: "complete" };
    },
  });

  assert.equal(summary.completed, 1);
  assert.equal(summary.paused, 1);
  assert.deepEqual(summary.bad_ips, ["1.1.1.1"]);
  assert.equal(calls.filter(c => c.startsWith("fresh1@")).length, 1);
  assert.equal(summary.retry_rounds_run, 0);
});

test("runResumePool respects optional instanceGroup and instanceCountry pool filters", async () => {
  const ranOn = [];
  const summary = await runResumePool({
    targets: [{ account: { username: "u1" }, stage: "needs_claude" }],
    instances: [
      { id: "android-1", name: "android-1", proxy: "p1", group: "安卓虚拟机", exit_country: "JP", state: { vm: false, service: false } },
      { id: "browser-sg", name: "browser-sg", proxy: "p2", group: "轻量浏览器", exit_country: "SG", state: { vm: false, service: false } },
      { id: "browser-jp", name: "browser-jp", proxy: "p3", group: "轻量浏览器", exit_country: "JP", state: { vm: false, service: false } },
    ],
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      selectedInstanceIds: [],
      stopWhenDone: true,
      instanceGroup: "轻量浏览器",
      instanceCountry: "JP",
    },
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async (_target, inst) => {
      ranOn.push(inst.id);
      return { username: "u1", final_stage: "complete" };
    },
  });
  assert.equal(summary.completed, 1);
  assert.deepEqual(ranOn, ["browser-jp"]);
});

test("selectInstanceForAccount & runResumePool auto-switch to same-country instance under ip_change_policy=same_country", async () => {
  const switched = [];
  let asked = false;
  const summary = await runResumePool({
    targets: [{ account: { username: "jpuser", claude_session_key: "sk-1", exit_ip: "1.1.1.1", exit_country: "Japan", exit_location: "Japan Tokyo Tokyo" }, stage: "needs_check" }],
    instances: [
      { id: "us-1", name: "us-1", proxy: "p-us", exit_country: "US", state: { vm: false, service: false } },
      { id: "jp-2", name: "jp-2", proxy: "p-jp2", exit_country: "JP", state: { vm: false, service: false } },
    ],
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      selectedInstanceIds: [],
      stopWhenDone: true,
      ipChangePolicy: "same_country",
    },
    exitIPByProxy: new Map([["p-us", "2.2.2.2"], ["p-jp2", "3.3.3.3"]]),
    onAccountSwitched: async (acc, inst, info) => {
      switched.push({ user: acc.username, inst: inst.id, ...info });
    },
    onAffinityDecision: async () => {
      asked = true;
      return { action: "skip" };
    },
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async (_target, inst) => ({ username: "jpuser", inst: inst.id }),
  });
  assert.equal(asked, false);
  assert.equal(summary.completed, 1);
  assert.deepEqual(switched, [{ user: "jpuser", inst: "jp-2", fromIP: "1.1.1.1", toIP: "3.3.3.3", reason: "same_country" }]);
});
