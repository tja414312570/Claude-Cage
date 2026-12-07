import test from "node:test";
import assert from "node:assert/strict";
import { createHubTransport } from "./hub/api.mjs";

const response = (status, hub = "same-hub", recovery = "") => new Response(null, {
  status, headers: { "X-Cage-Hub-ID": hub, "X-Cage-Recovery": recovery },
});

test("concurrent calls share session renewal and send a rejected mutation only once to its handler", async () => {
  let session = true;
  let renewals = 0;
  let changes = 0;
  let unblock;
  const lateResponse = new Promise(resolve => { unblock = resolve; });
  const client = createHubTransport(async (path, options) => {
    if (path === "/") {
      assert.equal(options.method, "HEAD");
      assert.equal(options.headers["X-Cage-Hub-ID"], "same-hub");
      session = true;
      renewals++;
      return response(200);
    }
    if (!session) {
      if (path === "/api/late") await lateResponse;
      return response(401, "same-hub", "hub-session");
    }
    if (options.method === "POST") changes++;
    return response(200);
  });
  await client.request("/hub", { method: "GET" });
  session = false;
  const query = client.request("/late", { method: "GET" });
  const results = await Promise.all([client.request("/hub", { method: "GET" }), client.request("/instances", { method: "POST", body: "{}" })]);
  unblock();
  assert.equal((await query).status, 200);
  assert.deepEqual(results.map(result => result.status), [200, 200]);
  assert.equal(renewals, 1);
  assert.equal(changes, 1);
});

test("handler authentication failures and transport errors do not replay mutations", async () => {
  let sends = 0;
  const client = createHubTransport(async (path) => {
    sends++;
    assert.notEqual(path, "/");
    if (path.endsWith("uncertain")) throw new TypeError("network error");
    return response(401);
  });
  assert.equal((await client.request("/business", { method: "POST" })).status, 401);
  await assert.rejects(client.request("/uncertain", { method: "POST" }));
  assert.equal(sends, 2);
});

test("a different Hub on the same origin cannot renew for an existing window", async () => {
  let calls = 0;
  const client = createHubTransport(async (path, options) => {
    calls++;
    if (calls === 1) return response(200);
    assert.equal(options.headers["X-Cage-Hub-ID"], "same-hub");
    if (path === "/") return response(409, "different-hub");
    return response(401, "same-hub", "hub-session");
  });
  await client.request("/hub", { method: "GET" });
  await assert.rejects(client.request("/instances", { method: "POST" }));
  assert.equal(calls, 3);
});

test("repeated middleware rejection stops after one renewal", async () => {
  let renewals = 0;
  const client = createHubTransport(async path => {
    if (path === "/") {
      renewals++;
      return response(200);
    }
    return response(401, "same-hub", "hub-session");
  });
  await assert.rejects(client.request("/instances", { method: "GET" }));
  assert.equal(renewals, 1);
});
