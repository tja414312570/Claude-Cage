import assert from "node:assert/strict";
import test from "node:test";
import { classifyAccount, runResumePool, selectResumeTargets, summarizeIncomplete } from "./resume-model.ts";

test("classifyAccount & summarizeIncomplete handle every real account shape accurately", () => {
  const sample = [
    { username: "u_unver", password: "pw" },
    { username: "u_rec", password: "pw", nickname: "Leo" },
    { username: "u_claude", password: "pw", nickname: "Leo", recovery_email: "a@gmail.com", recovery_email_verified: true },
    { username: "u_imported_norec", password: "pw", claude_session_key: "sk-ant-1" },
    { username: "u_check", password: "pw", recovery_email: "a@gmail.com", recovery_email_verified: true, claude_session_key: "sk-ant-2" },
    { username: "u_done", password: "pw", recovery_email: "a@gmail.com", recovery_email_verified: true, claude_session_key: "sk-ant-3", checked_at: "2026-12-07T00:00:00Z", check_state: "正常", banned: false },
    { username: "u_ban", banned: true, claude_session_key: "sk-ant-4" },
  ];

  assert.equal(classifyAccount(sample[0]), "unverified_proton");
  assert.equal(classifyAccount(sample[1]), "needs_recovery");
  assert.equal(classifyAccount(sample[2]), "needs_claude");
  assert.equal(classifyAccount(sample[3]), "needs_recovery");
  assert.equal(classifyAccount(sample[4]), "needs_check");
  assert.equal(classifyAccount(sample[5]), "complete");
  assert.equal(classifyAccount(sample[6]), "banned");

  const summary = summarizeIncomplete(sample);
  assert.equal(summary.unverified_proton, 1);
  assert.equal(summary.needs_recovery, 2);
  assert.equal(summary.needs_claude, 1);
  assert.equal(summary.needs_check, 1);
  assert.equal(summary.complete, 1);
  assert.equal(summary.banned, 1);
});

test("selectResumeTargets filters stages, explicit usernames, and skips marked invalid by default", () => {
  const accounts = [
    { username: "skip_invalid", password: "pw", proton_status: "未注册" },
    { username: "keep_unver", password: "pw" },
    { username: "keep_claude", password: "pw", nickname: "Leo", recovery_email: "r@g.com", recovery_email_verified: true },
    { username: "done_one", recovery_email: "r@g.com", recovery_email_verified: true, claude_session_key: "sk", checked_at: "x", check_state: "正常" },
  ];
  const targets = selectResumeTargets(accounts, {
    stages: ["unverified_proton", "needs_claude"],
    usernames: [],
    unverifiedPolicy: "mark_invalid",
    concurrency: 2,
    instanceMode: "auto_rolling",
    selectedInstanceIds: [],
    stopWhenDone: true,
    includeMarkedInvalid: false,
  });
  assert.deepEqual(targets.map(t => t.account.username), ["keep_unver", "keep_claude"]);
});

test("runResumePool assigns distinct instances concurrently, cleans before/after, and isolates single-instance faults", async () => {
  const targets = [
    { account: { username: "a1", exit_ip: "1.1.1.1" }, stage: "needs_claude" },
    { account: { username: "a2", exit_ip: "2.2.2.2" }, stage: "needs_recovery" },
    { account: { username: "a3" }, stage: "needs_claude" },
  ];
  const instances = [
    { id: "i1", name: "i1", proxy: "p1", state: { service: false, vm: false } },
    { id: "i2", name: "i2", proxy: "p2", state: { service: false, vm: false } },
    { id: "i3", name: "i3", proxy: "p3", state: { service: true, vm: true } },
  ];
  const exitIPByProxy = new Map([["p1", "1.1.1.1"], ["p2", "2.2.2.2"], ["p3", "3.3.3.3"]]);

  const activeByInst = new Set();
  const cleanCounts = new Map();
  const stopped = [];
  const started = [];

  const summary = await runResumePool({
    targets,
    instances,
    cfg: { concurrency: 2, instanceMode: "auto_rolling", selectedInstanceIds: [], stopWhenDone: true },
    exitIPByProxy,
    startInstance: async inst => { started.push(inst.id); },
    stopInstance: async inst => { stopped.push(inst.id); },
    cleanInstance: async inst => { cleanCounts.set(inst.id, (cleanCounts.get(inst.id) || 0) + 1); },
    runAccount: async (target, inst) => {
      assert.equal(activeByInst.has(inst.id), false, `instance ${inst.id} double-booked`);
      activeByInst.add(inst.id);
      try {
        await new Promise(r => setTimeout(r, 15));
        if (target.account.username === "a2") {
          const err = new Error("AI 判定网络断开");
          err.category = "network_error";
          throw err;
        }
        return { ok: true };
      } finally {
        activeByInst.delete(inst.id);
      }
    },
  });

  assert.equal(summary.total, 3);
  assert.equal(summary.completed, 2);
  assert.equal(summary.paused, 1);
  assert.deepEqual(summary.paused_instances, ["i2"]);
  const a3Row = summary.rows.find(r => r.username === "a3");
  assert.notEqual(a3Row?.instance_id, "i2", "faulted instance i2 must stay paused and not take a3");
  // Every used instance cleaned both before and after.
  for (const [, count] of cleanCounts) {
    assert.equal(count, 2);
  }
  // Auto-started i1 and i2 stopped; pre-running i3 stayed running.
  assert.equal(stopped.includes("i3"), false);
  assert.deepEqual(stopped.sort(), started.sort());
});

