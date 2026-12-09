import type { AiPermissionChoice, AiQuestionField, AiTaskContext, AiToolDef, AiToolRisk } from "./ai-assist.ts";
import { actMcp, cleanInstanceEnvironment, ensureInstanceInternetOpen } from "./browser-env.ts";

export function sanitizeAccountForAi(account: any, usernameFallback = "") {
  const uname = String(account?.username || usernameFallback || "").trim();
  const email = String(account?.email || (uname ? `${uname}@proton.me` : "")).trim();
  return {
    username: uname,
    email,
    recovery_email: account?.recovery_email || null,
    recovery_email_verified: Boolean(account?.recovery_email_verified),
    proton_verified: Boolean(account?.proton_verified),
    proton_status: account?.proton_status || null,
    claude_status: account?.claude_status || null,
    check_state: account?.check_state || null,
    has_password: Boolean(account?.password),
    has_session_key: Boolean(account?.claude_session_key),
    exit_ip: account?.exit_ip || null,
    claude_exit_ip: account?.claude_exit_ip || null,
    fault_category: account?.fault_category || null,
    last_error: account?.last_error || null,
  };
}

export function createToolAuthorizer(opts: {
  cage: any;
  humanLock: <T>(fn: () => Promise<T>) => Promise<T>;
  label: string;
}) {
  const { cage, humanLock, label } = opts;
  return async (req: {
    tool: string;
    risk: AiToolRisk;
    description: string;
    args: Record<string, any>;
    options: { value: AiPermissionChoice; label: string; description: string }[];
  }): Promise<string> =>
    humanLock(async () => {
      const riskLabel = req.risk === "destructive" ? "高危破坏性操作" : "敏感操作";
      const argsPreview = JSON.stringify(req.args || {}).slice(0, 220);
      const chosen = await cage
        .ask({
          title: `${label} · AI 权限请求（${riskLabel}）`,
          message: `AI 请求调用工具「${req.tool}」\n说明：${req.description}\n参数：${argsPreview}\n\n请选择授权方式：`,
          options: req.options,
        })
        .catch(() => "deny_once");
      return String(chosen || "deny_once");
    });
}

export function createEscalateToUserHandler(opts: {
  cage: any;
  humanLock: <T>(fn: () => Promise<T>) => Promise<T>;
  label: string;
}) {
  const { cage, humanLock, label } = opts;
  return async (info: {
    reason: string;
    category: string;
    markdown?: string;
    fields?: AiQuestionField[];
    options: { value: string; label: string; description?: string }[];
  }): Promise<string> =>
    humanLock(async () => {
      const chosen = await cage
        .ask({
          title: `${label} · AI 协助建议`,
          message: `诊断结果：${info.reason}\n分类：${info.category}\n\n请选择处理方式（也可填写表单或追问指令）：`,
          ...(info.markdown ? { markdown: info.markdown } : {}),
          ...(info.fields?.length ? { fields: info.fields } : {}),
          options: info.options,
          text: true,
        })
        .catch(() => "pause");
      return String(chosen || "pause");
    });
}

