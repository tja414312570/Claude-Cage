import test from "node:test";
import assert from "node:assert/strict";
import { automate } from "./browser-automate.mjs";

function fake(replies = {}) {
  const calls = [];
  const cdp = async (method, params, sid) => {
    calls.push({ method, params, sid });
    const reply = replies[method];
    return typeof reply === "function" ? reply(params) : reply ?? {};
  };
  return { cdp, calls };
}

test("click moves, presses and releases at the point", async () => {
  const { cdp, calls } = fake();
  await automate(cdp, "s1", { op: "click", x: 10, y: 20 });
  assert.deepEqual(calls.map(c => c.params.type), ["mouseMoved", "mousePressed", "mouseReleased"]);
  assert.equal(calls[1].params.clickCount, 1);
  assert.ok(calls.every(c => c.sid === "s1"));
});

test("click rejects bad coordinates", async () => {
  const { cdp, calls } = fake();
  for (const point of [{ x: -1, y: 0 }, { x: "1", y: 0 }, { x: NaN, y: 0 }, { x: 1e9, y: 0 }, {}]) {
    await assert.rejects(automate(cdp, "s", { op: "click", ...point }));
  }
  assert.equal(calls.length, 0);
});

test("type inserts text and refuses empty or huge text", async () => {
  const { cdp, calls } = fake();
  await automate(cdp, "s", { op: "type", text: "你好" });
  assert.equal(calls[0].method, "Input.insertText");
  await assert.rejects(automate(cdp, "s", { op: "type", text: "" }));
  await assert.rejects(automate(cdp, "s", { op: "type", text: "x".repeat(9000) }));
  await assert.rejects(automate(cdp, "s", { op: "type", text: 5 }));
});

test("keys: named keys work, letters need ctrl and a known shortcut", async () => {
  const { cdp, calls } = fake();
  await automate(cdp, "s", { op: "key", key: "Enter" });
  assert.equal(calls[0].params.type, "keyDown");
  assert.equal(calls[0].params.text, "\r");
  await automate(cdp, "s", { op: "key", key: "a", modifiers: ["ctrl"] });
  assert.deepEqual(calls[2].params.commands, ["selectAll"]);
  await assert.rejects(automate(cdp, "s", { op: "key", key: "a" }));
  await assert.rejects(automate(cdp, "s", { op: "key", key: "w", modifiers: ["ctrl"] }));
  await assert.rejects(automate(cdp, "s", { op: "key", key: "F12" }));
  await assert.rejects(automate(cdp, "s", { op: "key", key: "toString" }));
  await assert.rejects(automate(cdp, "s", { op: "key", key: "Enter", modifiers: ["meta"] }));
});

test("scroll sends a wheel event within limits", async () => {
  const { cdp, calls } = fake();
  await automate(cdp, "s", { op: "scroll", deltaY: 300 });
  assert.equal(calls[0].params.type, "mouseWheel");
  await assert.rejects(automate(cdp, "s", { op: "scroll", deltaY: 99999 }));
});

test("screenshot retries at lower quality, then gives up", async () => {
  const sizes = [];
  const big = "x".repeat(800000);
  let n = 0;
  const { cdp } = fake({ "Page.captureScreenshot": p => { sizes.push(p.quality); return { data: n++ === 0 ? big : "ok" }; } });
  assert.deepEqual(await automate(cdp, "s", { op: "screenshot" }), { mime: "image/jpeg", data: "ok" });
  assert.deepEqual(sizes, [60, 30]);
  const huge = fake({ "Page.captureScreenshot": () => ({ data: big }) });
  await assert.rejects(automate(huge.cdp, "s", { op: "screenshot" }));
});

test("snapshot evaluates a fixed function and never caller code", async () => {
  const { cdp, calls } = fake({ "Runtime.evaluate": () => ({ result: { value: { url: "https://a.example", elements: [] } } }) });
  const out = await automate(cdp, "s", { op: "snapshot", expression: "document.cookie" });
  assert.equal(out.url, "https://a.example");
  assert.ok(!calls[0].params.expression.includes("document.cookie"));
  assert.ok(calls[0].params.expression.includes('type === "password"'));
  const failing = fake({ "Runtime.evaluate": () => ({ exceptionDetails: {} }) });
  await assert.rejects(automate(failing.cdp, "s", { op: "snapshot" }));
});

test("unknown operations are refused", async () => {
  await assert.rejects(automate(fake().cdp, "s", { op: "evaluate" }));
});