test("classifyAccount treats invalid or expired Session Key as needs_claude", () => {
  assert.equal(
    classifyAccount({
      username: "u_bad_key",
      recovery_email: "a@gmail.com",
      recovery_email_verified: true,
      claude_session_key: "sk-ant-old",
      check_state: "密钥无效",
      checked_at: "2026-12-07T00:00:00Z",
    }),
    "needs_claude",
  );
  assert.equal(
    classifyAccount({
      username: "u_expired_key",
      recovery_email: "a@gmail.com",
      recovery_email_verified: true,
      claude_session_key: "sk-ant-exp",
      claude_session_key_expires: "2020-01-01T00:00:00Z",
      check_state: "正常",
      checked_at: "2026-12-07T00:00:00Z",
    }),
    "needs_claude",
  );
});

test("runResumePool respects maxAccountsPerInstance and distributes accounts across distinct instances", async () => {
  const targets = ["a1", "a2", "a3", "a4"].map(u => ({
    account: { username: u, instance_id: "i1", exit_ip: "1.1.1.1" },
    stage: "needs_claude",
  }));
  const instances = ["i1", "i2", "i3", "i4"].map((id, idx) => ({
    id,
    name: id,
    proxy: `p${idx + 1}`,
    state: { service: false, vm: false },
  }));
  const exitIPByProxy = new Map([["p1", "1.1.1.1"], ["p2", "2.2.2.2"], ["p3", "3.3.3.3"], ["p4", "4.4.4.4"]]);

  const summary = await runResumePool({
    targets,
    instances,
    cfg: { concurrency: 2, maxAccountsPerInstance: 1, instanceMode: "auto_rolling", selectedInstanceIds: [], stopWhenDone: true },
    exitIPByProxy,
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async () => ({ ok: true }),
  });

  assert.equal(summary.completed, 4);
  const usedIds = summary.rows.map(r => r.instance_id);
  assert.equal(new Set(usedIds).size, 4, `expected 4 distinct instances, got ${usedIds.join(",")}`);

  // Also test maxAccountsPerInstance = 2 capping cleanly when fewer instances exist.
  const twoInstSummary = await runResumePool({
    targets,
    instances: instances.slice(0, 2),
    cfg: { concurrency: 1, maxAccountsPerInstance: 2, instanceMode: "auto_rolling", selectedInstanceIds: [], stopWhenDone: true },
    exitIPByProxy,
    startInstance: async () => {},
    stopInstance: async () => {},
    cleanInstance: async () => {},
    runAccount: async () => ({ ok: true }),
  });
  assert.equal(twoInstSummary.completed, 4);
  const counts = new Map();
  for (const r of twoInstSummary.rows) counts.set(r.instance_id, (counts.get(r.instance_id) || 0) + 1);
  assert.equal(counts.get("i1"), 2);
  assert.equal(counts.get("i2"), 2);
});

