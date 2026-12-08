import { activeInterfaceLanguage } from "../interface-language.mjs";
import { translate } from "../message-catalog.mjs";
import { hubApi, hubUpload } from "./api.mjs";
import { hostClientMode, nativeBridge } from "./runtime-env.mjs";
import { openAsyncUrlInNewTab, openLinkInNewTab } from "./window-open.mjs";

export { nativeBridge };

export const TABS = [
  ["installed", "已安装"],
  ["catalog", "市场"],
  ["ops", "调度与日志"],
  ["ai", "AI 服务"],
];

export function normalizeAppsTab(initialTab) {
  if (initialTab === "runs" || initialTab === "automation") return "ops";
  if (initialTab === "extensions") return "installed";
  return TABS.some(([id]) => id === initialTab) ? initialTab : "installed";
}

export const PERMISSION_TEXT = {
  "instances.read": "读取实例列表和状态",
  "instances.manage": "启动和停止实例",
  "browser.control": "控制实例里的浏览器：打开网页、点击、输入和截图",
  network: "访问应用列出的网站",
  ai: "使用你配置的 AI 服务",
  mcp: "通过 MCP 使用 Cage 的全部功能，包括敏感和破坏性操作",
  "ui.window": "允许在运行时主动弹出应用窗口",
  "ui.topmost": "在应用窗口标题栏显示置顶按钮（仅由用户点击控制）",
  "instance.inject": "向匹配的实例注入扩展能力",
};

export const EVENT_LABELS = {
  "instance.started": "实例启动",
  "instance.stopped": "实例停止",
  "instance.operation_failed": "实例操作失败",
  "app.run_succeeded": "应用运行成功",
  "app.run_failed": "应用运行失败",
};

export const WEEKDAY_LABELS = [
  [0, "周日"],
  [1, "周一"],
  [2, "周二"],
  [3, "周三"],
  [4, "周四"],
  [5, "周五"],
  [6, "周六"],
];

export const PROVIDER_PRESETS = [
  { id: "deepseek", name: "DeepSeek", base_url: "https://api.deepseek.com", model: "deepseek-chat" },
  { id: "openai", name: "OpenAI", base_url: "https://api.openai.com/v1", model: "gpt-4o-mini" },
  { id: "openrouter", name: "OpenRouter", base_url: "https://openrouter.ai/api/v1", model: "openai/gpt-4o-mini" },
  { id: "siliconflow", name: "硅基流动", base_url: "https://api.siliconflow.cn/v1", model: "deepseek-ai/DeepSeek-V3" },
];

export const SOURCE_LABELS = {
  catalog: "市场安装",
  link: "热加载目录",
  file: "文件导入",
  folder: "本地目录",
};

export const STATE_TEXT = {
  running: "进行中",
  succeeded: "已完成",
  failed: "失败",
  canceled: "已取消",
  interrupted: "已中断",
};

export function formatDateTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleString(activeInterfaceLanguage() || undefined);
}

export function formatTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso);
  return d.toLocaleTimeString(activeInterfaceLanguage() || undefined);
}

export function seconds(run) {
  const end = run.ended ? new Date(run.ended) : new Date();
  return Math.max(0, Math.round((end - new Date(run.started)) / 1000));
}

export function scopeLabel(scope, tr) {
  const mode = scope?.mode || "none";
  if (mode === "all") return tr("全部实例");
  if (mode === "selected") return tr("指定 {0} 个实例", scope?.instances?.length || 0);
  return tr("停用注入");
}

export function canAppPinWindow(app) {
  return Boolean(app?.granted && (app?.granted_permissions || []).includes("ui.topmost"));
}

async function loadWindowIconData(url) {
  if (!url) return "";
  try {
    const resp = await fetch(url);
    if (!resp.ok) return "";
    const blob = await resp.blob();
    const objectUrl = URL.createObjectURL(blob);
    try {
      const img = await new Promise((resolve, reject) => {
        const el = new Image();
        el.onload = () => resolve(el);
        el.onerror = reject;
        el.src = objectUrl;
      });
      const canvas = document.createElement("canvas");
      canvas.width = 64;
      canvas.height = 64;
      const ctx = canvas.getContext("2d");
      if (!ctx) return "";
      ctx.clearRect(0, 0, 64, 64);
      ctx.drawImage(img, 0, 0, 64, 64);
      return canvas.toDataURL("image/png");
    } finally {
      URL.revokeObjectURL(objectUrl);
    }
  } catch {
    return "";
  }
}

