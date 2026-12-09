import test from "node:test";
import assert from "node:assert/strict";
import { createStoreQueue } from "./batch.ts";
import {
  compactSessionBundle,
  deleteAccountSession,
  exportSiteSession,
  findRememberedProtonAccount,
  importSiteSession,
  loadAccountSession,
  saveAccountSession,
} from "./session-store.ts";

function makeFakeCage(opts = {}) {
  const backing = new Map(Object.entries(opts.store || {}));
  const mcpCalls = [];
  return {
    mcpCalls,
    store: {
      async get(k) {
        return backing.get(k);
      },
      async set(k, v) {
        backing.set(k, structuredClone(v));
      },
    },
    mcp: {
      async call(name, args) {
        mcpCalls.push({ name, args });
        if (opts.onCall) return await opts.onCall(name, args);
        return {};
      },
    },
  };
}

test("saveAccountSession isolates payloads in session_states and updates metadata timestamps on accounts", async () => {
  const cage = makeFakeCage({
    store: {
      accounts: [{ username: "alice01", email: "alice01@proton.me" }],
    },
  });
  const lock = createStoreQueue();
  const protonBundle = { version: 1, exportedAt: "2026-12-09T08:00:00Z", cookies: [{ name: "AUTH-1" }], origins: {} };
  const claudeBundle = { version: 1, exportedAt: "2026-12-09T08:01:00Z", cookies: [{ name: "sessionKey" }], origins: {} };

  await saveAccountSession(cage, lock, "Alice01", "proton", protonBundle);
  await saveAccountSession(cage, lock, "alice01", "claude", claudeBundle);

  assert.deepEqual(await loadAccountSession(cage, "ALICE01", "proton"), protonBundle);
  assert.deepEqual(await loadAccountSession(cage, "alice01", "claude"), claudeBundle);

  const accounts = await cage.store.get("accounts");
  assert.ok(accounts[0].proton_session_saved_at);
  assert.ok(accounts[0].claude_session_saved_at);
  assert.equal(accounts[0].session_states, undefined);

  await deleteAccountSession(cage, lock, "Alice01");
  assert.equal(await loadAccountSession(cage, "alice01", "proton"), null);
  assert.equal(await loadAccountSession(cage, "alice01", "claude"), null);
});

test("findRememberedProtonAccount matches account switcher cards and ignores Add/Forgot buttons", () => {
  const page = {
    elements: [
      { tag: "button", label: "Add Proton account", x: 100, y: 50 },
      { tag: "button", label: "アカウントを追加", x: 100, y: 90 },
      { tag: "button", label: "axyuge328888@proton.me", x: 200, y: 200 },
    ],
  };
  const hit = findRememberedProtonAccount(page, "axyuge328888@proton.me", "axyuge328888");
  assert.equal(hit?.x, 200);
  assert.equal(findRememberedProtonAccount(page, "other@proton.me", "other"), undefined);
});

test("exportSiteSession and importSiteSession gracefully fall back when browser.session-state is unsupported", async () => {
  const logs = [];
  const log = { info: m => logs.push(m), warn: m => logs.push(m) };
  const cage = makeFakeCage({
    onCall: async () => {
      throw new Error("404 Not Found");
    },
  });
  const inst = { id: "inst1", name: "日本-06" };
  assert.equal(await exportSiteSession(cage, log, inst, "tab1", "proton"), null);
  assert.equal(await importSiteSession(cage, log, inst, "tab1", { version: 1, exportedAt: "", cookies: [], origins: {} }), null);
  assert.equal(logs.length, 2);
});

test("compactSessionBundle strips unleash/UI caches and compacts legacy stored sessions on save", async () => {
  const legacyBig = {
    version: 1,
    exportedAt: "2026-12-09T08:00:00Z",
    cookies: [{ name: "AUTH-1" }],
    origins: {
      "https://mail.proton.me": {
        localStorage: {
          "unleash:repository:repo": "x".repeat(40000),
          "ps-1": "keep-session",
          "telemetry_dump": "y".repeat(9000),
        },
        sessionStorage: {},
      },
    },
  };
  const compactedProton = compactSessionBundle("proton", legacyBig);
  assert.equal(compactedProton.origins["https://mail.proton.me"].localStorage["ps-1"], "keep-session");
  assert.equal(compactedProton.origins["https://mail.proton.me"].localStorage["unleash:repository:repo"], undefined);
  assert.equal(compactedProton.origins["https://mail.proton.me"].localStorage.telemetry_dump, undefined);

  const compactedClaude = compactSessionBundle("claude", {
    version: 1,
    exportedAt: "2026-12-09T08:00:00Z",
    cookies: [{ name: "sessionKey", value: "sk-ant" }],
    origins: { "https://claude.ai": { localStorage: { huge: "z".repeat(50000) }, sessionStorage: {} } },
  });
  assert.deepEqual(compactedClaude.origins, {});

  const cage = makeFakeCage({
    store: {
      accounts: [{ username: "bob01" }],
      session_states: {
        legacy01: { proton: legacyBig },
      },
    },
  });
  await saveAccountSession(cage, createStoreQueue(), "bob01", "claude", {
    version: 1,
    exportedAt: "2026-12-09T08:01:00Z",
    cookies: [{ name: "sessionKey", value: "sk" }],
    origins: { "https://claude.ai": { localStorage: { bloat: "a".repeat(20000) }, sessionStorage: {} } },
  });
  const states = await cage.store.get("session_states");
  assert.equal(states.legacy01.proton.origins["https://mail.proton.me"].localStorage["unleash:repository:repo"], undefined);
  assert.deepEqual(states.bob01.claude.origins, {});
});
