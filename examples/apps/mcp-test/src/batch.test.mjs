import assert from "node:assert/strict";
import test from "node:test";
import {
  buildInstanceListFilterArgs,
  createStoreQueue,
  matchesInstancePoolFilter,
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

test("runRollingBatch bad_ip_policy=transfer cools bad IPs and transfers shortfall within IP quota", async () => {
  const cfg = normalizeBatchConfig({
    target_count: 7,
    concurrency: 2,
    max_accounts_per_instance: 1,
    ip_quota_max_count: 3,
    bad_ip_policy: "transfer",
    stop_when_done: true,
  });
  const instances = [1, 2, 3, 4, 5, 6, 7].map(n => ({
    id: `i${n}`,
    name: `jp-0${n}`,
    proxy: `p${n}`,
    state: { service: false, vm: false },
  }));
  const exitIPByProxy = new Map([1, 2, 3, 4, 5, 6, 7].map(n => [`p${n}`, `10.0.0.${n}`]));
  const candidates = planCandidates(instances, [], cfg, { exitIPByProxy });
  const okByIP = new Map();
  const recordedFailures = [];

  const summary = await runRollingBatch({
    candidates,
    cfg,
    exitIPByProxy,
    sleep: async () => {},
    backoffMs: [1, 1],
    onRecordIPUsage: async rec => {
      if (!rec.ok) recordedFailures.push(rec);
    },
    startInstance: async () => {},
    stopInstance: async () => {},
    runSlot: async inst => {
      if (inst.id === "i1" || inst.id === "i2") {
        throw new Error("Loading Proton Account timeout ERR_TIMED_OUT");
      }
      const ip = exitIPByProxy.get(inst.proxy);
      okByIP.set(ip, (okByIP.get(ip) || 0) + 1);
      return { ok: true };
    },
  });

  assert.equal(summary.bad_ip_policy, "transfer");
  assert.equal(summary.succeeded, 7);
  assert.equal(summary.failed, 2);
  assert.equal(summary.skipped_slots, 0);
  assert.equal(summary.remaining_shortfall, 0);
  assert.deepEqual([...summary.bad_ips].sort(), ["10.0.0.1", "10.0.0.2"]);
  assert.equal(recordedFailures.filter(r => r.error_kind === "network_bad_ip").length, 2);
  for (const [, count] of okByIP.entries()) {
    assert.ok(count <= 3, `IP completion count ${count} must stay within quota 3`);
  }
});

test("runRollingBatch bad_ip_policy=skip drops bad-IP slots without overloading healthy IPs", async () => {
  const cfg = normalizeBatchConfig({
    target_count: 7,
    concurrency: 2,
    max_accounts_per_instance: 1,
    ip_quota_max_count: 3,
    bad_ip_policy: "skip",
    stop_when_done: true,
  });
  const instances = [1, 2, 3, 4, 5, 6, 7].map(n => ({
    id: `i${n}`,
    name: `jp-0${n}`,
    proxy: `p${n}`,
    state: { service: false, vm: false },
  }));
  const exitIPByProxy = new Map([1, 2, 3, 4, 5, 6, 7].map(n => [`p${n}`, `10.0.0.${n}`]));
  const candidates = planCandidates(instances, [], cfg, { exitIPByProxy });
  const runsByInst = new Map();

  const summary = await runRollingBatch({
    candidates,
    cfg,
    exitIPByProxy,
    sleep: async () => {},
    backoffMs: [1, 1],
    startInstance: async () => {},
    stopInstance: async () => {},
    runSlot: async inst => {
      runsByInst.set(inst.id, (runsByInst.get(inst.id) || 0) + 1);
      if (inst.id === "i1" || inst.id === "i2") {
        throw new Error("ERR_TIMED_OUT 代理连接超时");
      }
      return { ok: true };
    },
  });

  assert.equal(summary.bad_ip_policy, "skip");
  assert.equal(summary.succeeded, 5);
  assert.equal(summary.failed, 2);
  assert.equal(summary.skipped_slots, 2);
  assert.equal(summary.remaining_shortfall, 2);
  assert.deepEqual([...summary.bad_ips].sort(), ["10.0.0.1", "10.0.0.2"]);
  for (const n of [3, 4, 5, 6, 7]) {
    assert.equal(runsByInst.get(`i${n}`), 1);
  }
});

test("runRollingBatch retries transient host RAM errors via backoff and batch-end auto_retry_rounds", async () => {
  const cfg = normalizeBatchConfig({
    target_count: 2,
    concurrency: 1,
    max_accounts_per_instance: 1,
    auto_retry_rounds: 1,
    stop_when_done: true,
  });
  const instances = ["m1", "m2"].map(id => ({
    id,
    name: id,
    proxy: `p-${id}`,
    state: { service: false, vm: false },
  }));
  const candidates = planCandidates(instances, [], cfg);
  let m1Boots = 0;

  const summary = await runRollingBatch({
    candidates,
    cfg,
    sleep: async () => {},
    backoffMs: [1, 1],
    startInstance: async inst => {
      if (inst.id === "m1") {
        m1Boots += 1;
        // Fails all 3 initial backoff attempts so it falls through to batch-end retry round, then succeeds on 4th boot.
        if (m1Boots <= 3) {
          throw new Error("instance_start：主机可为新实例分配约 1 GiB，实例需要 2 GiB");
        }
      }
    },
    stopInstance: async () => {},
    runSlot: async inst => ({ id: inst.id }),
  });

  assert.equal(m1Boots, 4);
  assert.equal(summary.succeeded, 2);
  assert.equal(summary.retried_rounds, 1);
  assert.equal(summary.remaining_shortfall, 0);
});

test("pool filters (group, country, tag) scope planCandidates and MCP query args", () => {
  const cfg = normalizeBatchConfig({
    instance_group: "轻量浏览器",
    instance_country: "jp",
    instance_tag: "prod",
  });
  assert.equal(cfg.instanceGroup, "轻量浏览器");
  assert.equal(cfg.instanceCountry, "JP");
  assert.equal(cfg.instanceTag, "prod");
  assert.deepEqual(buildInstanceListFilterArgs({ group: cfg.instanceGroup, country: cfg.instanceCountry, tag: cfg.instanceTag }), {
    group: "轻量浏览器",
    country: "JP",
    tag: "prod",
  });

  const instances = [
    { id: "a", name: "jp-1", proxy: "p1", group: "轻量浏览器", exit_country: "JP", tags: ["prod"], state: { vm: false, service: false } },
    { id: "b", name: "android-1", proxy: "p2", group: "安卓虚拟机", exit_country: "JP", tags: ["prod"], state: { vm: false, service: false } },
    { id: "c", name: "sg-1", proxy: "p3", group: "轻量浏览器", exit_country: "SG", tags: ["prod"], state: { vm: false, service: false } },
    { id: "d", name: "notag-1", proxy: "p4", group: "轻量浏览器", exit_country: "JP", tags: [], state: { vm: false, service: false } },
    { id: "e", name: "ungrouped", proxy: "p5", group: "", exit_country: "JP", tags: [], state: { vm: false, service: false } },
  ];
  const candidates = planCandidates(instances, [], cfg);
  assert.deepEqual(candidates.map(c => c.instance.id), ["a"]);
  assert.equal(matchesInstancePoolFilter(instances[4], { group: "__ungrouped__" }), true);
  assert.equal(matchesInstancePoolFilter(instances[0], { group: "__ungrouped__" }), false);
});

test("runRollingBatch concurrency=1 prewarms next instance after boot and gates 3rd start on 1st stop", async () => {
  const events = [];
  let releaseStop1;
  const stop1Promise = new Promise(resolve => {
    releaseStop1 = resolve;
  });
  const candidates = [
    { instance: { id: "b1", name: "b-1", proxy: "p1", exit_ip: "10.0.0.1", state: { vm: false, service: false } }, remainingSlots: 1 },
    { instance: { id: "b2", name: "b-2", proxy: "p2", exit_ip: "10.0.0.2", state: { vm: false, service: false } }, remainingSlots: 1 },
    { instance: { id: "b3", name: "b-3", proxy: "p3", exit_ip: "10.0.0.3", state: { vm: false, service: false } }, remainingSlots: 1 },
  ];
  const cfg = normalizeBatchConfig({
    target_count: 3,
    concurrency: 1,
    max_accounts_per_instance: 1,
    instance_mode: "auto_rolling",
    stop_when_done: true,
    auto_retry_rounds: 0,
  });

  const summary = await runRollingBatch({
    candidates,
    cfg,
    queryHostMemory: async () => ({ guest_gib: 2, min_guest_gib: 2, budget_known: true }),
    sleep: async () => {},
    startInstance: async inst => {
      events.push(`start:${inst.id}`);
    },
    stopInstance: async inst => {
      events.push(`stop-begin:${inst.id}`);
      if (inst.id === "b1") await stop1Promise;
      events.push(`stop-end:${inst.id}`);
    },
    runSlot: async (inst, ctx) => {
      events.push(`slot:${ctx.slotIndex}@${inst.id}`);
      await new Promise(r => setTimeout(r, 15));
      if (inst.id === "b2") {
        assert.equal(events.includes("start:b3"), false);
        releaseStop1();
        await new Promise(r => setTimeout(r, 20));
      }
      return { ok: true };
    },
  });

  assert.equal(summary.succeeded, 3);
  assert.ok(events.indexOf("start:b2") < events.indexOf("stop-begin:b1"));
  assert.ok(events.indexOf("slot:2@b2") < events.indexOf("stop-end:b1"));
  assert.ok(events.indexOf("stop-end:b1") < events.indexOf("start:b3"));
});

test("runRollingBatch preserves original network_bad_ip fault from prewarm failure", async () => {
  const candidates = [
    { instance: { id: "i1", name: "i-1", proxy: "p1", exit_ip: "10.0.0.1", state: { vm: false, service: false } }, remainingSlots: 1 },
    { instance: { id: "i2", name: "i-2", proxy: "p2", exit_ip: "10.0.0.2", state: { vm: false, service: false } }, remainingSlots: 1 },
  ];
  const cfg = normalizeBatchConfig({
    target_count: 2,
    concurrency: 1,
    max_accounts_per_instance: 1,
    instance_mode: "auto_rolling",
    stop_when_done: true,
    bad_ip_policy: "skip",
    auto_retry_rounds: 0,
  });

  const summary = await runRollingBatch({
    candidates,
    cfg,
    queryHostMemory: async () => ({ guest_gib: 4, min_guest_gib: 2, budget_known: true }),
    sleep: async () => {},
    backoffMs: [1, 1],
    startInstance: async inst => {
      if (inst.id === "i2") throw new Error("ERR_TIMED_OUT 代理连接超时");
    },
    stopInstance: async () => {},
    runSlot: async () => ({ ok: true }),
  });

  assert.equal(summary.succeeded, 1);
  assert.equal(summary.failed, 1);
  assert.deepEqual(summary.bad_ips, ["10.0.0.2"]);
});
