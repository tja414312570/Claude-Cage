import assert from "node:assert/strict";
import test from "node:test";
import { PRESET_GROUPS, UNGROUPED_FILTER, buildProxyGroupUsage, canBatchSelect, canDeleteInstance, canPreview, copyName, filterBatchProxies, filterInstances, formatBytes, instanceActions, instanceLabels, instanceState, instanceStatus, nextInstanceName, parseTagsInput, pollDelay, sortInstances, suggestedProxy, waitOperation } from "./instances-model.mjs";

test("byte sizes use compact binary units", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(999), "999 B");
  assert.equal(formatBytes(1024), "1.0 KB");
  assert.equal(formatBytes(12.5 * 1024 ** 3), "12.5 GB");
});

const stopped = { id: "a1b2c3", name: "work", state: { service: false, vm: false } };
const running = { ...stopped, state: { service: true, vm: true } };

test("state follows the service and the VM", () => {
  assert.equal(instanceState(stopped), "stopped");
  assert.equal(instanceState(running), "running");
  assert.equal(instanceState({ ...stopped, state: { service: false, vm: true } }), "running");
  assert.equal(instanceState({ ...stopped, state: { service: true, vm: false } }), "service");
  assert.equal(instanceState({ ...stopped, state_error: "x" }), "unknown");
  assert.equal(instanceState({ ...stopped, cloning: true }), "cloning");
  assert.equal(instanceState({ ...stopped, reinitializing: true }), "reinitializing");
  assert.equal(instanceState({ ...running, deleting: true }), "deleting");
});

test("a stopped instance can start, be copied, change proxy, be renamed and deleted", () => {
  assert.deepEqual(instanceActions(stopped), ["start", "clone", "set-proxy", "rename", "reinitialize", "delete"]);
  assert.deepEqual(instanceActions({ ...stopped, needs_setup: true }), ["start", "clone", "set-proxy", "rename", "reinitialize", "delete"]);
});

test("a running instance must be stopped before deletion", () => {
  const actions = instanceActions(running);
  assert.deepEqual(actions, ["open", "stop", "restart", "rename", "reinitialize"]);
  for (const forbidden of ["clone", "set-proxy", "start"]) assert.ok(!actions.includes(forbidden), forbidden);
  assert.ok(!actions.includes("delete"));
  assert.equal(canDeleteInstance(running), false);
  assert.equal(canDeleteInstance({ ...running, state: { service: true, vm: false } }), false);
  assert.equal(canDeleteInstance(stopped), true);
  assert.equal(canBatchSelect(running), true);
  assert.equal(canBatchSelect(stopped), true);
});

test("the default environment keeps its disk", () => {
  const actions = instanceActions({ ...stopped, default: true });
  assert.deepEqual(actions, ["start", "clone", "set-proxy", "rename"]);
  assert.ok(!actions.includes("delete"));
  assert.ok(!actions.includes("reinitialize"));
});

test("a running operation keeps only the instance window reopenable", () => {
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: true } }), ["open"]);
  assert.deepEqual(instanceActions({ ...running, operation: { kind: "restart", running: true } }), ["open"]);
  for (const kind of ["stop", "clone", "delete"]) {
    assert.deepEqual(instanceActions({ ...running, operation: { kind, running: true } }), []);
  }
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: false, error: "boom" } }), instanceActions(stopped));
});

test("broken, interrupted copies and unreadable states can be reinitialized or deleted", () => {
  for (const item of [{ ...stopped, cloning: true }, { ...stopped, reinitializing: true }, { ...stopped, state_error: "x" }]) {
    assert.deepEqual(instanceActions(item), ["reinitialize", "delete"]);
  }
  for (const item of [{ ...stopped, deleting: true }]) {
    assert.deepEqual(instanceActions(item), ["delete"]);
  }
});

test("only a running instance with its service is previewed", () => {
  assert.equal(canPreview(running), true);
  assert.equal(canPreview(stopped), false);
  assert.equal(canPreview({ ...running, state: { service: false, vm: true } }), false);
  assert.equal(canPreview({ ...running, operation: { running: true } }), false);
});

test("a start waits for its durable operation and never opens a failed one", async () => {
  const replies = [
    { running: true },
    { running: false, state: "succeeded", id: "op" },
  ];
  const updates = [];
  const done = await waitOperation("op", async () => replies.shift(), {
    interval: 0,
    sleep: async () => {},
    onUpdate: op => updates.push(op),
  });
  assert.equal(done.state, "succeeded");
  assert.deepEqual(updates.map(op => op.running), [true, false]);
  await assert.rejects(
    waitOperation("op", async () => ({ running: false, state: "failed", error: "controller not ready" }), { interval: 0, sleep: async () => {} }),
    /controller not ready/,
  );
  const clock = [0, 11, 11];
  await assert.rejects(
    waitOperation("op", async () => ({ running: true }), { timeout: 10, now: () => clock.shift() ?? 11, sleep: async () => {} }),
    /仍在运行/,
  );
});

