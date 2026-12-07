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
