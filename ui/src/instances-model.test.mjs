import assert from "node:assert/strict";
import test from "node:test";
import { copyName, instanceActions, instanceState, otherInstances, pollDelay } from "./instances-model.mjs";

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

test("a stopped instance can start, copy, rename and be deleted", () => {
  assert.deepEqual(instanceActions(stopped), ["start", "clone", "rename", "delete"]);
});

test("a running instance can open, stop and restart, not be deleted", () => {
  assert.deepEqual(instanceActions(running), ["open", "stop", "restart"]);
});

test("the default instance cannot be renamed or deleted", () => {
  assert.deepEqual(instanceActions({ ...stopped, default: true }), ["start", "clone"]);
  assert.deepEqual(instanceActions({ ...running, default: true }), ["open", "stop", "restart"]);
});

test("the instance of this page cannot stop, restart or delete itself", () => {
  assert.deepEqual(instanceActions({ ...running, current: true }), ["rename"]);
  assert.deepEqual(instanceActions({ ...running, current: true, default: true }), []);
  for (const item of [{ ...stopped, current: true }, { ...running, current: true }]) {
    for (const forbidden of ["stop", "restart", "delete", "start", "open", "clone"]) {
      assert.ok(!instanceActions(item).includes(forbidden), `${forbidden} offered for the current instance`);
    }
  }
});

test("nothing is offered while an operation runs", () => {
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: true } }), []);
});

test("a failed operation does not hide the actions", () => {
  assert.deepEqual(instanceActions({ ...stopped, operation: { kind: "start", running: false, error: "boom" } }), ["start", "clone", "rename", "delete"]);
});

test("an unfinished copy can only be deleted, and never an unreadable default", () => {
  assert.deepEqual(instanceActions({ ...stopped, cloning: true }), ["delete"]);
  assert.deepEqual(instanceActions({ ...stopped, state_error: "x" }), ["delete"]);
  assert.deepEqual(instanceActions({ ...stopped, state_error: "x", default: true }), []);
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

test("only non-default instances count for the empty hint", () => {
  assert.deepEqual(otherInstances([{ default: true, name: "default" }, { name: "x" }]).map(item => item.name), ["x"]);
});