test("polling is quick while something changes and off while hidden", () => {
  assert.equal(pollDelay([stopped], false), 0);
  assert.equal(pollDelay([stopped, running], true), 5000);
  assert.equal(pollDelay([{ ...stopped, operation: { running: true } }], true), 1500);
  assert.equal(pollDelay([{ ...stopped, cloning: true }], true), 1500);
  assert.equal(pollDelay([{ ...stopped, reinitializing: true }], true), 1500);
});

test("a copy's name does not repeat an existing one", () => {
  assert.equal(copyName("work", [{ name: "work" }]), "work 2");
  assert.equal(copyName("work", [{ name: "work" }, { name: "Work 2" }]), "work 3");
});

test("new instance names increment from existing Cage names", () => {
  assert.equal(nextInstanceName([]), "cage-01");
  assert.equal(nextInstanceName([{ name: "cage-01" }]), "cage-02");
  assert.equal(nextInstanceName([{ name: "cage-02" }, { name: "cage-09" }, { name: "custom" }]), "cage-10");
  assert.equal(nextInstanceName([{ name: "CAGE-7" }]), "cage-08");
});

test("the suggested proxy is a usable one with the fewest instances", () => {
  const proxies = [
    { id: "a", name: "Busy", used_by: ["x", "y"] },
    { id: "b", name: "Broken", problem: "gone" },
    { id: "c", name: "Quiet", used_by: ["x"] },
  ];
  assert.equal(suggestedProxy(proxies), "c");
  assert.equal(suggestedProxy([{ id: "b", name: "Broken", problem: "gone" }]), "b");
  assert.equal(suggestedProxy([]), "");
});

test("batch proxy filters search name, port, country and verified exit IP", () => {
  const proxies = [
    { id: "jp", name: "日本 01", port: 18100, exit_policy: { country_code: "JP" } },
    { id: "sg", name: "新加坡 01", port: 18101, exit_policy: { country_code: "SG" } },
    { id: "us", name: "美国 01", port: 18102 },
  ];
  const exits = {
    jp: { state: "fresh", verification: { ip: "57.182.202.247", country: "Japan", country_code: "JP", city: "Tokyo" } },
    sg: { state: "failed", reason: "timeout" },
  };
  const ids = options => filterBatchProxies(proxies, exits, options).map(proxy => proxy.id);
  assert.deepEqual(ids({ query: "日本" }), ["jp"]);
  assert.deepEqual(ids({ query: "18101" }), ["sg"]);
  assert.deepEqual(ids({ query: "57.182" }), ["jp"]);
  assert.deepEqual(ids({ query: "Tokyo" }), ["jp"]);
  assert.deepEqual(ids({ country: "SG" }), ["sg"]);
  assert.deepEqual(ids({ verifiedOnly: true }), ["jp"]);
  assert.deepEqual(ids({ query: "不存在" }), []);
});

test("batch proxy filters also read the exit cached on the proxy status", () => {
  const proxies = [{ id: "us", name: "美国 01", port: 18102, exit: { state: "fresh", verification: { ip: "154.17.2.9", country: "United States", country_code: "US", city: "Los Angeles" } } }];
  const ids = options => filterBatchProxies(proxies, options.exits || {}, options).map(proxy => proxy.id);
  assert.deepEqual(ids({ query: "154.17" }), ["us"]);
  assert.deepEqual(ids({ verifiedOnly: true }), ["us"]);
  assert.deepEqual(ids({ verifiedOnly: true, exits: { us: { state: "failed", reason: "timeout" } } }), []);
});

test("instance filters search existing names and proxies", () => {
  const items = [
    { id: "1", name: "项目 Alpha", proxy: "jp", proxy_name: "日本东京" },
    { id: "2", name: "项目 Beta", proxy: "us", proxy_name: "美国洛杉矶" },
    { id: "3", name: "Staging", proxy: "jp", proxy_name: "日本大阪" },
  ];
  assert.deepEqual(filterInstances(items, "", ""), items);
  assert.deepEqual(filterInstances(items, "alpha", ""), [items[0]]);
  assert.deepEqual(filterInstances(items, "项目", ""), [items[0], items[1]]);
  assert.deepEqual(filterInstances(items, "日本", ""), [items[0], items[2]]);
  assert.deepEqual(filterInstances(items, "大阪", ""), [items[2]]);
  assert.deepEqual(filterInstances(items, "", "jp"), [items[0], items[2]]);
  assert.deepEqual(filterInstances(items, "staging", "jp"), [items[2]]);
  assert.deepEqual(filterInstances(items, "removed", ""), []);
});

