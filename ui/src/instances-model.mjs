// What global management shows for one entry of GET /api/instances, and
// which actions it offers. Kept apart from the component so it can be tested.

// One of: running, service, stopped, reinitializing, cloning, deleting, unknown.
export function instanceState(item) {
  if (item.deleting) return "deleting";
  if (item.reinitializing) return "reinitializing";
  if (item.cloning) return "cloning";
  if (item.state_error) return "unknown";
  const { service, vm } = item.state || {};
  if (vm) return "running"; // also a VM left running without its service
  if (service) return "service";
  return "stopped";
}

// The actions to offer, in display order. Copying, changing the proxy and
// deleting need a stopped instance. A broken, unfinished copy or unknown
// instance can be reinitialized or deleted.
export function instanceActions(item) {
  if (item.operation?.running) {
    // The user may close the instance window while it boots. Opening it
    // again is a read-only action and must stay available during start or
    // restart; every other action waits for the durable operation.
    return ["start", "restart"].includes(item.operation.kind) ? ["open"] : [];
  }
  const state = instanceState(item);
  let actions;
  if (state === "deleting") actions = ["delete"];
  else if (state === "reinitializing" || state === "cloning" || state === "unknown") actions = ["reinitialize", "delete"];
  else if (state === "stopped") actions = ["start", "clone", "set-proxy", "rename", "reinitialize", "delete"];
  // Deletion never stops a running environment as a side effect. The user
  // must stop it first; this keeps a mistaken click from terminating work.
  else actions = ["open", "stop", "restart", "rename", "reinitialize"];
  // The legacy root environment keeps its disk and projects.
  return item.default ? actions.filter(action => action !== "delete" && action !== "reinitialize") : actions;
}

// Batch selection is for lifecycle actions. Deletion has its own stricter
// predicate below because a running instance must never be removed.
export function canBatchSelect(item) {
  return !item.operation?.running && ["running", "service", "stopped"].includes(instanceState(item));
}

export function canDeleteInstance(item) {
  return !item.default && instanceState(item) === "stopped";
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
  const changing = items.some(item => item.operation?.running || item.reinitializing || item.cloning || item.deleting);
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

// The exit measurement of a proxy: a local ensure/verify result overrides the
// cached one that came with the proxy status. Both are ExitInfo shapes, with
// the measurement itself under "verification".
export function exitOf(proxy, exitInfo) {
  return exitInfo?.[proxy?.id] || proxy?.exit || { state: "missing" };
}

// Batch creation filters proxies by the visible name, port, policy country
// and the exit IP/country returned by network verification.
export function filterBatchProxies(proxies, exitInfo, { query = "", country = "", verifiedOnly = false } = {}) {
  const needle = String(query).trim().toLowerCase();
  const wantedCountry = String(country).trim().toUpperCase();
  return (proxies || []).filter(proxy => {
    const info = exitOf(proxy, exitInfo).verification || {};
    const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
    const text = [
      proxy.name, proxy.node_name, proxy.port, code, info.country,
      info.ip, info.region, info.city,
    ].filter(Boolean).join(" ").toLowerCase();
    if (needle && !text.includes(needle)) return false;
    if (wantedCountry && code !== wantedCountry) return false;
    if (verifiedOnly && !info.ip) return false;
    return true;
  });
}

// "busy" groups durable lifecycle work so starting, stopping, copying and
// deleting cannot be mistaken for a stable running/stopped state.
export function instanceStatus(item) {
  if (item.operation?.running || item.reinitializing || item.cloning || item.deleting) return "busy";
  return instanceState(item);
}

// The instance list is filtered by an already-created instance's name, proxy,
// stable status and labels. These controls never participate in creating an
// instance.
export function filterInstances(items, nameQuery, proxy, status = "", group = "", tag = "") {
  const query = String(nameQuery || "").trim().toLocaleLowerCase();
  return items.filter(item => {
    const haystack = `${item.name || ""} ${item.proxy_name || ""} ${item.proxy || ""}`.toLocaleLowerCase();
    const matchesName = !query || haystack.includes(query);
    const matchesProxy = !proxy || item.proxy === proxy;
    const matchesStatus = !status || instanceStatus(item) === status;
    const matchesGroup = !group || (item.group || "") === group;
    const matchesTag = !tag || (item.tags || []).includes(tag);
    return matchesName && matchesProxy && matchesStatus && matchesGroup && matchesTag;
  });
}

// The groups and tags in use, ordered, for the filter selects.
export function instanceLabels(items) {
  const groups = new Set(), tags = new Set();
  for (const item of items || []) {
    if (item.group) groups.add(item.group);
    for (const tag of item.tags || []) tags.add(tag);
  }
  return { groups: [...groups].sort(), tags: [...tags].sort() };
}

// How the list is ordered. An empty order keeps the registry's own order.
const stateOrder = { running: 0, service: 1, stopped: 2, busy: 3, unknown: 4 };

// sortInstances orders a copy of the list: by name, by what runs, by the
// proxy it is bound to, or newest first. Ties fall back to the name, so the
// order does not jump around between refreshes.
export function sortInstances(items, order = "") {
  const list = [...(items || [])];
  const byName = (a, b) => String(a.name || "").localeCompare(String(b.name || ""));
  switch (order) {
    case "name":
      return list.sort(byName);
    case "state":
      return list.sort((a, b) =>
        (stateOrder[instanceStatus(a)] ?? 4) - (stateOrder[instanceStatus(b)] ?? 4) || byName(a, b));
    case "proxy":
      return list.sort((a, b) =>
        String(a.proxy_name || "").localeCompare(String(b.proxy_name || "")) || byName(a, b));
    case "created":
      return list.sort((a, b) => String(b.created || "").localeCompare(String(a.created || "")) || byName(a, b));
    default:
      return list;
  }
}
