import assert from "node:assert/strict";
import test from "node:test";
import { AiFatalError, AiPermissionManager, aiRecoverStep, parseAiDecision } from "./ai-assist.ts";
import { buildTaskContext, createAccountAppTools } from "./ai-app-tools.ts";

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

test("aiRecoverStep user retry reloads page (F5) and returns retry_step instead of re-calling AI immediately", async () => {
  const keys = [];
  let aiCalls = 0;
  const cage = {
    mcp: {
      call: async (tool, args) => {
        if (tool === "browser_snapshot") return { text: JSON.stringify({ url: "https://claude.ai/onboarding", title: "Loading", elements: [] }) };
        if (tool === "browser_key") { keys.push(args.key); return { text: "{}" }; }
        return { images: [] };
      },
    },
    ai: {
      chat: async () => {
        aiCalls += 1;
        return { json: { decision: "fatal", category: "network_error", reason: "页面未加载" } };
      },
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
    goal: "引导页",
    expected: "显示控件",
    errorText: "empty",
    cfg: { enabled: true, maxSteps: 4 },
    onEscalateToUser: async () => "retry",
  });

  assert.equal(aiCalls, 1);
  assert.deepEqual(keys, ["F5"]);
  assert.equal(res.outcome, "retry_step");
});

test("aiRecoverStep passes task_context, executes multi-turn MCP + App tool_calls, and runs dynamic ask_user action", async () => {
  const seenPrompts = [];
  const typedValues = [];
  let stage = "need_cred";
  const storeMap = new Map();
  const cage = {
    store: {
      async get(k) { return storeMap.get(k); },
      async set(k, v) { storeMap.set(k, v); },
    },
    mcp: {
      tools: async () => [
        { name: "browser_snapshot", description: "snap", read_only: true },
        { name: "instance_restart", description: "restart vm", destructive: false },
      ],
      call: async (tool, args) => {
        if (tool === "browser_snapshot") {
          const url = stage === "done" ? "https://claude.ai/new" : "https://claude.ai/login";
          return { text: JSON.stringify({ url, title: "Claude", elements: [] }) };
        }
        if (tool === "browser_type") {
          typedValues.push(args.text);
          return { text: "{}" };
        }
        if (tool === "browser_key" && args.key === "F5") {
          stage = "done";
          return { text: "{}" };
        }
        return { text: "{}" };
      },
    },
    ai: {
      chat: async ({ messages }) => {
        seenPrompts.push(messages);
        const turn = seenPrompts.length;
        if (turn === 1) {
          return {
            json: {
              decision: "tool_calls",
              reason: "先用 app_fill_credential 填入账号邮箱",
              calls: [{ tool: "app_fill_credential", args: { field: "email", x: 100, y: 200 } }],
            },
          };
        }
        return {
          json: {
            decision: "ask_user",
            reason: "需要确认是否刷新重试",
            options: [
              {
                value: "custom_reload",
                label: "刷新页面并继续恢复",
                description: "发送 F5 刷新后继续检测",
                action: { kind: "agent_tools", steps: [{ tool: "browser_key", args: { key: "F5" } }], then: "continue_agent" },
              },
            ],
          },
        };
      },
    },
    sleep: async () => {},
    artifact: async () => {},
  };
  const log = { info: () => {}, warn: () => {} };
  const appTools = createAccountAppTools({
    cage,
    log,
    inst: { id: "i1", name: "日本-06" },
    defaultTab: "t1",
    username: "alice01",
    getAccount: async () => ({ username: "alice01", email: "alice01@proton.me", password: "secret-pw" }),
  });

  const res = await aiRecoverStep({
    cage,
    log,
    inst: { id: "i1", name: "日本-06", exit_ip: "1.2.3.4" },
    tab: "t1",
    goal: "登录 Claude",
    expected: "进入 /new",
    errorText: "停在登录页",
    checkReady: s => s.url.includes("/new"),
    cfg: { enabled: true, maxSteps: 5 },
    taskContext: buildTaskContext({
      action: "check-accounts",
      stepName: "claude_login",
      account: { username: "alice01", password: "secret-pw" },
    }),
    appTools,
    onEscalateToUser: async () => "custom_reload",
  });

  assert.equal(res.outcome, "recovered");
  assert.deepEqual(typedValues, ["alice01@proton.me"]);
  const firstUserMsg = JSON.parse(seenPrompts[0][1].content);
  assert.equal(firstUserMsg.task_context.action, "check-accounts");
  assert.equal(firstUserMsg.task_context.account.password, undefined);
  assert.equal(firstUserMsg.task_context.account.has_password, true);
  assert.ok(firstUserMsg.tools_catalog.some(t => t.name === "app_fill_credential"));
  assert.ok(firstUserMsg.tools_catalog.some(t => t.name === "instance_restart"));
});

