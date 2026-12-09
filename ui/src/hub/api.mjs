import { localizeBackendMessage } from "../backend-message.mjs";
import { translate } from "../message-catalog.mjs";
import { nativeBridge } from "./runtime-env.mjs";

const hubIDHeader = "X-Cage-Hub-ID";
const sessionExpired = response =>
  response.status === 401 && response.headers.get("X-Cage-Recovery") === "hub-session";

export function createHubTransport(fetcher) {
  let hubID = "";
  let generation = 0;
  let renewal;
  let disconnected = false;
  const listeners = new Set();
  const setDisconnected = next => {
    if (next === disconnected) return;
    disconnected = next;
    for (const listener of listeners) listener(next);
  };
  const connectionError = (uncertain = false) => {
    setDisconnected(true);
    return new Error(uncertain
      ? translate("{0}失败：工作台与 Cage 后台的连接已中断。请点击重新连接；若刚才正在保存或上传，恢复后先核对结果再重试。", translate("操作"))
      : translate("连接中断"));
  };
  const send = async (path, options) => {
    const headers = { ...options.headers };
    if (hubID) headers[hubIDHeader] = hubID;
    let response;
    try {
      response = await fetcher(path, { ...options, headers, credentials: "same-origin", redirect: "error" });
    } catch {
      throw connectionError(options.method !== "GET" && options.method !== "HEAD" && path !== "/api/session");
    }
    const target = response.headers.get(hubIDHeader);
    if (hubID && target !== hubID) throw connectionError();
    if (target) hubID = target;
    return response;
  };
  const renew = (observedGeneration) => {
    if (observedGeneration !== generation) return Promise.resolve();
    if (!renewal) {
      // This is the same entry response that sets the local session on a
      // normal visit. HEAD refreshes the cookie without replacing the page.
      renewal = send("/", { method: "HEAD", cache: "no-store" }).then(response => {
        if (!response.ok || !hubID) throw connectionError();
        generation++;
      }).finally(() => { renewal = undefined; });
    }
    return renewal;
  };
  return {
    subscribe(listener) {
      listeners.add(listener);
      listener(disconnected);
      return () => { listeners.delete(listener); };
    },
    async request(path, options) {
      const observedGeneration = generation;
      let response = await send("/api" + path, options);
      // Only the session middleware marks a request as rejected before it
      // enters a handler. Business 401s and lost responses are never retried.
      if (path !== "/session" && sessionExpired(response)) {
        await renew(observedGeneration);
        response = await send("/api" + path, options);
        if (sessionExpired(response)) throw connectionError();
      }
      if (response.ok) setDisconnected(false);
      return response;
    },
  };
}

const transport = createHubTransport((path, options) => fetch(path, options));
export const subscribeHubConnection = transport.subscribe;

export async function reconnectHub() {
  // The native host can find its own Hub even if it is stopped or moved to
  // another port. Leave recovery at the current origin to normal browser tabs.
  const bridge = nativeBridge();
  try {
    return await hubApi("/hub");
  } catch (error) {
    if (!bridge || !await bridge.postMessage({ action: "reconnect" })) throw error;
    return null; // The native app will navigate after starting its backend.
  }
}

// Requests to the global management service. Its errors are short texts
// written by Cage; they are shown translated.
export function hubApi(path, body, method, extraHeaders = null) {
  const headers = body === undefined
    ? (extraHeaders ? { ...extraHeaders } : undefined)
    : { "Content-Type": "application/json", ...(extraHeaders || {}) };
  const options = body === undefined
    ? { method: "GET", ...(headers ? { headers } : {}) }
    : { method: method || "POST", headers, body: JSON.stringify(body) };
  return transport.request(path, options).then(jsonResponse);
}

async function jsonResponse(response) {
  if (!response.ok) {
    const text = (await response.text()).trim();
    let payload = null;
    try { payload = JSON.parse(text); } catch {}
    const error = new Error(payload?.code === "settings_locked" ? translate("另一个实例的设置尚未保存。请先完成或关闭那个设置窗口。")
      : payload?.error ? localizeBackendMessage(payload.error, translate)
      : text ? localizeBackendMessage(text, translate) : translate("请求失败（HTTP {0}）", response.status));
    error.status = response.status;
    error.payload = payload;
    throw error;
  }
  return response.json();
}

// hubUpload streams a local file to a raw-body endpoint. It deliberately does
// not load the archive into JavaScript memory.
export function hubUpload(path, file, contentType = "application/x-cageenv") {
  return transport.request(path, {
    method: "POST",
    headers: { "Content-Type": contentType },
    body: file,
  }).then(jsonResponse);
}

// The entry address carries a one-time ticket as "?t=". It opens a session
// once and is removed from the address bar.
export async function openSession() {
  const ticket = new URLSearchParams(location.search).get("t");
  if (ticket) {
    history.replaceState(null, "", location.pathname + location.hash);
    try {
      await hubApi("/session", { token: ticket });
    } catch (error) {
      // If the backend restarted after the entry page loaded, its ticket is
      // already stale. The next Hub read can establish a normal local session.
      if (error.status !== 401) throw error;
    }
  }
}
