import assert from "node:assert/strict";
import test from "node:test";
import {
  exitDelayMs,
  filterAndSortProxies,
  proxyFilterCounts,
  selectEnsureExitQueue,
} from "./proxy-exits-model.mjs";

const sample = [
  { id: "p1", name: "US-Home", port: 18102, node: "n1", node_name: "US-1", used_by: ["work"], exit: { state: "verified", verification: { ip: "1.2.3.4", country: "United States", city: "Austin" } } },
  { id: "p2", name: "JP-Idle", port: 18100, node: "n2", node_name: "JP-1", used_by: [], exit: { state: "missing" } },
  { id: "p3", name: "DE-Fail", port: 18101, node: "n3", node_name: "DE-1", used_by: [], problem: "node missing", exit: { state: "failed" } },
];

test("proxyFilterCounts and filterAndSortProxies handle filter, search, and sort", () => {
  const counts = proxyFilterCounts(sample, {});
  assert.deepEqual(counts, { all: 3, inUse: 1, idle: 2, problem: 1, unverified: 1 });

  assert.deepEqual(filterAndSortProxies(sample, { filterMode: "idle" }).map(p => p.id), ["p2", "p3"]);
  assert.deepEqual(filterAndSortProxies(sample, { filterMode: "in-use" }).map(p => p.id), ["p1"]);
  assert.deepEqual(filterAndSortProxies(sample, { filterMode: "problem" }).map(p => p.id), ["p3"]);
  assert.deepEqual(filterAndSortProxies(sample, { filterMode: "unverified" }).map(p => p.id), ["p2"]);

  assert.deepEqual(filterAndSortProxies(sample, { query: "austin" }).map(p => p.id), ["p1"]);
  assert.deepEqual(filterAndSortProxies(sample, { query: "18100" }).map(p => p.id), ["p2"]);

  assert.deepEqual(filterAndSortProxies(sample, { sortBy: "port" }).map(p => p.id), ["p2", "p3", "p1"]);
  assert.deepEqual(
    filterAndSortProxies(sample, { sortBy: "delay", exitDelays: { p1: { ms: 180 }, p2: { ms: 45 }, p3: { label: "不可用" } } }).map(p => p.id),
    ["p2", "p1", "p3"],
  );
  assert.equal(exitDelayMs("42 ms"), 42);
  assert.equal(exitDelayMs("不可用"), null);
});

test("selectEnsureExitQueue prioritizes in-use proxies, skips attempted keys, and caps batch size", () => {
  const many = Array.from({ length: 20 }, (_, i) => ({
    id: `id-${i}`,
    node: `n-${i}`,
    used_by: i === 15 ? ["cage-01"] : [],
    exit: { state: "missing" },
  }));
  const attempted = new Set(["id-0:n-0:missing"]);
  const queue = selectEnsureExitQueue(many, attempted, 5);
  assert.equal(queue.length, 5);
  assert.equal(queue[0].proxy.id, "id-15");
  assert.ok(!queue.some(item => item.proxy.id === "id-0"));
});