export function createAccountAppTools(opts: {
  cage: any;
  log: any;
  inst: any;
  defaultTab: string;
  username: string;
  getAccount: () => Promise<any>;
  mutateAccount?: (fn: (acc: any) => void) => Promise<any>;
  deleteAccount?: (reason: string) => Promise<void>;
}): AiToolDef[] {
  const { cage, log, inst, defaultTab, username, getAccount, mutateAccount, deleteAccount } = opts;
  const tools: AiToolDef[] = [
    {
      name: "app_get_account",
      description: "读取当前正在处理账号的脱敏状态（用户名、邮箱、密保状态、Proton/Claude 状态、出口 IP、最近错误；不含明文密码或密钥）",
      input_schema: { type: "object", properties: {} },
      risk: "read",
      source: "app",
      execute: async () => sanitizeAccountForAi(await getAccount(), username),
    },
    {
      name: "app_fill_credential",
      description: "将当前账号的指定凭据安全填入页面输入框（可选提供坐标 x, y 先点击聚焦），不会向模型暴露明文密码",
      input_schema: {
        type: "object",
        properties: {
          field: { type: "string", enum: ["email", "password", "recovery_email"] },
          tab: { type: "string" },
          x: { type: "number" },
          y: { type: "number" },
        },
        required: ["field"],
      },
      risk: "act",
      source: "app",
      execute: async args => {
        const acc = await getAccount();
        const field = String(args?.field || "");
        let value = "";
        if (field === "email") value = String(acc?.email || (username ? `${username}@proton.me` : ""));
        else if (field === "password") value = String(acc?.password || "");
        else if (field === "recovery_email") value = String(acc?.recovery_email || "");
        else throw new Error(`不支持的凭据字段: ${field}`);
        if (!value) throw new Error(`当前账号缺少 ${field}，无法填入`);

        const tab = String(args?.tab || defaultTab);
        if (typeof args?.x === "number" && typeof args?.y === "number") {
          await actMcp(cage, log, "browser_click", { instance: inst.id, tab, x: args.x, y: args.y });
          await cage.sleep(200);
        }
        await actMcp(cage, log, "browser_key", { instance: inst.id, tab, key: "a", modifiers: ["ctrl"] });
        await actMcp(cage, log, "browser_type", { instance: inst.id, tab, text: value });
        await cage.sleep(300);
        return { ok: true, field, length: value.length };
      },
    },
    {
      name: "app_ensure_internet",
      description: "检查并放行当前实例的外网代理连接",
      input_schema: { type: "object", properties: {} },
      risk: "act",
      source: "app",
      execute: async () => {
        await ensureInstanceInternetOpen(cage, log, inst, "AI 恢复检查外网");
        return { ok: true };
      },
    },
    {
      name: "app_clean_instance",
      description: "清理当前实例的浏览器 Cookie、站点数据与多余标签页（敏感操作，需授权）",
      input_schema: { type: "object", properties: {} },
      risk: "sensitive",
      source: "app",
      execute: async () => {
        const summary = await cleanInstanceEnvironment(cage, log, inst);
        return { ok: true, summary };
      },
    },
  ];

  if (mutateAccount) {
    tools.push({
      name: "app_save_account_status",
      description: "更新当前账号的非敏感状态字段（proton_status、claude_status、check_state、check_error、last_error、fault_category）",
      input_schema: {
        type: "object",
        properties: {
          proton_status: { type: "string" },
          claude_status: { type: "string" },
          check_state: { type: "string" },
          check_error: { type: "string" },
          last_error: { type: "string" },
          fault_category: { type: "string" },
        },
      },
      risk: "act",
      source: "app",
      execute: async args => {
        const updated = await mutateAccount(acc => {
          for (const k of ["proton_status", "claude_status", "check_state", "check_error", "last_error", "fault_category"]) {
            if (typeof args?.[k] === "string") acc[k] = args[k];
          }
        });
        return sanitizeAccountForAi(updated, username);
      },
    });
  }

  if (deleteAccount) {
    tools.push({
      name: "app_delete_account",
      description: "从「账号管理」永久删除当前账号并归档到「已删除记录」（高危破坏性操作，必须获得明确授权）",
      input_schema: {
        type: "object",
        properties: { reason: { type: "string" } },
      },
      risk: "destructive",
      source: "app",
      execute: async args => {
        const reason = String(args?.reason || "AI 判定账号不可用并经授权删除");
        await deleteAccount(reason);
        return { ok: true, deleted: username, reason };
      },
    });
  }

  return tools;
}

export function buildTaskContext(opts: {
  action: string;
  stepName: string;
  pipelineSteps?: string[];
  currentStep?: string;
  account: any;
  username?: string;
  tabs?: { proton?: string; claude?: string; active?: string };
  extra?: Record<string, any>;
}): AiTaskContext {
  return {
    action: opts.action,
    stepName: opts.stepName,
    ...(opts.pipelineSteps?.length ? { pipelineSteps: opts.pipelineSteps } : {}),
    ...(opts.currentStep ? { currentStep: opts.currentStep } : {}),
    account: sanitizeAccountForAi(opts.account, opts.username),
    ...(opts.tabs ? { tabs: opts.tabs } : {}),
    ...(opts.extra ? { extra: opts.extra } : {}),
  };
}
