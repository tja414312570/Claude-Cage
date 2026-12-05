// What global management shows for one entry of GET /api/instances, and
// which actions it offers. Kept apart from the component so it can be tested.

// One of: running, service, stopped, cloning, deleting, unknown.
export function instanceState(item) {
  if (item.deleting) return "deleting";
  if (item.cloning) return "cloning";
  if (item.state_error) return "unknown";
  const { service, vm } = item.state || {};
  if (vm) return "running"; // also a VM left running without its service
  if (service) return "service";
  return "stopped";
}

// The actions to offer, in display order. Copying, changing the proxy and
// deleting need a stopped instance; an unfinished copy or deletion can only
// be deleted.
export function instanceActions(item) {
  if (item.operation?.running) {
    // The user may close the instance window while it boots. Opening it
    // again is a read-only action and must stay available during start or
    // restart; every other action waits for the durable operation.
    return ["start", "restart"].includes(item.operation.kind) ? ["open"] : [];
  }
  const state = instanceState(item);
  let actions;
  if (state === "deleting" || state === "cloning" || state === "unknown") actions = ["delete"];
  else if (state === "stopped") actions = ["start", "clone", "set-proxy", "rename", "delete"];
  else actions = ["open", "stop", "restart", "rename", "delete"];
  // The legacy root environment keeps its disk and projects.
  return item.default ? actions.filter(action => action !== "delete") : actions;
}

// Deleting a running instance is allowed, but the stop must finish before the
// files can be removed. The confirmation page explains and performs both.
export function deleteStopsFirst(item) {
  return ["running", "service"].includes(instanceState(item));
}

// waitOperation follows a durable operation until it ends. It returns the
// finished record only on success; failures and timeouts are errors for the
// caller to show in the instance row.
export async function waitOperation(id, fetchOperation, options = {}) {
  const interval = options.interval ?? 1000;
  const timeout = options.timeout ?? 30 * 60 * 1000;
  const now = options.now ?? (() => Date.now());
  const sleep = options.sleep ?? (ms => new Promise(resolve => setTimeout(resolve, ms)));
  const deadline = now() + timeout;
  for (;;) {
    const op = await fetchOperation(id);
    options.onUpdate?.(op);
    if (!op.running) {
      if (op.state === "succeeded") return op;
      throw new Error(op.error || op.message || "操作失败");
    }
    if (now() >= deadline) throw new Error("操作仍在运行，请到“操作”页查看进度。");
    await sleep(interval);
  }
}

// Only a running instance has a browser to preview.
export function canPreview(item) {
  return instanceState(item) === "running" && Boolean(item.state?.service) && !item.operation?.running;
}

// How long to wait before asking again: soon while something is changing,
// never while the window is hidden.
export function pollDelay(items, visible) {
  if (!visible) return 0;
  const changing = items.some(item => item.operation?.running || item.cloning || item.deleting);
  return changing ? 1500 : 5000;
}

// The name offered for a copy: "name 2", "name 3"… not already used.
export function copyName(source, items) {
  const taken = new Set(items.map(item => item.name.toLowerCase()));
  for (let n = 2; ; n++) {
    const candidate = `${source} ${n}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
}

// The default name for a new instance. Existing Cage names reserve their
// numbers even when other custom names are present.
export function nextInstanceName(items, prefix = "cage") {
  const pattern = new RegExp(`^${prefix}-(\\d+)$`, "i");
  let highest = 0;
  for (const item of items) {
    const match = pattern.exec(String(item.name || "").trim());
    if (match) highest = Math.max(highest, Number(match[1]));
  }
  return `${prefix}-${String(highest + 1).padStart(2, "0")}`;
}

// A compact size for the instance row, status bar and settings. Binary units
// match how the workbench reports disks and memory.
export function formatBytes(bytes, digits = 1) {
  let value = Number(bytes);
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  const places = unit === 0 ? 0 : value >= 100 ? 0 : digits;
  return `${value.toFixed(places)} ${units[unit]}`;
}

// The proxy offered by default: the one with fewest instances, then by name.
export function suggestedProxy(proxies) {
  const usable = proxies.filter(p => !p.problem);
  const pool = usable.length ? usable : proxies;
  return [...pool].sort((a, b) => (a.used_by?.length || 0) - (b.used_by?.length || 0) || a.name.localeCompare(b.name))[0]?.id || "";
}

// "busy" groups durable lifecycle work so starting, stopping, copying and
// deleting cannot be mistaken for a stable running/stopped state.
export function instanceStatus(item) {
  if (item.operation?.running || item.cloning || item.deleting) return "busy";
  return instanceState(item);
}

// The instance list is filtered by an already-created instance's name, proxy
// and stable status. These controls never participate in creating an instance.
export function filterInstances(items, nameQuery, proxy, status = "") {
  const query = String(nameQuery || "").trim().toLocaleLowerCase();
  return items.filter(item => {
    const matchesName = !query || String(item.name || "").toLocaleLowerCase().includes(query);
    const matchesProxy = !proxy || item.proxy === proxy;
    const matchesStatus = !status || instanceStatus(item) === status;
    return matchesName && matchesProxy && matchesStatus;
  });
}
