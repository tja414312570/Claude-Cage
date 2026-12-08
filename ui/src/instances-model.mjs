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

export const PRESET_GROUPS = ["轻量浏览器", "完整工作台", "Claude", "安卓虚拟机"];
export const UNGROUPED_FILTER = "__ungrouped__";

export function parseTagsInput(raw) {
  const out = [];
  const seen = new Set();
  for (const part of String(raw || "").split(/[,，]/)) {
    const tag = part.trim();
    if (!tag || seen.has(tag)) continue;
    seen.add(tag);
    out.push(tag);
  }
  return out;
}

/**
 * Computes total, target-group, and other-group instance counts per proxy ID.
 */
export function buildProxyGroupUsage(proxies, instances = [], targetGroup = "") {
  const cleanGroup = String(targetGroup || "").trim();
  const byProxy = new Map();
  const hasInstanceList = Array.isArray(instances) && instances.length > 0;

  if (hasInstanceList) {
    for (const inst of instances) {
      const pid = String(inst?.proxy || "").trim();
      if (!pid) continue;
      const cur = byProxy.get(pid) || { total: 0, inGroup: 0, otherGroups: 0 };
      cur.total += 1;
      const g = String(inst?.group || "").trim();
      if (cleanGroup && g === cleanGroup) {
        cur.inGroup += 1;
      } else if (cleanGroup) {
        cur.otherGroups += 1;
      }
      byProxy.set(pid, cur);
    }
  }

  for (const proxy of proxies || []) {
    if (!proxy?.id) continue;
    const existing = byProxy.get(proxy.id);
    if (existing) continue;
    const fallbackTotal = Array.isArray(proxy.used_by) ? proxy.used_by.length : 0;
    byProxy.set(proxy.id, {
      total: fallbackTotal,
      inGroup: 0,
      otherGroups: cleanGroup ? fallbackTotal : 0,
    });
  }
  return byProxy;
}

// Batch creation filters proxies by target group scope, visible name, port,
// policy country, usage status, unique exit IP and verified exit IP/country.
export function filterBatchProxies(
  proxies,
  exitInfo,
  {
    query = "",
    country = "",
    countries = [],
    verifiedOnly = false,
    unusedOnly = false,
    uniqueExitIP = false,
    instances = [],
    targetGroup = "",
  } = {},
) {
  const needle = String(query).trim().toLowerCase();
  const cleanGroup = String(targetGroup || "").trim();
  const wantedCountries = new Set(
    Array.isArray(countries) && countries.length
      ? countries.map(c => String(c || "").trim().toUpperCase()).filter(Boolean)
      : (String(country || "").trim() ? [String(country).trim().toUpperCase()] : []),
  );
  const all = proxies || [];
  const usageMap = buildProxyGroupUsage(all, instances, cleanGroup);
  const isUsedInScope = proxy => {
    if (cleanGroup) return (usageMap.get(proxy?.id)?.inGroup || 0) > 0;
    const u = usageMap.get(proxy?.id);
    return u ? u.total > 0 : (proxy?.used_by?.length || 0) > 0;
  };

  const usedExitIPs = new Set();
  if (uniqueExitIP) {
    for (const p of all) {
      if (isUsedInScope(p)) {
        const ip = String(exitOf(p, exitInfo).verification?.ip || "").trim();
        if (ip) usedExitIPs.add(ip);
      }
    }
  }
  const filtered = all.filter(proxy => {
    const info = exitOf(proxy, exitInfo).verification || {};
    const code = String(info.country_code || proxy.exit_policy?.country_code || "").toUpperCase();
    const ip = String(info.ip || "").trim();
    const used = isUsedInScope(proxy);
    const text = [
      proxy.name, proxy.node_name, proxy.port, code, info.country,
      info.ip, info.region, info.city,
    ].filter(Boolean).join(" ").toLowerCase();
    if (needle && !text.includes(needle)) return false;
    if (wantedCountries.size > 0 && !wantedCountries.has(code)) return false;
    if (verifiedOnly && !ip) return false;
    if (unusedOnly && used) return false;
    if (unusedOnly && uniqueExitIP && ip && usedExitIPs.has(ip)) return false;
    return true;
  });
  if (!uniqueExitIP) return filtered;
  const preferredIdByIP = new Map();
  for (const proxy of filtered) {
    const ip = String(exitOf(proxy, exitInfo).verification?.ip || "").trim();
    if (!ip) continue;
    const prev = preferredIdByIP.get(ip);
    const isUnused = !isUsedInScope(proxy);
    if (!prev || (prev.used && isUnused)) {
      preferredIdByIP.set(ip, { id: proxy.id, used: !isUnused });
    }
  }
  return filtered.filter(proxy => {
    const ip = String(exitOf(proxy, exitInfo).verification?.ip || "").trim();
    if (!ip) return true;
    return preferredIdByIP.get(ip)?.id === proxy.id;
  });
}

// "busy" groups durable lifecycle work so starting, stopping, copying and
// deleting cannot be mistaken for a stable running/stopped state.
export function instanceStatus(item) {
  if (item.operation?.running || item.reinitializing || item.cloning || item.deleting) return "busy";
  return instanceState(item);
}

/**
 * Resolves the uppercase exit country code of an instance from its bound proxy.
 */
export function instanceCountryCode(item, proxyById, exitInfo) {
  const proxy = item?.proxy && proxyById ? proxyById.get(item.proxy) : null;
  if (!proxy) return "";
  const info = exitOf(proxy, exitInfo).verification || {};
  return String(info.country_code || proxy.exit_policy?.country_code || "").trim().toUpperCase();
}

// The instance list is filtered by an already-created instance's name, proxy,
// stable status, labels and exit country.
export function filterInstances(items, nameQuery, proxy, status = "", group = "", tag = "", country = "", proxyById = null, exitInfo = null) {
  const query = String(nameQuery || "").trim().toLocaleLowerCase();
  const wantedCountry = String(country || "").trim().toUpperCase();
  return items.filter(item => {
    const haystack = `${item.name || ""} ${item.proxy_name || ""} ${item.proxy || ""}`.toLocaleLowerCase();
    const matchesName = !query || haystack.includes(query);
    const matchesProxy = !proxy || item.proxy === proxy;
    const matchesStatus = !status || instanceStatus(item) === status;
    const matchesGroup = !group
      ? true
      : group === UNGROUPED_FILTER
        ? !String(item.group || "").trim()
        : (item.group || "") === group;
    const matchesTag = !tag || (item.tags || []).includes(tag);
    const matchesCountry = !wantedCountry || instanceCountryCode(item, proxyById, exitInfo) === wantedCountry;
    return matchesName && matchesProxy && matchesStatus && matchesGroup && matchesTag && matchesCountry;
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
    case "group": {
      const groupRank = g => {
        const clean = String(g || "").trim();
        if (!clean) return Number.MAX_SAFE_INTEGER;
        const idx = PRESET_GROUPS.indexOf(clean);
        return idx >= 0 ? idx : PRESET_GROUPS.length;
      };
      return list.sort((a, b) =>
        groupRank(a.group) - groupRank(b.group)
        || String(a.group || "").localeCompare(String(b.group || ""))
        || byName(a, b));
    }
    case "created":
      return list.sort((a, b) => String(b.created || "").localeCompare(String(a.created || "")) || byName(a, b));
    default:
      return list;
  }
}
