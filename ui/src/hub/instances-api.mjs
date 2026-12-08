import { hubApi, hubUpload } from "./api.mjs";
import { waitOperation } from "../instances-model.mjs";
import { hostClientMode } from "./runtime-env.mjs";

export function storedViewMode() {
  try {
    return localStorage.getItem("cage-hub-instance-view") === "grid" ? "grid" : "list";
  } catch {
    return "list";
  }
}

export function saveViewMode(viewMode) {
  try {
    localStorage.setItem("cage-hub-instance-view", viewMode);
  } catch {}
}

export function desktopQuery(target) {
  const params = new URLSearchParams();
  if (target.target && target.target !== "browser") params.set("target", target.target);
  if (target.id) params.set("id", target.id);
  if (target.plugin) params.set("plugin", target.plugin);
  if (target.app) params.set("app", target.app);
  const text = params.toString();
  return text ? `?${text}` : "";
}

export function fetchInstancesOverview() {
  return Promise.all([hubApi("/instances"), hubApi("/proxies"), hubApi("/base/versions")]);
}

export function sendInstanceCommand(body) {
  return hubApi("/instances", { request_id: crypto.randomUUID(), ...body });
}

export function postInstances(body) {
  return hubApi("/instances", body);
}

export function fetchInstanceDefaults() {
  return hubApi("/instance-defaults");
}

export function importInstancePackage(name, proxy, file) {
  const query = new URLSearchParams({ name, proxy });
  return hubUpload(`/instances/import?${query}`, file);
}

export function fetchInstanceApps(instanceId) {
  return hubApi(`/instances/${instanceId}/apps`);
}

export function triggerInstanceAppAction(instanceId, kind, app, action) {
  const path = kind === "claude"
    ? `/instances/${instanceId}/claude-desktop/${action}`
    : `/instances/${instanceId}/apps/${app.plugin}/${app.id}/${action}`;
  return hubApi(path, {});
}

export function sendInstanceDesktopInput(instanceId, body) {
  return hubApi(`/instances/${instanceId}/desktop/input`, body);
}

export function fetchInstanceNetwork(instanceId) {
  return hubApi(`/instances/${instanceId}/network`);
}

export function updateInstanceNetwork(instanceId, body) {
  return hubApi(`/instances/${instanceId}/network`, body);
}

export function runInstanceNetworkCheck(instanceId) {
  return hubApi(`/instances/${instanceId}/network-check`, {});
}

export function fetchInstanceSettingsLease() {
  return hubApi("/instance-settings/lease");
}

export function releaseInstanceSettingsLease(session) {
  return hubApi("/instance-settings/lease", { instance: "", session, force: true });
}

export function openInstanceSettingsWindow(instanceId) {
  return hubApi(`/instances/${instanceId}/settings/window`, { client_mode: hostClientMode() });
}

export function ensureProxyExitStatus(proxyId, force = false) {
  return hubApi("/proxies", { action: force ? "verify" : "ensure-exit", proxy: proxyId });
}

export function waitInstanceOperation(operationId) {
  return waitOperation(operationId, id => hubApi(`/v1/operations/${id}`));
}
