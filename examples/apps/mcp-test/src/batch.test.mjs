import assert from "node:assert/strict";
import test from "node:test";
import {
  createStoreQueue,
  normalizeBatchConfig,
  planCandidates,
  runRollingBatch,
} from "./batch.ts";

test("runRollingBatch maintains bounded concurrency and rolls stopped instances cleanly", async () => {
  const cfg = normalizeBatchConfig({
    flow_mode: "full",
    instance_mode: "auto_rolling",
    target_count: 4,
    concurrency: 2,
    max_accounts_per_instance: 1,
    stop_when_done: true,
  });

  const instances = ["i1", "i2", "i3", "i4"].map(id => ({
    id,
    name: id,
    proxy: `p-${id}`,
    state: { service: false, vm: false },
  }));
  const candidates = planCandidates(instances, [], cfg);
  assert.equal(candidates.length, 4);

  let active = 0;
  let maxActive = 0;
  let concurrentTasks = 0;
  let maxConcurrentTasks = 0;
  const started = [];
  const stopped = [];
  const runs = [];
  let i1FinishedAt = 0;
  let i3StartedAt = 0;

  const summary = await runRollingBatch({
    candidates,
    cfg,
    startInstance: async inst => {
      if (inst.id === "i3") i3StartedAt = Date.now();
      started.push(inst.id);
      active += 1;
      maxActive = Math.max(maxActive, active);
      await new Promise(r => setTimeout(r, 15));
    },
    stopInstance: async inst => {
      stopped.push(inst.id);
      active -= 1;
    },
    runSlot: async (inst, ctx) => {
      concurrentTasks += 1;
      maxConcurrentTasks = Math.max(maxConcurrentTasks, concurrentTasks);
      runs.push(`${inst.id}#${ctx.slotIndex}`);
      await new Promise(r => setTimeout(r, 25));
      if (inst.id === "i1") i1FinishedAt = Date.now();
      concurrentTasks -= 1;
      return { id: inst.id, slot: ctx.slotIndex };
    },
  });

  assert.equal(maxConcurrentTasks, 2);
  assert.ok(maxActive <= 3, `at most concurrency + 1 prewarmed VM, got ${maxActive}`);
  assert.ok(i3StartedAt <= i1FinishedAt, "i3 should pre-warm before i1 completes");
  assert.equal(active, 0);
  assert.equal(summary.succeeded, 4);
  assert.equal(summary.failed, 0);
  assert.equal(summary.started_instances, 4);
  assert.equal(summary.stopped_instances, 4);
  assert.equal(started.length, 4);
  assert.equal(stopped.length, 4);
  assert.equal(runs.length, 4);
});

test("planCandidates enforces max_accounts_per_instance and target_count stops early", async () => {
  const cfg = normalizeBatchConfig({
    target_count: 3,
    concurrency: 2,
    max_accounts_per_instance: 2,
    stop_when_done: true,
  });
  const instances = [
    { id: "full-inst", name: "full-inst", proxy: "p1", state: { service: false, vm: false } },
    { id: "one-used", name: "one-used", proxy: "p2", state: { service: true, vm: true } },
    { id: "fresh-a", name: "fresh-a", proxy: "p3", state: { service: false, vm: false } },
    { id: "fresh-b", name: "fresh-b", proxy: "p4", state: { service: false, vm: false } },
  ];
  const existing = [
    { instance_id: "full-inst", username: "a1" },
    { instance_id: "full-inst", username: "a2" },
    { instance_id: "one-used", username: "b1" },
  ];
  const candidates = planCandidates(instances, existing, cfg);
  assert.deepEqual(candidates.map(c => [c.instance.id, c.remainingSlots]), [
    ["one-used", 1],
    ["fresh-a", 2],
    ["fresh-b", 2],
  ]);

  const started = [];
  const stopped = [];
  const summary = await runRollingBatch({
    candidates,
    cfg,
    startInstance: async inst => { started.push(inst.id); },
    stopInstance: async inst => { stopped.push(inst.id); },
    runSlot: async inst => {
      await new Promise(r => setTimeout(r, inst.id === "one-used" ? 5 : 25));
      return { ok: true };
    },
  });

  assert.equal(summary.succeeded, 3);
  assert.equal(summary.started_instances, 2);
  // Pre-running one-used was NOT stopped, while auto-started instances WERE stopped.
  assert.equal(stopped.includes("one-used"), false);
  assert.deepEqual(stopped.sort(), started.sort());
});

test("single instance failure stops auto-started instance and batch continues", async () => {
  const cfg = normalizeBatchConfig({
    target_count: 2,
    concurrency: 1,
    max_accounts_per_instance: 1,
    stop_when_done: true,
  });
  const instances = ["bad", "good1", "good2"].map(id => ({
    id, name: id, proxy: `p-${id}`, state: { service: false, vm: false },
  }));
  const candidates = planCandidates(instances, [], cfg);
  const stopped = [];

  const summary = await runRollingBatch({
    candidates,
    cfg,
    startInstance: async () => {},
    stopInstance: async inst => { stopped.push(inst.id); },
    runSlot: async inst => {
      if (inst.id === "bad") throw new Error("boom");
      return { id: inst.id };
    },
  });

  assert.equal(summary.succeeded, 2);
  assert.equal(summary.failed, 1);
  assert.deepEqual(stopped, ["bad", "good1", "good2"]);
});

test("running_only and selected modes filter candidates accurately", () => {
  const instances = [
    { id: "r1", name: "r1", proxy: "p1", state: { service: true, vm: true } },
    { id: "s1", name: "s1", proxy: "p2", state: { service: false, vm: false } },
  ];
  const runningCfg = normalizeBatchConfig({ instance_mode: "running_only" });
  assert.deepEqual(planCandidates(instances, [], runningCfg).map(c => c.instance.id), ["r1"]);

  const selectedCfg = normalizeBatchConfig({ instance_mode: "selected", instances: ["s1"] });
  assert.deepEqual(planCandidates(instances, [], selectedCfg).map(c => c.instance.id), ["s1"]);
});

test("createStoreQueue serializes concurrent store updates without losing writes", async () => {
  const withLock = createStoreQueue();
  let backing = [];

  await Promise.all([1, 2, 3, 4, 5].map(n =>
    withLock(async () => {
      const copy = [...backing];
      await new Promise(r => setTimeout(r, 6 - n));
      copy.push(n);
      backing = copy;
    }),
  ));

  assert.equal(backing.length, 5);
  assert.deepEqual([...backing].sort((a, b) => a - b), [1, 2, 3, 4, 5]);
});
