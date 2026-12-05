import assert from "node:assert/strict";
import test from "node:test";
import { baseSetupVisible } from "./hub/setup-state.mjs";

test("base setup is automatic only for a fresh Hub, or when explicitly opened", () => {
  const fresh = { base_ready: false, has_environment: false };
  const legacy = { base_ready: false, has_environment: true };
  const ready = { base_ready: true, has_environment: true };
  assert.equal(baseSetupVisible(fresh, false, false), true);
  assert.equal(baseSetupVisible(legacy, false, false), false);
  assert.equal(baseSetupVisible(legacy, false, true), true);
  assert.equal(baseSetupVisible(legacy, true, true), false);
  assert.equal(baseSetupVisible(ready, false, true), false);
  assert.equal(baseSetupVisible(null, false, true), false);
});
