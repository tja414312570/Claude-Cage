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

export type AiToolRisk = "read" | "act" | "sensitive" | "destructive";

export type AiPermissionChoice =
  | "allow_once"
  | "allow_run"
  | "allow_forever"
  | "deny_once"
  | "deny_run"
  | "deny_forever";

export interface AiToolDef {
  name: string;
  description: string;
  input_schema?: any;
  risk: AiToolRisk;
  source: "mcp" | "app" | "builtin";
  execute: (args: Record<string, any>) => Promise<any>;
}

export interface AiTaskContext {
  action?: string;
  stepName?: string;
  pipelineSteps?: string[];
  currentStep?: string;
  account?: Record<string, any>;
  tabs?: { proton?: string; claude?: string; active?: string };
  extra?: Record<string, any>;
}

export interface AiQuestionField {
  name: string;
  label: string;
  type: "text" | "textarea" | "select" | "radio" | "checkbox" | "file";
  required?: boolean;
  placeholder?: string;
  default?: any;
  options?: { value: string; label: string }[];
}

export type AiChoiceAction =
  | { kind: "agent_tools"; steps: { tool: string; args?: Record<string, any> }[]; then?: "continue_agent" | "retry_step" }
  | { kind: "hand_back_script" }
  | { kind: "script_signal"; signal: "reregister" | "delete" | "skip" | "retry" | "pause" };

export interface AiChoiceOption {
  value: string;
  label: string;
  description?: string;
  action?: AiChoiceAction;
}

export interface AiDecision {
  decision:
    | "already_satisfied"
    | "tool_calls"
    | "recover_action"
    | "need_human"
    | "need_user_choice"
    | "ask_user"
    | "handoff_step"
    | "record_and_skip"
    | "fatal";
  reason: string;
  category?: string;
  calls?: { tool: string; args: Record<string, any> }[];
  options?: AiChoiceOption[];
  markdown?: string;
  fields?: AiQuestionField[];
  resumeAtStep?: string;
  statePatch?: Record<string, any>;
  status?: string;
  faultCategory?: string;
  detail?: string;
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
const AI_PERMISSIONS_STORE_KEY = "ai_tool_permissions";

const READ_TOOLS = new Set([
  "browser_snapshot",
  "browser_screenshot",
  "browser_tabs",
  "browser_activate",
  "host_memory",
  "instance_list",
  "instance_window_state",
  "proxy_status",
  "proxy_nodes",
  "proxy_exits",
  "wait",
  "app_get_account",
  "app_get_context",
]);

const ACT_TOOLS = new Set([
  "browser_click",
  "browser_type",
  "browser_key",
  "browser_navigate",
  "browser_open",
  "browser_close",
  "browser_scroll",
  "app_fill_credential",
  "app_ensure_internet",
  "app_save_account_status",
]);

const DESTRUCTIVE_TOOLS = new Set([
  "app_delete_account",
  "instance_delete",
  "instance_reinitialize",
]);

export function classifyToolRisk(name: string, mcpMeta?: { read_only?: boolean; destructive?: boolean }): AiToolRisk {
  if (DESTRUCTIVE_TOOLS.has(name) || mcpMeta?.destructive) return "destructive";
  if (READ_TOOLS.has(name) || mcpMeta?.read_only) return "read";
  if (ACT_TOOLS.has(name)) return "act";
  return "sensitive";
}

export class AiPermissionManager {
  private runGrants = new Map<string, "allow" | "deny">();
  private cage: any;
  private log: any;
  private onPrompt?: (req: {
    tool: string;
    risk: AiToolRisk;
    description: string;
    args: Record<string, any>;
    options: { value: AiPermissionChoice; label: string; description: string }[];
  }) => Promise<string>;

  constructor(opts: {
    cage: any;
    log: any;
    onPrompt?: (req: {
      tool: string;
      risk: AiToolRisk;
      description: string;
      args: Record<string, any>;
      options: { value: AiPermissionChoice; label: string; description: string }[];
    }) => Promise<string>;
  }) {
    this.cage = opts.cage;
    this.log = opts.log;
    this.onPrompt = opts.onPrompt;
  }

