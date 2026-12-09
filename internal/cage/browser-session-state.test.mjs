import test from "node:test";
import assert from "node:assert/strict";
import { browserSessionState } from "./browser-session-state.mjs";

test("export filters domain cookies, excludes partitioned cookies, and reads existing + background origins", async () => {
  const closed = [];
  const created = [];
  const stores = {
    "https://mail.proton.me": {
      ls: { "ps-1": '{"UID":"u1"}' },
      ss: { unlocked: "yes" },
    },
    "https://account.proton.me": {
      ls: { "ps-1": '{"UID":"uacc"}', ClientKey: "ck" },
      ss: {},
    },
  };
  const targetOriginBySession = new Map([
    ["sid-mail", "https://mail.proton.me"],
  ]);

  const cdp = async (method, params, sid) => {
    if (method === "Storage.getCookies") {
      return {
        cookies: [
          { name: "AUTH-1", value: "tok1", domain: "mail.proton.me", path: "/api/", secure: true, httpOnly: true, sameSite: "None", expires: 1999999999 },
          { name: "Session-Id", value: "sid1", domain: ".proton.me", path: "/", secure: true, httpOnly: true, sameSite: "None", expires: 1999999999 },
          { name: "PART", value: "p", domain: ".proton.me", path: "/", secure: true, partitionKey: "pk" },
          { name: "other", value: "o", domain: "example.com", path: "/", secure: true },
        ],
      };
    }
    if (method === "Target.createTarget") {
      const origin = new URL(params.url).origin;
      const targetId = `temp-${created.length + 1}`;
      created.push(params.url);
      targetOriginBySession.set(`sid-${targetId}`, origin);
      return { targetId };
    }
    if (method === "Target.attachToTarget") {
      return { sessionId: `sid-${params.targetId}` };
    }
    if (method === "Target.closeTarget") {
      closed.push(params.targetId);
      return {};
    }
    if (method === "Runtime.evaluate") {
      const origin = targetOriginBySession.get(sid);
      if (params.expression.includes("document.readyState")) {
        return { result: { value: JSON.stringify({ origin, ready: "complete" }) } };
      }
      return {
        result: {
          value: {
            origin,
            localStorage: stores[origin].ls,
            sessionStorage: stores[origin].ss,
          },
        },
      };
    }
    throw new Error(`unexpected CDP call ${method}`);
  };

  const targets = new Map([
    ["tab-mail", { targetId: "tab-mail", url: "https://mail.proton.me/u/1/inbox", incognito: false, login: false }],
  ]);
  const session = async id => (id === "tab-mail" ? "sid-mail" : `sid-${id}`);

  const bundle = await browserSessionState(
    cdp,
    session,
    targets,
    { targetId: "tab-mail", url: "https://mail.proton.me/u/1/inbox", login: false },
    { mode: "export", domains: ["proton.me"], origins: ["https://mail.proton.me", "https://account.proton.me"] },
  );

  assert.equal(bundle.version, 1);
  assert.equal(bundle.cookies.length, 2);
  assert.deepEqual(bundle.cookies.map(c => c.name), ["AUTH-1", "Session-Id"]);
  assert.deepEqual(bundle.origins["https://mail.proton.me"].localStorage, { "ps-1": '{"UID":"u1"}' });
  assert.deepEqual(bundle.origins["https://account.proton.me"].localStorage, { "ps-1": '{"UID":"uacc"}', ClientKey: "ck" });
  assert.deepEqual(created, ["https://account.proton.me/robots.txt"]);
  assert.deepEqual(closed, ["temp-1"]);
});

