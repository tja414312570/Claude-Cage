import { actMcp, callMcp, ensureInstanceInternetOpen, isNetworkErrorPage } from "./browser-env.ts";

export interface AiAssistConfig {
  enabled: boolean;
  provider?: string;
  maxSteps?: number;
}

export class AiFatalError extends Error {
  category: string;
  artifact?: string;
  constructor(message: string, category = "ai_fatal", artifact?: string) {
    super(message);
    this.name = "AiFatalError";
    this.category = category;
    this.artifact = artifact;
  }
}

export interface AiChoiceOption {
  value: string;
  label: string;
  description?: string;
}

export interface AiDecision {
  decision: "already_satisfied" | "recover_action" | "need_human" | "need_user_choice" | "fatal";
  reason: string;
  category?: string;
  options?: AiChoiceOption[];
  action?: {
    kind: "click" | "type" | "key" | "navigate" | "reload" | "scroll" | "wait";
    x?: number;
    y?: number;
    text?: string;
    key?: string;
    url?: string;
    deltaY?: number;
    ms?: number;
  };
}

const VALID_CHOICE_VALUES = new Set(["reregister", "delete", "skip", "retry", "pause"]);

export function defaultUserOptions(): AiChoiceOption[] {
  return [
    { value: "retry", label: "重试当前步骤", description: "再尝试一次刚才失败的操作" },
    { value: "reregister", label: "重新注册此账号", description: "清空当前浏览器并按原账号密码重走注册" },
    { value: "skip", label: "标记跳过此账号", description: "保留记录但跳过继续处理，推进下一个账号" },
    { value: "delete", label: "删除此账号记录", description: "从账号管理中移除这条失效记录" },
    { value: "pause", label: "仅暂停此实例任务", description: "保存现场并停用当前实例，其他并发实例继续运行" },
  ];
}