test("AiPermissionManager enforces 6-way authorization scopes for destructive and sensitive tools", async () => {
  const storeMap = new Map();
  const cage = {
    store: {
      async get(k) { return storeMap.get(k); },
      async set(k, v) { storeMap.set(k, { ...v }); },
    },
  };
  const prompts = [];
  let nextReply = "deny_once";
  const mgr = new AiPermissionManager({
    cage,
    log: { info: () => {}, warn: () => {} },
    onPrompt: async req => {
      prompts.push(req.tool);
      return nextReply;
    },
  });

  const delTool = { name: "app_delete_account", description: "delete", risk: "destructive", source: "app", execute: async () => {} };
  const cleanTool = { name: "app_clean_instance", description: "clean", risk: "sensitive", source: "app", execute: async () => {} };
  const readTool = { name: "app_get_account", description: "read", risk: "read", source: "app", execute: async () => {} };

  // Read tool is auto-trusted without prompt
  assert.equal((await mgr.authorize(readTool, {})).allowed, true);
  assert.equal(prompts.length, 0);

  // Destructive tool prompts and respects deny_once, then allow_run caches for this run
  nextReply = "deny_once";
  assert.equal((await mgr.authorize(delTool, {})).allowed, false);
  nextReply = "allow_run";
  assert.equal((await mgr.authorize(delTool, {})).allowed, true);
  assert.equal((await mgr.authorize(delTool, {})).allowed, true);
  assert.equal(prompts.filter(x => x === "app_delete_account").length, 2);

  // Sensitive tool with deny_forever persists in cage.store and blocks across new AiPermissionManager instances
  nextReply = "deny_forever";
  assert.equal((await mgr.authorize(cleanTool, {})).allowed, false);
  const mgr2 = new AiPermissionManager({ cage, log: { info: () => {}, warn: () => {} }, onPrompt: async () => "allow_once" });
  const blocked = await mgr2.authorize(cleanTool, {});
  assert.equal(blocked.allowed, false);
  assert.equal(blocked.scope, "deny_forever");
});

test("parseAiDecision parses handoff_step, record_and_skip, and ask_user rich fields", () => {
  const handoff = parseAiDecision({
    decision: "handoff_step",
    reason: "已完成步骤1-3，交还步骤4",
    resume_at_step: "extract_session_key",
    state_patch: { proton_status: "正常" },
  });
  assert.equal(handoff.decision, "handoff_step");
  assert.equal(handoff.resumeAtStep, "extract_session_key");
  assert.equal(handoff.statePatch.proton_status, "正常");

  const skip = parseAiDecision({
    decision: "record_and_skip",
    reason: "账号已封禁",
    status: "failed",
    fault_category: "account_banned",
    detail: "Claude 提示 Account suspended",
  });
  assert.equal(skip.decision, "record_and_skip");
  assert.equal(skip.faultCategory, "account_banned");
  assert.equal(skip.detail, "Claude 提示 Account suspended");

  const ask = parseAiDecision({
    decision: "ask_user",
    reason: "需要人工补充信息",
    markdown: "## 请填写",
    fields: [
      { name: "code", label: "验证码", type: "text", required: true },
      { name: "bad", label: "无效类型", type: "script" },
    ],
    options: [{ value: "submit", label: "提交", action: { kind: "hand_back_script" } }],
  });
  assert.equal(ask.decision, "ask_user");
  assert.equal(ask.markdown, "## 请填写");
  assert.equal(ask.fields.length, 1);
  assert.equal(ask.fields[0].name, "code");
});

test("aiRecoverStep preserves system prompt when userPrompt is provided and loops on rich form reply", async () => {
  const recordedMessages = [];
  const escalated = [];
  let chatCalls = 0;
  const cage = {
    sleep: async () => {},
    mcp: {
      tools: async () => [],
      call: async name => {
        if (name === "browser_snapshot") return { url: "https://claude.ai/login", title: "Claude", text: "Need code", elements: [] };
        if (name === "browser_screenshot") return { images: [] };
        return {};
      },
    },
    ai: {
      chat: async ({ messages }) => {
        chatCalls += 1;
        recordedMessages.push(JSON.parse(JSON.stringify(messages)));
        if (chatCalls === 1) {
          return {
            json: {
              decision: "ask_user",
              reason: "需要验证码",
              markdown: "**请输入收到的验证码**",
              fields: [{ name: "otp", label: "验证码", type: "text", required: true }],
              options: [],
            },
          };
        }
        return {
          json: {
            decision: "handoff_step",
            reason: "已收到表单并完成验证，交还第4步",
            resume_at_step: "extract_session_key",
            state_patch: { claude_status: "正常" },
          },
        };
      },
    },
    artifact: async () => {},
    store: { get: async () => ({}), set: async () => {} },
  };

  const res = await aiRecoverStep({
    cage,
    log: { info: () => {}, warn: () => {} },
    inst: { id: "i1", name: "日本-04" },
    tab: "tab-1",
    goal: "登录 Claude",
    expected: "进入聊天页",
    errorText: "等待验证码",
    cfg: { enabled: true, maxSteps: 4 },
    userPrompt: "我要睡觉了，能做的就做，不能做的直接跳过",
    taskContext: {
      action: "check-accounts",
      stepName: "claude_login",
      pipelineSteps: ["proton_login", "claude_login", "extract_session_key"],
      currentStep: "claude_login",
    },
    onEscalateToUser: async info => {
      escalated.push(info);
      return JSON.stringify({ option: "", fields: { otp: "654321" }, text: "请用这个验证码继续" });
    },
  });

  assert.equal(chatCalls, 2);
  assert.equal(escalated.length, 1);
  assert.equal(escalated[0].markdown, "**请输入收到的验证码**");
  assert.equal(escalated[0].fields[0].name, "otp");
  // System prompt at messages[0] must remain untouched; userPrompt goes into user observation
  assert.equal(recordedMessages[0][0].role, "system");
  assert.ok(!recordedMessages[0][0].content.includes("我要睡觉了"));
  assert.ok(recordedMessages[0][1].content.includes("我要睡觉了"));
  assert.ok(recordedMessages[0][1].content.includes("extract_session_key"));
  // Second chat turn received the user's structured form & follow-up text
  assert.ok(recordedMessages[1][3].content.includes("654321"));
  assert.ok(recordedMessages[1][3].content.includes("请用这个验证码继续"));
  assert.equal(res.outcome, "handoff_step");
  assert.equal(res.resumeAtStep, "extract_session_key");
  assert.equal(res.statePatch.claude_status, "正常");
});