test("instance filters narrow by group and tag, and the labels in use are listed", () => {
  const items = [
    { id: "1", name: "甲", group: "日本", tags: ["prod", "东京"] },
    { id: "2", name: "乙", group: "日本", tags: ["dev"] },
    { id: "3", name: "丙", tags: ["prod"] },
  ];
  assert.deepEqual(filterInstances(items, "", "", "", "日本"), [items[0], items[1]]);
  assert.deepEqual(filterInstances(items, "", "", "", "", "prod"), [items[0], items[2]]);
  assert.deepEqual(filterInstances(items, "", "", "", "日本", "prod"), [items[0]]);
  assert.deepEqual(filterInstances(items, "", "", "", "没有"), []);
  assert.deepEqual(instanceLabels(items), { groups: ["日本"], tags: ["dev", "prod", "东京"] });
  assert.deepEqual(instanceLabels([]), { groups: [], tags: [] });
});

test("instance filters include stable status while lifecycle work stays busy", () => {
  const items = [
    { ...running, id: "run", name: "running", proxy: "jp" },
    { ...stopped, id: "stop", name: "stopped", proxy: "jp" },
    { ...stopped, id: "service", name: "service", proxy: "us", state: { service: true, vm: false } },
    { ...running, id: "busy", name: "busy", proxy: "us", operation: { running: true, kind: "stop" } },
    { ...stopped, id: "broken", name: "broken", proxy: "us", state_error: "x" },
  ];
  assert.equal(instanceStatus(items[3]), "busy");
  assert.deepEqual(filterInstances(items, "", "", "running"), [items[0]]);
  assert.deepEqual(filterInstances(items, "", "", "stopped"), [items[1]]);
  assert.deepEqual(filterInstances(items, "", "", "service"), [items[2]]);
  assert.deepEqual(filterInstances(items, "", "", "busy"), [items[3]]);
  assert.deepEqual(filterInstances(items, "", "", "unknown"), [items[4]]);
  assert.deepEqual(filterInstances(items, "stop", "jp", "stopped"), [items[1]]);
});

test("the list can be ordered by name, state, proxy or age without changing it", () => {
  const list = [
    { id: "1", name: "日本-03", proxy_name: "Tokyo", created: "2026-12-05T08:00:00Z", state: { service: false, vm: false } },
    { id: "2", name: "日本-01", proxy_name: "Osaka", created: "2026-12-06T08:00:00Z", state: { service: true, vm: true } },
    { id: "3", name: "日本-02", proxy_name: "Tokyo", created: "2026-12-04T08:00:00Z", state: { service: true, vm: false } },
  ];
  assert.deepEqual(sortInstances(list, "").map(i => i.id), ["1", "2", "3"]);
  assert.deepEqual(sortInstances(list, "name").map(i => i.id), ["2", "3", "1"]);
  assert.deepEqual(sortInstances(list, "state").map(i => i.id), ["2", "3", "1"]);
  assert.deepEqual(sortInstances(list, "proxy").map(i => i.id), ["2", "3", "1"]);
  assert.deepEqual(sortInstances(list, "created").map(i => i.id), ["2", "1", "3"]);
  assert.deepEqual(list.map(i => i.id), ["1", "2", "3"], "the caller's list must stay as it was");
  assert.deepEqual(sortInstances(null, "name"), []);
});

test("batch proxy filters support multi-country, unusedOnly, and uniqueExitIP", () => {
  const proxies = [
    { id: "jp1", name: "日本 01", port: 18100, used_by: ["i1"], exit: { state: "fresh", verification: { ip: "1.1.1.1", country_code: "JP" } } },
    { id: "sg1", name: "新加坡 01", port: 18101, used_by: ["i2"], exit: { state: "fresh", verification: { ip: "67.159.48.146", country_code: "SG" } } },
    { id: "sg2", name: "高速专线 01", port: 18134, exit: { state: "fresh", verification: { ip: "67.159.48.146", country_code: "US" } } },
    { id: "us1", name: "美国 01", port: 18126, exit: { state: "fresh", verification: { ip: "162.251.162.203", country_code: "US" } } },
    { id: "us2", name: "美国 02", port: 18127, exit: { state: "fresh", verification: { ip: "162.251.162.203", country_code: "US" } } },
  ];
  assert.deepEqual(filterBatchProxies(proxies, {}, { countries: ["SG", "US"] }).map(p => p.id), ["sg1", "sg2", "us1", "us2"]);
  assert.deepEqual(filterBatchProxies(proxies, {}, { unusedOnly: true }).map(p => p.id), ["sg2", "us1", "us2"]);
  assert.deepEqual(filterBatchProxies(proxies, {}, { unusedOnly: true, uniqueExitIP: true }).map(p => p.id), ["us1"]);
  assert.deepEqual(filterBatchProxies(proxies, {}, { uniqueExitIP: true }).map(p => p.id), ["jp1", "sg2", "us1"]);
});