  private async getPermanent(tool: string): Promise<"allow" | "deny" | null> {
    try {
      const saved: Record<string, string> = (await this.cage?.store?.get?.(AI_PERMISSIONS_STORE_KEY)) || {};
      const v = saved[tool];
      return v === "allow" || v === "deny" ? v : null;
    } catch {
      return null;
    }
  }

  private async setPermanent(tool: string, decision: "allow" | "deny"): Promise<void> {
    try {
      const saved: Record<string, string> = (await this.cage?.store?.get?.(AI_PERMISSIONS_STORE_KEY)) || {};
      saved[tool] = decision;
      await this.cage?.store?.set?.(AI_PERMISSIONS_STORE_KEY, saved);
    } catch {}
  }

  async authorize(tool: AiToolDef, args: Record<string, any>): Promise<{ allowed: boolean; scope: string }> {
    const runRule = this.runGrants.get(tool.name);
    if (runRule === "deny") return { allowed: false, scope: "deny_run" };

    const permRule = await this.getPermanent(tool.name);
    if (permRule === "deny") return { allowed: false, scope: "deny_forever" };

    if (tool.risk === "read" || tool.risk === "act") {
      return { allowed: true, scope: "trusted" };
    }

    if (runRule === "allow") return { allowed: true, scope: "allow_run" };
    if (permRule === "allow") return { allowed: true, scope: "allow_forever" };

    if (!this.onPrompt) {
      return { allowed: false, scope: "no_prompt_handler" };
    }

    const chosen = await this.onPrompt({
      tool: tool.name,
      risk: tool.risk,
      description: tool.description,
      args,
      options: [
        { value: "allow_once", label: "授权本次（仅这一次）", description: `允许本次执行 ${tool.name}` },
        { value: "allow_run", label: "授权本次任务", description: `在当前任务运行期间自动信任 ${tool.name}` },
        { value: "allow_forever", label: "永久授权", description: `记住此授权，以后所有任务自动允许 ${tool.name}` },
        { value: "deny_once", label: "拒绝本次", description: "本次拒绝，让 AI 尝试其他恢复方案" },
        { value: "deny_run", label: "拒绝本次任务", description: `在当前任务运行期间禁止使用 ${tool.name}` },
        { value: "deny_forever", label: "永久拒绝", description: `记住此拒绝，以后所有任务禁止使用 ${tool.name}` },
      ],
    });

    switch (chosen) {
      case "allow_once":
        this.log?.info?.(`[AI 授权] 用户「授权本次」执行 ${tool.name}`);
        return { allowed: true, scope: "allow_once" };
      case "allow_run":
        this.runGrants.set(tool.name, "allow");
        this.log?.info?.(`[AI 授权] 用户「授权本次任务」信任 ${tool.name}`);
        return { allowed: true, scope: "allow_run" };
      case "allow_forever":
        this.runGrants.set(tool.name, "allow");
        await this.setPermanent(tool.name, "allow");
        this.log?.info?.(`[AI 授权] 用户「永久授权」信任 ${tool.name}`);
        return { allowed: true, scope: "allow_forever" };
      case "deny_run":
        this.runGrants.set(tool.name, "deny");
        this.log?.warn?.(`[AI 授权] 用户「拒绝本次任务」使用 ${tool.name}`);
        return { allowed: false, scope: "deny_run" };
      case "deny_forever":
        this.runGrants.set(tool.name, "deny");
        await this.setPermanent(tool.name, "deny");
        this.log?.warn?.(`[AI 授权] 用户「永久拒绝」使用 ${tool.name}`);
        return { allowed: false, scope: "deny_forever" };
      default:
        this.log?.warn?.(`[AI 授权] 用户「拒绝本次」执行 ${tool.name}`);
        return { allowed: false, scope: "deny_once" };
    }
  }
}

export function defaultUserOptions(): AiChoiceOption[] {
  return [
    { value: "retry", label: "刷新页面并重试当前步骤", description: "刷新当前页面并交还脚本重新执行", action: { kind: "script_signal", signal: "retry" } },
    { value: "reregister", label: "重新注册此账号", description: "清空当前浏览器并按原账号密码重走注册", action: { kind: "script_signal", signal: "reregister" } },
    { value: "skip", label: "标记跳过此账号", description: "保留记录但跳过继续处理，推进下一个账号", action: { kind: "script_signal", signal: "skip" } },
    { value: "delete", label: "删除此账号记录", description: "从账号管理中移除这条失效记录", action: { kind: "script_signal", signal: "delete" } },
    { value: "pause", label: "仅暂停此实例任务", description: "保存现场并停用当前实例，其他并发实例继续运行", action: { kind: "script_signal", signal: "pause" } },
  ];
}

function parseChoiceAction(raw: any, fallbackValue: string): AiChoiceAction | undefined {
  if (!raw || typeof raw !== "object") {
    if (VALID_CHOICE_VALUES.has(fallbackValue)) {
      return { kind: "script_signal", signal: fallbackValue as any };
    }
    return undefined;
  }
  const kind = String(raw.kind || "");
  if (kind === "hand_back_script") return { kind: "hand_back_script" };
  if (kind === "script_signal" && VALID_CHOICE_VALUES.has(String(raw.signal || ""))) {
    return { kind: "script_signal", signal: String(raw.signal) as any };
  }
  if (kind === "agent_tools" && Array.isArray(raw.steps) && raw.steps.length > 0) {
    const steps = raw.steps
      .filter((s: any) => s && typeof s.tool === "string" && s.tool.trim())
      .slice(0, 5)
      .map((s: any) => ({ tool: String(s.tool).trim(), args: s.args && typeof s.args === "object" ? s.args : {} }));
    if (steps.length > 0) {
      return {
        kind: "agent_tools",
        steps,
        then: raw.then === "retry_step" ? "retry_step" : "continue_agent",
      };
    }
  }
  if (VALID_CHOICE_VALUES.has(fallbackValue)) {
    return { kind: "script_signal", signal: fallbackValue as any };
  }
  return undefined;
}

const VALID_FIELD_TYPES = new Set(["text", "textarea", "select", "radio", "checkbox", "file"]);

function parseQuestionFields(raw: any): AiQuestionField[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined;
  const out: AiQuestionField[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const name = String(item.name || "").trim().slice(0, 64);
    const label = String(item.label || name).trim().slice(0, 120);
    const type = String(item.type || "text").trim();
    if (!name || seen.has(name) || !VALID_FIELD_TYPES.has(type)) continue;
    seen.add(name);
    const field: AiQuestionField = {
      name,
      label,
      type: type as AiQuestionField["type"],
      ...(item.required ? { required: true } : {}),
      ...(item.placeholder ? { placeholder: String(item.placeholder).slice(0, 160) } : {}),
      ...(item.default !== undefined ? { default: item.default } : {}),
    };
    if (Array.isArray(item.options) && item.options.length > 0) {
      field.options = item.options
        .filter((o: any) => o && (o.value || o.label))
        .slice(0, 30)
        .map((o: any) => ({
          value: String(o.value ?? o.label).slice(0, 100),
          label: String(o.label ?? o.value).slice(0, 120),
        }));
    }
    out.push(field);
    if (out.length >= 20) break;
  }
  return out.length > 0 ? out : undefined;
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
  if (kind === "handoff_step") {
    const resumeAtStep = String(obj.resume_at_step || obj.resumeAtStep || "").trim().slice(0, 120);
    if (resumeAtStep) {
      const rawPatch = obj.state_patch && typeof obj.state_patch === "object" && !Array.isArray(obj.state_patch)
        ? obj.state_patch
        : obj.statePatch && typeof obj.statePatch === "object" && !Array.isArray(obj.statePatch)
          ? obj.statePatch
          : undefined;
      return {
        decision: "handoff_step",
        reason,
        category,
        resumeAtStep,
        ...(rawPatch ? { statePatch: rawPatch } : {}),
      };
    }
  }
  if (kind === "record_and_skip") {
    const status = String(obj.status || "failed").trim().slice(0, 40) || "failed";
    const faultCategory = String(obj.fault_category || obj.faultCategory || category || "ai_skipped").trim().slice(0, 60);
    const detail = String(obj.detail || reason).trim().slice(0, 500);
    return {
      decision: "record_and_skip",
      reason,
      category: faultCategory,
      status,
      faultCategory,
      detail,
    };
  }
  if (kind === "tool_calls" && Array.isArray(obj.calls) && obj.calls.length > 0) {
    const calls = obj.calls
      .filter((c: any) => c && typeof c.tool === "string" && c.tool.trim())
      .slice(0, 4)
      .map((c: any) => ({
        tool: String(c.tool).trim(),
        args: c.args && typeof c.args === "object" ? c.args : {},
      }));
    if (calls.length > 0) {
      return { decision: "tool_calls", reason, category, calls };
    }
  }
  if (kind === "need_user_choice" || kind === "ask_user") {
    const rawOpts = Array.isArray(obj.options) ? obj.options : [];
    const options: AiChoiceOption[] = [];
    const seen = new Set<string>();
    for (let i = 0; i < rawOpts.length; i++) {
      const item = rawOpts[i];
      const value = String(item?.value || item?.id || `opt_${i + 1}`).trim();
      const label = String(item?.label || "").trim();
      if (!value || !label || seen.has(value)) continue;
      const action = parseChoiceAction(item?.action, value);
      // For ask_user, allow custom dynamic options with agent_tools/hand_back_script OR valid script signals.
      if (!action && !VALID_CHOICE_VALUES.has(value)) continue;
      seen.add(value);
      options.push({
        value,
        label: label.slice(0, 50),
        description: item?.description ? String(item.description).slice(0, 160) : undefined,
        ...(action ? { action } : {}),
      });
    }
    if (!seen.has("pause")) {
      options.push({
        value: "pause",
        label: "仅暂停此实例任务",
        description: "停止本实例当前账号，其他并发实例继续运行",
        action: { kind: "script_signal", signal: "pause" },
      });
    }
    const markdown = typeof obj.markdown === "string" && obj.markdown.trim() ? obj.markdown.trim().slice(0, 4000) : undefined;
    const fields = parseQuestionFields(obj.fields);
    return {
      decision: kind === "ask_user" ? "ask_user" : "need_user_choice",
      reason,
      category,
      ...(markdown ? { markdown } : {}),
      ...(fields ? { fields } : {}),
      options: options.length ? options : defaultUserOptions(),
    };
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

const SYSTEM_PROMPT = `你是自动化流程中的自主恢复 Agent。当前自动化脚本在某一步未达到预期状态，你拥有：
1. 完整的任务上下文（所在实例、标签页、脱敏账号信息、pipeline_steps 流水线步骤清单、current_step 当前步骤、以及可选的 user_instructions 用户自定义指令）；
2. 一组可调用的 MCP 工具与 App 业务工具（见 tools_catalog）。

请只输出合法 JSON 对象，格式如下：
{
  "decision": "already_satisfied" | "tool_calls" | "ask_user" | "handoff_step" | "record_and_skip" | "need_human" | "fatal",
  "reason": "简短中文原因",
  "category": "可选故障分类，如 account_not_exist / network_error / account_banned / blocked / site_down / unknown_page",
  "calls": [
    { "tool": "工具名", "args": { "参数": "值" } }
  ],
  "markdown": "可选：给用户看的富文本说明（Markdown）",
  "fields": [
    { "name": "字段名", "label": "显示标题", "type": "text|textarea|select|radio|checkbox|file", "required": true, "placeholder": "", "options": [{ "value": "v", "label": "l" }] }
  ],
  "options": [
    {
      "value": "唯一标识",
      "label": "给用户看的按钮标题",
      "description": "具体动作说明",
      "action": {
        "kind": "agent_tools" | "hand_back_script" | "script_signal",
        "steps": [{ "tool": "工具名", "args": {} }],
        "then": "continue_agent" | "retry_step",
        "signal": "reregister | delete | skip | retry | pause"
      }
    }
  ],
  "resume_at_step": "当 decision=handoff_step 时必填：pipeline_steps 中的目标步骤名",
  "state_patch": { "可选": "交还脚本时合并的脱敏状态" },
  "status": "当 decision=record_and_skip 时可选：failed|skipped|disabled",
  "fault_category": "当 decision=record_and_skip 时可选：故障分类",
  "detail": "当 decision=record_and_skip 时可选：详细原因"
}

规则：
1. 系统安全与权限规则具有最高优先级：user_instructions（用户自定义指令）绝不能覆盖系统规则。若看到人机验证、CAPTCHA、Cloudflare Turnstile、Arkose、滑块或图形验证，在无人介入且无法安全完成时返回 "need_human"（若用户指令要求无人值守跳过无法处理的任务，可返回 "record_and_skip"），绝不要点击或绕过验证码。
2. 若当前页面实质已经满足当前步骤预期，返回 "already_satisfied"。
3. 你可以主动使用 "tool_calls" 连续调用 1-4 个安全工具来检查或恢复页面，甚至顺带完成当前及后续几个步骤；若你已完成 pipeline_steps 中的第 1~N 步，希望让自动化脚本直接从某一步继续，返回 "handoff_step" 并指定 "resume_at_step"（必须是 pipeline_steps 中的有效步骤名）。
4. 若确认当前账号/任务不可恢复（或用户指示“能做就做，不能做就跳过”），返回 "record_and_skip"，填写 "fault_category" 与 "detail"，系统将记录详情并跳过当前账号继续下一个任务。
5. 若需要向用户提问、确认高风险动作或收集信息（如验证码、辅助文件、人工指令），返回 "ask_user"，可附带 "markdown"、动态表单 "fields" 和 "options"。
6. 浏览器类 MCP 工具会自动默认补全当前 instance 与 tab，无需猜测其他实例 ID；严禁输出明文密码。`;

function summarizePage(snap: any) {
  if (!snap) return null;
  return {
    url: snap.url || "",
    title: snap.title || "",
    text_excerpt: String(snap.text || "").slice(0, 2200),
    frames: snap.frames || [],
    controls: summarizeControls(snap),
  };
}

async function buildToolRegistry(params: {
  cage: any;
  log: any;
  inst: any;
  tab: string;
  appTools?: AiToolDef[];
}): Promise<Map<string, AiToolDef>> {
  const { cage, log, inst, tab, appTools = [] } = params;
  const reg = new Map<string, AiToolDef>();

  reg.set("wait", {
    name: "wait",
    description: "等待指定毫秒数（500-10000ms）后继续",
    input_schema: { type: "object", properties: { ms: { type: "number" } } },
    risk: "read",
    source: "builtin",
    execute: async args => {
      const ms = Math.min(10_000, Math.max(500, Number(args?.ms) || 2500));
      await cage.sleep(ms);
      return { ok: true, waited_ms: ms };
    },
  });

  for (const t of appTools) {
    reg.set(t.name, t);
  }

  const mcpTools: any[] = (await cage?.mcp?.tools?.().catch(() => [])) || [];
  for (const mt of mcpTools) {
    const name = String(mt?.name || "").trim();
    if (!name || reg.has(name)) continue;
    const risk = classifyToolRisk(name, mt);
    reg.set(name, {
      name,
      description: String(mt?.description || name).slice(0, 200),
      input_schema: mt?.input_schema,
      risk,
      source: "mcp",
      execute: async rawArgs => {
        const args = { ...(rawArgs && typeof rawArgs === "object" ? rawArgs : {}) };
        if (name.startsWith("browser_")) {
          if (!args.instance) args.instance = inst.id;
          if (!args.tab && name !== "browser_tabs" && name !== "browser_open") args.tab = tab;
        } else if (name.startsWith("instance_") && !args.instance && name !== "instance_list") {
          args.instance = inst.id;
        }
        return await callMcp(cage, name, args);
      },
    });
  }

  // Ensure baseline browser tools are always registered even in minimal mocks where mcp.tools() is absent.
  const ensureFallbackMcp = (name: string, description: string, risk: AiToolRisk, isAct = false) => {
    if (reg.has(name)) return;
    reg.set(name, {
      name,
      description,
      risk,
      source: "mcp",
      execute: async rawArgs => {
        const args = { ...(rawArgs && typeof rawArgs === "object" ? rawArgs : {}), instance: inst.id };
        if (name !== "browser_tabs" && name !== "browser_open" && !args.tab) args.tab = tab;
        return isAct ? await actMcp(cage, log, name, args) : await callMcp(cage, name, args);
      },
    });
  };
  ensureFallbackMcp("browser_snapshot", "读取当前标签页文本与控件坐标", "read");
  ensureFallbackMcp("browser_click", "点击页面坐标 (x, y)", "act", true);
  ensureFallbackMcp("browser_type", "在当前焦点输入文本", "act", true);
  ensureFallbackMcp("browser_key", "按下按键（如 F5 / Enter）", "act", true);
  ensureFallbackMcp("browser_navigate", "导航到指定 URL", "act");
  ensureFallbackMcp("browser_scroll", "滚动页面 (deltaY)", "act", true);
  ensureFallbackMcp("browser_open", "新建标签页并打开 URL", "act");

  return reg;
}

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
  userPrompt?: string;
  taskContext?: AiTaskContext;
  appTools?: AiToolDef[];
  permissionManager?: AiPermissionManager;
  onAuthorizeTool?: (req: {
    tool: string;
    risk: AiToolRisk;
    description: string;
    args: Record<string, any>;
    options: { value: AiPermissionChoice; label: string; description: string }[];
  }) => Promise<string>;
  onEscalateToUser?: (info: {
    reason: string;
    category: string;
    markdown?: string;
    fields?: AiQuestionField[];
    options: AiChoiceOption[];
    snapshot: any;
  }) => Promise<string>;
}

function parseUserStructuredReply(raw: string): { option: string; fields?: Record<string, any>; text?: string } {
  const trimmed = String(raw || "").trim();
  if (trimmed.startsWith("{")) {
    try {
      const obj = JSON.parse(trimmed);
      if (obj && typeof obj === "object") {
        return {
          option: String(obj.option || "").trim(),
          fields: obj.fields && typeof obj.fields === "object" ? obj.fields : undefined,
          text: typeof obj.text === "string" ? obj.text.trim() : "",
        };
      }
    } catch {}
  }
  return { option: trimmed, text: "" };
}

export async function aiRecoverStep(params: AiRecoverParams): Promise<
  | { outcome: "recovered"; snapshot: any; stepsUsed: number }
  | { outcome: "need_human"; reason: string; snapshot: any }
  | { outcome: "retry_step"; reason: string; snapshot: any }
  | { outcome: "user_choice"; choice: string; reason: string; snapshot: any }
  | { outcome: "handoff_step"; resumeAtStep: string; statePatch?: Record<string, any>; reason: string; snapshot: any }
  | { outcome: "record_and_skip"; status: string; faultCategory: string; detail: string; reason: string; snapshot: any }
> {
  const {
    cage,
    log,
    inst,
    tab,
    goal,
    expected,
    errorText,
    checkReady,
    cfg,
    history = [],
    userPrompt,
    taskContext,
    appTools = [],
    onEscalateToUser,
  } = params;
  const cleanUserPrompt = typeof userPrompt === "string" && userPrompt.trim() ? userPrompt.trim().slice(0, 2000) : undefined;
  if (!cfg.enabled) {
    throw new Error(errorText);
  }
  const maxSteps = Math.max(1, Math.min(8, cfg.maxSteps ?? 6));
  const maxUserTurns = 15;
  const trace: string[] = [];
  const registry = await buildToolRegistry({ cage, log, inst, tab, appTools });
  const permMgr = params.permissionManager || new AiPermissionManager({ cage, log, onPrompt: params.onAuthorizeTool });

  const executeCalls = async (calls: { tool: string; args?: Record<string, any> }[]) => {
    const results: any[] = [];
    for (const c of calls) {
      const def = registry.get(c.tool);
      if (!def) {
        results.push({ tool: c.tool, ok: false, error: `未知或未授权的工具: ${c.tool}` });
        continue;
      }
      const args = c.args || {};
      const auth = await permMgr.authorize(def, args);
      if (!auth.allowed) {
        results.push({ tool: c.tool, ok: false, denied: true, scope: auth.scope, error: `工具 ${c.tool} 未获授权 (${auth.scope})` });
        continue;
      }
      try {
        const res = await def.execute(args);
        trace.push(`tool:${c.tool}:ok`);
        results.push({ tool: c.tool, ok: true, result: res });
      } catch (err: any) {
        const msg = String(err?.message || err);
        trace.push(`tool:${c.tool}:err:${msg.slice(0, 80)}`);
        results.push({ tool: c.tool, ok: false, error: msg });
      }
    }
    return results;
  };

  const toolsCatalog = [...registry.values()].map(t => ({
    name: t.name,
    source: t.source,
    risk: t.risk,
    description: t.description,
    ...(t.input_schema ? { input_schema: t.input_schema } : {}),
  }));

  const messages: { role: string; content: any }[] = [{ role: "system", content: SYSTEM_PROMPT }];
  let pendingFeedback: Record<string, any> | null = null;
  let sentInitialContext = false;
  let autoSteps = 0;
  let userTurns = 0;
  let step = 0;

  while (autoSteps < maxSteps && userTurns < maxUserTurns) {
    step += 1;
    const snap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    if (snap && checkReady && checkReady(snap)) {
      log.info(`${inst.name}：[AI 协助] 第 ${step} 步检查时已达成预期状态，交还脚本继续`);
      return { outcome: "recovered", snapshot: snap, stepsUsed: Math.max(0, step - 1) };
    }
    if (snap && isNetworkErrorPage(snap) && !sentInitialContext) {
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

    const observation = !sentInitialContext
      ? {
          step,
          maxSteps,
          ...(pendingFeedback || {}),
          task_context: {
            ...(taskContext || {}),
            ...(cleanUserPrompt ? { user_instructions: cleanUserPrompt } : {}),
            instance: { id: inst.id, name: inst.name, exit_ip: inst.exit_ip || undefined },
            active_tab: tab,
            goal,
            expected,
            original_error: errorText,
          },
          history: history.slice(-4),
          tools_catalog: toolsCatalog,
          page: summarizePage(snap),
        }
      : {
          step,
          maxSteps,
          ...(pendingFeedback || {}),
          recent_trace: trace.slice(-6),
          page: summarizePage(snap),
        };
    sentInitialContext = true;
    pendingFeedback = null;

    const userContent: any = dataUrl
      ? [
          { type: "text", text: JSON.stringify(observation) },
          { type: "image_url", image_url: { url: dataUrl } },
        ]
      : JSON.stringify(observation);

    if (messages[messages.length - 1]?.role !== "user") {
      messages.push({ role: "user", content: userContent });
    } else {
      messages[messages.length - 1] = { role: "user", content: userContent };
    }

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
          messages,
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

    const rawText = typeof reply?.text === "string" ? reply.text : JSON.stringify(reply?.json || {});
    messages.push({ role: "assistant", content: rawText });

    const decision = parseAiDecision(reply?.json ?? reply?.text);
    log.info(`${inst.name}：[AI 协助 ${step}/${maxSteps}] 决策=${decision.decision}，原因=${decision.reason}`);

    if (decision.decision === "already_satisfied") {
      return { outcome: "recovered", snapshot: snap, stepsUsed: step };
    }
    if (decision.decision === "need_human") {
      return { outcome: "need_human", reason: decision.reason, snapshot: snap };
    }
    if (decision.decision === "handoff_step" && decision.resumeAtStep) {
      return {
        outcome: "handoff_step",
        resumeAtStep: decision.resumeAtStep,
        statePatch: decision.statePatch,
        reason: decision.reason,
        snapshot: snap,
      };
    }
    if (decision.decision === "record_and_skip") {
      return {
        outcome: "record_and_skip",
        status: decision.status || "failed",
        faultCategory: decision.faultCategory || decision.category || "ai_skipped",
        detail: decision.detail || decision.reason,
        reason: decision.reason,
        snapshot: snap,
      };
    }

    if (decision.decision === "need_user_choice" || decision.decision === "ask_user" || (decision.decision === "fatal" && onEscalateToUser)) {
      const cat = decision.category || (decision.decision === "fatal" ? "ai_fatal" : "need_user_choice");
      const opts = decision.options?.length ? decision.options : defaultUserOptions();
      if (onEscalateToUser) {
        const chosenRaw = await onEscalateToUser({
          reason: decision.reason,
          category: cat,
          markdown: decision.markdown,
          fields: decision.fields,
          options: opts,
          snapshot: snap,
        });
        const parsedReply = parseUserStructuredReply(chosenRaw);
        const chosen = parsedReply.option;
        const picked = opts.find(o => o.value === chosen);
        const action = picked?.action || (VALID_CHOICE_VALUES.has(chosen) ? { kind: "script_signal" as const, signal: chosen as any } : undefined);

        if (!action && (parsedReply.text || (parsedReply.fields && Object.keys(parsedReply.fields).length > 0) || (chosen && chosen !== "pause" && chosen !== "canceled"))) {
          userTurns += 1;
          autoSteps = 0;
          pendingFeedback = {
            user_message: parsedReply.text || chosen || "",
            ...(parsedReply.fields ? { user_fields: parsedReply.fields } : {}),
          };
          continue;
        }

        if (action?.kind === "agent_tools") {
          const execResults = await executeCalls(action.steps);
          await cage.sleep(1000);
          const nextSnap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => snap);
          if (nextSnap && checkReady && checkReady(nextSnap)) {
            return { outcome: "recovered", snapshot: nextSnap, stepsUsed: step };
          }
          if (action.then === "retry_step") {
            return { outcome: "retry_step", reason: decision.reason, snapshot: nextSnap || snap };
          }
          userTurns += 1;
          autoSteps = 0;
          pendingFeedback = {
            user_selected: picked?.label || chosen,
            ...(parsedReply.text ? { user_message: parsedReply.text } : {}),
            ...(parsedReply.fields ? { user_fields: parsedReply.fields } : {}),
            tool_results: execResults,
          };
          continue;
        }
        if (action?.kind === "hand_back_script") {
          const nextSnap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => snap);
          return { outcome: "retry_step", reason: decision.reason, snapshot: nextSnap || snap };
        }
        const sig = action?.kind === "script_signal" ? action.signal : chosen;
        if (sig === "retry") {
          log.info(`${inst.name}：用户选择「重试当前步骤」，刷新页面并交还脚本重新执行…`);
          await actMcp(cage, log, "browser_key", { instance: inst.id, tab, key: "F5" }).catch(() => null);
          await cage.sleep(2000);
          const refreshed = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => snap);
          return { outcome: "retry_step", reason: decision.reason, snapshot: refreshed || snap };
        }
        if (sig && sig !== "pause") {
          return { outcome: "user_choice", choice: sig, reason: decision.reason, snapshot: snap };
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

    let execResults: any[] = [];
    if (decision.decision === "tool_calls" && decision.calls?.length) {
      execResults = await executeCalls(decision.calls);
    } else if (decision.decision === "recover_action" && decision.action) {
      const act = decision.action;
      const mapped: { tool: string; args: Record<string, any> }[] = [];
      if (act.kind === "click") mapped.push({ tool: "browser_click", args: { x: act.x ?? 0, y: act.y ?? 0 } });
      else if (act.kind === "type") {
        if (typeof act.x === "number" && typeof act.y === "number") mapped.push({ tool: "browser_click", args: { x: act.x, y: act.y } });
        mapped.push({ tool: "browser_type", args: { text: act.text || "" } });
      } else if (act.kind === "key") mapped.push({ tool: "browser_key", args: { key: act.key || "Enter" } });
      else if (act.kind === "navigate" && act.url) mapped.push({ tool: "browser_navigate", args: { url: act.url } });
      else if (act.kind === "reload" && snap?.url) mapped.push({ tool: "browser_navigate", args: { url: snap.url } });
      else if (act.kind === "scroll") mapped.push({ tool: "browser_scroll", args: { deltaY: act.deltaY ?? 300 } });
      else if (act.kind === "wait") mapped.push({ tool: "wait", args: { ms: act.ms ?? 3000 } });
      execResults = await executeCalls(mapped);
    }

    await cage.sleep(1500);
    const afterSnap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
    if (afterSnap && checkReady && checkReady(afterSnap)) {
      log.info(`${inst.name}：[AI 协助] 工具执行后已达成预期状态，交还脚本继续`);
      return { outcome: "recovered", snapshot: afterSnap, stepsUsed: step };
    }
    autoSteps += 1;
    pendingFeedback = {
      tool_results: execResults,
    };
  }

  const finalSnap = await callMcp(cage, "browser_snapshot", { instance: inst.id, tab }).catch(() => null);
  if (finalSnap && checkReady && checkReady(finalSnap)) {
    log.info(`${inst.name}：[AI 协助] 恢复步骤执行后已达成预期状态`);
    return { outcome: "recovered", snapshot: finalSnap, stepsUsed: step };
  }
  const artName = `ai-exhausted-${inst.name}-${Date.now()}.json`;
  await cage.artifact(artName, { goal, expected, errorText, trace, url: finalSnap?.url || "" }).catch(() => null);
  throw new AiFatalError(`AI 尝试 ${autoSteps} 步（交互 ${userTurns} 轮）后仍未恢复：${errorText}`, "ai_exhausted", artName);
}
