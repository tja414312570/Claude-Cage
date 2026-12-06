import assert from "node:assert/strict";
import test from "node:test";
import { canRetry, filterOperations, instanceNames } from "./hub/operations-filter.mjs";

const op = (kind, state, extra = {}) => ({
  id: `${kind}-${state}`, kind, state, running: state === "running" || state === "queued",
  instance_id: "ca9efe", instance_name: "日本-01", ...extra,
});

test("only a finished start, stop or restart of a known instance can be retried", () => {
  assert.equal(canRetry(op("start", "failed")), true);
  assert.equal(canRetry(op("stop", "cancelled")), true);
  assert.equal(canRetry(op("restart", "interrupted")), true);
  assert.equal(canRetry(op("start", "running")), false);
  assert.equal(canRetry(op("start", "succeeded")), false);
  assert.equal(canRetry(op("delete", "failed")), false);
  assert.equal(canRetry(op("clone", "failed")), false);
  assert.equal(canRetry(op("start", "failed", { instance_id: "" })), false);
  assert.equal(canRetry(null), false);
});

test("the list filters by state and by instance, and by both together", () => {
  const list = [
    op("start", "failed"),
    op("stop", "succeeded", { instance_name: "日本-02", instance_id: "5e9862" }),
    op("start", "failed", { instance_name: "日本-02", instance_id: "5e9862" }),
  ];
  assert.equal(filterOperations(list, "", "").length, 3);
  assert.deepEqual(filterOperations(list, "failed", "").map(o => o.id), ["start-failed", "start-failed"]);
  assert.deepEqual(filterOperations(list, "", "日本-02").map(o => o.kind), ["stop", "start"]);
  assert.deepEqual(filterOperations(list, "failed", "日本-02").map(o => o.id), ["start-failed"]);
  assert.deepEqual(filterOperations(list, "cancelled", ""), []);
  assert.deepEqual(filterOperations(null, "", ""), []);
});

test("the instance filter lists every name once, without empty ones", () => {
  assert.deepEqual(instanceNames([
    op("start", "failed"),
    op("stop", "succeeded", { instance_name: "日本-02" }),
    op("start", "failed", { instance_name: "" }),
  ]), ["日本-01", "日本-02"]);
  assert.deepEqual(instanceNames(null), []);
});