test("import restores cookies, skips expired cookies, writes sessionStorage onto caller tab when targetOrigin matches, and closes temp targets", async () => {
  const setCookiesCalls = [];
  const navigated = [];
  const closed = [];
  const written = [];
  const sessionOrigins = new Map([["sid-caller", "about:blank"]]);

  const cdp = async (method, params, sid) => {
    if (method === "Storage.setCookies") {
      setCookiesCalls.push(params.cookies);
      return {};
    }
    if (method === "Page.navigate") {
      navigated.push({ sid, url: params.url });
      sessionOrigins.set(sid, new URL(params.url).origin);
      return {};
    }
    if (method === "Target.createTarget") {
      const targetId = "temp-acc";
      sessionOrigins.set(`sid-${targetId}`, new URL(params.url).origin);
      return { targetId };
    }
    if (method === "Target.attachToTarget") {
      return { sessionId: `sid-${params.targetId}` };
    }
    if (method === "Target.closeTarget") {
      closed.push(params.targetId);
      return {};
    }
    if (method === "Runtime.evaluate") {
      const origin = sessionOrigins.get(sid);
      if (params.expression.includes("document.readyState")) {
        return { result: { value: JSON.stringify({ origin, ready: "complete" }) } };
      }
      written.push({ sid, origin });
      return { result: { value: { origin, lsCount: 1, ssCount: sid === "sid-caller" ? 1 : 0 } } };
    }
    throw new Error(`unexpected CDP call ${method}`);
  };

  const res = await browserSessionState(
    cdp,
    async () => "sid-caller",
    new Map(),
    { targetId: "tab-caller", url: "about:blank", login: false },
    {
      mode: "import",
      targetOrigin: "https://mail.proton.me",
      state: {
        cookies: [
          { name: "AUTH-1", value: "live", domain: "mail.proton.me", path: "/api/", secure: true, httpOnly: true, expires: Math.floor(Date.now() / 1000) + 3600 },
          { name: "EXPIRED", value: "old", domain: "mail.proton.me", path: "/", secure: true, expires: 1000 },
          { name: "PART", value: "p", domain: ".proton.me", path: "/", secure: true, partitionKey: "pk" },
        ],
        origins: {
          "https://account.proton.me": { localStorage: { "ps-1": "a" }, sessionStorage: {} },
          "https://mail.proton.me": { localStorage: { "ps-1": "m" }, sessionStorage: { s: "1" } },
        },
      },
    },
  );

  assert.equal(res.ok, true);
  assert.equal(res.cookies, 1);
  assert.equal(setCookiesCalls.length, 1);
  assert.equal(setCookiesCalls[0][0].name, "AUTH-1");
  assert.deepEqual(navigated, [
    { sid: "sid-caller", url: "https://mail.proton.me/robots.txt" },
    { sid: "sid-caller", url: "https://mail.proton.me/" },
  ]);
  assert.deepEqual(closed, ["temp-acc"]);
  assert.ok(written.some(w => w.sid === "sid-caller" && w.origin === "https://mail.proton.me"));
});

test("propagates Runtime.evaluate exceptionDetails and marks temp tabs background + excluded", async () => {
  const exclusions = new Set();
  const created = [];
  const cdp = async (method, params) => {
    if (method === "Storage.setCookies") return {};
    if (method === "Target.createTarget") {
      created.push(params);
      return { targetId: "temp-bg-1" };
    }
    if (method === "Target.attachToTarget") {
      assert.ok(exclusions.has("temp-bg-1"));
      return { sessionId: "sid-bg-1" };
    }
    if (method === "Target.closeTarget") return {};
    if (method === "Runtime.evaluate") {
      if (params.expression.includes("document.readyState")) {
        return { result: { value: JSON.stringify({ origin: "https://account.proton.me", ready: "complete" }) } };
      }
      return {
        exceptionDetails: {
          text: "Uncaught",
          exception: { description: "SecurityError: storage blocked" },
        },
      };
    }
    throw new Error(`unexpected ${method}`);
  };
  await assert.rejects(
    browserSessionState(
      cdp,
      async () => "sid-main",
      new Map(),
      { targetId: "t1", url: "about:blank", login: false },
      {
        mode: "import",
        state: {
          cookies: [],
          origins: { "https://account.proton.me": { localStorage: { k: "v" }, sessionStorage: {} } },
        },
      },
      exclusions,
    ),
    /SecurityError: storage blocked/,
  );
  assert.equal(created[0].background, true);
  assert.equal(exclusions.size, 0);
});

test("rejects login tabs and invalid mode or origins", async () => {
  await assert.rejects(
    browserSessionState(async () => ({}), async () => "s", new Map(), { targetId: "t1", login: true }, { mode: "export" }),
    /当前标签不可管理会话状态/,
  );
  await assert.rejects(
    browserSessionState(async () => ({}), async () => "s", new Map(), { targetId: "t1", login: false }, { mode: "bogus" }),
    /mode 必须为 export 或 import/,
  );
  await assert.rejects(
    browserSessionState(async () => ({}), async () => "s", new Map(), { targetId: "t1", login: false }, { mode: "export", domains: ["proton.me"], origins: ["ftp://bad.test"] }),
    /http 或 https/,
  );
  await assert.rejects(
    browserSessionState(async () => ({}), async () => "s", new Map(), { targetId: "t1", login: false }, { mode: "export", domains: ["com"] }),
    /目标域名格式无效/,
  );
});
