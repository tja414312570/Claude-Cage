import { localizeBackendMessage } from "../backend-message.mjs";
import { translate } from "../message-catalog.mjs";

// Requests to the global management service. Its errors are short texts
// written by Cage; they are shown translated.
export async function hubApi(path, body) {
  const options = body === undefined
    ? { method: "GET", credentials: "same-origin" }
    : { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
  let response;
  try {
    response = await fetch("/api" + path, options);
  } catch {
    throw new Error(translate("全局管理服务没有响应。请运行 cage hub 重新打开。"));
  }
  if (!response.ok) {
    const text = (await response.text()).trim();
    const error = new Error(response.status === 401
      ? translate("全局管理的会话已失效。请运行 cage hub 重新打开。")
      : text ? localizeBackendMessage(text, translate) : translate("请求失败（HTTP {0}）", response.status));
    error.status = response.status;
    throw error;
  }
  return response.json();
}

// hubUpload streams a local file to a raw-body endpoint. It deliberately does
// not load the archive into JavaScript memory.
export async function hubUpload(path, file) {
  let response;
  try {
    response = await fetch("/api" + path, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/x-cageenv" },
      body: file,
    });
  } catch {
    throw new Error(translate("全局管理服务没有响应。请运行 cage hub 重新打开。"));
  }
  if (!response.ok) {
    const text = (await response.text()).trim();
    throw new Error(text ? localizeBackendMessage(text, translate) : translate("请求失败（HTTP {0}）", response.status));
  }
  return response.json();
}

// The entry address carries a one-time ticket as "?t=". It opens a session
// once and is removed from the address bar.
export async function openSession() {
  const ticket = new URLSearchParams(location.search).get("t");
  if (ticket) {
    history.replaceState(null, "", location.pathname + location.hash);
    await hubApi("/session", { token: ticket });
  }
}