test("runResumePool concurrency=1 pipelines prewarm after boot, gates 3rd start on 1st stop, and obeys host memory budget", async () => {
  const events = [];
  let releaseStop1;
  const stop1Promise = new Promise(resolve => {
    releaseStop1 = resolve;
  });
  let runningCount = 0;
  let maxConcurrentRunning = 0;

  const instances = [
    { id: "i1", name: "inst-1", proxy: "p1", exit_ip: "1.1.1.1", state: { vm: false, service: false } },
    { id: "i2", name: "inst-2", proxy: "p2", exit_ip: "2.2.2.2", state: { vm: false, service: false } },
    { id: "i3", name: "inst-3", proxy: "p3", exit_ip: "3.3.3.3", state: { vm: false, service: false } },
  ];
  const targets = [
    { account: { username: "u1", password: "pw" }, stage: "needs_recovery" },
    { account: { username: "u2", password: "pw" }, stage: "needs_recovery" },
    { account: { username: "u3", password: "pw" }, stage: "needs_recovery" },
  ];

  const summary = await runResumePool({
    targets,
    instances,
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      stopWhenDone: true,
      unverifiedPolicy: "mark_invalid",
      stages: [],
      usernames: [],
      selectedInstanceIds: [],
      autoRetryRounds: 0,
    },
    queryHostMemory: async () => ({ guest_gib: 2, min_guest_gib: 2, budget_known: true }),
    startInstance: async inst => {
      events.push(`start:${inst.id}`);
      runningCount += 1;
      maxConcurrentRunning = Math.max(maxConcurrentRunning, runningCount);
    },
    stopInstance: async inst => {
      events.push(`stop-begin:${inst.id}`);
      if (inst.id === "i1") await stop1Promise;
      runningCount -= 1;
      events.push(`stop-end:${inst.id}`);
    },
    cleanInstance: async () => {},
    runAccount: async (target, inst) => {
      events.push(`run:${target.account.username}@${inst.id}`);
      await new Promise(r => setTimeout(r, 15));
      if (inst.id === "i2") {
        // Before i1 finishes stopping, i3 must not have started yet!
        assert.equal(events.includes("start:i3"), false);
        releaseStop1();
        await new Promise(r => setTimeout(r, 20));
      }
      return { ok: true };
    },
  });

  assert.equal(summary.completed, 3);
  // i2 must have been prewarmed while u1 was running on i1 (before stop-begin:i1),
  // and u2 must enter run on i2 before i1 finishes stopping.
  assert.ok(events.indexOf("start:i2") < events.indexOf("stop-begin:i1"));
  assert.ok(events.indexOf("run:u2@i2") < events.indexOf("stop-end:i1"));
  assert.ok(events.indexOf("stop-end:i1") < events.indexOf("start:i3"));
  assert.ok(maxConcurrentRunning <= 2);
});

test("runResumePool preserves prewarm error kind and Claude affinity across accounts", async () => {
  const assigned = [];
  const targets = [
    { account: { username: "u1", exit_ip: "10.0.0.1", claude_exit_ip: "10.0.0.1" }, stage: "needs_claude" },
    { account: { username: "u2", exit_ip: "10.0.0.2", claude_exit_ip: "10.0.0.2" }, stage: "needs_claude" },
  ];
  const instances = [
    { id: "i1", name: "i-1", proxy: "p1", exit_ip: "10.0.0.1", state: { vm: false, service: false } },
    { id: "i2", name: "i-2", proxy: "p2", exit_ip: "10.0.0.2", state: { vm: false, service: false } },
  ];
  const summary = await runResumePool({
    targets,
    instances,
    cfg: {
      concurrency: 1,
      maxAccountsPerInstance: 1,
      instanceMode: "auto_rolling",
      stopWhenDone: true,
      unverifiedPolicy: "mark_invalid",
      stages: [],
      usernames: [],
      selectedInstanceIds: [],
      autoRetryRounds: 0,
      ipChangePolicy: "strict_ip",
    },
    startInstance: async inst => {
      if (inst.id === "i2") {
        throw new Error("ERR_TIMED_OUT 代理连接超时");
      }
    },
    stopInstance: async () => {},
    cleanInstance: async () => {},
    sleep: async () => {},
    runAccount: async (target, inst) => {
      assigned.push(`${target.account.username}@${inst.id}`);
      return { ok: true };
    },
  });

  assert.deepEqual(assigned, ["u1@i1"]);
  assert.equal(summary.completed, 1);
  assert.equal(summary.paused, 1);
  assert.equal(summary.rows.find(r => r.username === "u2")?.fault_kind, "network_bad_ip");
});
