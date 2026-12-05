import assert from "node:assert/strict";
import test from "node:test";
import { canPreview, copyName, deleteStopsFirst, filterInstances, formatBytes, instanceActions, instanceState, instanceStatus, nextInstanceName, pollDelay, suggestedProxy, waitOperation } from "./instances-model.mjs";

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
  assert.equal(instanceState({ ...running, deleting: true }), "deleting");
});

test("a stopped instance can start, be copied, change proxy, be renamed and deleted", () => {
  assert.deepEqual(instanceActions(stopped), ["start", "clone", "set-proxy", "rename", "delete"]);
  assert.deepEqual(instanceActions({ ...stopped, needs_setup: true }), ["start", "clone", "set-proxy", "rename", "delete"]);
});

test("a running instance opens, stops and restarts, and can be deleted after stopping", () => {
  const actions = instanceActions(running);
  assert.deepEqual(actions, ["open", "stop", "restart", "rename", "delete"]);
  for (const forbidden of ["clone", "set-proxy", "start"]) assert.ok(!actions.includes(forbidden), forbidden);
  assert.equal(deleteStopsFirst(running), true);
  assert.equal(deleteStopsFirst(stopped), false);
});

test("the default environment keeps its disk", () => {
  const actions = instanceActions({ ...stopped, default: true });
  assert.deepEqual(actions, ["start", "clone", "set-proxy", "rename"]);
  assert.ok(!actions.includes("delete"));
});

test("a running operation keeps only the instance window reopenable", () => {
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: true } }), ["open"]);
  assert.deepEqual(instanceActions({ ...running, operation: { kind: "restart", running: true } }), ["open"]);
  for (const kind of ["stop", "clone", "delete"]) {
    assert.deepEqual(instanceActions({ ...running, operation: { kind, running: true } }), []);
  }
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: false, error: "boom" } }), instanceActions(stopped));
});

test("unfinished copies, deletions and unreadable states can only be deleted", () => {
  for (const item of [{ ...stopped, cloning: true }, { ...stopped, deleting: true }, { ...stopped, state_error: "x" }]) {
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

test("instance filters search existing names and proxies", () => {
  const items = [
    { id: "1", name: "项目 Alpha", proxy: "jp" },
    { id: "2", name: "项目 Beta", proxy: "us" },
    { id: "3", name: "Staging", proxy: "jp" },
  ];
  assert.deepEqual(filterInstances(items, "", ""), items);
  assert.deepEqual(filterInstances(items, "alpha", ""), [items[0]]);
  assert.deepEqual(filterInstances(items, "项目", ""), [items[0], items[1]]);
  assert.deepEqual(filterInstances(items, "", "jp"), [items[0], items[2]]);
  assert.deepEqual(filterInstances(items, "staging", "jp"), [items[2]]);
  assert.deepEqual(filterInstances(items, "removed", ""), []);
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
