import assert from "node:assert/strict";
import test from "node:test";
import { AiFatalError, aiRecoverStep, parseAiDecision } from "./ai-assist.ts";

test("parseAiDecision validates strict JSON decisions and safe actions", () => {
  assert.equal(parseAiDecision(`{"decision":"already_satisfied","reason":"ok"}`).decision, "already_satisfied");
  assert.equal(parseAiDecision(`{"decision":"need_human","reason":"captcha"}`).decision, "need_human");
  const uc = parseAiDecision({
    decision: "need_user_choice",
    reason: "邮箱不存在",
    options: [
      { value: "reregister", label: "重新注册" },
      { value: "delete", label: "删除账号" },
    ],
  });
  assert.equal(uc.decision, "need_user_choice");
  assert.equal(uc.options.some(o => o.value === "reregister"), true);
  assert.equal(uc.options.some(o => o.value === "pause"), true);
  const rec = parseAiDecision({ decision: "recover_action", reason: "click retry", action: { kind: "click", x: 100, y: 200 } });
  assert.equal(rec.decision, "recover_action");
  assert.equal(rec.action.x, 100);
  assert.equal(parseAiDecision("not json").decision, "fatal");
});

test("aiRecoverStep executes action and hands control back when checkReady succeeds", async () => {
  let clicks = 0;
  let stage = 0;
  const cage = {
    mcp: {
      call: async tool => {
        if (tool === "browser_snapshot") {
          return { text: JSON.stringify({ url: stage ? "https://proton.me/ok" : "https://proton.me/err", title: "Test", elements: [] }) };
        }
        if (tool === "browser_screenshot") return { images: [] };
        if (tool === "browser_click") {
          clicks += 1;
          stage = 1;
          return { text: "{}" };
        }
        return { text: "{}" };
      },
    },
    ai: {
      chat: async () => ({
        json: { decision: "recover_action", reason: "点击重试", action: { kind: "click", x: 50, y: 80 } },
      }),
    },
    sleep: async () => {},
    artifact: async () => {},
  };
  const log = { info: () => {}, warn: () => {} };

  const res = await aiRecoverStep({
    cage,
    log,
    inst: { id: "i1", name: "i1" },
    tab: "t1",
    goal: "打开首页",
    expected: "URL 包含 /ok",
    errorText: "timeout",
    checkReady: snap => snap.url.includes("/ok"),
    cfg: { enabled: true, maxSteps: 3 },
  });

  assert.equal(clicks, 1);
  assert.equal(res.outcome, "recovered");
});

test("aiRecoverStep throws AiFatalError and saves artifact on unrecoverable fault", async () => {
  const savedArtifacts = [];
  const cage = {
    mcp: {
      call: async tool => {
        if (tool === "cage_call") return { text: JSON.stringify({ network_open: true }) };
        if (tool === "browser_snapshot") return { text: JSON.stringify({ url: "chrome-error://chromewebdata/", title: "ERR_PROXY_CONNECTION_FAILED", text: "无法访问此网站", elements: [] }) };
        return { images: [] };
      },
    },
    ai: {
      chat: async () => ({
        json: { decision: "fatal", category: "network_error", reason: "代理连接失败，无法访问目标站点" },
      }),
    },
    sleep: async () => {},
    artifact: async name => { savedArtifacts.push(name); },
  };
  const log = { info: () => {}, warn: () => {} };

  await assert.rejects(
    () =>
      aiRecoverStep({
        cage,
        log,
        inst: { id: "i1", name: "i1" },
        tab: "t1",
        goal: "打开登录页",
        expected: "显示登录表单",
        errorText: "超时",
        cfg: { enabled: true },
      }),
    err => err instanceof AiFatalError && err.category === "network_error",
  );
  assert.equal(savedArtifacts.length, 1);
});
