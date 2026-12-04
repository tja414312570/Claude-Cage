import assert from "node:assert/strict";
import test from "node:test";
import { canPreview, copyName, instanceActions, instanceState, pollDelay, suggestedProxy } from "./instances-model.mjs";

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
  // Without an account it is opened first, never started from global management.
  assert.deepEqual(instanceActions({ ...stopped, needs_setup: true }), ["open", "set-proxy", "rename", "delete"]);
});

test("a running instance opens, stops and restarts, and is never deleted or copied", () => {
  const actions = instanceActions(running);
  assert.deepEqual(actions, ["open", "stop", "restart", "rename"]);
  for (const forbidden of ["delete", "clone", "set-proxy", "start"]) assert.ok(!actions.includes(forbidden), forbidden);
});

test("nothing is offered while an operation runs; a failure does not hide the actions", () => {
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: true } }), []);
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