export function parseAiDecision(raw: any): AiDecision {
  let obj = raw;
  if (typeof raw === "string") {
    const trimmed = raw.trim().replace(/^```json\s*/i, "").replace(/^```/, "").replace(/```$/, "").trim();
    try {
      obj = JSON.parse(trimmed);
    } catch {
      return { decision: "fatal", category: "invalid_ai_reply", reason: `AI 返回了无法解析的内容：${trimmed.slice(0, 120)}` };
    }
  }
  if (!obj || typeof obj !== "object") {
    return { decision: "fatal", category: "invalid_ai_reply", reason: "AI 没有返回结构化决策" };
  }
  const kind = String(obj.decision || "");
  const reason = String(obj.reason || "未说明原因").slice(0, 300);
  const category = obj.category ? String(obj.category).slice(0, 60) : undefined;
  if (kind === "already_satisfied" || kind === "need_human" || kind === "fatal") {
    return { decision: kind, reason, category };
  }
  if (kind === "need_user_choice") {
    const rawOpts = Array.isArray(obj.options) ? obj.options : [];
    const options: AiChoiceOption[] = [];
    const seen = new Set<string>();
    for (const item of rawOpts) {
      const value = String(item?.value || "").trim();
      const label = String(item?.label || "").trim();
      if (!VALID_CHOICE_VALUES.has(value) || !label || seen.has(value)) continue;
      seen.add(value);
      options.push({
        value,
        label: label.slice(0, 40),
        description: item?.description ? String(item.description).slice(0, 120) : undefined,
      });
    }
    if (!seen.has("pause")) {
      options.push({ value: "pause", label: "仅暂停此实例任务", description: "停止本实例当前账号，其他并发实例继续运行" });
    }
    return { decision: "need_user_choice", reason, category, options: options.length ? options : defaultUserOptions() };
  }
  if (kind === "recover_action" && obj.action && typeof obj.action === "object") {
    const ak = String(obj.action.kind || "");
    if (["click", "type", "key", "navigate", "reload", "scroll", "wait"].includes(ak)) {
      return {
        decision: "recover_action",
        reason,
        category,
        action: {
          kind: ak as any,
          x: typeof obj.action.x === "number" ? obj.action.x : undefined,
          y: typeof obj.action.y === "number" ? obj.action.y : undefined,
          text: typeof obj.action.text === "string" ? obj.action.text : undefined,
          key: typeof obj.action.key === "string" ? obj.action.key : undefined,
          url: typeof obj.action.url === "string" ? obj.action.url : undefined,
          deltaY: typeof obj.action.deltaY === "number" ? obj.action.deltaY : undefined,
          ms: typeof obj.action.ms === "number" ? obj.action.ms : undefined,
        },
      };
    }
  }
  return { decision: "fatal", category: "invalid_ai_action", reason: `AI 返回了不支持的动作：${JSON.stringify(obj).slice(0, 140)}` };
}

function summarizeControls(snap: any) {
  return ((snap?.elements || []) as any[])
    .filter((e: any) => !e.secret)
    .slice(0, 40)
    .map((e: any) => ({
      tag: e.tag,
      type: e.type || undefined,
      label: String(e.label || "").slice(0, 80),
      href: e.href ? String(e.href).slice(0, 120) : undefined,
      x: Math.round(Number(e.x || 0)),
      y: Math.round(Number(e.y || 0)),
    }));
}

function extractImageDataUrl(img: any): string {
  if (!img) return "";
  if (typeof img === "string") {
    return img.startsWith("data:") ? img : `data:image/jpeg;base64,${img}`;
  }
  if (typeof img?.data === "string" && img.data) {
    const mime = img.mimeType || img.mime || "image/jpeg";
    return img.data.startsWith("data:") ? img.data : `data:${mime};base64,${img.data}`;
  }
  return "";
}

const SYSTEM_PROMPT = `你是自动化流程异常诊断助手。自动化脚本在某一步未达到预期页面状态，请你根据当前步骤目标、期望页面、页面快照（DOM 控件含坐标）及截图（如有），给出严格 JSON 决策：
只输出合法 JSON 对象，字段如下：
{
  "decision": "already_satisfied" | "recover_action" | "need_human" | "need_user_choice" | "fatal",
  "reason": "简短中文原因",
  "category": "仅 fatal 或 need_user_choice 时可选填，如 account_not_exist / network_error / account_banned / blocked / site_down / unknown_page",
  "options": [
    { "value": "reregister | delete | skip | retry | pause", "label": "选项标题", "description": "选项说明" }
  ],
  "action": {
    "kind": "click" | "type" | "key" | "navigate" | "reload" | "scroll" | "wait",
    "x": 0,
    "y": 0,
    "text": "...",
    "key": "Enter",
    "url": "https://...",
    "deltaY": 300,
    "ms": 3000
  }
}
规则：
1. 若看到人机验证、CAPTCHA、Cloudflare Turnstile、Arkose、滑块或图形验证，必须返回 "need_human"，绝不要尝试点击或绕过验证码。
2. 若页面已经是目标预期（例如文案略有变化但实质已到位），返回 "already_satisfied"。
3. 若可以通过 1 次导航、关闭弹窗、重试按钮、刷新或点击进入预期页面，返回 "recover_action" 与具体坐标/参数。
4. 若属于需要用户做策略决策的问题（例如邮箱不存在、账号已被封禁、表单异常等可选「重新注册 / 删除记录 / 跳过 / 重试 / 暂停」的场景），返回 "need_user_choice" 并在 options 中列出最相关的 2-5 个选项（value 仅能从 "reregister", "delete", "skip", "retry", "pause" 中选择）。
5. 若遇到断网、代理不可用、端口拒绝连接或明确无法继续的硬件/系统级故障，返回 "fatal" 并说明清晰中文故障原因。`;

export interface AiRecoverParams {
  cage: any;
  log: any;
  inst: any;
  tab: string;
  goal: string;
  expected: string;
  errorText: string;
  checkReady?: (snap: any) => boolean;
  cfg: AiAssistConfig;
  history?: string[];
  onEscalateToUser?: (info: { reason: string; category: string; options: AiChoiceOption[]; snapshot: any }) => Promise<string>;
}

export async function aiRecoverStep(params: AiRecoverParams): Promise<
  | { outcome: "recovered"; snapshot: any; stepsUsed: number }
  | { outcome: "need_human"; reason: string; snapshot: any }
  | { outcome: "user_choice"; choice: string; reason: string; snapshot: any }
> {
  const { cage, log, inst, tab, goal, expected, errorText, checkReady, cfg, history = [], onEscalateToUser } = params;
  if (!cfg.enabled) {
    throw new Error(errorText);
  }
  const maxSteps = Math.max(1, Math.min(6, cfg.maxSteps ?? 5));
  const trace: string[] = [];

  for (let step = 1; step <= maxSteps; step++) {
    const snap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    if (snap && checkReady && checkReady(snap)) {
      log.info(`${inst.name}：[AI 协助] 第 ${step} 步检查时已达成预期状态，交还脚本继续`);
      return { outcome: "recovered", snapshot: snap, stepsUsed: step - 1 };
    }
    if (snap && isNetworkErrorPage(snap) && step === 1) {
      await ensureInstanceInternetOpen(cage, log, inst, "检测到网页无法打开，优先检查外网放行状态");
      await actMcp(cage, log, "browser_key", { instance: inst.id, tab, key: "F5" }).catch(() => null);
      await cage.sleep(2500);
      const reloaded = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
      if (reloaded && checkReady && checkReady(reloaded)) {
        log.info(`${inst.name}：外网放行并刷新后已达成预期状态，交还脚本继续`);
        return { outcome: "recovered", snapshot: reloaded, stepsUsed: step };
      }
      if (reloaded && !isNetworkErrorPage(reloaded)) {
        trace.push(`#${step}:network_restored:外网已放行并刷新页面`);
        continue;
      }
    }
    const shotRes = await cage.mcp.call("browser_screenshot", { instance: inst.id, tab }).catch(() => null);
    const dataUrl = extractImageDataUrl(shotRes?.images?.[0]);

    const promptText = JSON.stringify({
      step,
      maxSteps,
      instance: inst.name,
      goal,
      expected,
      original_error: errorText,
      history: [...history.slice(-4), ...trace],
      page: snap
        ? {
            url: snap.url || "",
            title: snap.title || "",
            text_excerpt: String(snap.text || "").slice(0, 2200),
            frames: snap.frames || [],
            controls: summarizeControls(snap),
          }
        : null,
    });

    const userContent: any = dataUrl
      ? [
          { type: "text", text: promptText },
          { type: "image_url", image_url: { url: dataUrl } },
        ]
      : promptText;

    let reply: any;
    let lastAiErr: any = null;
    for (let attempt = 1; attempt <= 3; attempt++) {
      try {
        reply = await cage.ai.chat({
          provider: cfg.provider || undefined,
          json: true,
          temperature: 0.1,
          max_tokens: 2048,
          timeout_seconds: 60,
          messages: [
            { role: "system", content: SYSTEM_PROMPT },
            { role: "user", content: userContent },
          ],
        });
        lastAiErr = null;
        break;
      } catch (aiErr: any) {
        lastAiErr = aiErr;
        const msg = String(aiErr?.message || aiErr);
        const transient = /\b(429|500|502|503|504)\b|overloaded|timeout|temporarily unavailable|ECONNRESET/i.test(msg);
        if (!transient || attempt >= 3) break;
        log.warn(`${inst.name}：AI 服务瞬时繁忙（第 ${attempt} 次），${1500 * attempt}ms 后重试…`);
        await cage.sleep(1500 * attempt);
      }
    }
    if (lastAiErr) {
      log.warn(`${inst.name}：调用 AI 异常诊断失败：${lastAiErr?.message || lastAiErr}`);
      throw new AiFatalError(`脚本失败（${errorText}），且 AI 协助不可用：${lastAiErr?.message || lastAiErr}`, "ai_unavailable");
    }

    const decision = parseAiDecision(reply?.json ?? reply?.text);
    log.info(`${inst.name}：[AI 协助 ${step}/${maxSteps}] 决策=${decision.decision}，原因=${decision.reason}`);

    if (decision.decision === "already_satisfied") {
      return { outcome: "recovered", snapshot: snap, stepsUsed: step };
    }
    if (decision.decision === "need_human") {
      return { outcome: "need_human", reason: decision.reason, snapshot: snap };
    }
    if (decision.decision === "need_user_choice" || (decision.decision === "fatal" && onEscalateToUser)) {
      const cat = decision.category || (decision.decision === "fatal" ? "ai_fatal" : "need_user_choice");
      const opts = decision.options?.length ? decision.options : defaultUserOptions();
      if (onEscalateToUser) {
        const chosen = await onEscalateToUser({ reason: decision.reason, category: cat, options: opts, snapshot: snap });
        if (chosen === "retry") {
          trace.push(`#${step}:user_retry:${decision.reason}`);
          await cage.sleep(1000);
          continue;
        }
        if (chosen && chosen !== "pause") {
          return { outcome: "user_choice", choice: chosen, reason: decision.reason, snapshot: snap };
        }
      }
      const artName = `ai-fatal-${inst.name}-${Date.now()}.json`;
      await cage.artifact(artName, {
        instance: inst.name,
        goal,
        expected,
        errorText,
        category: cat,
        reason: decision.reason,
        url: snap?.url || "",
        title: snap?.title || "",
        trace,
      }).catch(() => null);
      if (shotRes?.images?.[0]) {
        await cage.artifact(`ai-fatal-${inst.name}-${Date.now()}.jpg`, shotRes.images[0]).catch(() => null);
      }
      throw new AiFatalError(decision.reason, cat, artName);
    }
    if (decision.decision === "fatal") {
      const artName = `ai-fatal-${inst.name}-${Date.now()}.json`;
      await cage.artifact(artName, {
        instance: inst.name,
        goal,
        expected,
        errorText,
        category: decision.category || "ai_fatal",
        reason: decision.reason,
        url: snap?.url || "",
        title: snap?.title || "",
        trace,
      }).catch(() => null);
      if (shotRes?.images?.[0]) {
        await cage.artifact(`ai-fatal-${inst.name}-${Date.now()}.jpg`, shotRes.images[0]).catch(() => null);
      }
      throw new AiFatalError(decision.reason, decision.category || "ai_fatal", artName);
    }

    const act = decision.action!;
    trace.push(`#${step}:${act.kind}:${decision.reason}`);
    const target = { instance: inst.id, tab };
    try {
      switch (act.kind) {
        case "click":
          await actMcp(cage, log, "browser_click", { ...target, x: act.x ?? 0, y: act.y ?? 0 });
          break;
        case "type":
          if (typeof act.x === "number" && typeof act.y === "number") {
            await actMcp(cage, log, "browser_click", { ...target, x: act.x, y: act.y });
            await cage.sleep(200);
          }
          await actMcp(cage, log, "browser_type", { ...target, text: act.text || "" });
          break;
        case "key":
          await actMcp(cage, log, "browser_key", { ...target, key: act.key || "Enter" });
          break;
        case "navigate":
          if (act.url) await callMcp(cage, "browser_navigate", { ...target, url: act.url });
          break;
        case "reload":
          if (snap?.url) await callMcp(cage, "browser_navigate", { ...target, url: snap.url });
          break;
        case "scroll":
          await actMcp(cage, log, "browser_scroll", { ...target, deltaY: act.deltaY ?? 300 });
          break;
        case "wait":
          await cage.sleep(Math.min(10_000, Math.max(500, act.ms ?? 3000)));
          break;
      }
    } catch (execErr: any) {
      trace.push(`exec_err:${execErr?.message || execErr}`);
    }
    await cage.sleep(1500);
  }

  const finalSnap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
  if (finalSnap && checkReady && checkReady(finalSnap)) {
    log.info(`${inst.name}：[AI 协助] 恢复步骤执行后已达成预期状态`);
    return { outcome: "recovered", snapshot: finalSnap, stepsUsed: maxSteps };
  }
  const artName = `ai-exhausted-${inst.name}-${Date.now()}.json`;
  await cage.artifact(artName, { goal, expected, errorText, trace, url: finalSnap?.url || "" }).catch(() => null);
  throw new AiFatalError(`AI 尝试 ${maxSteps} 步后仍未恢复：${errorText}`, "ai_exhausted", artName);
}
