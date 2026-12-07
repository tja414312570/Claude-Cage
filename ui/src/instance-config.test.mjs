import test from "node:test";
import assert from "node:assert/strict";
import {
  browserStartupTarget,
  initialInstanceSidebarCollapsed,
} from "./instance-config.mjs";

test("each lightweight window starts with its sidebar closed, even with a legacy preference", () => {
  assert.equal(initialInstanceSidebarCollapsed({ preset: "browser" }, undefined), true);
  assert.equal(initialInstanceSidebarCollapsed({ preset: "browser" }, false), true);
  assert.equal(initialInstanceSidebarCollapsed({ preset: "workbench" }, false), false);
  assert.equal(initialInstanceSidebarCollapsed({ preset: "workbench" }, true), true);
  assert.equal(initialInstanceSidebarCollapsed({ preset: "custom" }, undefined), false);
});

test("browser startup waits for the guest tab list before creating a page", () => {
  assert.equal(browserStartupTarget({}, "terminal:1"), null);
  assert.deepEqual(browserStartupTarget({ tabs: [] }, "terminal:1"), { id: undefined });
});

test("browser startup restores an existing page instead of a terminal or settings page", () => {
  const tabs = [{ id: "settings", kind: "browser-settings" }, { id: "a", kind: "web" }, { id: "b", kind: "web" }];
  assert.deepEqual(browserStartupTarget({ tabs, active: "a" }, "b"), { id: "b" });
  assert.deepEqual(browserStartupTarget({ tabs, active: "a" }, "b", true), { id: "a" });
  assert.deepEqual(browserStartupTarget({ tabs, active: "b" }, "terminal:1"), { id: "b" });
  assert.deepEqual(browserStartupTarget({ tabs, active: "settings" }, "settings"), { id: "a" });
  assert.deepEqual(browserStartupTarget({ tabs: [tabs[0]], active: "settings" }, ""), { id: undefined });
});