test("aiRecoverStep returns record_and_skip when AI decides to record failure and skip", async () => {
  const cage = {
    sleep: async () => {},
    mcp: {
      tools: async () => [],
      call: async name => {
        if (name === "browser_snapshot") return { url: "https://claude.ai/", title: "Suspended", text: "Account suspended", elements: [] };
        if (name === "browser_screenshot") return { images: [] };
        return {};
      },
    },
    ai: {
      chat: async () => ({
        json: {
          decision: "record_and_skip",
          reason: "账号已被封禁，按无人值守策略跳过",
          status: "failed",
          fault_category: "account_banned",
          detail: "Account suspended",
        },
      }),
    },
    artifact: async () => {},
  };

  const res = await aiRecoverStep({
    cage,
    log: { info: () => {}, warn: () => {} },
    inst: { id: "i1", name: "日本-04" },
    tab: "tab-1",
    goal: "检查 Claude",
    expected: "正常进入",
    errorText: "封禁",
    cfg: { enabled: true, maxSteps: 3 },
    userPrompt: "遇到封禁直接记录并跳过",
  });

  assert.equal(res.outcome, "record_and_skip");
  assert.equal(res.faultCategory, "account_banned");
  assert.equal(res.detail, "Account suspended");
});

test("aiRecoverStep preserves task_context after step 1 network recovery and separates userTurns from maxSteps", async () => {
  const chats = [];
  let snapCount = 0;
  let userTurn = 0;
  const cage = {
    sleep: async () => {},
    mcp: {
      tools: async () => [],
      call: async name => {
        if (name === "browser_snapshot") {
          snapCount += 1;
          if (snapCount === 1) {
            return { url: "chrome-error://chromewebdata/", title: "ERR_CONNECTION_TIMED_OUT", text: "ERR_CONNECTION_TIMED_OUT", elements: [] };
          }
          return { url: "https://claude.ai/login", title: "Claude", text: "Need follow up", elements: [] };
        }
        if (name === "browser_screenshot") return { images: [] };
        return {};
      },
    },
    ai: {
      chat: async ({ messages }) => {
        chats.push(JSON.parse(JSON.stringify(messages)));
        if (chats.length <= 3) {
          return {
            json: {
              decision: "ask_user",
              reason: `需要用户第 ${chats.length} 次确认`,
              options: [],
            },
          };
        }
        return { json: { decision: "already_satisfied", reason: "交互完成" } };
      },
    },
    artifact: async () => {},
  };

  const res = await aiRecoverStep({
    cage,
    log: { info: () => {}, warn: () => {} },
    inst: { id: "i1", name: "日本-04", proxy: "p1" },
    tab: "tab-1",
    goal: "测试网络恢复与多轮交互",
    expected: "进入 Claude",
    errorText: "超时",
    cfg: { enabled: true, maxSteps: 2 },
    userPrompt: "优先尝试继续",
    taskContext: { action: "check-accounts", stepName: "claude_login", pipelineSteps: ["proton_login", "claude_login"] },
    onEscalateToUser: async () => {
      userTurn += 1;
      return JSON.stringify({ option: "", text: `补充信息 #${userTurn}` });
    },
  });

  // Step 1 network restore continued before any AI chat call; first AI chat call still carries full task_context + user_instructions + tools_catalog!
  assert.ok(chats[0][1].content.includes("优先尝试继续"));
  assert.ok(chats[0][1].content.includes("tools_catalog"));
  // Even with maxSteps=2, 3 user Q&A turns completed without hitting ai_exhausted!
  assert.equal(chats.length, 4);
  assert.equal(res.outcome, "recovered");
});