test("group presets, ungrouped filter, sort by group, and tag parsing work accurately", () => {
  assert.deepEqual(PRESET_GROUPS, ["轻量浏览器", "完整工作台", "Claude", "安卓虚拟机"]);
  assert.deepEqual(parseTagsInput("a, b，a , c , "), ["a", "b", "c"]);
  const list = [
    { id: "1", name: "c1", group: "Claude" },
    { id: "2", name: "n1" },
    { id: "3", name: "b1", group: "轻量浏览器" },
  ];
  assert.deepEqual(filterInstances(list, "", "", "", UNGROUPED_FILTER).map(i => i.id), ["2"]);
  assert.deepEqual(sortInstances(list, "group").map(i => i.id), ["3", "1", "2"]);
});

test("group-scoped proxy filtering allows reusing another group's proxies and exit IPs", () => {
  const proxies = [
    { id: "p1", name: "日本-01", used_by: ["i1"], exit: { state: "fresh", verification: { ip: "1.1.1.1", country_code: "JP" } } },
    { id: "p2", name: "日本-02", used_by: ["i2"], exit: { state: "fresh", verification: { ip: "2.2.2.2", country_code: "JP" } } },
    { id: "p1-dup", name: "专线-01", exit: { state: "fresh", verification: { ip: "1.1.1.1", country_code: "JP" } } },
    { id: "p3", name: "新加坡-01", used_by: ["i3"], exit: { state: "fresh", verification: { ip: "3.3.3.3", country_code: "SG" } } },
    { id: "p4", name: "美国-01", exit: { state: "fresh", verification: { ip: "4.4.4.4", country_code: "US" } } },
  ];
  const instances = [
    { id: "i1", name: "jp-b1", proxy: "p1", group: "轻量浏览器" },
    { id: "i2", name: "jp-b2", proxy: "p2", group: "轻量浏览器" },
    { id: "i3", name: "sg-a1", proxy: "p3", group: "安卓虚拟机" },
  ];

  // Creating more 轻量浏览器 instances: hides p1, p2 (and p1-dup when uniqueExitIP=true), keeps p3 (安卓虚拟机) & p4.
  assert.deepEqual(
    filterBatchProxies(proxies, {}, { instances, targetGroup: "轻量浏览器", unusedOnly: true }).map(p => p.id),
    ["p1-dup", "p3", "p4"],
  );
  assert.deepEqual(
    filterBatchProxies(proxies, {}, { instances, targetGroup: "轻量浏览器", unusedOnly: true, uniqueExitIP: true }).map(p => p.id),
    ["p3", "p4"],
  );

  // Creating 安卓虚拟机 instances: p1 & p2 are unused in 安卓虚拟机, hides only p3, and deduplicates 1.1.1.1 cleanly!
  assert.deepEqual(
    filterBatchProxies(proxies, {}, { instances, targetGroup: "安卓虚拟机", unusedOnly: true }).map(p => p.id),
    ["p1", "p2", "p1-dup", "p4"],
  );
  assert.deepEqual(
    filterBatchProxies(proxies, {}, { instances, targetGroup: "安卓虚拟机", unusedOnly: true, uniqueExitIP: true }).map(p => p.id),
    ["p1", "p2", "p4"],
  );

  const usage = buildProxyGroupUsage(proxies, instances, "安卓虚拟机");
  assert.deepEqual(usage.get("p1"), { total: 1, inGroup: 0, otherGroups: 1 });
  assert.deepEqual(usage.get("p3"), { total: 1, inGroup: 1, otherGroups: 0 });
});

test("filterInstances filters instances by resolved proxy exit country code", () => {
  const proxyById = new Map([
    ["p-jp", { id: "p-jp", exit_policy: { country_code: "JP" } }],
    ["p-sg", { id: "p-sg", exit: { state: "fresh", verification: { country_code: "SG" } } }],
    ["p-us", { id: "p-us" }],
  ]);
  const exitInfo = { "p-us": { state: "fresh", verification: { country_code: "US" } } };
  const items = [
    { id: "1", name: "jp-1", proxy: "p-jp" },
    { id: "2", name: "sg-1", proxy: "p-sg" },
    { id: "3", name: "us-1", proxy: "p-us" },
  ];
  assert.deepEqual(filterInstances(items, "", "", "", "", "", "SG", proxyById, exitInfo).map(i => i.id), ["2"]);
  assert.deepEqual(filterInstances(items, "", "", "", "", "", "US", proxyById, exitInfo).map(i => i.id), ["3"]);
});