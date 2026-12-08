import test from "node:test";
import assert from "node:assert/strict";
import {
  clearPendingTray,
  isModalMinimized,
  listMinimizedModals,
  minimizeModal,
  restoreModal,
  syncMinimizedKeys,
} from "./pending-tray.mjs";

test("pending-tray minimizes, restores, and prunes stale modal items", () => {
  clearPendingTray();
  assert.equal(listMinimizedModals().length, 0);

  minimizeModal("browser_action", "run1:q1", "需要人工操作", "一键自动化 · 日本-10");
  minimizeModal("authz", "auth1", "权限审批请求", "MCP · browser_open");
  assert.equal(isModalMinimized("browser_action", "run1:q1"), true);
  assert.equal(isModalMinimized("authz", "auth1"), true);
  assert.equal(listMinimizedModals().length, 2);

  // Restoring browser_action removes only that entry.
  restoreModal("browser_action", "run1:q1");
  assert.equal(isModalMinimized("browser_action", "run1:q1"), false);
  assert.equal(isModalMinimized("authz", "auth1"), true);

  // Pruning stale authz keys removes auth1 when it is no longer pending.
  syncMinimizedKeys("authz", []);
  assert.equal(isModalMinimized("authz", "auth1"), false);
  assert.equal(listMinimizedModals().length, 0);
});
