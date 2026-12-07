import assert from "node:assert/strict";
import test from "node:test";
import {
  filterAndSortNodes,
  isNodeCreatable,
  isNodeTestable,
  nodeExitUsers,
  nodeFilterCounts,
} from "./proxy-nodes-model.mjs";

const sampleNodes = [
  {
    id: "n-us-1",
    name: "US Alpha",
    type: "vless",
    source: "SubA",
    source_id: "sub-a",
    server: "us1.example.com",
    port: 443,
    used_by: ["Exit US 1"],
    exit_used_by: ["Exit US 1"],
  },
  {
    id: "n-jp-1",
    name: "JP Beta",
    type: "hysteria2",
    source: "SubB",
    source_id: "sub-b",
    server: "jp1.example.com",
    port: 35000,
    used_by: ["Relay JP"],
    exit_used_by: [],
  },
  {
    id: "n-sg-1",
    name: "SG Gamma",
    type: "trojan",
    source: "SubA",
    source_id: "sub-a",
    server: "sg1.example.com",
    port: 8443,
    relay_required: true,
  },
  {
    id: "n-hk-1",
    name: "HK Delta",
    type: "ss",
    source: "SubB",
    source_id: "sub-b",
    server: "hk1.example.com",
    port: 9000,
    blocked_reason: "unsupported cipher",
  },
];

test("node helpers and counts distinguish creatable, exit-used, relay-only, and problem nodes", () => {
  assert.deepEqual(nodeExitUsers(sampleNodes[0]), ["Exit US 1"]);
  assert.deepEqual(nodeExitUsers(sampleNodes[1]), []);
  assert.equal(isNodeCreatable(sampleNodes[0]), false);
  assert.equal(isNodeCreatable(sampleNodes[1]), true);
  assert.equal(isNodeCreatable(sampleNodes[2]), false);
  assert.equal(isNodeCreatable(sampleNodes[3]), false);

  assert.equal(isNodeTestable(sampleNodes[0]), true);
  assert.equal(isNodeTestable(sampleNodes[2]), true);
  assert.equal(isNodeTestable(sampleNodes[3]), false);

  assert.deepEqual(nodeFilterCounts(sampleNodes), {
    all: 4,
    free: 1,
    used: 1,
    problem: 2,
  });
});

test("filterAndSortNodes handles status, source, query, and sorting modes", () => {
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { statusFilter: "free" }).map(n => n.id),
    ["n-jp-1"],
  );
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { statusFilter: "used" }).map(n => n.id),
    ["n-us-1"],
  );
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { statusFilter: "problem" }).map(n => n.id),
    ["n-sg-1", "n-hk-1"],
  );
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { sourceFilter: "sub-b" }).map(n => n.id),
    ["n-jp-1", "n-hk-1"],
  );
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { query: "35000" }).map(n => n.id),
    ["n-jp-1"],
  );
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { query: "Relay JP" }).map(n => n.id),
    ["n-jp-1"],
  );

  // Region sort preserves original order.
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { sortBy: "region" }).map(n => n.id),
    ["n-us-1", "n-jp-1", "n-sg-1", "n-hk-1"],
  );

  // Name sort uses localeCompare.
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { sortBy: "name" }).map(n => n.id),
    ["n-hk-1", "n-jp-1", "n-sg-1", "n-us-1"],
  );

  // Protocol sort orders by type then name.
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { sortBy: "protocol" }).map(n => n.id),
    ["n-jp-1", "n-hk-1", "n-sg-1", "n-us-1"],
  );

  // Delay sort places measured nodes ascending before failed/unmeasured ones.
  const delays = {
    "n-us-1": { label: "180 ms", ms: 180 },
    "n-sg-1": { label: "失败" },
    "n-jp-1": { label: "42 ms", ms: 42 },
  };
  assert.deepEqual(
    filterAndSortNodes(sampleNodes, { sortBy: "delay", delays }).map(n => n.id),
    ["n-jp-1", "n-us-1", "n-hk-1", "n-sg-1"],
  );
});