export async function openAppWindow(app, action, runId = "") {
  const path = `/#app-window/${encodeURIComponent(app.name)}/${encodeURIComponent(action.id)}${runId ? `/${encodeURIComponent(runId)}` : ""}`;
  const { width = 520, height = 720 } = action.window || {};
  const key = action.window?.key || `app:${app.name}`;
  const bridge = nativeBridge();
  if (bridge) {
    const canPin = canAppPinWindow(app);
    const iconData = await loadWindowIconData(app.window_icon_url || app.icon_url);
    return bridge.postMessage({ action: "openAppWindow", path, key, title: app.title, width, height, canPin, iconData });
  }
  return openLinkInNewTab(path);
}

export async function openAppPage(app, spec) {
  const cleanPage = String(spec.page || "").replace(/^\/+/, "");
  const path = `/api/apps/pages/${encodeURIComponent(app.name)}/${cleanPage.split("/").map(encodeURIComponent).join("/")}`;
  const width = spec.width || 620;
  const height = spec.height || 680;
  const title = spec.title || app.title;
  const key = spec.key || `app:${app.name}`;
  const bridge = nativeBridge();
  if (bridge) {
    const canPin = canAppPinWindow(app);
    const iconData = await loadWindowIconData(app.window_icon_url || app.icon_url);
    return bridge.postMessage({ action: "openAppWindow", path, key, title, width, height, canPin, iconData });
  }
  return openLinkInNewTab(path);
}

export function uploadZip(file) {
  return hubUpload("/apps/upload", file, "application/zip");
}

export function fetchAppsOverview() {
  return hubApi("/apps");
}

export function postAppAction(body) {
  return hubApi("/apps", body);
}

export function startAppRun(name, action, inputs) {
  return hubApi("/apps/run", { name, action, inputs, client_mode: hostClientMode() });
}

export function fetchInstancesList() {
  return hubApi("/instances");
}

export function fetchAppRevision(name) {
  return hubApi(`/apps/revision/${encodeURIComponent(name)}`);
}

export function fetchAppRuns(appFilter = "") {
  const q = appFilter ? `?app=${encodeURIComponent(appFilter)}` : "";
  return hubApi(`/apps/runs${q}`);
}

export function clearAppRuns(app = "") {
  return hubApi("/apps/runs/clear", { app });
}

export function fetchAppRunDetail(id, after = 0) {
  return hubApi(`/apps/runs/${id}?after=${after}`);
}

export function cancelAppRun(id) {
  return hubApi(`/apps/runs/${id}/cancel`, {});
}

export function pauseAppRun(id) {
  return hubApi(`/apps/runs/${id}/pause`, {});
}

export function resumeAppRun(id) {
  return hubApi(`/apps/runs/${id}/resume`, {});
}

export function deleteAppRun(id) {
  return hubApi(`/apps/runs/${id}`, undefined, "DELETE");
}

export function answerAppRun(id, value) {
  return hubApi(`/apps/runs/${id}/answer`, { value });
}

export function fetchAutomation() {
  return hubApi("/automation");
}

export function postAutomation(body) {
  return hubApi("/automation", body);
}

export function fetchExtensions() {
  return hubApi("/extensions");
}

export async function openInstanceSettingsFromApps(instance) {
  const clientMode = hostClientMode();
  if (clientMode === "desktop") {
    return hubApi(`/instances/${instance}/settings/window`, { client_mode: clientMode });
  }
  const res = await openAsyncUrlInNewTab(async () => {
    const reply = await hubApi(`/instances/${instance}/settings/window`, { client_mode: clientMode });
    return reply?.url || "";
  });
  if (res.blocked) {
    throw new Error(translate("浏览器阻止了自动打开新标签页，请允许本页打开新标签页后重试。"));
  }
  return res;
}

export function fetchProviders() {
  return hubApi("/apps/providers");
}

export function postProviders(body) {
  return hubApi("/apps/providers", body);
}

export function fetchAppZipArchive(name) {
  return fetch(`/api/apps/export/${encodeURIComponent(name)}`);
}
